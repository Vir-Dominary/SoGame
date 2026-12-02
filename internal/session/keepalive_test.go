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
	"fmt"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	roomapi "sogame/internal/roomapi"
)

// swapKeepaliveProbe 替换包级探测函数并返回恢复闭包（测试专用）。
func swapKeepaliveProbe(fake func(ips []string)) (restore func()) {
	var mu sync.Mutex
	original := probeRoomPeersOnce
	probeRoomPeersOnce = fake
	return func() {
		mu.Lock()
		probeRoomPeersOnce = original
		mu.Unlock()
	}
}

func newKeepaliveService(now func() time.Time) *Service {
	return &Service{now: now}
}

// TestKeepaliveProbesRoomPeers（lazy connection 修复回归）：
// 房间有其他成员且距上次探测超期时，keepalive 必须对每个成员虚拟 IP
// 发出探测——不探测则 NetBird lazy 隧道永远不会建立（双机"永远连接中"）。
func TestKeepaliveProbesRoomPeers(t *testing.T) {
	var (
		mu      sync.Mutex
		probed  [][]string
		probing = make(chan []string, 4)
	)
	restore := swapKeepaliveProbe(func(ips []string) {
		mu.Lock()
		probed = append(probed, ips)
		mu.Unlock()
		probing <- ips
	})
	defer restore()
	// 探测是异步 goroutine：每轮测试前等待残留 goroutine 归零。
	resetProbing := func() {
		for keepaliveProbing.Load() {
			time.Sleep(5 * time.Millisecond)
		}
	}

	clock := time.Date(2026, 12, 1, 20, 0, 0, 0, time.UTC)
	service := newKeepaliveService(func() time.Time { return clock })

	view := RoomViewSnapshot{Peers: []roomapi.Peer{
		{ID: "peer-1", NetBirdIP: "100.66.41.22/16"},
		{ID: "peer-2", NetBirdIP: "100.66.57.156/16"},
	}}

	// 首轮：立即探测（last 为零值）。
	service.maybeKeepaliveRoomPeers(view, "100.66.205.18/16")
	select {
	case ips := <-probing:
		if len(ips) != 2 || ips[0] != "100.66.41.22" || ips[1] != "100.66.57.156" {
			t.Fatalf("probed ips=%v, want both member IPs with CIDR stripped", ips)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("keepalive probe was not dispatched asynchronously")
	}
	resetProbing()

	// 间隔内（+30s）：不得重复探测。
	clock = clock.Add(30 * time.Second)
	service.maybeKeepaliveRoomPeers(view, "100.66.205.18/16")
	select {
	case ips := <-probing:
		t.Fatalf("probe must be throttled within interval, got %v", ips)
	case <-time.After(150 * time.Millisecond):
	}

	// 超期（+60s）：再次探测。
	clock = clock.Add(peerKeepaliveInterval)
	service.maybeKeepaliveRoomPeers(view, "100.66.205.18/16")
	select {
	case <-probing:
	case <-time.After(2 * time.Second):
		t.Fatal("probe must fire after interval elapsed")
	}
	resetProbing()
}

// TestKeepaliveSkipsWhenNoPeers：房间无其他成员时不探测（独居房间
// 无隧道可建，不产生任何流量）。
func TestKeepaliveSkipsWhenNoPeers(t *testing.T) {
	restore := swapKeepaliveProbe(func(ips []string) {
		t.Errorf("probe fired for empty room: %v", ips)
	})
	defer restore()

	service := newKeepaliveService(time.Now)
	service.maybeKeepaliveRoomPeers(RoomViewSnapshot{}, "")
	time.Sleep(50 * time.Millisecond)
}

// TestKeepaliveReceiverRecordsReceipts（诊断 V4 数据源回归）：
// 接收器绑定回环 IP 后，来自对端 IP 的探测包必须被记录到
// KeepaliveReceipts（count/lastSeen）。
func TestKeepaliveReceiverRecordsReceipts(t *testing.T) {
	service := newKeepaliveService(time.Now)
	service.ensureKeepaliveReceiver("127.0.0.1")
	defer service.closeKeepaliveReceiver()

	// 接收器惰性启动，等绑定生效。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if service.KeepaliveReceipts() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if service.KeepaliveReceipts() == nil {
		t.Skip("receiver not bound in this environment")
	}

	// 经系统 discard 语义发送一个探测包（端口 9 = receiver 监听口）。
	if err := probeDirect("127.0.0.1", "9"); err != nil {
		t.Fatalf("send probe: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		receipts := service.KeepaliveReceipts()
		if receipts["127.0.0.1"].Count >= 1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("receipt was not recorded")
}

// probeDirect 向 ip:port 直发一个单字节 UDP 包（不经包级探测函数替身）。
func probeDirect(ip, port string) error {
	conn, err := net.DialTimeout("udp", net.JoinHostPort(ip, port), time.Second)
	if err != nil {
		return err
	}
	_, err = conn.Write([]byte{0})
	conn.Close()
	return err
}

// TestKeepaliveProbeReachesPeer：探测真实路径验证——UDP 包可送达
// 成员地址（DialTimeout → Write 语义有效）。
func TestKeepaliveProbeReachesPeer(t *testing.T) {
	listener, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("udp listener unavailable: %v", err)
	}
	defer listener.Close()
	memberAddr := listener.LocalAddr().(*net.UDPAddr)

	// 生产探测端口恒为 discard(9)；测试重定向到本地 listener 实际端口验证送达。
	originalPort := peerKeepalivePort
	peerKeepalivePort = strconv.Itoa(memberAddr.Port)
	defer func() { peerKeepalivePort = originalPort }()

	// 探测函数带 3s 拨号超时，读包侧给足窗口。
	errCh := make(chan error, 1)
	go func() {
		buffer := make([]byte, 16)
		_ = listener.SetReadDeadline(time.Now().Add(3 * time.Second))
		n, _, readErr := listener.ReadFrom(buffer)
		if readErr != nil {
			errCh <- readErr
			return
		}
		if n != 1 {
			errCh <- fmt.Errorf("unexpected probe payload length: %d", n)
		}
		errCh <- nil
	}()

	probeRoomPeersOnce([]string{memberAddr.IP.String()})

	select {
	case readErr := <-errCh:
		if readErr != nil {
			t.Fatalf("probe packet did not arrive: %v", readErr)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("probe packet never arrived at member")
	}
}
