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

package session

import (
	"net"
	"sync/atomic"
	"time"

	"sogame/internal/logger"
)

// 成员 keepalive 探测：NetBird v0.74 的 lazy connection 由 Management
// 服务端 feature flag 强制开启（daemon 日志："lazy connection manager is
// enabled by management feature flag"），客户端 Login/SetConfig 均无法
// 关闭。lazy 语义下 peer 隧道仅在"有流量发往该 peer 虚拟 IP"时建立，
// 且 15 分钟无活动会自动断开（daemon 日志：inactivity threshold 15m）。
// 游戏联机工具的客户端本身只做控制面 HTTP 轮询、不产生任何 100.x 网段
// 流量，导致双方永远停在"连接中"（daemon 0/N Connected、peer 全 Idle、
// 无 ICE 候选）——2026-12-01 双机实测确认，向对端虚拟 IP ping 两个包
// 隧道立即建立。
//
// 因此由 session 层周期性向房间其他成员的虚拟 IP 发送轻量 UDP 探测包
// （目标 discard 端口 9，对端防火墙直接丢弃、不产生任何弹窗或日志；
// daemon 为 userspace wireguard，发往 100.x 的任何包都经过 lazy
// activity listener，必然触发并保持隧道）。
const (
	// peerKeepaliveInterval 探测周期：显著小于 daemon 15m 无活动阈值，
	// 覆盖"进房首连触发"与"游戏中隧道保活"两个场景；足够轻量
	//（每成员每周期 1 字节 UDP）。
	peerKeepaliveInterval = 60 * time.Second
	// peerKeepaliveTimeout 单个探测包的网络超时（UDP 实际只做本机
	// 发送，超时仅防御异常路由栈）。
	peerKeepaliveTimeout = 3 * time.Second
)

// peerKeepalivePort 探测目标端口：9 = discard 协议，语义就是"收下即丢"，
// 对端无需任何服务在监听、防火墙静默丢弃不产生弹窗或日志。
// var 而非 const 仅供测试重定向到本地 listener 验证送达（生产恒 9）。
var peerKeepalivePort = "9"

// probeRoomPeersOnce 对给定成员虚拟 IP 列表各发一个 UDP 探测包。
// 包级 var 便于测试注入替身；生产路径经 maybeKeepaliveRoomPeers 节流调度。
var probeRoomPeersOnce = func(ips []string) {
	for _, ip := range ips {
		conn, err := net.DialTimeout("udp", net.JoinHostPort(ip, peerKeepalivePort), peerKeepaliveTimeout)
		if err != nil {
			continue
		}
		// 单字节载荷；UDP 语义即"发送即完成"，无需读取响应。
		_, _ = conn.Write([]byte{0})
		_ = conn.Close()
	}
}

// keepaliveProbing 防止探测 goroutine 重叠（View 5s 一拍，探测串行且
// 可能因异常网络拖延；重叠探测没有收益只会放大流量）。
var keepaliveProbing atomic.Bool

// maybeKeepaliveRoomPeers 由 View 轮询驱动：距上次探测超过周期阈值时，
// 对房间其他成员（排除本机）异步发一轮探测。View 是高频只读路径，
// 探测绝不阻塞它——网络动作全部在后台 goroutine 中执行。
// localIP 是本机虚拟 IP（可能为空）：顺带确保接收器运行（诊断 V4 证据，
// 绑定失败静默冷却重试，绝不影响探测主路径）。
func (s *Service) maybeKeepaliveRoomPeers(view RoomViewSnapshot, localIP string) {
	if len(view.Peers) == 0 {
		return
	}
	if ip := ipHost(localIP); ip != "" {
		s.ensureKeepaliveReceiver(ip)
	}
	s.mu.Lock()
	last := s.lastPeerKeepalive
	s.mu.Unlock()
	nowFn := s.now
	if nowFn == nil {
		nowFn = time.Now // 防御：手工构造的 Service 缺时钟时回退真实时钟
	}
	now := nowFn()
	if !last.IsZero() && now.Sub(last) < peerKeepaliveInterval {
		return
	}
	s.mu.Lock()
	s.lastPeerKeepalive = now
	s.mu.Unlock()

	ips := make([]string, 0, len(view.Peers))
	for _, member := range view.Peers {
		if ip := ipHost(member.NetBirdIP); ip != "" {
			ips = append(ips, ip)
		}
	}
	if len(ips) == 0 {
		return
	}
	logger.Debugf("express keepalive: probing %d room peer(s) to trigger/hold lazy tunnels", len(ips))
	if !keepaliveProbing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer keepaliveProbing.Store(false)
		probeRoomPeersOnce(ips)
	}()
}
