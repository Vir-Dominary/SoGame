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

package diagnose

import (
	"context"
	"errors"
	"net/netip"
	"strings"
	"testing"
	"time"

	"sogame/internal/netbird"
	"sogame/internal/nic"
	"sogame/internal/platform"
	"sogame/internal/session"
	"sogame/internal/tap"
)

// addrOf 是 netip.Addr 的测试简写别名。
type addrOf = netip.Addr

// mustAddr 解析 IPv4 字面量（测试数据）。
func mustAddr(value string) netip.Addr {
	return netip.MustParseAddr(value)
}

// ---- 测试夹具 ----

// fakeEnv 是一轮诊断的可注入环境。
type fakeEnv struct {
	Mode         string
	PeerIPs      []string
	Supernode    string
	RoomAPI      string
	Stun         []string

	NicList      []nic.Info
	NicErr       error
	IPv4         nic.AdapterIPInfo
	IPv4Err      error
	Known        tap.KnownAdapter
	HasKnown     bool

	Snapshots    []netbird.Snapshot // NetbirdStatus 依次返回（双采样）
	SnapErr      error
	Receipts     map[string]session.KeepaliveReceipt

	Route        platform.RouteDecision
	RouteErr     error
	Metric       int
	MetricErr    error
	FwRule       platform.FirewallRuleState
	FwErr        error
	Profile      platform.NetworkProfileInfo
	ProfileErr   error
	PingRTT      time.Duration
	PingErr      error
	StunOK       bool
	HTTPStatus   int
	HTTPErr      error
}

func (e *fakeEnv) deps() *Deps {
	deps := &Deps{
		Mode: e.Mode, PeerIPs: e.PeerIPs, Supernode: e.Supernode,
		RoomAPIBaseURL: e.RoomAPI, STUNCandidates: e.Stun,
		NetbirdStatus: func(ctx context.Context) (netbird.Snapshot, error) {
			if e.SnapErr != nil {
				return netbird.Snapshot{}, e.SnapErr
			}
			if len(e.Snapshots) == 0 {
				return netbird.Snapshot{}, nil
			}
			if len(e.Snapshots) == 1 {
				return e.Snapshots[0], nil
			}
			snap := e.Snapshots[0]
			e.Snapshots = e.Snapshots[1:]
			return snap, nil
		},
		KeepaliveReceipts: func() map[string]session.KeepaliveReceipt { return e.Receipts },
		KnownAdapter:      func() (tap.KnownAdapter, bool) { return e.Known, e.HasKnown },
		NicList:           func() ([]nic.Info, error) { return e.NicList, e.NicErr },
		AdapterIPv4Info:   func(uint64) (nic.AdapterIPInfo, error) { return e.IPv4, e.IPv4Err },
		FindRoute:         func(context.Context, string) (platform.RouteDecision, error) { return e.Route, e.RouteErr },
		InterfaceMetric:   func(context.Context, string) (int, error) { return e.Metric, e.MetricErr },
		FirewallRule:      func(context.Context, string) (platform.FirewallRuleState, error) { return e.FwRule, e.FwErr },
		NetworkProfile:    func(context.Context) (platform.NetworkProfileInfo, error) { return e.Profile, e.ProfileErr },
		Ping:              func(string, time.Duration) (time.Duration, error) { return e.PingRTT, e.PingErr },
		STUNProbe:         func(context.Context, []string) bool { return e.StunOK },
		HTTPProbe:         func(context.Context, string, time.Duration) (int, error) { return e.HTTPStatus, e.HTTPErr },
	}
	return deps
}

func findItem(t *testing.T, items []CheckItem, id string) CheckItem {
	t.Helper()
	for _, item := range items {
		if item.ID == id {
			return item
		}
	}
	t.Fatalf("检查项 %s 未出现在结果中（共 %d 项）", id, len(items))
	return CheckItem{}
}

func runQuiet(t *testing.T, env *fakeEnv) Report {
	t.Helper()
	return Run(context.Background(), env.deps(), nil)
}

func init() {
	// 测试提速：把隧道双采样窗口压到最小（不改变判定语义）。
	tunnelSampleInterval = time.Millisecond
}

// classicEnv 返回一个经典模式的"全绿"环境基线。
func classicEnv() *fakeEnv {
	return &fakeEnv{
		Mode:      ModeClassic,
		Supernode: "8.148.244.159:10090",
		PeerIPs:   []string{"10.10.10.2"},
		NicList: []nic.Info{
			{FriendlyName: "SoGame TAP", Description: "TAP-Windows Adapter V9", Luid: 42, AdminStatus: 1, OperStatus: 1},
		},
		IPv4:      nic.AdapterIPInfo{IPv4Addrs: []addrOf{mustAddr("10.10.10.1")}},
		Known:     tap.KnownAdapter{LUID: 42, FriendlyName: "SoGame TAP"},
		HasKnown:  true,
		Route:     platform.RouteDecision{Found: true, InterfaceAlias: "SoGame TAP"},
		FwRule:    platform.FirewallRuleState{Found: true, Enabled: true, Allow: true, InterfaceAlias: "SoGame TAP"},
		Profile:   platform.NetworkProfileInfo{Category: 1, DefaultInboundAction: 1},
		PingRTT:   30 * time.Millisecond,
	}
}

// ---- 判定矩阵 ----

func TestClassicAllGreen(t *testing.T) {
	report := runQuiet(t, classicEnv())
	for _, id := range []string{"A1", "A2", "A3", "A4", "R1", "F1", "F2", "C", "S1", "D1"} {
		if item := findItem(t, report.Items, id); item.Verdict != VerdictPass {
			t.Errorf("%s = %s（%s），期望 PASS", id, item.Verdict, item.Detail)
		}
	}
	// 全绿时结论一句话收尾（2026-12-02 二次拍板精简）。
	if !strings.Contains(report.Summary, "本机各项检查通过") {
		t.Fatalf("全绿时结论应一句话收尾，got %s", report.Summary)
	}
	if strings.Contains(report.Summary, "一切正常") {
		t.Fatal("结论禁止出现一切正常")
	}
}

func TestClassicMissingAdapter(t *testing.T) {
	env := classicEnv()
	env.NicList = []nic.Info{} // 无任何网卡
	report := runQuiet(t, env)
	item := findItem(t, report.Items, "A1")
	if item.Verdict != VerdictFail || item.FixAction != FixActionReconnect {
		t.Fatalf("A1=%+v，期望 FAIL+reconnect", item)
	}
	if item.FixSuggestion == "" {
		t.Fatal("FAIL 项必须携带解决方法")
	}
	// 结论一句话指引（不再整段复制解决方法文本）。
	if !strings.Contains(report.Summary, "发现 1 个影响联机的问题") {
		t.Fatalf("结论应一句话指引，got %s", report.Summary)
	}
}

func TestClassicDisabledAdapterAndWrongIP(t *testing.T) {
	env := classicEnv()
	env.NicList = []nic.Info{{FriendlyName: "SoGame TAP", Description: "TAP-Windows Adapter V9", Luid: 42, AdminStatus: 2, OperStatus: 1}}
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "A2"); item.Verdict != VerdictFail {
		t.Errorf("A2 应 FAIL（网卡被禁用），got %s", item.Verdict)
	}

	env = classicEnv()
	env.IPv4 = nic.AdapterIPInfo{IPv4Addrs: []addrOf{mustAddr("192.168.50.9")}}
	report = runQuiet(t, env)
	if item := findItem(t, report.Items, "A4"); item.Verdict != VerdictFail || item.FixAction != FixActionReconnect {
		t.Errorf("A4=%+v，期望 FAIL+reconnect", item)
	}
}

func TestClassicRouteHijackAndMetricRootCause(t *testing.T) {
	env := classicEnv()
	env.Route = platform.RouteDecision{Found: true, InterfaceAlias: "以太网"}
	env.Metric = 300
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "R1"); item.Verdict != VerdictFail {
		t.Errorf("R1 应 FAIL（选路被劫持）")
	}
	if item := findItem(t, report.Items, "R2"); item.Verdict != VerdictFail {
		t.Errorf("R2 应 FAIL（跃点数根因确认）")
	}
	if !strings.Contains(findItem(t, report.Items, "R2").Detail, "根因确认") {
		t.Error("R2 FAIL 应注明根因确认")
	}
}

func TestClassicFirewallMissingWithDefaultBlock(t *testing.T) {
	env := classicEnv()
	env.FwRule = platform.FirewallRuleState{}
	env.Profile = platform.NetworkProfileInfo{Category: 0, DefaultInboundAction: 2}
	report := runQuiet(t, env)
	item := findItem(t, report.Items, "F1")
	if item.Verdict != VerdictFail || item.FixAction != FixActionRebuildFirewall {
		t.Fatalf("F1=%+v，期望 FAIL+rebuild-firewall", item)
	}
}

func TestClassicFirewallStaleBinding(t *testing.T) {
	env := classicEnv()
	env.FwRule = platform.FirewallRuleState{Found: true, Enabled: true, Allow: true, InterfaceAlias: "旧网卡名"}
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "F2"); item.Verdict != VerdictFail || item.FixAction != FixActionRebuildFirewall {
		t.Fatalf("F2=%+v，期望 FAIL（网卡改名失绑）", item)
	}
}

func TestTailscaleConflictFailsInExpress(t *testing.T) {
	env := expressEnv()
	env.NicList = append(env.NicList, nic.Info{FriendlyName: "Tailscale", Description: "WireGuard TUN", AdminStatus: 1, OperStatus: 1})
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "C"); item.Verdict != VerdictFail {
		t.Fatalf("Tailscale+极速模式应 FAIL（100.64/10 网段冲突），got %s", item.Verdict)
	}

	// 经典模式下同样软件只是 WARN。
	envClassic := classicEnv()
	envClassic.NicList = append(envClassic.NicList, nic.Info{FriendlyName: "Tailscale", Description: "WireGuard TUN", AdminStatus: 1, OperStatus: 1})
	report = runQuiet(t, envClassic)
	if item := findItem(t, report.Items, "C"); item.Verdict != VerdictWarn {
		t.Fatalf("经典模式 Tailscale 应 WARN，got %s", item.Verdict)
	}
}

// expressEnv 返回极速模式的全绿环境（隧道建立、双向有流量、探测收讫）。
func expressEnv() *fakeEnv {
	peer := netbird.Peer{
		NetBirdIP: "100.66.41.22/16", State: netbird.PeerConnected, Path: netbird.PathP2P,
		BytesSent: 100, BytesReceived: 100,
	}
	peerLater := peer
	peerLater.BytesSent, peerLater.BytesReceived = 360, 260 // 2s 采样增量 > 0
	snapshot := netbird.Snapshot{
		DaemonState: netbird.DaemonConnected, LocalNetBirdIP: "100.66.205.18/16",
		ManagementConnected: true, SignalConnected: true,
		Peers: []netbird.Peer{peer},
	}
	snapshotLater := netbird.Snapshot{
		DaemonState: netbird.DaemonConnected, LocalNetBirdIP: "100.66.205.18/16",
		ManagementConnected: true, SignalConnected: true,
		Peers: []netbird.Peer{peerLater},
	}
	return &fakeEnv{
		Mode: ModeExpress, PeerIPs: []string{"100.66.41.22"},
		RoomAPI: "https://legengen.top", Stun: []string{"legengen.top:3478"},
		NicList: []nic.Info{
			{FriendlyName: "wt0", Description: "WireGuard TUN", AdminStatus: 1, OperStatus: 1},
		},
		// 快照消费顺序：A1 → S3 → T first → T second（其后恒返回最后一张）。
		Snapshots:  []netbird.Snapshot{snapshot, snapshot, snapshot, snapshotLater},
		Receipts:   map[string]session.KeepaliveReceipt{"100.66.41.22": {Count: 5, LastSeen: time.Now().Add(-20 * time.Second)}},
		Route:      platform.RouteDecision{Found: true, InterfaceAlias: "wt0"},
		FwRule:     platform.FirewallRuleState{},
		Profile:    platform.NetworkProfileInfo{Category: 1, DefaultInboundAction: 1},
		StunOK:     true,
		HTTPStatus: 200,
	}
}

func TestExpressAllGreen(t *testing.T) {
	report := runQuiet(t, expressEnv())
	for _, id := range []string{"A1", "A2", "R1", "S2", "S3", "S4", "T1", "T3", "D1", "V1", "V3", "V4"} {
		if item := findItem(t, report.Items, id); item.Verdict != VerdictPass {
			t.Errorf("%s = %s（%s），期望 PASS", id, item.Verdict, item.Detail)
		}
	}
	// V2 恒 SKIP（本机不可判）且必须给出边界声明。
	v2 := findItem(t, report.Items, "V2")
	if v2.Verdict != VerdictSkip || v2.FixSuggestion == "" {
		t.Errorf("V2 应为 SKIP 且带边界声明，got %+v", v2)
	}
	if !strings.Contains(report.Summary, "本机各项检查通过") {
		t.Errorf("全绿时结论应一句话收尾：%s", report.Summary)
	}
	if strings.Contains(report.Text, "一切正常") {
		t.Error("报告文本禁止出现一切正常")
	}
}

func TestExpressICMPBlockedDissolves(t *testing.T) {
	env := expressEnv()
	env.PingErr = platform.ErrPingTimeout
	report := runQuiet(t, env)
	item := findItem(t, report.Items, "D1")
	if item.Verdict != VerdictWarn || item.Impact != ImpactAdvisory {
		t.Fatalf("隧道正常时 ICMP 超时应消解为 advisory WARN，got %+v", item)
	}
	if !strings.Contains(item.Detail, "不影响联机") {
		t.Error("advisory WARN 必含消解语")
	}
}

func TestExpressICMPTimeoutFailsWithoutTunnel(t *testing.T) {
	env := expressEnv()
	env.PingErr = platform.ErrPingTimeout
	// 隧道未建立：peer idle（T first 用的第 3 张快照）。
	env.Snapshots[2].Peers[0].State = netbird.PeerIdle
	env.Snapshots[3].Peers[0].State = netbird.PeerIdle
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "D1"); item.Verdict != VerdictFail {
		t.Fatalf("隧道未建立时 ICMP 超时应维持 FAIL，got %s", item.Verdict)
	}
}

func TestExpressPeerMissing(t *testing.T) {
	env := expressEnv()
	env.Snapshots = []netbird.Snapshot{{
		DaemonState: netbird.DaemonConnected, LocalNetBirdIP: "100.66.205.18/16",
		ManagementConnected: true, SignalConnected: true, Peers: nil,
	}}
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "T1"); item.Verdict != VerdictFail {
		t.Fatalf("对端不在虚拟网络应 FAIL，got %s", item.Verdict)
	}
	if !strings.Contains(report.Summary, "发现 1 个影响联机的问题") {
		t.Errorf("结论应一句话指引，got %s", report.Summary)
	}
}

func TestExpressPingToolUnavailableSkips(t *testing.T) {
	env := expressEnv()
	env.PingErr = platform.ErrPingToolUnavailable
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "D1"); item.Verdict != VerdictSkip {
		t.Fatalf("工具被拦应 SKIP（不得误报对端不可达），got %s", item.Verdict)
	}
}

func TestS2ServerErrorVsUnreachable(t *testing.T) {
	env := expressEnv()
	env.HTTPErr = errors.New("dial timeout")
	if item := findItem(t, runQuiet(t, env).Items, "S2"); item.Verdict != VerdictFail {
		t.Error("网络层失败应 FAIL")
	}
	env = expressEnv()
	env.HTTPStatus = 503
	item := findItem(t, runQuiet(t, env).Items, "S2")
	if item.Verdict != VerdictFail || !strings.Contains(item.Detail, "服务器侧") {
		t.Errorf("5xx 应 FAIL 且注明服务器侧责任，got %+v", item)
	}
}

func TestRouteQueryUnavailableSkips(t *testing.T) {
	env := classicEnv()
	env.RouteErr = platform.ErrPSQueryUnavailable
	report := runQuiet(t, env)
	if item := findItem(t, report.Items, "R1"); item.Verdict != VerdictSkip {
		t.Fatalf("PowerShell 不可用应 SKIP，got %s", item.Verdict)
	}
	// 但防火墙查询不可用不影响其独立降级。
	env.FwErr = platform.ErrPSQueryUnavailable
	report = runQuiet(t, env)
	if item := findItem(t, report.Items, "F"); item.Verdict != VerdictSkip {
		t.Fatalf("防火墙查询不可用应整组 SKIP，got %s", item.Verdict)
	}
}

// ---- 文案红线与脱敏 ----

func TestValidateItemsCatchesMissingFix(t *testing.T) {
	problems := validateItems([]CheckItem{
		{ID: "X1", Verdict: VerdictFail, FixSuggestion: "有方法"},
		{ID: "X2", Verdict: VerdictFail}, // 违规：无解决方法
		{ID: "X3", Verdict: VerdictWarn, Impact: ImpactAdvisory, Detail: "隐患"}, // 违规：无消解语
		{ID: "X4", Verdict: VerdictWarn, Impact: ImpactAdvisory, Detail: "隐患，不影响联机"},
	})
	if len(problems) != 2 {
		t.Fatalf("期望 2 个违规，got %v", problems)
	}
}

func TestAllCheckItemsRespectCopyRules(t *testing.T) {
	// 全矩阵跑一遍：任何 FAIL 必有解决方法、advisory WARN 必有消解语——
	// 文案红线的机制化验收（docs §10）。
	envs := []*fakeEnv{classicEnv(), expressEnv(),
		func() *fakeEnv { e := classicEnv(); e.NicList = nil; return e }(),
		func() *fakeEnv { e := classicEnv(); e.IPv4 = nic.AdapterIPInfo{DHCPEnabled: true}; return e }(),
		func() *fakeEnv {
			e := classicEnv()
			e.Route = platform.RouteDecision{Found: true, InterfaceAlias: "以太网"}
			return e
		}(),
		func() *fakeEnv { e := expressEnv(); e.PingErr = platform.ErrPingTimeout; return e }(),
		func() *fakeEnv {
			e := expressEnv()
			e.Snapshots = []netbird.Snapshot{{DaemonState: netbird.DaemonNeedsLogin}}
			return e
		}(),
	}
	for index, env := range envs {
		report := Run(context.Background(), env.deps(), nil)
		if problems := validateItems(report.Items); len(problems) > 0 {
			t.Errorf("环境 %d 文案违规: %v", index, problems)
		}
	}
}

func TestRenderTextMasksIPs(t *testing.T) {
	report := runQuiet(t, expressEnv())
	text := report.Text
	if strings.Contains(text, "100.66.41.22") || strings.Contains(text, "100.66.205.18") {
		t.Fatal("报告文本不得包含完整 IP")
	}
	if !strings.Contains(text, "100.66.*.*") {
		t.Error("IP 应掩码为前两段")
	}
	if !strings.Contains(text, "结论：") {
		t.Error("文本应包含结论区")
	}
}

func TestSkipIsFirstClass(t *testing.T) {
	// 未进房（无对端）：第三层端到端检查整体不出现，但报告明确列出
	// 已执行项——检测边界诚实呈现。
	env := classicEnv()
	env.PeerIPs = nil
	report := runQuiet(t, env)
	for _, id := range []string{"T", "D1", "V1", "R1"} {
		for _, item := range report.Items {
			if item.ID == id {
				t.Errorf("无对端时不应出现 %s", id)
			}
		}
	}
	if item := findItem(t, report.Items, "S1"); item.Verdict != VerdictPass {
		t.Error("服务器可达检查不受无对端影响")
	}
}
