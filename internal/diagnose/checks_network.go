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
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sogame/internal/netbird"
	"sogame/internal/platform"
)

// probeHTTPResult 是 probeHTTP 的结果（状态码）。
type probeHTTPResult struct {
	statusCode int
}

// tunnelSampleInterval 是 T 组双采样的观测窗口。包级 var 仅供测试提速
//（生产 2s；测试中改小不改变判定语义）。
var tunnelSampleInterval = 2 * time.Second

// probeHTTP 发起一次 GET 探测（body 读完即弃，兼顾连接复用）。
func probeHTTP(ctx context.Context, url string, timeout time.Duration) (probeHTTPResult, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return probeHTTPResult{}, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	request = request.WithContext(probeCtx)
	defer cancel()
	client := &http.Client{}
	response, err := client.Do(request)
	if err != nil {
		return probeHTTPResult{}, err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	return probeHTTPResult{statusCode: response.StatusCode}, nil
}

// checkSupernode 是经典模式 S1：中心节点可达性。域名先解析再 ICMP
//（ping.exe 只收 IPv4 字面量）；ICMP 不通仅 WARN——服务器禁 ping 很常见，
// 不必然代表 UDP 故障；域名解析失败才是 FAIL。
func checkSupernode(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	host := deps.Supernode
	if index := strings.LastIndexByte(host, ':'); index > 0 {
		host = strings.Trim(host[:index], "[]")
	}
	if host == "" {
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "未配置中心节点，无法检测"}}
	}

	// 域名 → 解析出 IPv4 再探测；解析失败即网络层 FAIL。
	target := host
	if net.ParseIP(host) == nil {
		resolveCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		ips, rerr := net.DefaultResolver.LookupIPAddr(resolveCtx, host)
		if rerr != nil || len(ips) == 0 {
			return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "无法解析中心节点域名，导致联机请求无法发出（本机网络或 DNS 异常）",
				Evidence:      host,
				FixSuggestion: "解决方法：检查本机能否打开网站（DNS 正常）；或回到设置换一个中心节点"}}
		}
		target = ips[0].IP.String()
	}

	rtt, err := deps.ping(target, 2*time.Second)
	switch {
	case err == nil:
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "中心节点可达（" + strconv.Itoa(int(rtt.Milliseconds())) + "ms）", Evidence: host}}
	case errors.Is(err, platform.ErrPingTimeout):
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictWarn, Impact: ImpactBlocking,
			Detail:        "无法确认中心节点可达（服务器可能禁用了 ping，不必然影响联机）",
			Evidence:      target + " 无 ICMP 响应",
			FixSuggestion: "解决方法：回到主界面点“测速”验证节点真实延迟；若测速全部“不可用”，再检查本机网络/路由器是否拦 UDP"}}
	case errors.Is(err, platform.ErrPingToolUnavailable):
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail:        "无法检测中心节点（探测工具被安全软件拦截）——不代表节点故障",
			FixSuggestion: "本项可忽略；用主界面的“测速”功能代替本项检测"}}
	case errors.Is(err, platform.ErrInvalidPingTarget):
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "中心节点地址无效，导致联机请求无法发出",
			Evidence:      err.Error(),
			FixSuggestion: "解决方法：回到设置检查“中心节点”填写是否正确（应为 地址:端口 或域名:端口）"}}
	default:
		return []CheckItem{{ID: "S1", Title: "中心节点", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测中心节点（未知错误）", Evidence: err.Error()}}
	}
}

// checkServerReachabilityExpress 是极速模式 S2~S4：
// Room API 可达 → daemon 控制面 → STUN 可达。
func checkServerReachabilityExpress(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	items := []CheckItem{}

	// ---- S2 Room API ----
	if deps.RoomAPIBaseURL != "" {
		probeURL := strings.TrimRight(deps.RoomAPIBaseURL, "/") + "/rooms/healthz"
		statusCode, herr := deps.httpStatus(ctx, probeURL, 3*time.Second)
		switch {
		case herr != nil:
			items = append(items, CheckItem{ID: "S2", Title: "房间服务器", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "房间服务器不可达，导致无法创建/加入房间（本机网络问题或服务器维护）",
				Evidence:      herr.Error(),
				FixSuggestion: "解决方法：先确认本机能打开其他网站；若网络正常仍失败，多为服务器维护，请稍后再试"})
		case statusCode >= 500:
			items = append(items, CheckItem{ID: "S2", Title: "房间服务器", Verdict: VerdictFail, Impact: ImpactBlocking,
				Detail:        "房间服务器故障（服务器侧问题，不是你的网络），暂时无法联机",
				Evidence:      "HTTP " + strconv.Itoa(statusCode),
				FixSuggestion: "解决方法：无需任何操作，稍后重试即可；持续故障请到反馈渠道告知开发者"})
		default:
			items = append(items, CheckItem{ID: "S2", Title: "房间服务器", Verdict: VerdictPass, Impact: ImpactBlocking,
				Detail: "房间服务器正常"})
		}
	}

	// ---- S3 daemon 控制面 ----
	if deps.NetbirdStatus != nil {
		if snapshot, err := deps.NetbirdStatus(ctx); err == nil {
			switch {
			case !snapshot.ManagementConnected && !snapshot.SignalConnected:
				items = append(items, CheckItem{ID: "S3", Title: "注册服务器", Verdict: VerdictFail, Impact: ImpactBlocking,
					Detail:        "极速模式组件连不上注册/信令服务器，导致虚拟网无法建立",
					Evidence:      "Management=" + boolText(snapshot.ManagementConnected) + " Signal=" + boolText(snapshot.SignalConnected),
					FixSuggestion: "解决方法：断开房间重新加入；仍失败请重启电脑（代理/VPN 软件也可能拦截，见“冲突软件”项）"})
			case !snapshot.ManagementConnected || !snapshot.SignalConnected:
				items = append(items, CheckItem{ID: "S3", Title: "注册服务器", Verdict: VerdictWarn, Impact: ImpactBlocking,
					Detail:        "注册/信令服务器之一连接异常，联机可能不稳定",
					Evidence:      "Management=" + boolText(snapshot.ManagementConnected) + " Signal=" + boolText(snapshot.SignalConnected),
					FixSuggestion: "解决方法：通常稍候自愈；持续异常请断开房间重新加入"})
			default:
				items = append(items, CheckItem{ID: "S3", Title: "注册服务器", Verdict: VerdictPass, Impact: ImpactBlocking,
					Detail: "注册/信令服务器连接正常"})
			}
		}
	}

	// ---- S4 STUN ----
	if len(deps.STUNCandidates) > 0 {
		if deps.stunReachable(ctx) {
			items = append(items, CheckItem{ID: "S4", Title: "打洞服务（STUN）", Verdict: VerdictPass, Impact: ImpactAdvisory,
				Detail: "打洞服务可用，直连能力正常"})
		} else {
			items = append(items, CheckItem{ID: "S4", Title: "打洞服务（STUN）", Verdict: VerdictWarn, Impact: ImpactAdvisory,
				Detail:        "打洞服务全部不可达，P2P 直连能力受损，联机将更依赖中继（可能不通或延迟高）",
				FixSuggestion: "解决方法：检查路由器/网络是否拦 UDP；着急联机可先让房主在服务器开启中继，长期请排查本机网络（不影响已有联机，可忽略）"})
		}
	}
	return items
}

// checkTunnel 是极速模式 T 组：隧道状态 + 双采样（T3 的数据与 V 组同源，
// 一次 2s 间隔采样同时读 BytesSent/BytesReceived 增量——无间隔的两次
// 读取增量恒为 0，采样窗口是观测的前提）。
func checkTunnel(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	if deps.NetbirdStatus == nil {
		return []CheckItem{{ID: "T", Title: "虚拟隧道", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail: "无法检测虚拟隧道（数据源未就绪）"}}
	}
	first, err := deps.NetbirdStatus(ctx)
	if err != nil {
		return []CheckItem{{ID: "T1", Title: "虚拟隧道", Verdict: VerdictSkip, Impact: ImpactBlocking,
			Detail:        "无法检测虚拟隧道（网络组件无响应）",
			FixSuggestion: "解决方法：重启 SoGame 后重试诊断"}}
	}

	// T1：匹配房间成员的 peer 隧道状态（过滤历史残留 peer）。
	peerByName := map[string]netbird.Peer{}
	for _, peer := range first.Peers {
		peerByName[ipHostOf(peer.NetBirdIP)] = peer
	}
	matched, hit := peerByName[deps.PeerIPs[0]]
	var t1Item CheckItem
	switch {
	case !hit:
		// 对端不在虚拟网络：结论级发现，无需采样，直接返回。
		return []CheckItem{{ID: "T1", Title: "虚拟隧道", Verdict: VerdictFail, Impact: ImpactBlocking,
			Detail:        "对方不在你的虚拟网络里（对方未进房或已掉线），没有可用的传输通道",
			Evidence:      "未找到对端 " + deps.PeerIPs[0] + " 的 peer 记录",
			FixSuggestion: "解决方法：请对方确认已进入同一房间（房间码一致）并处于“已连接”状态后重新诊断"}}
	case matched.State != netbird.PeerConnected:
		state.tunnelConnected = false
		state.tunnelConnectedKnown = true
		t1Item = CheckItem{ID: "T1", Title: "虚拟隧道", Verdict: VerdictWarn, Impact: ImpactBlocking,
			Detail:        "与对方的加密隧道尚未建立（状态：" + string(matched.State) + "），数据暂时传不过去",
			Evidence:      "peer 状态=" + string(matched.State),
			FixSuggestion: "解决方法：等待 30 秒后重新诊断（系统会自动保活触发隧道）；持续“连接中”请让对端也跑一次诊断对照"}
	default:
		state.tunnelConnected = true
		state.tunnelConnectedKnown = true
		t1Item = CheckItem{ID: "T1", Title: "虚拟隧道", Verdict: VerdictPass, Impact: ImpactBlocking,
			Detail: "与对方的加密隧道已建立（" + pathText(matched.Path) + "）", Evidence: "路径=" + string(matched.Path)}
	}

	// ---- 双采样 ----
	select {
	case <-ctx.Done():
		return []CheckItem{t1Item}
	case <-time.After(tunnelSampleInterval):
	}
	second, err2 := deps.NetbirdStatus(ctx)
	if err2 != nil {
		second = first
	}
	secondByName := map[string]netbird.Peer{}
	for _, peer := range second.Peers {
		secondByName[ipHostOf(peer.NetBirdIP)] = peer
	}
	if later, ok := secondByName[deps.PeerIPs[0]]; ok {
		state.bytesSentDelta = later.BytesSent - matched.BytesSent
		state.bytesRecvDelta = later.BytesReceived - matched.BytesReceived
		state.sampled = true
	}

	items := []CheckItem{t1Item}
	if state.sampled && state.tunnelConnected {
		if state.bytesSentDelta > 0 {
			items = append(items, CheckItem{ID: "T3", Title: "隧道收发", Verdict: VerdictPass, Impact: ImpactBlocking,
				Detail: "本机数据已通过隧道发出"})
		} else {
			items = append(items, CheckItem{ID: "T3", Title: "隧道收发", Verdict: VerdictWarn, Impact: ImpactBlocking,
				Detail:        "本机探测包未发出增量（隧道可能假死或刚建立），数据传输可能不通",
				FixSuggestion: "解决方法：稍候重新诊断；持续无收发请断开房间重新加入"})
		}
	}
	return items
}

// checkICMP 是 D 组：ICMP 探测 + 假失败消解（T1/T3 联动）+
// 工具被拦 SKIP（PingHost 三态）。
func checkICMP(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	target := deps.PeerIPs[0]
	rtt, err := deps.ping(target, 2*time.Second)
	switch {
	case err == nil:
		return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictPass, Impact: ImpactConditional,
			Detail: "对方主机可达（" + strconv.Itoa(int(rtt.Milliseconds())) + "ms）", Evidence: target}}
	case errors.Is(err, platform.ErrPingToolUnavailable):
		return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail:        "无法执行连通探测（探测工具被安全软件拦截）——不代表对方不可达",
			FixSuggestion: "本项可忽略；极速模式看“虚拟隧道”与“双向观测”两项即可确认连通性"}}
	case errors.Is(err, platform.ErrPingTimeout):
		// 消解：隧道已建立且本机有发出流量 → ICMP 被策略拦截但数据正常。
		if state.tunnelConnectedKnown && state.tunnelConnected && state.bytesSentDelta > 0 {
			return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictWarn, Impact: ImpactAdvisory,
				Detail:   "ICMP 探测被拦截，但加密隧道正常且数据在收发——不影响联机，可忽略",
				Evidence: target + " 无 ICMP 响应；隧道字节计数在增长"}}
		}
		if state.tunnelConnectedKnown && state.tunnelConnected {
			return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictWarn, Impact: ImpactAdvisory,
				Detail:   "ICMP 探测被拦截（对方或网络设备禁 ping），隧道本身正常——不影响联机，可忽略",
				Evidence: target + " 无 ICMP 响应"}}
		}
		return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictFail, Impact: ImpactConditional,
			Detail:        "对方主机不可达（" + target + " 无响应），游戏数据无法送达",
			Evidence:      "ping 超时",
			FixSuggestion: "解决方法：① 请对方检查是否已进房/在线并运行诊断；② 确认双方防火墙未拦截游戏本身；③ 经典模式确认对方虚拟 IP 填写正确"}}
	case errors.Is(err, platform.ErrInvalidPingTarget):
		return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail: "无法检测连通性（目标地址无效）", Evidence: err.Error()}}
	default:
		return []CheckItem{{ID: "D1", Title: "连通探测", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail: "无法检测连通性（未知错误）", Evidence: err.Error()}}
	}
}

// checkBidirectional 是 V 组四格（被动层，零协调——docs §6.3）：
// V1 你→对方已发出 / V2 你→对方已送达（本机不可判，SKIP）
// V3 对方→你已到达（隧道字节计数）/ V4 对方探测直达（应用层收讫）。
func checkBidirectional(ctx context.Context, deps *Deps, state *checkState) []CheckItem {
	items := []CheckItem{
		{ID: "V1", Title: "双向观测（发出）", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail:        "无采样数据，无法观测收发方向",
			FixSuggestion: "解决方法：重新诊断即可获得采样"},
		{ID: "V2", Title: "双向观测（送达对方）", Verdict: VerdictSkip, Impact: ImpactConditional,
			Detail:        "无法从本机确认你的数据是否送达对方（需要对方配合验证）",
			FixSuggestion: "解决方法：请对方也运行一次诊断并对照两份报告；两端报告都正常仍联机失败时，请复制诊断报告反馈开发者"},
	}
	if state.sampled {
		if state.bytesSentDelta > 0 {
			items[0] = CheckItem{ID: "V1", Title: "双向观测（发出）", Verdict: VerdictPass, Impact: ImpactConditional,
				Detail: "本机已持续向对方发送保活数据"}
		} else {
			items[0] = CheckItem{ID: "V1", Title: "双向观测（发出）", Verdict: VerdictWarn, Impact: ImpactConditional,
				Detail:        "本机没有发出数据的迹象，隧道可能未激活",
				FixSuggestion: "解决方法：等待 1 分钟（保活周期）后重新诊断；持续异常请断开重进房间"}
		}
	}

	// V3：对端→本机字节增量。
	v3 := CheckItem{ID: "V3", Title: "双向观测（对方→你）", Verdict: VerdictSkip, Impact: ImpactConditional,
		Detail:        "未观测到对方发来的数据（对方客户端可能未运行或回程不通）",
		FixSuggestion: "解决方法：请对方确认 SoGame 正在运行且已进房，然后重新诊断"}
	if state.sampled {
		if state.bytesRecvDelta > 0 {
			v3 = CheckItem{ID: "V3", Title: "双向观测（对方→你）", Verdict: VerdictPass, Impact: ImpactConditional,
				Detail: "对方发来的数据已到达你的电脑（回程通路正常）"}
		} else {
			v3 = CheckItem{ID: "V3", Title: "双向观测（对方→你）", Verdict: VerdictWarn, Impact: ImpactConditional,
				Detail:        "采样期间没有收到对方的数据，回程通路可能不通",
				FixSuggestion: "解决方法：请对方也运行诊断确认其“发出”方向正常；对方正常则可能是中间设备拦截，请复制报告反馈"}
		}
	}
	items = append(items, v3)

	// V4：应用层探测收讫（对端 keepalive 包直达本机 discard 监听）。
	v4 := CheckItem{ID: "V4", Title: "双向观测（对方探测直达）", Verdict: VerdictSkip, Impact: ImpactConditional,
		Detail:        "应用层未收到对方的探测包（监听未就绪或被防火墙拦截）",
		FixSuggestion: "本项可忽略：它只是额外证据，“对方→你”以隧道字节计数（上一项）为准"}
	if deps.KeepaliveReceipts != nil {
		for _, ip := range deps.PeerIPs {
			if receipt, ok := deps.KeepaliveReceipts()[ip]; ok && !receipt.LastSeen.IsZero() {
				since := deps.now().Sub(receipt.LastSeen)
				if since > 0 && since < 3*time.Minute {
					v4 = CheckItem{ID: "V4", Title: "双向观测（对方探测直达）", Verdict: VerdictPass, Impact: ImpactConditional,
						Detail:   "对方的保活探测已直达你的电脑（应用层通路完好）",
						Evidence: strconv.Itoa(receipt.Count) + " 次，最近一次 " + strconv.Itoa(int(since.Seconds())) + " 秒前"}
					break
				}
			}
		}
	}
	items = append(items, v4)
	return items
}

// pathText 把隧道路径转为人话。
func pathText(path netbird.PathType) string {
	switch path {
	case netbird.PathP2P:
		return "P2P 直连"
	case netbird.PathRelay:
		return "中继"
	default:
		return "未知路径"
	}
}
