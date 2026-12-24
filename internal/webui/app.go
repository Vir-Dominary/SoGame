// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 SoGame Contributors
//
// This file is part of SoGame.
//
// SoGame is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// SoGame is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with SoGame. If not, see <https://www.gnu.org/licenses/>.

package app

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"sogame/internal/config"
	"sogame/internal/diagnose"
	"sogame/internal/logger"
	"sogame/internal/n2n"
	"sogame/internal/natdetect"
	"sogame/internal/nic"
	"sogame/internal/platform"
	"sogame/internal/plugin"
	"sogame/internal/plugins"
	"sogame/internal/plugins/civ6"
	"sogame/internal/syspath"
	tapadapter "sogame/internal/tap"
	"sogame/internal/updater"
)

type AppState string

const (
	StateDisconnected AppState = "disconnected"
	StateConnecting   AppState = "connecting"
	StateConnected    AppState = "connected"
	StateFailed       AppState = "failed"
)

// 联机模式
type AppMode string

const (
	ModeClassic AppMode = "classic" // 经典模式：n2n + tap 网卡
	ModeExpress AppMode = "express" // 极速模式：netbird + wireguard
)

type App struct {
	mu       sync.Mutex
	ctx      context.Context
	edge     *n2n.Edge
	cfg      *config.Config
	state    AppState
	errMsg   string
	express  *ExpressController
	natResult *natdetect.NATResult
	plugins  *plugin.Manager
	hostIP   string // 房主 VPN IP，从邀请码解析获得（为空表示自己是房主）
	isHost    bool  // 是否为房主（由前端创建/加入模式显式指定，避免 IP 比较误判）
	// lastUpdateManifest 缓存最近一次 CheckUpdate 的结果，供
	// PerformUpdate 校验前端回传参数与会话内版本信息一致。
	lastUpdateManifest *updater.UpdateInfo
	// classicBusy 经典模式连接编排互斥（M-W1）：Wails 每个 JS 调用
	// 独立 goroutine，连点两次"连接"会并发执行 TAP 安装与 edge 启动
	//（适配器 before/after 快照差分互相污染、双 edge 进程竞态）。
	// Disconnect 不占此位——用户中断权优先，必须总能执行。
	classicBusy bool
}

func NewApp() *App {
	cfg, err := config.LoadOrCreate()
	if err != nil {
		logger.Errorf("failed to load config: %v", err)
		cfg = config.DefaultConfig()
	}

	// 构造极速模式控制器。NetBird 守护进程不可用时控制器会携带错误状态，
	// 前端通过 ExpressGetState() 读取错误并引导用户修复。
	roomAPIURL := cfg.RoomAPIURL
	if roomAPIURL == "" {
		roomAPIURL = config.DefaultRoomAPIURL
	}
	express := NewWindowsExpressController(roomAPIURL)

	return &App{
		edge:     &n2n.Edge{},
		cfg:      cfg,
		state:    StateDisconnected,
		plugins:  plugin.NewManager(plugins.All()...),
		express:  express,
	}
}

func (a *App) Startup(ctx context.Context) {
	a.mu.Lock()
	a.ctx = ctx
	a.mu.Unlock()

	// 启动极速模式控制器（后台刷新房间视图与守护进程状态）
	if a.express != nil {
		a.express.Startup(ctx)
		a.express.StartExpressStateRefresh(ctx)
	}
}

func (a *App) Shutdown(ctx context.Context) {
	a.mu.Lock()
	edge := a.edge
	express := a.express
	a.mu.Unlock()

	if edge != nil {
		if err := edge.Stop(); err != nil {
			logger.Warnf("shutdown: failed to stop edge: %v", err)
		} else {
			logger.Infof("shutdown: edge process stopped")
		}
	}
	if err := n2n.KillOrphanEdgeProcess(); err != nil {
		logger.Warnf("shutdown: failed to kill orphan edge process: %v", err)
	}

	if express != nil {
		express.Shutdown(ctx)
	}
}

func (a *App) GetState() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return string(a.state)
}

func (a *App) GetErrorMessage() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.errMsg
}

type ConfigInfo struct {
	Community string `json:"community"`
	IP        string `json:"ip"`
	KeyMasked string `json:"keyMasked"`
	KeySet    bool   `json:"keySet"`
	Supernode string `json:"supernode"`
}

func maskKey(key string) string {
	if key == "" {
		return "(none)"
	}
	if len(key) <= 4 {
		return "****"
	}
	return key[:2] + "****" + key[len(key)-2:]
}

func (a *App) GetConfig() ConfigInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	supernode := a.cfg.Supernode
	if supernode == "" {
		supernode = config.DefaultSupernode // 空 = 跟随内置默认，展示生效值
	}
	return ConfigInfo{
		Community: a.cfg.Community,
		IP:        a.cfg.IP,
		KeyMasked: maskKey(a.cfg.Key),
		KeySet:    a.cfg.Key != "",
		Supernode: supernode,
	}
}

type NodeInfo struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

type NodeLatencyInfo struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Latency int    `json:"latency"`
}

func (a *App) GetNodes() []NodeInfo {
	nodes := n2n.GetKnownNodes()
	result := make([]NodeInfo, 0, len(nodes))
	for _, node := range nodes {
		result = append(result, NodeInfo{Name: node.Name, Address: node.Address})
	}
	return result
}

// latencyMu 保证节点测速 goroutine 单飞：连续调用（用户反复点测速）
// 不会叠加多轮全节点 ping。
var latencyMu sync.Mutex

func (a *App) GetNodesWithLatency() []NodeLatencyInfo {
	nodes := n2n.GetKnownNodes()
	out := make([]NodeLatencyInfo, 0, len(nodes))
	for _, node := range nodes {
		out = append(out, NodeLatencyInfo{
			Name:    node.Name,
			Address: node.Address,
			Latency: -2,
		})
	}

	if !latencyMu.TryLock() {
		// 已有一轮测速在跑：本轮结果仍会通过事件下发，直接复用。
		return out
	}
	go func() {
		defer latencyMu.Unlock()
		results := n2n.MeasureAllNodesLatency()
		updated := make([]NodeLatencyInfo, 0, len(results))
		for _, r := range results {
			updated = append(updated, NodeLatencyInfo{
				Name:    r.Name,
				Address: r.Address,
				Latency: r.Latency,
			})
		}
		a.mu.Lock()
		ctx := a.ctx
		a.mu.Unlock()
		if ctx != nil {
			runtime.EventsEmit(ctx, "nodeLatencyUpdated", updated)
		}
	}()

	return out
}

type inviteData struct {
	Community string `json:"c"`
	Key       string `json:"k"`
	Supernode string `json:"s"`
	// HostIP 是房主在虚拟网中的稳定 IP（generateStableIP 派生）。
	// 随邀请码 v3 分发（bit1），客机侧插件（如文明6 注入）用作发现目标；
	// 纯经典模式场景无消费者时仅作为信息携带，不影响连接。
	HostIP string `json:"h,omitempty"`
}

const communityPrefix = "community-"

// encodeInvite 将邀请数据编码为邀请码。
// 优先使用 v3 分组紧凑格式（SG-XXXX-XXXX，Crockford Base32 + crc8，
// 见 invite_codec.go——2026-12-22 标准化），不满足条件时回退到 v1 JSON 格式。
// v2（整串 base64url）不再生成，保留解码兼容。
func encodeInvite(data inviteData) (string, error) {
	// 尝试 v3 格式：标准 "community-XXX" 社区名 + 16 字节 hex 密钥
	if strings.HasPrefix(data.Community, communityPrefix) {
		if code, err := encodeInviteV3(data, config.DefaultSupernode); err == nil {
			return code, nil
		}
	}

	// 尝试 v2 格式：仅适用于标准 "community-XXX" 社区名 + hex 密钥
	if strings.HasPrefix(data.Community, communityPrefix) {
		if keyBytes, err := hex.DecodeString(data.Key); err == nil {
			communityShort := data.Community[len(communityPrefix):]
			keyB64 := base64.RawURLEncoding.EncodeToString(keyBytes)
			inner := communityShort + "|" + keyB64 + "|" + data.Supernode + "|" + data.HostIP
			return base64.RawURLEncoding.EncodeToString([]byte(inner)), nil
		}
	}

	// 回退到 v1 JSON 格式
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		return "", fmt.Errorf("生成邀请码失败: %w", err)
	}
	return base64.StdEncoding.EncodeToString(jsonBytes), nil
}

// decodeInvite 解码邀请码，同时支持 v3（SG- 分组格式）、v2（紧凑格式）
// 与 v1（JSON + standard base64）。存量用户的旧码始终可用。
func decodeInvite(code string) (*inviteData, error) {
	// 长度上限：邀请码是"群名+密钥+节点"的紧凑编码，正常在数百字节内；
	// 超长输入只会是畸形数据，提前拒绝避免无谓的 base64 内存放大。
	const maxInviteLength = 8 << 10
	if len(code) == 0 || len(code) > maxInviteLength {
		return nil, fmt.Errorf("无效的邀请码格式")
	}

	// 尝试 v3：SG- 前缀（大小写不敏感 + 纠错映射在解码器内处理）。
	// 省略形态（编码时 supernode=默认节点）返回空，此处回填当前默认——
	// 下游 NormalizeSupernode 迁移机制不变（默认节点废弃时仍会被替换）。
	if data, err := decodeInviteV3(code); err == nil {
		if data.Supernode == "" {
			data.Supernode = config.DefaultSupernode
		}
		return data, nil
	}

	// 尝试 v1：standard base64 + JSON
	if decoded, err := base64.StdEncoding.DecodeString(code); err == nil {
		s := string(decoded)
		if strings.HasPrefix(s, "{") {
			var data inviteData
			if err := json.Unmarshal(decoded, &data); err == nil {
				return &data, nil
			}
		}
		// 也可能是用 standard base64 编码的 v2 格式
		if data, err := parseInviteV2(s); err == nil {
			return data, nil
		}
	}

	// 尝试 v2：base64url（无填充）
	if decoded, err := base64.RawURLEncoding.DecodeString(code); err == nil {
		if data, err := parseInviteV2(string(decoded)); err == nil {
			return data, nil
		}
	}

	return nil, fmt.Errorf("无效的邀请码格式")
}

// parseInviteV2 解析 v2 格式的邀请码内容（已 base64 解码后的字符串）。
// 格式：<community_short>|<key_base64url>|<supernode>[|<host_ip>]
// 第 4 字段 host_ip 为可选（旧版 v2 邀请码不含此字段）。
func parseInviteV2(s string) (*inviteData, error) {
	parts := strings.SplitN(s, "|", 4)
	if len(parts) < 3 {
		return nil, fmt.Errorf("v2 格式字段数不足")
	}

	keyBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("v2 密钥解码失败: %w", err)
	}

	data := &inviteData{
		Community: communityPrefix + parts[0],
		Key:       hex.EncodeToString(keyBytes),
		Supernode: parts[2],
	}
	if len(parts) >= 4 {
		data.HostIP = parts[3]
	}
	return data, nil
}

func getStableDeviceID() string {
	hostname, err := os.Hostname()
	if err != nil {
		hostname = "unknown"
	}
	exePath, err := os.Executable()
	if err != nil {
		exePath = "default"
	}
	h := sha256.New()
	h.Write([]byte(hostname + exePath))
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func generateStableIP(deviceID, community string) string {
	h := sha256.New()
	h.Write([]byte(deviceID + community))
	hash := hex.EncodeToString(h.Sum(nil))
	b, _ := hex.DecodeString(hash[:4])
	host := int(b[0])%254 + 1
	return fmt.Sprintf("10.10.10.%d", host)
}

func (a *App) GenerateInvite(supernode string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.cfg.Community == "" {
		return "", fmt.Errorf("社区名为空")
	}

	if a.cfg.Key == "" {
		keyBytes := make([]byte, 16)
		if _, err := rand.Read(keyBytes); err != nil {
			return "", fmt.Errorf("生成密钥失败: %w", err)
		}
		a.cfg.Key = hex.EncodeToString(keyBytes)
		if err := config.SaveCached(a.cfg); err != nil {
			return "", fmt.Errorf("保存密钥失败: %w", err)
		}
		logger.Infof("自动生成房间密钥: %s", maskKey(a.cfg.Key))
	}

	deviceID := getStableDeviceID()
	hostIP := generateStableIP(deviceID, a.cfg.Community)

	data := inviteData{
		Community: a.cfg.Community,
		Key:       a.cfg.Key,
		Supernode: supernode,
		HostIP:    hostIP,
	}
	if data.Supernode == "" {
		// 防御：前端未传节点时以当前默认节点编码，保证邀请码自足可用
		data.Supernode = config.DefaultSupernode
	}

	return encodeInvite(data)
}

func (a *App) ConnectWithInvite(code string) error {
	return a.connectWithInvite(code, false)
}

// ConnectAsHost 以房主身份连接房间。房主无需注入，仅加入者需要注入。
func (a *App) ConnectAsHost(code string) error {
	return a.connectWithInvite(code, true)
}

// connectWithInvite 解析邀请码并连接房间，同时设置房主身份标志。
// isHost 为 true 表示当前用户是房主（创建房间），为 false 表示加入者。
func (a *App) connectWithInvite(code string, isHost bool) error {
	data, err := decodeInvite(code)
	if err != nil {
		return fmt.Errorf("邀请码解析失败: %w", err)
	}

	if data.Community == "" {
		return fmt.Errorf("邀请码中缺少群名")
	}
	if data.Supernode == "" {
		return fmt.Errorf("邀请码中缺少中心节点")
	}

	// 旧邀请码可能内嵌已下线的中心节点地址；命中废弃名单时替换为当前默认，
	// 使节点下线后已传播的邀请码仍可使用。
	if normalized := config.NormalizeSupernode(data.Supernode); normalized != data.Supernode {
		logger.Infof("邀请码中的中心节点已下线，替换为当前默认节点: %s", n2n.MaskSupernode(data.Supernode))
		data.Supernode = normalized
	}

	deviceID := getStableDeviceID()
	ip := generateStableIP(deviceID, data.Community)

	logger.Infof("邀请码解析成功:")
	logger.Infof("  群名: %s", data.Community)
	logger.Infof("  中心节点: %s", n2n.MaskSupernode(data.Supernode))
	if data.Key != "" {
		logger.Infof("  密钥: %s", maskKey(data.Key))
	}
	if data.HostIP != "" {
		logger.Infof("  房主IP: %s", data.HostIP)
	}
	logger.Infof("  分配IP: %s", ip)
	logger.Infof("  身份: %s", map[bool]string{true: "房主", false: "加入者"}[isHost])

	// 保存房主 IP 和身份标志供插件使用（加锁防止与 pluginSession 竞争）
	a.mu.Lock()
	a.hostIP = data.HostIP
	a.isHost = isHost
	a.mu.Unlock()

	return a.Connect(data.Community, ip, data.Key, data.Supernode)
}

func (a *App) Connect(community, ip, key, supernode string) error {
	// 经典模式命令互斥：连接编排（TAP 安装可达数十秒 + edge 启动）期间
	// 拒绝并发连接请求（连点两次"连接"会让两轮快照差分与 edge 启动互相
	// 踩踏）。Disconnect 不占位——中断权优先。
	a.mu.Lock()
	if a.classicBusy {
		a.mu.Unlock()
		return errors.New("连接操作正在进行中，请等待完成")
	}
	a.classicBusy = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.classicBusy = false
		a.mu.Unlock()
	}()

	// 输入校验必须在任何落盘与进程编排之前：前端传入的字符串将直接进入
	// edge.exe argv 与 config.yaml，非法值会造成 argv 语义注入或配置损坏
	// （此前校验只在下次启动 LoadOrCreate 时触发，为时已晚）。
	if err := config.ValidateCommunity(community); err != nil {
		return fmt.Errorf("群名无效: %w", err)
	}
	if err := config.ValidateIP(ip); err != nil {
		return fmt.Errorf("IP 地址无效: %w", err)
	}
	if key != "" {
		if err := config.ValidateKey(key); err != nil {
			return fmt.Errorf("密钥无效: %w", err)
		}
	}
	// 归一化中心节点：废弃节点替换为当前默认；空值跟随默认。
	supernode = config.NormalizeSupernode(supernode)
	if supernode == "" {
		supernode = config.DefaultSupernode
	}
	if err := config.ValidateSupernode(supernode); err != nil {
		return fmt.Errorf("中心节点地址无效: %w", err)
	}

	a.mu.Lock()
	a.state = StateConnecting
	a.errMsg = ""
	a.cfg.Community = community
	a.cfg.IP = ip
	if key != "" {
		a.cfg.Key = key
	}
	// 生效值等于内置默认时存空，避免默认值固化导致未来节点迁移无法穿透
	if supernode == config.DefaultSupernode {
		a.cfg.Supernode = ""
	} else {
		a.cfg.Supernode = supernode
	}
	cfgSnapshot := *a.cfg
	keySet := a.cfg.Key != ""
	a.mu.Unlock()

	if err := config.SaveCached(&cfgSnapshot); err != nil {
		a.mu.Lock()
		a.state = StateFailed
		a.errMsg = fmt.Sprintf("保存配置失败: %v", err)
		a.mu.Unlock()
		return fmt.Errorf("保存配置失败: %w", err)
	}

	if !keySet {
		a.mu.Lock()
		a.state = StateFailed
		a.errMsg = "请先设置密码"
		a.mu.Unlock()
		return fmt.Errorf("请先设置密码")
	}

	status, err := platform.EnsureSoGameAdapter()
	if err != nil || (status != platform.TapInstallSuccess && status != platform.TapAlreadyInstalled) {
		a.mu.Lock()
		a.state = StateFailed
		a.errMsg = fmt.Sprintf("网络适配器安装失败: %v", err)
		a.mu.Unlock()
		return fmt.Errorf("网络适配器安装失败: %w", err)
	}

	a.edge.SetConnectionStateCallback(func(state n2n.ConnectionState) {
		a.mu.Lock()
		defer a.mu.Unlock()
		switch state {
		case n2n.StateConnecting:
			a.state = StateConnecting
			a.errMsg = ""
		case n2n.StateConnected:
			a.state = StateConnecting
			a.errMsg = ""
		case n2n.StateRegistered:
			a.state = StateConnected
			a.errMsg = ""
		case n2n.StateError:
			a.state = StateFailed
			a.errMsg = "连接过程中发生错误"
		case n2n.StateDisconnected:
			a.state = StateDisconnected
			a.errMsg = ""
		}
	})

	a.edge.SetStatusCallback(func(isRunning bool, message string) {
		if !isRunning {
			a.mu.Lock()
			a.state = StateDisconnected
			a.errMsg = message
			a.mu.Unlock()
		}
	})

	a.mu.Lock()
	a.state = StateConnecting
	a.mu.Unlock()

	// edge 需要生效值（supernode 已回落默认）；a.cfg 中默认节点存空以便
	// 未来默认节点迁移时穿透，因此传副本给 edge，不影响已持久化的配置。
	a.mu.Lock()
	edgeCfg := *a.cfg
	a.mu.Unlock()
	edgeCfg.Supernode = supernode
	err = a.edge.Start(&edgeCfg)
	if err != nil {
		a.mu.Lock()
		a.state = StateFailed
		a.errMsg = fmt.Sprintf("连接失败: %v", err)
		a.mu.Unlock()
		return fmt.Errorf("连接失败: %w", err)
	}

	return nil
}

func (a *App) Disconnect() error {
	err := a.edge.Stop()
	if err != nil {
		a.mu.Lock()
		a.errMsg = fmt.Sprintf("断开失败: %v", err)
		a.mu.Unlock()
		return err
	}

	if fwErr := platform.RemoveFirewallRule(); fwErr != nil {
		logger.Warnf("断开连接时移除防火墙规则失败: %v", fwErr)
	}

	a.mu.Lock()
	a.state = StateDisconnected
	a.errMsg = ""
	a.hostIP = ""
	a.isHost = false
	a.mu.Unlock()
	return nil
}

func (a *App) IsNetworkAdapterReady() bool {
	return platform.IsNetworkAdapterReady()
}

func (a *App) OpenLogs() error {
	logFile := logger.GetLogFile()
	if _, err := os.Stat(logFile); err != nil {
		return fmt.Errorf("日志文件不存在: %s", logFile)
	}
	// 主程序以管理员身份运行：系统程序必须用 System32 绝对路径，
	// 禁止经 PATH 解析（用户级 PATH 目录放置同名 exe 即提权劫持面）。
	cmd := exec.Command(syspath.System32("notepad.exe"), logFile)
	if err := cmd.Start(); err != nil {
		return err
	}
	// 异步回收进程句柄（Windows 上未 Wait 不释放 Process 对象）。
	go func() { _ = cmd.Wait() }()
	return nil
}

type AboutInfo struct {
	AppName         string `json:"appName"`
	AppVersion      string `json:"appVersion"`
	AppAuthor       string `json:"appAuthor"`
	AppURL          string `json:"appURL"`
	AppBilibili     string `json:"bilibiliURL"`
	AppDesc         string `json:"appDesc"`
	AppSponsorURL   string `json:"sponsorURL"`
	N2NVersion      string `json:"n2nVersion"`      // edge.exe 实际版本号
	N2NBundledVer   string `json:"n2nBundledVer"`   // 随程序分发的版本号
	N2NNeedsUpgrade bool   `json:"n2nNeedsUpgrade"` // edge.exe 是否需要升级
	N2NFound        bool   `json:"n2nFound"`        // 是否找到 edge.exe
	TapVersion      string `json:"tapVersion"`      // 已安装 TAP 驱动版本号
	TapBundledVer   string `json:"tapBundledVer"`   // 随程序分发的 TAP 驱动版本号
	TapNeedsUpgrade bool   `json:"tapNeedsUpgrade"` // TAP 驱动是否需要升级
	TapAdapterFound bool   `json:"tapAdapterFound"` // 是否找到 TAP 适配器
}

type ConnectionDetails struct {
	Connected  bool   `json:"connected"`
	VirtualIP  string `json:"virtualIP"`
	NodeName   string `json:"nodeName"`
	Status     string `json:"status"`
	SponsorURL string `json:"sponsorURL"`
}

func (a *App) GetConnectionDetails() ConnectionDetails {
	a.mu.Lock()
	mode := AppMode(a.cfg.Mode)
	if mode == "" {
		mode = ModeClassic
	}
	a.mu.Unlock()

	// 极速模式：从 express 控制器获取真实状态
	if mode == ModeExpress && a.express != nil {
		expressState := a.express.GetState()
		connected := expressState.State == "ConnectedP2P" || expressState.State == "ConnectedRelay"
		details := ConnectionDetails{
			Connected:  connected,
			VirtualIP:  expressState.LocalIP,
			NodeName:   "NetBird",
			SponsorURL: config.AppSponsorURL,
		}
		switch {
		case connected:
			details.Status = "正常"
		case expressState.State == "Enrolling" || expressState.State == "ConnectingPeer" || expressState.State == "Reconnecting":
			details.Status = "连接中"
		case expressState.State == "RecoverableError":
			details.Status = "异常"
		default:
			details.Status = "未连接"
		}
		return details
	}

	// 经典模式
	a.mu.Lock()
	defer a.mu.Unlock()

	supernode := a.cfg.Supernode
	if supernode == "" {
		supernode = config.DefaultSupernode // 空 = 跟随内置默认
	}

	details := ConnectionDetails{
		Connected:  a.state == StateConnected,
		VirtualIP:  a.cfg.IP,
		NodeName:   n2n.LookupNodeName(supernode),
		SponsorURL: config.AppSponsorURL,
	}

	if details.NodeName == "" {
		details.NodeName = n2n.MaskSupernode(supernode)
	}

	switch a.state {
	case StateConnected:
		details.Status = "正常"
	case StateConnecting:
		details.Status = "连接中"
	case StateFailed:
		details.Status = "异常"
	default:
		details.Status = "未连接"
	}

	return details
}

func (a *App) GetAboutInfo() AboutInfo {
	n2nInfo := n2n.GetN2NVersionInfo()
	tapStatus, _ := tapadapter.CheckTapDriverStatus()
	return AboutInfo{
		AppName:         config.AppName,
		AppVersion:      config.AppVersion,
		AppAuthor:       config.AppAuthor,
		AppURL:          config.AppURL,
		AppBilibili:     config.AppBilibili,
		AppDesc:         config.AppDesc,
		AppSponsorURL:   config.AppSponsorURL,
		N2NVersion:      n2nInfo.InstalledVersion,
		N2NBundledVer:   n2nInfo.BundledVersion,
		N2NNeedsUpgrade: n2nInfo.NeedsUpgrade,
		N2NFound:        n2nInfo.Found,
		TapVersion:      tapStatus.InstalledVersion,
		TapBundledVer:   tapStatus.BundledVersion,
		TapNeedsUpgrade: tapStatus.NeedsUpgrade,
		TapAdapterFound: tapStatus.AdapterExists,
	}
}

func (a *App) CheckUpdate() updater.UpdateInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	info, err := updater.Check(ctx, config.AppVersion, config.UpdateURL)
	if err != nil {
		return updater.UpdateInfo{CurrentVersion: config.AppVersion, Error: err.Error()}
	}
	// 缓存本次会话检查到的 manifest：PerformUpdate 据此校验前端回传的
	// URL/哈希与会话内版本信息一致（防前端被驱动后传任意下载参数）。
	a.mu.Lock()
	a.lastUpdateManifest = &info
	a.mu.Unlock()
	return info
}

// updateStagingDir 返回热更新 zip 下载与解压的暂存目录
// （%ProgramData%\SoGame\update-staging）。
//
// 安全红线（H-6）：暂存内容由提权子进程（--update-apply）复制进安装
// 目录并以管理员启动。目录必须不可被同用户 medium 完整性进程写入：
// %TEMP% 下"下载校验通过→解压→子进程消费"的窗口内（等锁最长 60s）
// 可被替换为恶意 exe 完成本地提权。ProgramData 下的目录由管理员进程
// 创建，继承 Users 只读 ACL。
func updateStagingDir() (string, error) {
	programData := os.Getenv("ProgramData")
	if programData == "" {
		return "", errors.New("ProgramData 环境变量不可用")
	}
	dir := filepath.Join(programData, "SoGame", "update-staging")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return dir, nil
}

func (a *App) PerformUpdate(downloadURL, sha256sum string) error {
	ctx := context.Background()
	a.mu.Lock()
	wailsCtx := a.ctx
	// M-C5：下载参数必须与 CheckUpdate 返回并被前端回传的 manifest 一致，
	// 防止前端被驱动后传入任意 URL/哈希让管理员进程下载执行任意内容。
	manifest := a.lastUpdateManifest
	a.mu.Unlock()
	if manifest == nil || manifest.DownloadURL != downloadURL || manifest.Sha256 != sha256sum {
		return errors.New("更新参数与会话内的版本信息不一致，请重新检查更新")
	}
	stagingDir, err := updateStagingDir()
	if err != nil {
		return err
	}
	zipPath, err := updater.Download(ctx, downloadURL, sha256sum, stagingDir, func(percent int) {
		if wailsCtx != nil {
			runtime.EventsEmit(wailsCtx, "updateProgress", percent)
		}
	})
	if err != nil {
		return err
	}
	extractDir := filepath.Join(stagingDir, "extracted")
	if err := updater.Extract(zipPath, extractDir); err != nil {
		updater.CleanupTemp(zipPath, extractDir)
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		updater.CleanupTemp(zipPath, extractDir)
		return err
	}
	// 必须执行解压目录中的新版本 exe：runUpdateApply 以 os.Args[0] 所在目录
	// 为复制源，只有源是解压目录，新文件才会真正复制进安装目录。
	// （历史上这里直接执行安装目录中的旧 exe，导致源目录==安装目录，更新静默失效。）
	newExe := filepath.Join(extractDir, "SoGame.exe")
	if _, err := os.Stat(newExe); err != nil {
		updater.CleanupTemp(zipPath, extractDir)
		return fmt.Errorf("更新包缺少主程序 SoGame.exe: %w", err)
	}
	cmd := exec.Command(newExe, "--update-apply", filepath.Dir(exe))
	if err := cmd.Start(); err != nil {
		updater.CleanupTemp(zipPath, extractDir)
		return err
	}
	os.Exit(0)
	return nil
}

func (a *App) DetectNATType() natdetect.NATResult {
	result := natdetect.DetectWithTimeout(config.STUNServerCandidates, 10*time.Second)
	if result.RawError != nil {
		// 原始错误（DNS/超时/协议细节）只进日志，不上屏。
		logger.Warnf("NAT detect failed: primary=%q secondary=%q err: %v",
			result.PrimaryServer, result.SecondaryServer, result.RawError)
	} else {
		logger.Infof("NAT detect: type=%s public=%s:%d primary=%q secondary=%q",
			result.Type, result.PublicIP, result.PublicPort, result.PrimaryServer, result.SecondaryServer)
	}
	a.mu.Lock()
	a.natResult = &result
	wailsCtx := a.ctx
	a.mu.Unlock()
	if wailsCtx != nil {
		runtime.EventsEmit(wailsCtx, "natDetectionComplete", result)
	}
	return result
}

func (a *App) GetNATResult() *natdetect.NATResult {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.natResult
}

// PingResult 是 PingHost 的结果快照（前端就地渲染）。
type PingResult struct {
	Host      string `json:"host"`
	Reachable bool   `json:"reachable"`
	RTTMs     int    `json:"rttMs"`
	Error     string `json:"error,omitempty"`
}

// PingHost 对目标 IPv4 发送一次 ICMP echo（约 2s 超时），用于房间内
// 主机连通性自检：极速模式 ping 成员虚拟 IP（NetBird 100.x），经典模式
// ping 对端 TAP IP（10.10.10.x）。阻塞最长约 2s，由 Wails 调用 goroutine
// 承担；不持锁、不影响会话状态。
func (a *App) PingHost(host string) PingResult {
	host = strings.TrimSpace(host)
	result := PingResult{Host: host}
	rtt, err := platform.PingHost(host, 2*time.Second)
	if err != nil {
		switch {
		case errors.Is(err, platform.ErrPingTimeout):
			result.Error = "超时"
		case errors.Is(err, platform.ErrInvalidPingTarget):
			result.Error = "请输入有效的 IPv4 地址"
		default:
			result.Error = "探测失败，请稍后重试"
			logger.Warnf("ping %q failed: %v", host, err)
		}
		return result
	}
	result.Reachable = true
	result.RTTMs = int(rtt.Milliseconds())
	return result
}

// ============================================================================
// 联机诊断（docs/DIAGNOSTICS_DESIGN.md）
// ============================================================================

// RunDiagnostics 执行一轮联机诊断（三层检查 + 双向观测），逐项经
// "diagProgress" 事件流式上报，返回完整报告（含脱敏的可复制文本）。
// targetIPs 是诊断目标（极速模式 = 房间成员虚拟 IP；经典模式 = 对端
// TAP IP，可空）；诊断只读，不修改任何系统状态。
func (a *App) RunDiagnostics(targetIPs []string) diagnose.Report {
	a.mu.Lock()
	cfg := *a.cfg
	express := a.express
	wailsCtx := a.ctx
	a.mu.Unlock()

	mode := cfg.Mode
	if mode == "" {
		mode = "classic"
	}
	deps := diagnose.Deps{
		Mode:           mode,
		PeerIPs:        targetIPs,
		Supernode:      cfg.Supernode,
		RoomAPIBaseURL: cfg.RoomAPIURL,
		STUNCandidates: config.STUNServerCandidates,
		AppVersion:     config.AppVersion,
		KnownAdapter: func() (tapadapter.KnownAdapter, bool) {
			known, err := tapadapter.LoadKnownAdapter()
			if err != nil || known == nil {
				return tapadapter.KnownAdapter{}, false
			}
			return *known, true
		},
		NicList:         nic.List,
		AdapterIPv4Info: nic.IPv4InfoByLuid,
	}
	if deps.Supernode == "" {
		deps.Supernode = config.DefaultSupernode
	}
	if deps.RoomAPIBaseURL == "" {
		deps.RoomAPIBaseURL = config.DefaultRoomAPIURL
	}
	if express != nil {
		deps.NetbirdStatus = express.DaemonSnapshot
		deps.KeepaliveReceipts = express.KeepaliveReceipts
	}

	// 诊断总预算 25s（单项超时由各检查自控）；进度事件驱动前端流式渲染。
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	return diagnose.Run(ctx, &deps, func(item diagnose.CheckItem) {
		if wailsCtx != nil {
			runtime.EventsEmit(wailsCtx, "diagProgress", item)
		}
	})
}

// ExecuteFix 执行白名单内的一键修复（docs §8.5：仅 SoGame 自有资源的
// 幂等操作；确认弹窗由前端呈现）。修复完成后前端应重新诊断复检。
func (a *App) ExecuteFix(action string) (string, error) {
	switch action {
	case diagnose.FixActionReconnect:
		a.mu.Lock()
		cfg := *a.cfg
		express := a.express
		a.mu.Unlock()
		if express != nil {
			go express.Reconnect()
			return "已发起重新连接，稍后将自动复检", nil
		}
		supernode := cfg.Supernode
		if supernode == "" {
			supernode = config.DefaultSupernode
		}
		go func() {
			if err := a.Connect(cfg.Community, cfg.IP, cfg.Key, supernode); err != nil {
				logger.Warnf("diagnose fix reconnect failed: %v", err)
			}
		}()
		return "已发起重新连接，稍后将自动复检", nil
	case diagnose.FixActionRebuildFirewall:
		name, err := locateTAPAdapterName()
		if err != nil {
			return "", fmt.Errorf("未找到虚拟网卡，无法重建规则：%w", err)
		}
		_ = platform.RemoveFirewallRule()
		if err := platform.AddFirewallRule(name); err != nil {
			return "", fmt.Errorf("重建防火墙规则失败：%w", err)
		}
		logger.Infof("diagnose fix: firewall rule rebuilt for %q", name)
		return "防火墙规则已重建", nil
	default:
		return "", fmt.Errorf("未知修复动作：%s", action)
	}
}

// locateTAPAdapterName 定位 TAP 网卡名（先持久化记录，后按描述特征兜底）。
func locateTAPAdapterName() (string, error) {
	if known, err := tapadapter.LoadKnownAdapter(); err == nil && known != nil && known.FriendlyName != "" {
		return known.FriendlyName, nil
	}
	list, err := nic.List()
	if err != nil {
		return "", err
	}
	for _, info := range list {
		if strings.Contains(strings.ToLower(info.Description), "tap-windows") {
			return info.FriendlyName, nil
		}
	}
	return "", errors.New("未找到 TAP-Windows 适配器")
}

func (a *App) GetLogContent() string {
	if err := logger.Init(); err != nil {
		return fmt.Sprintf("初始化日志失败: %v", err)
	}
	content, err := logger.GetLogContent(200)
	if err != nil {
		return fmt.Sprintf("读取日志失败: %v", err)
	}
	return content
}

func (a *App) pluginSession() plugin.Session {
	a.mu.Lock()
	classicConnected := a.state == StateConnected || a.state == StateConnecting
	cfgSnapshot := a.cfg
	express := a.express
	a.mu.Unlock()

	// 极速模式插件会话（方案 1 接入）：已连接状态（P2P/中继）等效
	// 经典模式的 Connected；房主判定用房主标志（Bug 1 修复点在房主
	// 进程，房主也必须注入）；HostIP 用服务端下发的房主虚拟 IP
	//（civ6 插件 mode:2 的游戏发现单播目标——NetBird L3 网络广播
	// 不可达，必须单播）。旧服务端无 owner_ip 字段时为空串：插件
	// CanActivate 拒绝并提示"邀请码缺少房主 IP"（优雅降级——
	// 极速会话不自动注入，补丁与发现均不生效但无副作用）。
	if express != nil {
		if expressState := express.GetState(); expressState.State == "ConnectedP2P" || expressState.State == "ConnectedRelay" {
			hostIP := expressState.OwnerIP
			if expressState.IsOwner {
				// 房主视角：本机即目标，无需外部地址。
				hostIP = expressState.LocalIP
			}
			return plugin.Session{
				Connected: true,
				IsHost:    expressState.IsOwner,
				MyIP:      expressState.LocalIP,
				HostIP:    hostIP,
				Community: cfgSnapshot.Community,
				Supernode: cfgSnapshot.Supernode,
			}
		}
	}

	return plugin.Session{
		Connected: classicConnected,
		IsHost:    a.isHost,
		MyIP:      cfgSnapshot.IP,
		HostIP:    a.hostIP,
		Community: cfgSnapshot.Community,
		Supernode: cfgSnapshot.Supernode,
	}
}

func (a *App) ListPlugins() []plugin.Meta {
	return a.plugins.ListMeta()
}

func (a *App) GetPluginStatus(pluginID string) (plugin.Status, error) {
	return a.plugins.Status(pluginID, a.pluginSession())
}

func (a *App) PluginAction(pluginID, actionID string) error {
	return a.plugins.RunAction(pluginID, actionID, a.pluginSession())
}

// PluginDebugInfo 返回插件调试信息，用于诊断注入按钮状态问题。
type PluginDebugInfo struct {
	State     string `json:"state"`
	IsHost    bool   `json:"isHost"`
	HostIP    string `json:"hostIP"`
	MyIP      string `json:"myIP"`
	Community string `json:"community"`
	Connected bool   `json:"connected"`
}

func (a *App) GetPluginDebugInfo() PluginDebugInfo {
	a.mu.Lock()
	defer a.mu.Unlock()
	return PluginDebugInfo{
		State:     string(a.state),
		IsHost:    a.isHost,
		HostIP:    a.hostIP,
		MyIP:      a.cfg.IP,
		Community: a.cfg.Community,
		Connected: a.state == StateConnected || a.state == StateConnecting,
	}
}

// GetPluginAutoConsent 查询用户是否已授权该插件自动执行
//（前端首次自动注入前弹确认，同意后经 SetPluginAutoConsent 持久化）。
func (a *App) GetPluginAutoConsent(pluginID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.PluginAutoConsent[pluginID]
}

// SetPluginAutoConsent 记录用户对插件自动执行的授权（true=自动，false=仅手动）。
func (a *App) SetPluginAutoConsent(pluginID string, enabled bool) error {
	a.mu.Lock()
	if a.cfg.PluginAutoConsent == nil {
		a.cfg.PluginAutoConsent = map[string]bool{}
	}
	a.cfg.PluginAutoConsent[pluginID] = enabled
	cfgSnapshot := *a.cfg
	a.mu.Unlock()
	// 快照后锁外保存（指针别名经 SaveCached 序列化会与持锁写构成 data race）。
	if err := config.SaveCached(&cfgSnapshot); err != nil {
		return fmt.Errorf("保存插件授权设置失败: %w", err)
	}
	logger.Infof("插件 %s 自动执行授权=%v", pluginID, enabled)
	return nil
}

// ============================================================================
// 文明6 IPv6 直连（方案 A，civ6 分支专属第三入口）
// ============================================================================

// civ6Plugin 经注册表取文明6 插件实例（类型断言到具体类型——IPv6 会话
// 是插件特有能力，不经通用 Action 通道是因为它需要携带参数与返回值）。
func (a *App) civ6Plugin() (*civ6.Plugin, error) {
	instance, err := a.plugins.Get(civ6.PluginID)
	if err != nil {
		return nil, fmt.Errorf("文明6 插件未注册（安装可能不完整）: %w", err)
	}
	p, ok := instance.(*civ6.Plugin)
	if !ok {
		return nil, fmt.Errorf("文明6 插件类型异常，请重新安装 SoGame")
	}
	return p, nil
}

// Civ6IPv6StartHost 以房主身份开启 IPv6 直连会话，返回分享码
//（发给客机：QQ/微信粘贴即可）。游戏未启动时注入由自动注入轮询在
// 游戏启动后完成（点按钮 → 开游戏 → 5s 内自动注入）。
func (a *App) Civ6IPv6StartHost() (string, error) {
	p, err := a.civ6Plugin()
	if err != nil {
		return "", err
	}
	return p.StartIPv6Host()
}

// Civ6IPv6Join 以客机身份加入 IPv6 直连：解析分享码 → 逐候选预检
//（选第一个通的）→ 建立会话。游戏未启动时同上由轮询自动注入。
func (a *App) Civ6IPv6Join(shareCode string) error {
	p, err := a.civ6Plugin()
	if err != nil {
		return err
	}
	return p.JoinIPv6(shareCode)
}

// Civ6IPv6Leave 结束 IPv6 会话（幂等）。已注入且游戏在跑时注入随
// 游戏退出自然结束，房主防火墙规则在解除注入/游戏退出时清理。
func (a *App) Civ6IPv6Leave() error {
	p, err := a.civ6Plugin()
	if err != nil {
		return err
	}
	return p.LeaveIPv6()
}

// Civ6IPv6Status 返回 IPv6 会话面板状态（无会话时 Active=false）。
func (a *App) Civ6IPv6Status() civ6.IPv6Status {
	p, err := a.civ6Plugin()
	if err != nil {
		return civ6.IPv6Status{}
	}
	return p.IPv6Snapshot()
}

// Civ6IPv6Capable 报告本机是否具备公网 IPv6 环境（"文明六专属链路"
// 选项卡的置灰判定）。枚举失败（无公网 IPv6/接口异常）一律 false——
// 置灰提示由前端负责，不区分失败原因。
func (a *App) Civ6IPv6Capable() bool {
	_, err := civ6.EnumerateHostIPv6()
	return err == nil
}

// ============================================================================
// 联机模式 API
// ============================================================================

// ModeInfo 返回当前模式与极速模式配置
type ModeInfo struct {
	Current   string `json:"current"`   // classic / express
	Nickname  string `json:"nickname"`  // 极速模式昵称
	RoomAPIURL string `json:"roomApiUrl"` // Room API 服务地址
}

// GetMode 返回当前联机模式
func (a *App) GetMode() ModeInfo {
	a.mu.Lock()
	mode := a.cfg.Mode
	if mode == "" {
		mode = string(ModeClassic)
	}
	nickname := a.cfg.ExpressNickname
	roomAPIURL := a.cfg.RoomAPIURL
	a.mu.Unlock()

	if roomAPIURL == "" {
		roomAPIURL = config.DefaultRoomAPIURL
	}
	if nickname == "" {
		nickname = a.cfg.NodeName
	}

	return ModeInfo{
		Current:    mode,
		Nickname:   nickname,
		RoomAPIURL: roomAPIURL,
	}
}

// SetMode 切换联机模式。如果当前已连接，将先断开。
func (a *App) SetMode(mode string) error {
	if mode != string(ModeClassic) && mode != string(ModeExpress) {
		return fmt.Errorf("无效的模式: %s（仅支持 classic 或 express）", mode)
	}

	a.mu.Lock()
	connected := a.state == StateConnected || a.state == StateConnecting
	oldMode := AppMode(a.cfg.Mode)
	if oldMode == "" {
		oldMode = ModeClassic
	}
	a.mu.Unlock()

	// 模式切换且当前已连接，先断开
	if connected && oldMode != AppMode(mode) {
		if oldMode == ModeClassic {
			_ = a.Disconnect()
		} else if a.express != nil {
			_ = a.express.Disconnect()
		}
	}

	a.mu.Lock()
	a.cfg.Mode = mode
	cfgSnapshot := *a.cfg
	a.mu.Unlock()

	if err := config.SaveCached(&cfgSnapshot); err != nil {
		return fmt.Errorf("保存模式失败: %w", err)
	}
	logger.Infof("mode switched to: %s", mode)
	return nil
}

// GetExpressSettings 返回极速模式设置（Room API 地址生效值、昵称）。
func (a *App) GetExpressSettings() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	url := a.cfg.RoomAPIURL
	if url == "" {
		url = config.DefaultRoomAPIURL
	}
	return map[string]string{"roomApiUrl": url, "nickname": a.cfg.ExpressNickname}
}

// SaveExpressSettings 保存极速模式的配置（Room API 地址、昵称）
func (a *App) SaveExpressSettings(roomAPIURL, nickname string) error {
	if nickname == "" {
		return fmt.Errorf("昵称不能为空")
	}
	// 归一化（含废弃入口迁移）；等于当前默认或为空时存空，
	// 避免默认值固化——未来入口切换时老配置可自动跟随内置默认。
	roomAPIURL = config.NormalizeRoomAPIURL(roomAPIURL)
	if roomAPIURL == config.DefaultRoomAPIURL {
		roomAPIURL = ""
	}

	a.mu.Lock()
	oldURL := a.cfg.RoomAPIURL
	a.cfg.RoomAPIURL = roomAPIURL
	a.cfg.ExpressNickname = nickname
	cfgSnapshot := *a.cfg
	a.mu.Unlock()

	if err := config.SaveCached(&cfgSnapshot); err != nil {
		return err
	}

	// Room API 地址变化时重组装极速控制器（此前保存后不生效、必须重启）。
	// 房间命令进行中跳过：重组装会整体替换 session.Service，重启后生效。
	if a.express != nil && oldURL != roomAPIURL && a.express.GetState().BusyCommand == "" {
		effective := roomAPIURL
		if effective == "" {
			effective = config.DefaultRoomAPIURL
		}
		reassembleExpress(a.express, effective)
	}
	return nil
}

// TapUpgradeInfo 是返回给前端的 TAP 驱动升级检查结果。
type TapUpgradeInfo struct {
	NeedsUpgrade     bool   `json:"needsUpgrade"`
	InstalledVersion string `json:"installedVersion"`
	BundledVersion   string `json:"bundledVersion"`
	Dismissed        bool   `json:"dismissed"` // 用户是否已对当前分发版本选择"不再提示"
}

// CheckTapDriverUpgrade 在应用启动时由前端调用，检测系统中已安装的 TAP 驱动版本。
// 仅当存在 TAP 适配器、已安装版本低于随程序分发版本、且用户未对当前分发版本选择"不再提示"时，
// 返回 NeedsUpgrade=true。无 TAP 适配器时不触发升级提示（由后续 EnsureSoGameAdapter 流程处理）。
func (a *App) CheckTapDriverUpgrade() TapUpgradeInfo {
	a.mu.Lock()
	dismissedVer := a.cfg.TapUpgradeDismissedVer
	a.mu.Unlock()

	status, err := tapadapter.CheckTapDriverStatus()
	if err != nil {
		logger.Warnf("CheckTapDriverUpgrade: %v", err)
		return TapUpgradeInfo{BundledVersion: tapadapter.BundledDriverVersion}
	}

	info := TapUpgradeInfo{
		NeedsUpgrade:     status.NeedsUpgrade,
		InstalledVersion: status.InstalledVersion,
		BundledVersion:   status.BundledVersion,
	}
	if status.NeedsUpgrade && dismissedVer == status.BundledVersion {
		info.Dismissed = true
		info.NeedsUpgrade = false
	}
	return info
}

// UpgradeTapDriver 执行 TAP 驱动升级流程：仅移除 SoGame 自有适配器实例 →
// 安装新驱动到驱动存储 → 创建新适配器实例。
// 升级完成后调用 EnsureSoGameAdapter 完成重命名，确保新网卡可被选中。
func (a *App) UpgradeTapDriver() error {
	logger.Infof("用户触发 TAP 驱动升级")
	if err := tapadapter.UpgradeTapDriver(); err != nil {
		logger.Errorf("TAP 驱动升级失败: %v", err)
		return fmt.Errorf("驱动升级失败: %w", err)
	}

	// 等待新创建的 TAP 适配器完成 PnP 初始化。
	// CreateAdapterViaSetupAPI 返回时设备实例已注册，但 Windows PnP 管理器尚未完成
	// 网络接口表刷新和 netshell 改名就绪，立即调用 HrRenameConnection 会返回 "Incorrect function"。
	logger.Infof("等待新 TAP 适配器完成 PnP 初始化...")
	time.Sleep(6 * time.Second)

	// 升级后新适配器为默认名，调用 EnsureSoGameAdapter 认领并重命名为 SoGame-VPN
	status, err := platform.EnsureSoGameAdapter()
	if err != nil {
		return fmt.Errorf("升级后配置适配器失败: %w", err)
	}
	if status != platform.TapInstallSuccess && status != platform.TapAlreadyInstalled {
		return fmt.Errorf("升级后适配器状态异常: %v", status)
	}

	// 清除"不再提示"标记，因为已升级到当前版本。
	// 快照后锁外保存（指针别名经 SaveCached 序列化会与持锁写构成 data race）。
	a.mu.Lock()
	a.cfg.TapUpgradeDismissedVer = ""
	cfgSnapshot := *a.cfg
	a.mu.Unlock()
	if err := config.SaveCached(&cfgSnapshot); err != nil {
		logger.Warnf("清除升级忽略标记失败: %v", err)
	}
	return nil
}

// ============================================================================
// 极速模式 API（封装对 ExpressController 的调用，暴露给 Wails 前端）
// ============================================================================

// ExpressGetState 返回极速模式的当前状态快照
func (a *App) ExpressGetState() ExpressState {
	if a.express == nil {
		return ExpressState{
			State: "RecoverableError",
			Error: &ExpressError{
				Code:    expressErrServiceUnavailable,
				Message: "极速模式不可用",
				Action:  "请重启应用后重试",
			},
		}
	}
	return a.express.GetState()
}

// ExpressCreateRoom 创建房间（极速模式 - 创建者）
func (a *App) ExpressCreateRoom(nickname string) ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	a.mu.Lock()
	if strings.TrimSpace(nickname) == "" {
		nickname = a.cfg.ExpressNickname
	}
	if nickname == "" {
		nickname = a.cfg.NodeName
	}
	// 持久化昵称
	a.cfg.ExpressNickname = nickname
	cfgSnapshot := a.cfg
	a.mu.Unlock()
	_ = config.SaveCached(cfgSnapshot)
	return a.express.CreateRoom(nickname)
}

// ExpressJoinRoom 加入房间（极速模式 - 加入者）
func (a *App) ExpressJoinRoom(roomCode, nickname string) ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	a.mu.Lock()
	if strings.TrimSpace(nickname) == "" {
		nickname = a.cfg.ExpressNickname
	}
	if nickname == "" {
		nickname = a.cfg.NodeName
	}
	a.cfg.ExpressNickname = nickname
	cfgSnapshot := a.cfg
	a.mu.Unlock()
	_ = config.SaveCached(cfgSnapshot)
	return a.express.JoinRoom(roomCode, nickname)
}

// ExpressDisconnect 断开当前房间连接（保留房间记录）
func (a *App) ExpressDisconnect() ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	return a.express.Disconnect()
}

// ExpressReconnect 重新连接到已保存的房间
func (a *App) ExpressReconnect() ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	return a.express.Reconnect()
}

// ExpressLeaveRoom 离开房间，清除本地房间数据
func (a *App) ExpressLeaveRoom() ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	return a.express.LeaveRoom()
}

// ExpressRevealRoomCode 返回完整的房间码（供用户分享）。
// Wails 桥接红线：绑定方法的错误返回值必须是 error 接口本身，
// 不能是实现了 error 的具体类型（如 *ExpressError）——后者在成功
// 路径返回字面 nil 时会以 typed-nil 形式通过桥接的类型断言，
// 导致 Result 被当作"出错但空错误文本"丢弃、前端 resolve(null)。
func (a *App) ExpressRevealRoomCode() (string, error) {
	if a.express == nil {
		return "", errors.New("极速模式不可用")
	}
	return a.express.RevealRoomCode()
}

// ExpressPrepareDaemon 主动触发极速模式组件自动就绪（前端"立即准备"
// 提示条按钮）。房间命令入口也会自动就绪；守护进程对用户不可见。
func (a *App) ExpressPrepareDaemon() ExpressState {
	if a.express == nil {
		return ExpressState{State: "RecoverableError", Error: &ExpressError{Code: expressErrServiceUnavailable, Message: "极速模式不可用"}}
	}
	return a.express.ExpressPrepareDaemon()
}

// DismissTapUpgrade 记录用户对当前分发版本的"不再提示"选择。
// 当随程序分发的驱动版本变化（程序升级）时，会重新触发提示。
func (a *App) DismissTapUpgrade() error {
	a.mu.Lock()
	a.cfg.TapUpgradeDismissedVer = tapadapter.BundledDriverVersion
	cfgSnapshot := *a.cfg
	a.mu.Unlock()
	if err := config.SaveCached(&cfgSnapshot); err != nil {
		return fmt.Errorf("保存设置失败: %w", err)
	}
	logger.Infof("用户已选择不再提示 TAP 驱动升级（版本 %s）", tapadapter.BundledDriverVersion)
	return nil
}
