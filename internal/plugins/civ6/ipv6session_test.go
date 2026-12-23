//go:build windows

package civ6

import (
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"sogame/internal/platform"
	"sogame/internal/plugin"
)

// ---- IPv6 直连会话（方案 A 接线） ----

// withIPv6ProbeStub 替换 PingHost 的注入形态（probeIPv6Candidates 经
// platform.PingHost 调用——本测试注入其错误形态需包级注入点）。
// PingHost 是 platform 包导出函数，无注入点——预检矩阵经
// probeIPv6Candidates 的候选与"全部超时"行为实测（真实 ping 回环/不可达）。
func withIPv6CandidatesProbe() func() {
	// probeIPv6Candidates 直接调 platform.PingHost；测试用本机回环与
	// 不可达地址组合覆盖行为分支，无需替身。
	return func() {}
}

// TestIPv6SessionHostLifecycle：房主会话生命周期（开启→快照→重复开启拒绝→结束幂等）。
func TestIPv6SessionHostLifecycle(t *testing.T) {
	restoreReady := withReadyStub(true)
	defer restoreReady()

	p := New()
	// 无公网 IPv6 环境下 StartIPv6Host 无法枚举地址——直接注入会话状态
	// 走生命周期逻辑（等价于 StartHost 成功后的内部状态）。
	p.mu.Lock()
	p.ipv6 = &ipv6Session{
		isHost:    true,
		addrs:     []netip.Addr{netip.MustParseAddr("2408::1")},
		shareCode: "SGv6-TESTCODE",
	}
	p.mu.Unlock()

	// 重复开启拒绝。
	if _, err := p.StartIPv6Host(); err == nil || !strings.Contains(err.Error(), "已有进行中") {
		t.Fatalf("重复开启应拒绝，got %v", err)
	}

	// 快照。
	s := p.IPv6Snapshot()
	if !s.Active || !s.IsHost || s.ShareCode != "SGv6-TESTCODE" {
		t.Fatalf("快照不符: %+v", s)
	}

	// CanActivate 对 IPv6 会话放行（无房间连接）。
	if can, reason := p.CanActivate(plugin.Session{}); !can {
		t.Fatalf("IPv6 会话应可注入（不依赖房间连接），got %q", reason)
	}

	// AutoTrigger：游戏未跑不触发（复用既有 gameProbe stub）。
	restoreGame := withGameProbe(false)
	defer restoreGame()
	if ok, reason := p.AutoTrigger(plugin.Session{}); ok {
		_ = reason
		t.Fatal("游戏未运行不得触发")
	}

	// 结束（未注入）幂等。
	if err := p.LeaveIPv6(); err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if err := p.LeaveIPv6(); err != nil {
		t.Fatalf("二次 Leave 应幂等: %v", err)
	}
	if s := p.IPv6Snapshot(); s.Active {
		t.Fatal("会话应已结束")
	}
}

// TestIPv6SessionJoinProbe：客机会话的预检选优行为
//（回环地址可达 → 选定；全部不可达 → 仍建立会话并给出人话备注）。
func TestIPv6SessionJoinProbe(t *testing.T) {
	// probeIPv6Candidates 对回环 ::1 必然可达（ping -6 ::1，platform 测试已锁定）。
	chosen, note := probeIPv6Candidates([]netip.Addr{netip.MustParseAddr("::1")})
	if chosen != netip.MustParseAddr("::1") {
		t.Fatalf("回环应被选定，got %s", chosen)
	}
	if !strings.Contains(note, "预检通过") {
		t.Fatalf("备注应含预检通过，got %q", note)
	}

	// 全部不可达（TEST-NET-v6 文档段 2001:db8::/32 保留地址不可路由）：
	// 会话仍建立（选第一个候选）+ 房主未放行人话提示。
	chosen, note = probeIPv6Candidates([]netip.Addr{netip.MustParseAddr("2001:db8::9")})
	if chosen != netip.MustParseAddr("2001:db8::9") {
		t.Fatalf("全不可达应选第一候选，got %s", chosen)
	}
	if !strings.Contains(note, "预检未通过") {
		t.Fatalf("备注应含预检未通过指引，got %q", note)
	}

	// PingHost 工具不可用分支：验证其错误形态语义（不误报不可达）。
	if _, err := platform.PingHost("::1", 500*time.Millisecond); err != nil &&
		!errors.Is(err, platform.ErrPingTimeout) &&
		!errors.Is(err, platform.ErrPingToolUnavailable) {
		t.Fatalf("回环 ping 只允许超时/工具不可用两种错误形态: %v", err)
	}
}

// TestIPv6RuntimeConfigForms：BuildIPv6RuntimeConfig 的两种角色形态。
func TestIPv6RuntimeConfigForms(t *testing.T) {
	host := BuildIPv6RuntimeConfig("", true)
	if host.Mode != icv6ModeIPv6 || host.Role != icv6RoleHost {
		t.Fatalf("房主形态 mode=%d role=%d，期望 IPv6/HOST", host.Mode, host.Role)
	}
	if host.HostAddress != "::0" {
		t.Fatalf("房主 host_address 应为 ::0（injciv6 惯例），got %q", host.HostAddress)
	}
	if host.VlanBroadcastFanout {
		t.Fatal("IPv6 形态不应启用虚网广播扇出（无虚网）")
	}
	if !host.EnableEnginePatch {
		t.Fatal("引擎补丁必须默认开启")
	}

	client := BuildIPv6RuntimeConfig("2408:8456::1", false)
	if client.Mode != icv6ModeIPv6 || client.Role != icv6RoleClient {
		t.Fatalf("客机形态 mode=%d role=%d", client.Mode, client.Role)
	}
	if client.HostAddress != "2408:8456::1" {
		t.Fatalf("客机 host_address=%q", client.HostAddress)
	}
	if err := validateConfig(client); err != nil {
		t.Fatalf("客机配置应合法: %v", err)
	}
	// 客机缺地址：校验拒绝（IPv6 形态下 ::0 房主合法、空客机非法）。
	badClient := BuildIPv6RuntimeConfig("", false)
	if err := validateConfig(badClient); err == nil {
		t.Fatal("IPv6 客机缺地址应被拒绝")
	}
}

// TestStatusIPv6Branch：Status 对 IPv6 会话的独立分支
//（不依赖 Connected，auto_inject 通道、注入后补丁状态展示）。
func TestStatusIPv6Branch(t *testing.T) {
	restoreReady := withReadyStub(true)
	defer restoreReady()
	restoreGame := withGameProbe(true)
	defer restoreGame()

	p := New()
	p.mu.Lock()
	p.ipv6 = &ipv6Session{
		isHost:  false,
		addrs:   []netip.Addr{netip.MustParseAddr("2408::1")},
		chosen:  netip.MustParseAddr("2408::1"),
	}
	p.mu.Unlock()

	status := p.Status(plugin.Session{}) // 未连接房间（IPv6 会话独立）
	if status.State != plugin.StateReady {
		t.Fatalf("IPv6 会话（未注入+游戏在跑）应为 Ready，got %s", status.State)
	}
	if status.Details["auto_inject"] != "1" {
		t.Fatalf("满足条件应置 auto_inject 通道标记，got %v", status.Details["auto_inject"])
	}
	if !strings.Contains(status.Message, "IPv6") || !strings.Contains(status.Message, "2408::1") {
		t.Fatalf("消息应含 IPv6 与目标地址，got %q", status.Message)
	}

	// 已注入形态：Active + 补丁状态。
	p.mu.Lock()
	p.injected = true
	p.patchStatus = patchNetIntroApplied | patchENetApplied
	p.mu.Unlock()
	status = p.Status(plugin.Session{})
	if status.State != plugin.StateActive {
		t.Fatalf("已注入应为 Active，got %s", status.State)
	}
	if !strings.Contains(status.Message, "已注入") || !strings.Contains(status.Message, "已生效") {
		t.Fatalf("消息应含注入与补丁状态，got %q", status.Message)
	}
	if status.Actions[1].Enabled != true {
		t.Fatal("已注入状态应提供解除注入按钮")
	}
}
