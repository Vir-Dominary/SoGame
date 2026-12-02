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

// Package diagnose 实现联机诊断机制（设计文档 docs/DIAGNOSTICS_DESIGN.md）。
//
// 设计承诺边界：不承诺"找到确切根因"，承诺把断点定位到"一段路径 + 一个
// 最小嫌疑集"——检查项是有限集而故障原因是无限集，因此 SKIP（本机不可
// 判定）是一等公民，报告永远不说"一切正常"。
//
// 诊断轮只读红线：执行期间全部动作限于"查询系统状态 / 发探测包"，
// 零修改。修复是诊断之后的独立动作，按 §8.5 分级模型放行
//（FixAction 白名单：仅 SoGame 自有资源的幂等操作）。
package diagnose

import (
	"context"
	"strings"
	"time"

	"sogame/internal/logger"
	"sogame/internal/natdetect"
	"sogame/internal/netbird"
	"sogame/internal/nic"
	"sogame/internal/platform"
	"sogame/internal/session"
	"sogame/internal/tap"
)

// Verdict 是检查项的四级判定（docs/DIAGNOSTICS_DESIGN.md §3）。
type Verdict string

const (
	// VerdictPass 通过。
	VerdictPass Verdict = "PASS"
	// VerdictWarn 可疑，不必然阻断（advisory 项必附消解语）。
	VerdictWarn Verdict = "WARN"
	// VerdictFail 明确问题（blocking 时阻断联机）。
	VerdictFail Verdict = "FAIL"
	// VerdictSkip 本机不可判定（边界声明是一等公民）。
	VerdictSkip Verdict = "SKIP"
)

// Impact 是检查结果对联机的影响分级。
type Impact string

const (
	// ImpactBlocking 阻断联机。
	ImpactBlocking Impact = "blocking"
	// ImpactAdvisory 不影响联机，可忽略（防"假失败"误导的关键）。
	ImpactAdvisory Impact = "advisory"
	// ImpactConditional 结合其他项联动判定（如 D1 的 ICMP 消解）。
	ImpactConditional Impact = "conditional"
)

// FixAction 标识可一键执行的修复动作（§8.5 白名单）。
// 空串 = 无一键修复，只放文本指引。
const (
	// FixActionReconnect 重新执行连接/进房流程（含驱动安装、IP 配置、
	// 防火墙重建——幂等，作用域全部为 SoGame 自有资源）。
	FixActionReconnect = "reconnect"
	// FixActionRebuildFirewall 重建 SoGame 防火墙规则（先删后建，只动
	// SoGame 自己的规则）。
	FixActionRebuildFirewall = "rebuild-firewall"
)

// CheckItem 是单个检查项的结果（前端四态渲染 + 复制文本的数据源）。
type CheckItem struct {
	ID            string  `json:"id"`
	Title         string  `json:"title"`
	Verdict       Verdict `json:"verdict"`
	Impact        Impact  `json:"impact"`
	Detail        string  `json:"detail"`
	Evidence      string  `json:"evidence,omitempty"`
	FixSuggestion string  `json:"fixSuggestion,omitempty"`
	FixAction     string  `json:"fixAction,omitempty"`
}

// Mode 是诊断上下文的联机模式。
const (
	ModeClassic = "classic"
	ModeExpress = "express"
)

// Deps 是编排器的依赖注入（生产由 webui 组装真实实现；测试注入替身——
// 系统类查询默认回落真实实现，测试可覆盖；会话类数据源为 nil 时
// 相关检查项降级为 SKIP，不臆测）。
type Deps struct {
	// Mode 是当前联机模式（ModeClassic/ModeExpress）。
	Mode string
	// PeerIPs 是房间其他成员的虚拟 IP（已剥 CIDR；空 = 未进房/无成员）。
	PeerIPs []string
	// Supernode 是经典模式中心节点（host:port）。
	Supernode string
	// RoomAPIBaseURL 是极速模式 Room API 地址。
	RoomAPIBaseURL string
	// STUNCandidates 是 NAT 探测候选池。
	STUNCandidates []string
	// AppVersion / EdgeInfo 用于报告头。
	AppVersion string
	EdgeInfo   string

	// ---- 会话类数据源（nil → SKIP）----

	// NetbirdStatus 返回 daemon 状态快照（极速模式 A1'/S3/T/V 组数据源）。
	NetbirdStatus func(ctx context.Context) (netbird.Snapshot, error)
	// KeepaliveReceipts 返回对端探测收讫记录（V4 数据源）。
	KeepaliveReceipts func() map[string]session.KeepaliveReceipt
	// KnownAdapter 返回持久化的 TAP 适配器身份（A1 定位链第①级）。
	KnownAdapter func() (tap.KnownAdapter, bool)
	// NicList 枚举网卡。
	NicList func() ([]nic.Info, error)
	// AdapterIPv4Info 返回指定 LUID 适配器的 IPv4 配置（A4/A5）。
	AdapterIPv4Info func(luid uint64) (nic.AdapterIPInfo, error)
	// Now 是时钟（测试可控）。
	Now func() time.Time

	// ---- 系统类查询（nil → 默认真实实现；测试注入替身）----

	FindRoute       func(ctx context.Context, remoteIP string) (platform.RouteDecision, error)
	InterfaceMetric func(ctx context.Context, interfaceAlias string) (int, error)
	FirewallRule    func(ctx context.Context, displayName string) (platform.FirewallRuleState, error)
	NetworkProfile  func(ctx context.Context) (platform.NetworkProfileInfo, error)
	Ping            func(host string, timeout time.Duration) (time.Duration, error)
	STUNProbe       func(ctx context.Context, candidates []string) bool
	HTTPProbe       func(ctx context.Context, url string, timeout time.Duration) (int, error)
}

// now 兜底缺省时钟。
func (d *Deps) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now()
}

// route / metric / firewall / profile / ping / stun / http 是系统类查询的
// 默认回落封装（注入替身优先）。
func (d *Deps) route(ctx context.Context, remoteIP string) (platform.RouteDecision, error) {
	if d.FindRoute != nil {
		return d.FindRoute(ctx, remoteIP)
	}
	return platform.FindBestRoute(ctx, remoteIP)
}

func (d *Deps) metric(ctx context.Context, interfaceAlias string) (int, error) {
	if d.InterfaceMetric != nil {
		return d.InterfaceMetric(ctx, interfaceAlias)
	}
	return platform.InterfaceMetricOf(ctx, interfaceAlias)
}

func (d *Deps) firewall(ctx context.Context, displayName string) (platform.FirewallRuleState, error) {
	if d.FirewallRule != nil {
		return d.FirewallRule(ctx, displayName)
	}
	return platform.QueryFirewallRule(ctx, displayName)
}

func (d *Deps) profile(ctx context.Context) (platform.NetworkProfileInfo, error) {
	if d.NetworkProfile != nil {
		return d.NetworkProfile(ctx)
	}
	return platform.QueryNetworkProfile(ctx)
}

func (d *Deps) ping(host string, timeout time.Duration) (time.Duration, error) {
	if d.Ping != nil {
		return d.Ping(host, timeout)
	}
	return platform.PingHost(host, timeout)
}

func (d *Deps) stunReachable(ctx context.Context) bool {
	if d.STUNProbe != nil {
		return d.STUNProbe(ctx, d.STUNCandidates)
	}
	if len(d.STUNCandidates) == 0 {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, reachable, _ := natdetect.ProbeReachability(probeCtx, d.STUNCandidates)
	return reachable
}

func (d *Deps) httpStatus(ctx context.Context, url string, timeout time.Duration) (int, error) {
	if d.HTTPProbe != nil {
		return d.HTTPProbe(ctx, url, timeout)
	}
	result, err := probeHTTP(ctx, url, timeout)
	if err != nil {
		return 0, err
	}
	return result.statusCode, nil
}

// Report 是一轮诊断的完整产出。Text 是脱敏后的可复制文本
//（由 RenderText 生成，前端"复制报告"直接使用）。
// json tag 必须为小写字段名：Wails 桥接按 tag 序列化，前端读的正是
// items/summary/meta/text（漏 tag 时序列化为大写 Items，前端读 items
// 得 undefined，会把 diagProgress 流式积累的条目整体清空——
// 表现为"诊断跑完了却显示无结果"）。
type Report struct {
	Items   []CheckItem `json:"items"`
	Summary string      `json:"summary"`
	Meta    string      `json:"meta"`
	Text    string      `json:"text"`
}

// Run 执行一轮诊断：按层顺序运行检查项，逐项经 progress 上报（流式渲染），
// 返回完整报告。单项 panic 被捕获为 SKIP，不影响后续项。
// 只读红线由检查项实现保证；ctx 取消时已收集项保留。
func Run(ctx context.Context, deps *Deps, progress func(item CheckItem)) Report {
	if deps == nil {
		deps = &Deps{}
	}
	orchestrator := &orchestrator{deps: deps, state: &checkState{}}
	items := make([]CheckItem, 0, 24)
	for _, group := range orchestrator.plan() {
		for _, item := range safeRun(ctx, deps, group, orchestrator.state) {
			items = append(items, item)
			if progress != nil {
				progress(item)
			}
		}
	}
	report := Report{
		Items:   items,
		Summary: buildSummary(items),
		Meta:    buildMeta(deps, items),
	}
	report.Text = RenderText(report)
	// 文案句式机制化防线（docs §10）：FAIL 必有解决方法、advisory WARN
	// 必含消解语——违规只告警不阻断（新检查项接入时立刻暴露）。
	if problems := validateItems(items); len(problems) > 0 {
		logger.Warnf("diagnose: 文案句式校验发现问题: %s", strings.Join(problems, "; "))
	}
	return report
}

// group 是一个检查组（函数可产出多项，如 A 组的 A1~A5）。
type group struct {
	id   string // 展示顺序：层-组
	name string // 组名（报告分组）
	run  func(ctx context.Context, deps *Deps, state *checkState) []CheckItem
}

// checkState 携带跨检查组的中间观测（D1 的消解判定依赖 T1/T3 的结果）。
type checkState struct {
	// adapterName 是 A 组定位到的虚拟适配器名（R/F 组的匹配基准）。
	adapterName string
	// adapterKnown 表示 A 组是否成功定位适配器。
	adapterKnown bool
	// tunnelConnected 是 T1 的判定结果（匹配房间成员的 peer 隧道已建立）。
	tunnelConnected bool
	// tunnelConnectedKnown 表示 T1 是否执行过（express 才有）。
	tunnelConnectedKnown bool
	// bytesSentDelta / bytesRecvDelta 是双采样的收发增量（T3/V1/V3 同源）。
	bytesSentDelta int64
	bytesRecvDelta int64
	// sampled 是采样是否成功执行。
	sampled bool
}

// orchestrator 持有计划与跨组状态。
type orchestrator struct {
	deps  *Deps
	state *checkState
}

// plan 返回按层排序的检查计划（依 Mode 与上下文裁剪）。
func (o *orchestrator) plan() []group {
	express := o.deps.Mode == ModeExpress
	hasPeers := len(o.deps.PeerIPs) > 0

	plan := []group{
		// ---- 第一层：本机就绪 ----
		{id: "1-A", name: "虚拟适配器", run: func(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
			if express {
				return checkAdapterExpress(ctx, deps)
			}
			return checkAdapterClassic(ctx, deps, state)
		}},
	}

	if hasPeers {
		plan = append(plan, group{id: "1-R", name: "路由选路", run: checkRoute})
	}
	if !express {
		plan = append(plan, group{id: "1-F", name: "防火墙", run: checkFirewall})
	} else {
		plan = append(plan, group{id: "1-F", name: "防火墙", run: checkFirewallExpressManaged})
	}
	plan = append(plan, group{id: "1-C", name: "冲突软件", run: checkConflicts})

	// ---- 第二层：通路可达 ----
	if !express {
		plan = append(plan, group{id: "2-S", name: "服务器可达", run: checkSupernode})
	} else {
		plan = append(plan, group{id: "2-S", name: "服务器可达", run: checkServerReachabilityExpress})
	}

	// ---- 第三层：数据验证（有对端目标才做端到端检查） ----
	if hasPeers {
		if express {
			plan = append(plan,
				group{id: "3-T", name: "虚拟隧道", run: checkTunnel},
				group{id: "3-D", name: "连通探测", run: checkICMP},
				group{id: "3-V", name: "双向观测", run: checkBidirectional},
			)
		} else {
			plan = append(plan, group{id: "3-D", name: "连通探测", run: checkICMP})
		}
	}
	return plan
}

// safeRun 执行一个检查组，panic/异常降级为该组 SKIP（不中断整轮诊断）。
func safeRun(ctx context.Context, deps *Deps, g group, state *checkState) (items []CheckItem) {
	defer func() {
		if recovered := recover(); recovered != nil {
			items = []CheckItem{{
				ID: g.id, Title: g.name, Verdict: VerdictSkip, Impact: ImpactAdvisory,
				Detail: "该组检查执行时发生内部异常，已跳过（不影响其他检查项）",
			}}
		}
	}()
	return g.run(ctx, deps, state)
}
