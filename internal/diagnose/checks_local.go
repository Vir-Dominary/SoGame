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
	"strconv"
	"strings"

	"sogame/internal/nic"
	"sogame/internal/netbird"
	"sogame/internal/platform"
	"sogame/internal/tap"
)

// 文案规范（docs/DIAGNOSTICS_DESIGN.md §8.4，2026-12-02 拍板）：
// FAIL 项 Detail 说明"xx 导致 aa 无法传输到 bb"，FixSuggestion 必须紧跟
// "yy 方法可以解决 xx"——原因与解决方案成对出现；PASS/WARN/SKIP 按
// "xxx 正常 / xxx 可能存在隐患 / 无法检测 xxx（原因）"句式。

// tapMatchDescription 是 A1 定位链第③级的兜底匹配特征。
const tapMatchDescription = "tap-windows"

// netbirdInterfaceName 是 NetBird 的 TUN 接口名（其配置 WgIface）。
const netbirdInterfaceName = "wt0"

// checkAdapterClassic 是经典模式的 A 组（A1~A5）：TAP 定位链 → 管理状态 →
// 运行状态 → IP 段校验 → DHCP 残余。
func checkAdapterClassic(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	items := []CheckItem{}

	if deps.NicList == nil {
		return []CheckItem{{ID: "A", Title: "虚拟网卡", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测虚拟网卡（数据源未就绪）"}}
	}
	list, err := deps.NicList()
	if err != nil {
		return []CheckItem{{ID: "A", Title: "虚拟网卡", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测虚拟网卡（网卡枚举失败）", Evidence: err.Error()}}
	}

	// ---- A1 定位链：①持久化记录 → ②友好名称 → ③描述兜底 ----
	var located *nic.Info
	locatedVia := ""
	var tapCandidates []nic.Info

	known, hasKnown := tap.KnownAdapter{}, false
	if deps.KnownAdapter != nil {
		known, hasKnown = deps.KnownAdapter()
	}
	if hasKnown && known.LUID != 0 {
		for i := range list {
			if list[i].Luid == known.LUID {
				located = &list[i]
				locatedVia = "记录"
				break
			}
		}
	}
	if located == nil && hasKnown && known.FriendlyName != "" {
		for i := range list {
			if strings.EqualFold(list[i].FriendlyName, known.FriendlyName) {
				located = &list[i]
				locatedVia = "名称"
				break
			}
		}
	}
	for i := range list {
		if strings.Contains(strings.ToLower(list[i].Description), tapMatchDescription) {
			tapCandidates = append(tapCandidates, list[i])
		}
	}
	if located == nil {
		switch len(tapCandidates) {
		case 1:
			located = &tapCandidates[0]
			locatedVia = "特征"
		case 0:
			return append(items, CheckItem{ID: "A1", Title: "虚拟网卡", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "游戏用的虚拟网卡未安装，导致联机数据没有任何通道可以传输到对方",
				Evidence:      "未找到 TAP-Windows 适配器",
				FixSuggestion: "解决方法：点击下方“一键修复”重新执行连接流程，SoGame 会自动安装虚拟网卡；若反复失败，请暂时关闭安全软件后重试",
				FixAction:     FixActionReconnect})
		}
	}

	switch {
	case located != nil && locatedVia == "记录":
		items = append(items, CheckItem{ID: "A1", Title: "虚拟网卡", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "虚拟网卡正常（已按上次记录定位）", Evidence: "网卡 " + located.FriendlyName})
	case located != nil:
		items = append(items, CheckItem{ID: "A1", Title: "虚拟网卡", Verdict: VerdictWarn, Impact: ImpactBlocking,
			Detail:        "虚拟网卡已找到，但与上次记录不符（可能被重装或改名），联机可能受影响",
			Evidence:      "网卡 " + located.FriendlyName + "（按" + locatedVia + "匹配）",
			FixSuggestion: "解决方法：重新执行一次连接流程即可刷新记录；若当前无法联机，点击下方“一键修复”",
			FixAction:     FixActionReconnect})
	default:
		// located == nil 且候选 > 1：多块 TAP 无记录。
		return append(items, CheckItem{ID: "A1", Title: "虚拟网卡", Verdict: VerdictWarn, Impact: ImpactBlocking,
			Detail:        "检测到多块 TAP 虚拟网卡（可能残留自其他软件），无法确定该用哪一块，联机可能受影响",
			Evidence:      "候选数 " + strconv.Itoa(len(tapCandidates)),
			FixSuggestion: "解决方法：卸载不再使用的其他联机软件，或重新执行连接流程让 SoGame 重新标记自己的网卡",
			FixAction:     FixActionReconnect})
	}

	state.adapterName = located.FriendlyName
	state.adapterKnown = true

	// ---- A2 管理状态 / A3 运行状态 ----
	if located.AdminStatus != 1 {
		items = append(items, CheckItem{ID: "A2", Title: "网卡启用状态", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "虚拟网卡被禁用，导致联机数据无法通过它传输到对方",
			Evidence:      "管理状态=" + strconv.Itoa(int(located.AdminStatus)),
			FixSuggestion: "解决方法：打开“设备管理器”→“网络适配器”，找到 SoGame 的 TAP 网卡，右键选择“启用设备”"})
	} else {
		items = append(items, CheckItem{ID: "A2", Title: "网卡启用状态", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "网卡已启用"})
	}
	if located.OperStatus != 1 {
		items = append(items, CheckItem{ID: "A3", Title: "网卡连接状态", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "虚拟网卡未激活（驱动可能被安全软件停用），导致联机数据无法传输",
			Evidence:      "运行状态=" + strconv.Itoa(int(located.OperStatus)),
			FixSuggestion: "解决方法：检查你的安全软件（杀毒/防火墙类）是否拦截了 TAP-Windows 驱动，加入信任后重新执行连接；也可以先重启电脑再试"})
	} else {
		items = append(items, CheckItem{ID: "A3", Title: "网卡连接状态", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "网卡已激活"})
	}

	// ---- A4 IP 段 / A5 DHCP ----
	if deps.AdapterIPv4Info != nil {
		info, iperr := deps.AdapterIPv4Info(located.Luid)
		if iperr == nil {
			gamePrefix := netip.MustParsePrefix("10.10.10.0/24")
			valid := ""
			for _, addr := range info.IPv4Addrs {
				if gamePrefix.Contains(addr) {
					valid = addr.String()
					break
				}
			}
			switch {
			case valid != "":
				items = append(items, CheckItem{ID: "A4", Title: "本机虚拟 IP", Verdict: VerdictPass, Impact: ImpactBlocking,
					Detail: "本机虚拟 IP 正常（" + valid + "）"})
			case len(info.IPv4Addrs) > 0:
				items = append(items, CheckItem{ID: "A4", Title: "本机虚拟 IP", Verdict: VerdictFail, Impact: ImpactBlocking,
					Detail:        "虚拟网卡 IP 不在游戏网段（实际 " + info.IPv4Addrs[0].String() + "），导致联机数据无法送达对方",
					FixSuggestion: "解决方法：点击下方“一键修复”重新执行连接流程，SoGame 会重新配置正确的 IP（10.10.10.x）",
					FixAction:     FixActionReconnect})
			default:
				items = append(items, CheckItem{ID: "A4", Title: "本机虚拟 IP", Verdict: VerdictFail, Impact: ImpactBlocking,
					Detail:        "虚拟网卡没有获得 IP（连接流程未完成或地址分配失败），导致联机数据无法传输",
					FixSuggestion: "解决方法：点击下方“一键修复”重新执行连接流程；若仍失败，请检查安全软件是否拦截了网络配置",
					FixAction:     FixActionReconnect})
			}
			if info.DHCPEnabled {
				items = append(items, CheckItem{ID: "A5", Title: "IP 配置方式", Verdict: VerdictWarn, Impact: ImpactAdvisory,
					Detail:        "虚拟网卡启用了自动获取 IP（DHCP），配置可能被网络环境改写，存在隐患",
					Evidence:      "DHCP=启用",
					FixSuggestion: "解决方法：重新执行一次连接流程即可改回固定 IP；当前若能正常联机可暂不处理（不影响本次联机，可忽略）"})
			}
		}
	}
	return items
}

// checkAdapterExpress 是极速模式的 A 组（A1/A2）：daemon 连接状态与本机
// 虚拟 IP（100.64.0.0/10）→ TUN 接口注册。
func checkAdapterExpress(ctx context.Context, deps *Deps) []CheckItem {
	items := []CheckItem{}
	if deps.NetbirdStatus == nil {
		return []CheckItem{{ID: "A", Title: "虚拟网卡", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测极速模式组件（数据源未就绪）"}}
	}
	snapshot, err := deps.NetbirdStatus(ctx)
	if err != nil {
		return []CheckItem{{ID: "A1", Title: "极速模式组件", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "无法访问极速模式组件（网络组件服务无响应），导致无法联机",
			Evidence:      err.Error(),
			FixSuggestion: "解决方法：重启 SoGame 后重试；若持续失败，请检查安全软件是否拦截了 NetBird 服务，必要时重启电脑"}}
	}

	// A1：daemon 连接状态 + 虚拟 IP 网段。
	localIP := ipHostOf(snapshot.LocalNetBirdIP)
	ipValid := false
	if addr, perr := netip.ParseAddr(localIP); perr == nil {
		if prefix, cerr := netip.ParsePrefix("100.64.0.0/10"); cerr == nil && prefix.Contains(addr.Unmap()) {
			ipValid = true
		}
	}
	switch {
	case snapshot.DaemonState != netbird.DaemonConnected:
		items = append(items, CheckItem{ID: "A1", Title: "极速模式组件", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "极速模式组件未就绪（状态：" + string(snapshot.DaemonState) + "），导致无法建立联机通道",
			FixSuggestion: "解决方法：重新进入房间即可重新激活组件；若提示准备失败，请按界面提示重试并检查安全软件"})
	case !ipValid:
		items = append(items, CheckItem{ID: "A1", Title: "极速模式组件", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "本机未获得有效的虚拟网 IP（实际：" + orNA(localIP) + "），导致联机数据没有地址可走",
			FixSuggestion: "解决方法：断开当前房间后重新加入，让组件重新注册；若反复失败请重启电脑后再试"})
	default:
		items = append(items, CheckItem{ID: "A1", Title: "极速模式组件", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "极速模式组件正常（本机 IP " + localIP + "）"})
	}

	// A2：TUN 接口注册。
	if deps.NicList != nil {
		if list, lerr := deps.NicList(); lerr == nil {
			for _, info := range list {
				if strings.EqualFold(info.FriendlyName, netbirdInterfaceName) {
					if info.OperStatus != 1 {
						items = append(items, CheckItem{ID: "A2", Title: "虚拟网络接口", Verdict: VerdictFail, Impact: ImpactBlocking,
							Detail:        "虚拟网络接口未激活，导致联机数据无法传输",
							Evidence:      "接口 " + info.FriendlyName + " 运行状态=" + strconv.Itoa(int(info.OperStatus)),
							FixSuggestion: "解决方法：重启电脑后重试；若持续失败，请在安全软件中将 NetBird/Wintun 相关组件加入信任后重装 SoGame"})
					} else {
						items = append(items, CheckItem{ID: "A2", Title: "虚拟网络接口", Verdict: VerdictPass, Impact: ImpactBlocking,
							Detail: "虚拟网络接口正常"})
					}
					return items
				}
			}
			items = append(items, CheckItem{ID: "A2", Title: "虚拟网络接口", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "未找到极速模式的虚拟网络接口（网络组件驱动异常），导致联机数据没有通道",
				FixSuggestion: "解决方法：重启电脑后重试；若持续失败，请在安全软件中将 NetBird/Wintun 相关组件加入信任后重装 SoGame"})
		}
	}
	return items
}

// checkRoute 是 R 组（R1 选路决策 / R2 跃点数根因）——决策验证：
// 回答"发往对端的包会从哪块网卡出去"，覆盖跃点数/路由表/第三方注入
// 一切选路类故障（docs/DIAGNOSTICS_DESIGN.md §4.2）。
func checkRoute(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	target := deps.PeerIPs[0]
	skipItem := CheckItem{ID: "R1", Title: "路由选择", Verdict: VerdictSkip, Impact: ImpactBlocking,
		Detail: "无法检测路由选择（系统查询组件不可用，多数由安全策略导致）",
		Evidence: "目标 " + target}

	decision, err := deps.route(ctx, target)
	if err != nil {
		if errors.Is(err, platform.ErrPSQueryUnavailable) {
			return []CheckItem{skipItem}
		}
		skipItem.Detail = "无法检测路由选择（查询失败）"
		skipItem.Evidence = err.Error()
		return []CheckItem{skipItem}
	}
	if !decision.Found {
		return []CheckItem{{
			ID: "R1", Title: "路由选择", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "系统没有通往对方（" + target + "）的路由，导致游戏数据找不到出口",
			Evidence:      "无路由",
			FixSuggestion: "解决方法：先重新执行一次连接/进房流程（会自动重建路由）；仍无效时重启电脑后重试",
		}}
	}

	expected := state.adapterName
	if deps.Mode == ModeExpress {
		expected = netbirdInterfaceName
	}
	if expected != "" && !strings.EqualFold(decision.InterfaceAlias, expected) {
		items := []CheckItem{{
			ID: "R1", Title: "路由选择", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "系统把发往对方的数据交给了物理网卡（" + decision.InterfaceAlias + "）而非虚拟网卡，导致数据出不了虚拟网、对方收不到",
			Evidence:      "发往 " + target + " 走 " + decision.InterfaceAlias + "，期望 " + expected,
			FixSuggestion: "解决方法：打开 设置 → 网络 → 高级网络设置，把 SoGame/极速模式虚拟网卡的“跃点数”改为 10（确保小于你的物理网卡），改完回到这里重新诊断确认",
		}}
		// R2 根因细化：虚拟网卡 metric 过大。
		if metric, merr := deps.metric(ctx, expected); merr == nil && metric > 50 {
			items = append(items, CheckItem{ID: "R2", Title: "跃点数根因", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "根因确认：虚拟网卡跃点数过大（" + strconv.Itoa(metric) + "），优先级低于物理网卡，导致数据被送错出口",
				Evidence:      "跃点数=" + strconv.Itoa(metric),
				FixSuggestion: "解决方法：同上——把虚拟网卡跃点数改为 10 后重新诊断"})
		} else {
			items = append(items, CheckItem{ID: "R2", Title: "跃点数根因", Verdict: VerdictSkip, Impact: ImpactConditional,
				Detail:        "跃点数本身不大，选路异常可能来自第三方 VPN 注入的路由",
				Evidence:      "虚拟网卡跃点数未确认过大",
				FixSuggestion: "解决方法：检查本机其他 VPN/加速器软件（见“冲突软件”一项），退出后重新诊断"})
		}
		return items
	}

	return []CheckItem{
		{ID: "R1", Title: "路由选择", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail:   "路由选择正常（发往对方的数据走虚拟网卡）",
			Evidence: "发往 " + target + " 走 " + decision.InterfaceAlias},
		{ID: "R2", Title: "跃点数根因", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail: "路由正确，无需检查跃点数"},
	}
}

// checkFirewall 是经典模式的 F 组（F1 规则 / F2 绑定 / F3 默认策略联动）。
func checkFirewall(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	const ruleName = "SoGame VPN"
	rule, err := deps.firewall(ctx, ruleName)
	if err != nil {
		if errors.Is(err, platform.ErrPSQueryUnavailable) {
			return []CheckItem{{ID: "F", Title: "防火墙", Verdict: VerdictSkip, Impact: ImpactBlocking,
				Detail: "无法检测防火墙配置（系统查询组件不可用）"}}
		}
		return []CheckItem{{ID: "F", Title: "防火墙", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测防火墙配置（查询失败）", Evidence: err.Error()}}
	}

	items := []CheckItem{}
	switch {
	case !rule.Found:
		// 与 F3 联动：缺失 + 默认拦截 → FAIL；缺失 + 默认放行 → WARN。
		profile, perr := deps.profile(ctx)
		defaultBlocks := perr != nil // 查询失败按拦截处理（保守侧）
		if perr == nil {
			defaultBlocks = profile.DefaultInboundAction == 0 || profile.DefaultInboundAction == 2
		}
		if defaultBlocks {
			items = append(items, CheckItem{ID: "F1", Title: "防火墙放行规则", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "防火墙缺少 SoGame 的放行规则且系统默认拦截入站，导致其他玩家的数据包无法进入你的电脑",
				Evidence:      "规则 " + ruleName + " 不存在；当前网络默认入站=拦截",
				FixSuggestion: "解决方法：点击下方“一键修复”重建放行规则；也可以重新执行一次连接流程自动重建",
				FixAction:     FixActionRebuildFirewall})
		} else {
			items = append(items, CheckItem{ID: "F1", Title: "防火墙放行规则", Verdict: VerdictWarn, Impact: ImpactBlocking,
				Detail:        "防火墙缺少 SoGame 的放行规则，当前网络暂不拦入站，但连接其他网络后可能出现隐患",
				Evidence:      "规则 " + ruleName + " 不存在；当前网络默认入站=放行",
				FixSuggestion: "解决方法：点击下方“一键修复”重建规则，一劳永逸（当前通常不影响联机，可先忽略）",
				FixAction:     FixActionRebuildFirewall})
		}
	case !rule.Enabled || !rule.Allow:
		items = append(items, CheckItem{ID: "F1", Title: "防火墙放行规则", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "SoGame 的防火墙放行规则被禁用或改动，导致其他玩家的数据包无法进入你的电脑",
			Evidence:      "Enabled=" + boolText(rule.Enabled) + " Allow=" + boolText(rule.Allow),
			FixSuggestion: "解决方法：点击下方“一键修复”重建放行规则",
			FixAction:     FixActionRebuildFirewall})
	default:
		items = append(items, CheckItem{ID: "F1", Title: "防火墙放行规则", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "防火墙已放行联机流量"})
	}

	// F2：规则绑定的网卡与当前适配器一致（网卡改名导致规则失绑是
	// 真实历史 bug 场景，单列成项）。
	if rule.Found && state.adapterKnown {
		switch {
		case rule.InterfaceAlias != "" && !strings.EqualFold(rule.InterfaceAlias, state.adapterName):
			items = append(items, CheckItem{ID: "F2", Title: "规则绑定网卡", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "放行规则绑定在旧网卡名上（网卡改过名），导致规则对当前网卡不生效、对方数据仍被拦截",
				Evidence:      "规则绑定 " + rule.InterfaceAlias + "，当前网卡 " + state.adapterName,
				FixSuggestion: "解决方法：点击下方“一键修复”重建规则（会绑定到当前网卡名）",
				FixAction:     FixActionRebuildFirewall})
		case rule.InterfaceAlias == "":
			items = append(items, CheckItem{ID: "F2", Title: "规则绑定网卡", Verdict: VerdictWarn, Impact: ImpactAdvisory,
				Detail:        "放行规则未绑定具体网卡，多网卡环境下可能放行范围偏大",
				Evidence:      "规则未绑定 InterfaceAlias",
				FixSuggestion: "解决方法：不影响联机，可忽略；想收紧的话重新执行连接流程即可重建为绑定网卡的规则"})
		default:
			items = append(items, CheckItem{ID: "F2", Title: "规则绑定网卡", Verdict: VerdictPass, Impact: ImpactBlocking,
				Detail: "规则正确绑定到当前网卡"})
		}
	}
	return items
}

// checkFirewallExpressManaged 是极速模式的 F 组说明：NetBird 自管理防火墙，
// SoGame 不做检查也不给修复动作。
func checkFirewallExpressManaged(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	return []CheckItem{{ID: "F", Title: "防火墙", Verdict: VerdictSkip, Impact: ImpactAdvisory,
		Detail:        "极速模式的防火墙由网络组件自动管理，无需手动配置",
		FixSuggestion: "本项可忽略；若怀疑防火墙拦截，请在 Windows 安全中心→防火墙的“允许的应用”列表中确认 NetBird 相关项被允许"}}
}

// conflictPattern 是已知会与虚拟网冲突的第三方软件特征（名称/描述匹配）。
var conflictPatterns = []string{
	"tailscale", "zerotier", "蒲公英", "wireguard", "clash",
	"sing-box", "小气球", "openvpn", "leaf",
}

// checkConflicts 是 C 组：第三方 VPN/加速器检测。
// Tailscale 与 NetBird 同用 100.64.0.0/10 段（极速模式必然冲突 → FAIL）；
// 其余仅提示隐患（WARN），绝不触碰第三方软件（§8.5 ⛔ 项）。
func checkConflicts(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	if deps.NicList == nil {
		return []CheckItem{{ID: "C", Title: "冲突软件", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail: "无法检测冲突软件（数据源未就绪）"}}
	}
	list, err := deps.NicList()
	if err != nil {
		return []CheckItem{{ID: "C", Title: "冲突软件", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail: "无法检测冲突软件（网卡枚举失败）"}}
	}
	var found []string
	for _, info := range list {
		name := strings.ToLower(info.FriendlyName + " " + info.Description)
		for _, pattern := range conflictPatterns {
			if strings.Contains(name, pattern) && !strings.EqualFold(info.FriendlyName, netbirdInterfaceName) {
				found = append(found, strings.TrimSpace(info.FriendlyName))
				break
			}
		}
	}
	if len(found) == 0 {
		return []CheckItem{{ID: "C", Title: "冲突软件", Verdict: VerdictPass, Impact: ImpactConditional,
			Detail: "未检测到会与联机冲突的软件"}}
	}
	for _, name := range found {
		if strings.Contains(strings.ToLower(name), "tailscale") && deps.Mode == ModeExpress {
			return []CheckItem{{ID: "C", Title: "冲突软件", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "Tailscale 与极速模式占用同一网段（100.64.x.x），地址冲突导致联机数据无法正确传输",
				Evidence:      "检测到 " + name,
				FixSuggestion: "解决方法：退出 Tailscale（右下角托盘图标→Quit）后重新诊断；需要同时使用两个软件的话请通过反馈渠道联系我们"}}
		}
	}
	return []CheckItem{{ID: "C", Title: "冲突软件", Verdict: VerdictWarn, Impact: ImpactConditional,
		Detail:        "检测到可能干扰联机的软件：" + strings.Join(found, "、") + "，可能抢占路由或网段——当前不一定影响联机，可先忽略",
		Evidence:      strings.Join(found, "、"),
		FixSuggestion: "解决方法：退出上述软件后重新诊断；若“路由选择”一项显示异常，优先怀疑它"}}
}

// ---- 小工具 ----

func boolText(value bool) string {
	if value {
		return "是"
	}
	return "否"
}

func orNA(value string) string {
	if value == "" {
		return "无"
	}
	return value
}

// ipHostOf 剥掉 CIDR 前缀。
func ipHostOf(value string) string {
	if index := strings.IndexByte(value, '/'); index >= 0 {
		return value[:index]
	}
	return value
}
