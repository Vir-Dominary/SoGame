//go:build windows

package civ6

import (
	"errors"
	"net/netip"
	"time"

	"sogame/internal/logger"
	"sogame/internal/platform"
)

// IPv6 直连会话（方案 A 接线层，2026-12-22）。
//
// 会话语义与经典虚拟网房间解耦：不依赖 session.Connected——房主 =
// 分享码生成者（游戏内开房），客机 = 分享码粘贴者（发现单播目标）。
// 注入由既有前端 5s 自动注入轮询驱动（AutoTrigger 对 IPv6 会话的判定
// 不含房间连接条件），"点按钮时游戏未开"由轮询天然挂起（watcher 语义）。

// ipv6FirewallRule 是房主侧游戏入站放行的固定规则名（按程序匹配——
// SLAAC 临时地址 ~24h 轮换，按地址的规则会静默失效，见
// programfw_windows.go 头注释）。
const ipv6FirewallRule = "SoGame Civ6 IPv6 Direct"

// ipv6Session 是 IPv6 直连会话状态（p.mu 保护）。
type ipv6Session struct {
	isHost    bool
	addrs     []netip.Addr // 客机：分享码候选（排序即试连顺序）；房主：本机枚举结果
	shareCode string       // 房主：生成的分享码（面板展示/复制）
	chosen    netip.Addr   // 客机：预检选定的地址；房主：零值
}

// StartIPv6Host 以房主身份开启 IPv6 直连会话：枚举本机候选地址
//（临时地址优先）→ 生成 SGv6 分享码 → 记会话状态。返回分享码。
// 游戏此时可以未启动——注入由自动注入轮询在游戏启动后完成。
func (p *Plugin) StartIPv6Host() (string, error) {
	p.mu.Lock()
	if p.ipv6 != nil {
		p.mu.Unlock()
		return "", errors.New("已有进行中的 IPv6 会话，请先结束当前会话")
	}
	p.mu.Unlock()

	addrs, err := EnumerateHostIPv6()
	if err != nil {
		return "", err // 人话哨兵（无公网 IPv6 指引）
	}
	code, err := EncodeIPv6ShareCode(addrs)
	if err != nil {
		return "", err
	}

	p.mu.Lock()
	p.ipv6 = &ipv6Session{isHost: true, addrs: addrs, shareCode: code}
	p.mu.Unlock()

	logger.Infof("[civ6] IPv6 房主会话开启（%d 个候选地址，临时地址优先）", len(addrs))
	// 不在此处注入：游戏可能未启动。AutoTrigger 将在（a）游戏启动后
	// 由前端轮询触发，或（b）用户手动点注入时执行。
	return code, nil
}

// JoinIPv6 以客机身份加入 IPv6 直连：解析分享码 → 逐候选预检试连
//（ping -6，第一个通的选定）→ 记会话。预检失败不进入半成功状态
//（不注入、会话不建立）。
func (p *Plugin) JoinIPv6(shareCode string) error {
	p.mu.Lock()
	if p.ipv6 != nil {
		p.mu.Unlock()
		return errors.New("已有进行中的 IPv6 会话，请先结束当前会话")
	}
	p.mu.Unlock()

	addrs, err := DecodeIPv6ShareCode(shareCode)
	if err != nil {
		return err // 人话哨兵（前缀/校验/完整性）
	}

	chosen, probeNote := probeIPv6Candidates(addrs)

	p.mu.Lock()
	p.ipv6 = &ipv6Session{isHost: false, addrs: addrs, chosen: chosen}
	p.mu.Unlock()

	logger.Infof("[civ6] IPv6 客机会话开启（目标 %s）%s", chosen, probeNote)
	return nil
}

// probeIPv6Candidates 逐候选试连（顺序即分享码编码的房主侧排序：
// 临时地址第一），返回选定地址与备注。
// 探测工具不可用（ErrPingToolUnavailable）时退化为第一个候选——
// 分享码排序已编码"临时地址优先"，且该形态下任何候选都无从验证。
func probeIPv6Candidates(addrs []netip.Addr) (netip.Addr, string) {
	for _, addr := range addrs {
		if _, err := platform.PingHost(addr.String(), 2*time.Second); err == nil {
			return addr, "（预检通过）"
		} else if errors.Is(err, platform.ErrPingToolUnavailable) {
			logger.Warnf("[civ6] IPv6 预检工具不可用，退化为使用首个候选（房主侧已排序）")
			return addrs[0], "（预检工具被拦截，已按房主排序选用首个候选）"
		}
		// ErrPingTimeout：试下一个候选（多前缀环境常见部分不可达）。
	}
	// 全部超时：仍选第一个候选进入会话——房主防火墙放行发生在注入时
	//（游戏未注入前未放行是预检全超时的最常见原因），注入后可复测。
	// 会话保留让用户能"已注入但连不上"时在面板看到目标地址重新预检。
	logger.Warnf("[civ6] IPv6 预检全部超时（房主未注入/未放行是常见原因），保留会话待注入后复测")
	return addrs[0], "（预检未通过：房主可能尚未注入或防火墙未放行，注入后可在面板复测）"
}

// LeaveIPv6 结束 IPv6 会话。
// 已注入且游戏在跑：只清会话状态（注入随游戏退出自然结束——injciv6
// 明示游戏中解除注入会崩游戏），房主防火墙规则保留至解除注入时删除。
func (p *Plugin) LeaveIPv6() error {
	p.mu.Lock()
	ipv6 := p.ipv6
	injected := p.injected
	p.ipv6 = nil
	p.mu.Unlock()

	if ipv6 == nil {
		return nil // 幂等
	}

	// 未注入（或游戏已退出自动复位）时清理房主防火墙规则；
	// 已注入的规则由 deactivate / 注入复位路径删除。
	if ipv6.isHost && !injected {
		p.cleanupIPv6Firewall()
	}
	logger.Infof("[civ6] IPv6 会话结束（房主=%v）", ipv6.isHost)
	return nil
}

// IPv6Status 是 IPv6 会话的面板状态快照（webui 绑定的返回结构）。
type IPv6Status struct {
	Active    bool   `json:"active"`
	IsHost    bool   `json:"isHost"`
	ShareCode string `json:"shareCode,omitempty"`
	HostAddr  string `json:"hostAddr,omitempty"` // 客机：选定目标
	Injected  bool   `json:"injected"`
	PatchMsg  string `json:"patchMsg,omitempty"` // 注入后的补丁状态文案
}

// IPv6Snapshot 返回 IPv6 会话状态（无会话时 Active=false）。
func (p *Plugin) IPv6Snapshot() IPv6Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	status := IPv6Status{Injected: p.injected}
	if p.injected && p.patchStatus != 0 {
		status.PatchMsg = DescribePatchStatus(p.patchStatus)
	}
	if p.ipv6 == nil {
		return status
	}
	status.Active = true
	status.IsHost = p.ipv6.isHost
	status.ShareCode = p.ipv6.shareCode
	if !p.ipv6.isHost {
		status.HostAddr = p.ipv6.chosen.String()
	}
	return status
}

// activateIPv6HostFirewall 房主侧游戏入站放行（doActivate 在游戏路径
// 已知后调用——按程序匹配的规则需要 exe 路径）。
func (p *Plugin) activateIPv6HostFirewall(gameExePath string) {
	p.mu.Lock()
	fwActive := p.ipv6FirewallActive
	p.mu.Unlock()
	if fwActive {
		return // 幂等（游戏换路径重注入时也沿用，避免重复 netsh）
	}
	if err := platform.AddProgramUDPFirewallRule(ipv6FirewallRule, gameExePath); err != nil {
		// 放行失败不阻断注入——客机不可达的症状由预检/诊断暴露，
		// 注入本身（引擎补丁）仍然有效。
		logger.Warnf("[civ6] IPv6 房主防火墙放行失败（客机可能无法连入）: %v", err)
		return
	}
	p.mu.Lock()
	p.ipv6FirewallActive = true
	p.mu.Unlock()
	logger.Infof("[civ6] 已放行游戏入站 UDP（按程序匹配，规则 %q）", ipv6FirewallRule)
}

// cleanupIPv6Firewall 删除房主防火墙规则（幂等；失败仅告警——
// 残留一条无害放行规则的下场远好于阻塞会话收尾）。
func (p *Plugin) cleanupIPv6Firewall() {
	p.mu.Lock()
	fwActive := p.ipv6FirewallActive
	p.ipv6FirewallActive = false
	p.mu.Unlock()
	if !fwActive {
		return
	}
	if err := platform.RemoveProgramFirewallRule(ipv6FirewallRule); err != nil {
		logger.Warnf("[civ6] 清理 IPv6 防火墙规则失败: %v", err)
	} else {
		logger.Infof("[civ6] 已清理 IPv6 防火墙规则")
	}
}

// ipv6SessionActive 返回当前是否有活跃 IPv6 会话及其形态（内部锁外
// 只读快照语义——调用方持有快照后的业务判定由自身保证一致性；
// 注入互斥由 beginActivate 承担，会话在此期间的清空只影响下一次注入）。
func (p *Plugin) ipv6SessionActive() (*ipv6Session, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ipv6, p.ipv6 != nil
}

// checkIPv6HostAddr 返回 IPv6 会话的注入目标（客机选定地址/房主空串）。
// 无 IPv6 会话返回 ok=false。
func (p *Plugin) checkIPv6HostAddr() (hostAddr string, isHost bool, ok bool) {
	session, active := p.ipv6SessionActive()
	if !active {
		return "", false, false
	}
	if session.isHost {
		return "", true, true
	}
	return session.chosen.String(), false, true
}
