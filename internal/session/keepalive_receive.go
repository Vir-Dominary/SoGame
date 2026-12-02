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
	"sync"
	"time"

	"sogame/internal/logger"
)

// keepaliveReceiver 在本机虚拟 IP 的 discard 端口上监听并记录收到的
// 对端探测包（诊断 V4 的应用层证据：docs/DIAGNOSTICS_DESIGN.md §6.3——
// "对端→本机"方向除了隧道层字节计数外，应用层直接收到探测包是更强的
// 通路证据）。
//
// 生命周期与 Service 绑定：ensureKeepaliveReceiver 由 maybeKeepaliveRoomPeers
// 惰性启动（需要本机虚拟 IP，daemon 就绪后才有）；Close 统一回收。
// 绑定失败（虚拟 IP 尚未就绪/防火墙行为异常）按冷却退避——receiver 是
// 尽力而为的证据通道，失败不影响探测本身，诊断 V4 会回退到 V3 兜底。
type keepaliveReceiver struct {
	mu      sync.Mutex
	conn    *net.UDPConn
	running bool
	// receipts 记录各来源 IP 的收包计数与最后时刻（诊断快照读）。
	receipts map[string]KeepaliveReceipt
	// lastBindFailAt 控制绑定重试冷却（失败往往是虚拟 IP 未就绪，
	// 每次探测都重试没有意义）。
	lastBindFailAt time.Time
	localIP        string
}

// KeepaliveReceipt 是某来源 IP 的探测收讫记录。
type KeepaliveReceipt struct {
	Count    int
	LastSeen time.Time
}

// receiverBindRetryCooldown 绑定失败后的重试冷却。
const receiverBindRetryCooldown = 2 * time.Minute

// KeepaliveReceipts 返回各来源 IP 的收包记录快照（诊断 V4 数据源）。
func (s *Service) KeepaliveReceipts() map[string]KeepaliveReceipt {
	s.mu.Lock()
	receiver := s.keepaliveReceiver
	s.mu.Unlock()
	if receiver == nil {
		return nil
	}
	receiver.mu.Lock()
	defer receiver.mu.Unlock()
	snapshot := make(map[string]KeepaliveReceipt, len(receiver.receipts))
	for ip, receipt := range receiver.receipts {
		snapshot[ip] = receipt
	}
	return snapshot
}

// closeKeepaliveReceiver 停止接收器（Service.Close 调用）。
func (s *Service) closeKeepaliveReceiver() {
	s.mu.Lock()
	receiver := s.keepaliveReceiver
	s.keepaliveReceiver = nil
	s.mu.Unlock()
	if receiver != nil {
		receiver.stop()
	}
}

// ensureKeepaliveReceiver 确保接收器在给定本机虚拟 IP 上运行。
// 失败静默（冷却重试），绝不阻塞探测主路径。
func (s *Service) ensureKeepaliveReceiver(localIP string) {
	s.mu.Lock()
	receiver := s.keepaliveReceiver
	s.mu.Unlock()
	if receiver == nil {
		receiver = &keepaliveReceiver{receipts: map[string]KeepaliveReceipt{}}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return
		}
		s.keepaliveReceiver = receiver
		s.mu.Unlock()
	}
	receiver.ensure(localIP)
}

func (r *keepaliveReceiver) ensure(localIP string) {
	if localIP == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.running || r.conn != nil {
		return
	}
	if !r.lastBindFailAt.IsZero() && time.Since(r.lastBindFailAt) < receiverBindRetryCooldown {
		return
	}
	conn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(localIP), Port: 9})
	if err != nil {
		r.lastBindFailAt = time.Now()
		logger.Debugf("express keepalive receiver: bind on %s:9 failed (retry after cooldown): %v", localIP, err)
		return
	}
	r.conn = conn
	r.running = true
	r.localIP = localIP
	go r.serve(conn)
}

func (r *keepaliveReceiver) serve(conn *net.UDPConn) {
	buffer := make([]byte, 64)
	for {
		n, from, err := conn.ReadFromUDP(buffer)
		if err != nil {
			r.mu.Lock()
			r.running = false
			r.conn = nil
			r.mu.Unlock()
			conn.Close()
			return
		}
		if n == 0 || from == nil {
			continue
		}
		r.mu.Lock()
		receipt := r.receipts[from.IP.String()]
		receipt.Count++
		receipt.LastSeen = time.Now()
		r.receipts[from.IP.String()] = receipt
		r.mu.Unlock()
	}
}

func (r *keepaliveReceiver) stop() {
	r.mu.Lock()
	conn := r.conn
	r.running = false
	r.conn = nil
	r.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}
