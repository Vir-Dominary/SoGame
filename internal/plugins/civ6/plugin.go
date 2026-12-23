//go:build windows

package civ6

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"sogame/internal/logger"
	"sogame/internal/plugin"
)

const PluginID = "civ6.injciv6"

// Plugin 将 injciv6 集成封装为 SoGame 插件。
type Plugin struct {
	mu       sync.Mutex // 保护 activating/injected/patchStatus/ipv6（Wails 调用并发）
	gamePath string     // 已检测到的文明6安装目录
	injected bool       // 是否已注入

	// ipv6 是 IPv6 直连会话状态（方案 A，nil = 无会话；见 ipv6session.go）。
	ipv6 *ipv6Session
	// ipv6FirewallActive 房主侧入站放行规则是否由本插件添加
	//（删除与注入状态联动，见 activateIPv6HostFirewall/cleanupIPv6Firewall）。
	ipv6FirewallActive bool

	// activating 是 activate 执行中的并发互斥位：
	// Wails 每个 JS 调用独立 goroutine，前端自动注入轮询与手动按钮
	// 可能同时触发——双注入器并发会写两份配置、跑两个进程。
	// 也供 AutoTrigger 报告"正在执行"以压制重复触发。
	activating    bool
	patchStatus   uint32 // 注入后从 DLL 日志增量解析出的引擎补丁状态位（0 = 未知）
	lastAutoError string // 上次自动注入失败原因（人话，Status 展示，防重复弹授权）
}

func New() *Plugin {
	return &Plugin{}
}

func (p *Plugin) Meta() plugin.Meta {
	return plugin.Meta{
		ID:          PluginID,
		Name:        "文明6 联机",
		Description: "通过 injciv6 修复文明6 引擎联机缺陷（4 人加入卡死/掉线卡死），并将局域网发现改为基于 IP 的单播",
		Game:        "Civilization VI",
		RuntimeDir:  "bin/civ6",
		RequiresAdmin: true,
	}
}

// runtimeReadyFn 是就绪检查的注入点（测试替身用；生产恒为 RuntimeReady）。
var runtimeReadyFn = RuntimeReady

func (p *Plugin) Ready() bool {
	return runtimeReadyFn()
}

// CanActivate 双角色判定（§4.2 行为变更：房主不再排除——Bug 1 的
// 待连队列在房主进程内，房主不注入则第 4+ 名玩家加入永久卡死）。
func (p *Plugin) CanActivate(session plugin.Session) (bool, string) {
	// IPv6 直连会话：与经典房间解耦（不检查 Connected/HostIP——
	// IPv6 直连不经 SoGame 虚拟网，无房间概念）。
	if _, _, isIPv6 := p.checkIPv6HostAddr(); isIPv6 {
		if !p.Ready() {
			return false, "未找到 injciv6 组件，请确认 bin/civ6 已安装"
		}
		return true, ""
	}
	if !session.Connected {
		return false, "请先连接房间"
	}
	if !session.IsHost && session.HostIP == "" {
		return false, "邀请码缺少房主 IP"
	}
	if !p.Ready() {
		return false, "未找到 injciv6 组件，请确认 bin/civ6 已安装"
	}
	return true, ""
}

func (p *Plugin) Status(session plugin.Session) plugin.Status {
	meta := p.Meta()
	details := map[string]string{
		"runtime_dir": meta.RuntimeDir,
	}

	if !p.Ready() {
		return plugin.Status{
			State:   plugin.StateUnsupported,
			Message: "injciv6 运行时未就绪",
			Details: details,
			Actions: p.actions(false, false),
		}
	}

	details["runtime_ready"] = "true"
	if dir, err := FindRuntimeDir(); err == nil {
		details["runtime_path"] = dir
	}

	// IPv6 直连会话：独立状态分支（不依赖经典房间连接——方案 A 语义）。
	if session, ok := p.ipv6SessionActive(); ok {
		details["ipv6"] = "1"
		if auto, autoReason := p.AutoTrigger(plugin.Session{}); auto {
			details["auto_inject"] = "1"
		} else if autoReason != "" && autoReason != "已注入" {
			details["auto_inject_reason"] = autoReason
		}
		p.mu.Lock()
		if p.lastAutoError != "" {
			details["last_error"] = p.lastAutoError
		}
		p.mu.Unlock()

		if p.injected {
			if _, _, _, gameErr := gameProcessProbe(); gameErr == nil {
				message := fmt.Sprintf("已注入（IPv6 直连·%s）", roleLabel(session.isHost))
				if p.patchStatus != 0 {
					message += " · " + DescribePatchStatus(p.patchStatus)
				}
				return plugin.Status{State: plugin.StateActive, Message: message,
					Details: details, Actions: p.actions(false, true)}
			}
			// 游戏已退出：注入与房主防火墙规则一并复位。
			p.mu.Lock()
			p.injected = false
			p.patchStatus = 0
			p.mu.Unlock()
			p.cleanupIPv6Firewall()
		}

		message := "IPv6 直连会话进行中，等待游戏启动后自动注入"
		if !session.isHost {
			message = fmt.Sprintf("IPv6 直连会话进行中（目标 %s），等待游戏启动后自动注入", session.chosen)
		}
		return plugin.Status{State: plugin.StateReady, Message: message,
			Details: details, Actions: p.actions(true, false)}
	}

	if !session.Connected {
		return plugin.Status{
			State:   plugin.StateIdle,
			Message: "请先连接房间",
			Details: details,
			Actions: p.actions(false, false),
		}
	}

	canActivate, reason := p.CanActivate(session)
	if !canActivate {
		return plugin.Status{
			State:   plugin.StateReady,
			Message: reason,
			Details: details,
			Actions: p.actions(false, false),
		}
	}

	// 前端自动注入轮询的判定通道：满足 AutoTrigger 条件时置位
	//（已授权的用户由前端直接执行 activate；未授权的由前端弹授权确认）。
	if auto, autoReason := p.AutoTrigger(session); auto {
		details["auto_inject"] = "1"
	} else if autoReason != "" && autoReason != "已注入" {
		details["auto_inject_reason"] = autoReason
	}
	// 上次自动/手动注入失败原因透出（人话哨兵），供面板提示。
	p.mu.Lock()
	if p.lastAutoError != "" {
		details["last_error"] = p.lastAutoError
	}
	p.mu.Unlock()

	// 已注入状态：显示补丁状态（游戏关闭则自动重置）。
	if p.injected {
		if _, _, _, gameErr := gameProcessProbe(); gameErr == nil {
			message := fmt.Sprintf("已注入（%s）", roleLabel(session.IsHost))
			if summary := DescribePatchStatus(p.patchStatus); p.patchStatus != 0 {
				message = fmt.Sprintf("已注入（%s）· %s", roleLabel(session.IsHost), summary)
			}
			if session.IsHost {
				message += "；在游戏内创建局域网房间即可"
			} else {
				message += fmt.Sprintf("；目标房主 %s", session.HostIP)
			}
			return plugin.Status{
				State:   plugin.StateActive,
				Message: message,
				Details: details,
				Actions: p.actions(false, true),
			}
		}
		// 游戏已关闭：注入状态自动重置。
		p.mu.Lock()
		p.injected = false
		p.patchStatus = 0
		p.mu.Unlock()
	}

	message := "可注入"
	if session.IsHost {
		message = "可注入（启用防卡死引擎补丁——4 人以上联机房主必须注入）"
	} else {
		message = fmt.Sprintf("%s，目标房主 %s", message, session.HostIP)
	}
	return plugin.Status{
		State:   plugin.StateReady,
		Message: message,
		Details: details,
		Actions: p.actions(true, false),
	}
}

// roleLabel 注入角色的用户向名称。
func roleLabel(isHost bool) string {
	if isHost {
		return "房主"
	}
	return "客机"
}

// gameProcessProbe 是游戏进程探测的注入点（测试替身用；生产恒为
// findGameProcess——DX12 优先回退 DX11）。
var gameProcessProbe = findGameProcess

// AutoTrigger 声明自动注入条件（plugin.AutoInjector 接口）：
// IPv6 会话激活（不依赖房间连接）或已连接房间，+ 运行时就绪 + 角色可用 +
// 游戏进程在跑 + 当前未注入/未在执行。宿主在用户授权后据此自动执行
// activate——与手动按钮同一 ExecuteAction 路径。
// 游戏未启动时返回"游戏未运行"：前端轮询持续询问 = watcher 语义
//（用户先点会话按钮后开游戏的时序天然支持）。
func (p *Plugin) AutoTrigger(session plugin.Session) (bool, string) {
	if p.injected {
		return false, "已注入"
	}
	if p.activating {
		return false, "注入执行中"
	}
	if can, reason := p.CanActivate(session); !can {
		return false, reason
	}
	if _, _, _, err := gameProcessProbe(); err != nil {
		return false, "游戏未运行"
	}
	return true, ""
}

// beginActivate 以互斥锁置位执行标志：并发返回 false（已在执行中）。
func (p *Plugin) beginActivate() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.activating {
		return false
	}
	p.activating = true
	return true
}

func (p *Plugin) endActivate() {
	p.mu.Lock()
	p.activating = false
	p.mu.Unlock()
}

func (p *Plugin) actions(activateEnabled, deactivateEnabled bool) []plugin.Action {
	return []plugin.Action{
		{ID: plugin.ActionActivate, Label: "注入文明6", Enabled: activateEnabled},
		{ID: plugin.ActionDeactivate, Label: "解除注入", Enabled: deactivateEnabled},
	}
}

// ExecuteAction 分发插件操作。
func (p *Plugin) ExecuteAction(actionID string, session plugin.Session) error {
	switch actionID {
	case plugin.ActionActivate:
		return p.activate(session)
	case plugin.ActionDeactivate:
		return p.deactivate()
	default:
		return fmt.Errorf("civ6: 未知操作: %s", actionID)
	}
}

// activate 校验运行时 → 写 json 配置 → 注入 → 读取补丁状态。
// 并发互斥（自动注入轮询与手动按钮可能同时触发）。
func (p *Plugin) activate(session plugin.Session) error {
	if !p.beginActivate() {
		return fmt.Errorf("注入操作正在执行中，请稍候")
	}
	defer p.endActivate()

	err := p.doActivate(session)
	if err != nil {
		p.mu.Lock()
		p.lastAutoError = err.Error()
		p.mu.Unlock()
		return err
	}
	p.mu.Lock()
	p.lastAutoError = ""
	p.mu.Unlock()
	return nil
}

// doActivate 是注入的实际执行体（由 activate 互斥后调用）：
// 前置校验按安全顺序：房间语义 → 运行时完整性 → 游戏进程。
func (p *Plugin) doActivate(session plugin.Session) error {
	canActivate, reason := p.CanActivate(session)
	if !canActivate {
		return fmt.Errorf("%s", reason)
	}
	runtimeDir, err := FindRuntimeDir()
	if err != nil {
		return fmt.Errorf("找不到 injciv6 运行时: %w", err)
	}
	if err := VerifyRuntime(runtimeDir); err != nil {
		return err // 人话哨兵（缺失/损坏/版本不符）
	}

	_, gameExePath, _, err := findGameProcess()
	if err != nil {
		return err // "未检测到文明6 进程，请先启动游戏"
	}
	gamePath := filepath.Dir(gameExePath)

	// 记录注入前日志 offset：补丁状态只从"本次注入新增"的日志行解析
	//（历史行属于上一次注入，混入会把已还原的补丁误报为生效）。
	logOffset := int64(0)
	if info, statErr := os.Stat(filepath.Join(gamePath, logFileName)); statErr == nil {
		logOffset = info.Size()
	}

	// 按会话形态生成配置：IPv6 直连（mode:1）或经典虚拟网房间（mode:2）。
	// IPv6 房主顺带放行游戏入站 UDP——游戏路径此刻才已知（按程序匹配
	// 的规则需要 exe 路径，这是放行放在注入步而非会话步的原因）。
	var config RuntimeConfig
	if hostAddr, isHost, isIPv6 := p.checkIPv6HostAddr(); isIPv6 {
		if isHost {
			p.activateIPv6HostFirewall(gameExePath)
		}
		config = BuildIPv6RuntimeConfig(hostAddr, isHost)
	} else {
		config = BuildRuntimeConfig(session.HostIP, session.IsHost)
	}
	configPath, err := writeRuntimeConfig(gamePath, config)
	if err != nil {
		return err
	}
	logger.Infof("[civ6] 写入配置 %s（role=%s mode=%d host=%q）", configPath, roleLabel(config.Role == icv6RoleHost), config.Mode, config.HostAddress)

	exePath := filepath.Join(runtimeDir, Injciv6Exe)
	logger.Infof("[civ6] 运行注入工具: %s", exePath)
	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	output, injectErr := cmd.CombinedOutput()
	if injectErr != nil {
		logger.Errorf("[civ6] 注入失败: %v\n%s", injectErr, string(output))
		return classifyInjectorError(injectErr, string(output))
	}
	logger.Infof("[civ6] 注入成功")

	// 注入后轮询日志增量解析补丁状态（DLL 初始化 + 签名扫描需数秒）。
	// 结果缓存在插件内供 Status 显示；解析不到保持 0（面板显示"状态未知"）。
	p.mu.Lock()
	p.patchStatus = 0
	p.mu.Unlock()
	for attempt := 0; attempt < 4; attempt++ {
		time.Sleep(2 * time.Second)
		increment, _, readErr := readLogIncrement(gamePath, logOffset)
		if readErr != nil {
			logger.Warnf("[civ6] 读取注入日志失败: %v", readErr)
			break
		}
		p.mu.Lock()
		p.patchStatus = parsePatchStatus(increment)
		p.mu.Unlock()
		if p.patchStatus&(patchNetIntroApplied|patchNetIntroNomatch|patchError) != 0 &&
			p.patchStatus&(patchENetApplied|patchENetNomatch|patchError) != 0 {
			break // 两个补丁均已见终态
		}
	}
	if p.patchStatus != 0 {
		logger.Infof("[civ6] 引擎补丁状态: %s", DescribePatchStatus(p.patchStatus))
	}

	p.gamePath = gamePath
	p.injected = true
	return nil
}

// deactivate 运行解除注入工具（DLL 卸载流程自动还原两个引擎补丁字节）。
func (p *Plugin) deactivate() error {
	if _, _, _, err := findGameProcess(); err != nil {
		return fmt.Errorf("未检测到文明6 进程，请先启动游戏")
	}

	runtimeDir, err := FindRuntimeDir()
	if err != nil {
		return fmt.Errorf("找不到 injciv6 运行时: %w", err)
	}
	if err := VerifyRuntime(runtimeDir); err != nil {
		return err
	}

	exePath := filepath.Join(runtimeDir, Civ6RemoveExe)
	logger.Infof("[civ6] 运行解除注入工具: %s", exePath)

	cmd := exec.Command(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if output, err := cmd.CombinedOutput(); err != nil {
		logger.Errorf("[civ6] 解除注入失败: %v\n%s", err, string(output))
		return fmt.Errorf("解除注入失败: %w\n%s", err, string(output))
	}

	logger.Infof("[civ6] 解除注入成功（引擎补丁已随 DLL 卸载还原）")
	p.mu.Lock()
	p.injected = false
	p.patchStatus = 0
	p.mu.Unlock()
	// IPv6 房主防火墙规则随注入结束删除（放行与注入同生命周期）。
	p.cleanupIPv6Firewall()
	return nil
}

// classifyInjectorError 注入器失败的哨兵分类（§4.5：每类形态一句人话
// 解决方法，衔接 F-3 模式——裸错误输出对用户毫无指引）。
func classifyInjectorError(rawErr error, output string) error {
	lower := strings.ToLower(output)
	switch {
	case strings.Contains(lower, "拒绝访问"), strings.Contains(lower, "access is denied"):
		return fmt.Errorf("注入被拒绝访问。解决方法：游戏可能以更高权限运行，请右键以管理员身份运行 SoGame 后重试；仍失败则是安全软件在内核层拦截注入器，请将其加入信任区后重试（原始输出: %s）", strings.TrimSpace(output))
	case strings.Contains(lower, "not found"), strings.Contains(lower, "未找到"):
		return fmt.Errorf("注入器未找到目标进程。解决方法：请确认文明6 已启动且为 Steam/EOS 正版进程（原始输出: %s）", strings.TrimSpace(output))
	default:
		return fmt.Errorf("注入失败。解决方法：Windows Defender 大概率会拦截注入器，请暂时关闭实时防护或将 SoGame 目录加入信任区后重试（原始输出: %s）", strings.TrimSpace(output))
	}
}

// mustProcessPath 保留为防御性兜底（findGameProcess 的 PID→路径在
// 极端竞态下可能消失，如需重试按名再查时使用；当前主路径直接用
// findGameProcess 返回的完整路径）。
func mustProcessPath(pid uint32, gameName string) string {
	if path, ok := processImagePath(pid); ok {
		return path
	}
	return findProcessPath(gameName)
}
