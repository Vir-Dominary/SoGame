package rooms

// 极速模式插件会话接入（方案 1）的 OwnerIP 链路测试：
// 房主心跳上报 IP → 覆盖/保持语义 → Peers 响应下发 → 握手降级（旧客户端）。

import (
	"context"
	"testing"
)

// TestOwnerIPHeartbeatAndPeersDelivery：心跳带 IP 更新、空串保持、
// peers 响应下发——客机经此获得"房主发现单播目标"。
func TestOwnerIPHeartbeatAndPeersDelivery(t *testing.T) {
	service, _, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// 首跳带 IP → 记录。
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, "100.115.10.1"); err != nil {
		t.Fatalf("heartbeat with ip: %v", err)
	}
	peers, err := service.Peers(context.Background(), response.RoomCode)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	if peers.OwnerIP != "100.115.10.1" {
		t.Fatalf("OwnerIP 应随 peers 响应下发, got %q", peers.OwnerIP)
	}

	// 旧客户端心跳（空串）→ 保持已记录值，不被清空。
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, ""); err != nil {
		t.Fatalf("legacy heartbeat: %v", err)
	}
	peers, err = service.Peers(context.Background(), response.RoomCode)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	if peers.OwnerIP != "100.115.10.1" {
		t.Fatalf("空串心跳不应清空 OwnerIP, got %q", peers.OwnerIP)
	}

	// 新地址 → 覆盖。
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, "100.115.10.99"); err != nil {
		t.Fatalf("heartbeat with new ip: %v", err)
	}
	peers, err = service.Peers(context.Background(), response.RoomCode)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	if peers.OwnerIP != "100.115.10.99" {
		t.Fatalf("新 IP 应覆盖, got %q", peers.OwnerIP)
	}
}

// TestOwnerIPNonOwnerCannotSet：非房主令牌心跳被拒（不更新 IP）。
func TestOwnerIPNonOwnerCannotSet(t *testing.T) {
	service, _, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	err = service.Heartbeat(context.Background(), response.RoomCode, "wrong-token", "100.115.10.66")
	if err == nil {
		t.Fatal("错误令牌心跳必须被拒")
	}
	peers, err := service.Peers(context.Background(), response.RoomCode)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	if peers.OwnerIP != "" {
		t.Fatalf("被拒心跳不得写入 OwnerIP, got %q", peers.OwnerIP)
	}
}

var _ = context.Background
