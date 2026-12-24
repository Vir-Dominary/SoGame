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
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"sogame/internal/roomapi"
	"sogame/internal/securestore"
)

type fakePeerAPI struct {
	mu       sync.Mutex
	calls    []string
	response roomapi.PeerList
	err      error
}

func (f *fakePeerAPI) Peers(_ context.Context, roomCode string) (roomapi.PeerList, error) {
	f.mu.Lock()
	f.calls = append(f.calls, roomCode)
	f.mu.Unlock()
	return f.response, f.err
}

// TestPeerRefresherCarriesOwnerIP：OwnerIP（房主心跳上报的虚拟 IP，插件
// 会话的发现单播目标）必须随快照传递——丢失即极速模式客机无法定位房主。
func TestPeerRefresherCarriesOwnerIP(t *testing.T) {
	codes := &memoryRoomCode{value: []byte("AAAA-BBBB-CCCC")}
	api := &fakePeerAPI{response: roomapi.PeerList{
		RoomID:   "room-1",
		OwnerIP:  "100.115.10.1",
		Peers:    []roomapi.Peer{{ID: "peer-1", NetBirdIP: "100.115.10.1"}, {ID: "peer-2", NetBirdIP: "100.115.10.2"}},
	}}
	refresher := NewPeerRefresher(api, codes)
	snapshot, err := refresher.Refresh(context.Background())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if snapshot.OwnerIP != "100.115.10.1" {
		t.Fatalf("OwnerIP 未随快照传递: got %q", snapshot.OwnerIP)
	}
}

// TestPeerRefresherOwnerIPLegacyServer：旧服务端无 owner_ip 字段
//（零值）——快照零值传递，调用方按缺失降级（不报错）。
func TestPeerRefresherOwnerIPLegacyServer(t *testing.T) {
	codes := &memoryRoomCode{value: []byte("AAAA-BBBB-CCCC")}
	api := &fakePeerAPI{response: roomapi.PeerList{RoomID: "room-1"}}
	refresher := NewPeerRefresher(api, codes)
	snapshot, err := refresher.Refresh(context.Background())
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if snapshot.OwnerIP != "" {
		t.Fatalf("旧服务端 OwnerIP 应为零值, got %q", snapshot.OwnerIP)
	}
}

func TestPeerRefresherKeepsPreviousPeersAndMarksStaleOnFailure(t *testing.T) {
	codes := &memoryRoomCode{value: []byte("AAAA-BBBB-CCCC")}
	api := &fakePeerAPI{response: roomapi.PeerList{RoomID: "room-1", Peers: []roomapi.Peer{{ID: "peer-1", NetBirdIP: "100.115.10.21"}}}}
	refresher := NewPeerRefresher(api, codes)
	refresher.now = func() time.Time { return time.Date(2026, 7, 19, 12, 0, 0, 0, time.UTC) }

	snapshot, err := refresher.Refresh(context.Background())
	if err != nil || snapshot.Stale || len(snapshot.Peers) != 1 || snapshot.LastRefreshAt.IsZero() {
		t.Fatalf("first snapshot=%+v error=%v", snapshot, err)
	}
	api.err = errors.New("peer refresh unavailable")
	failed, err := refresher.Refresh(context.Background())
	if err == nil || !failed.Stale || len(failed.Peers) != 1 || failed.Peers[0].ID != "peer-1" {
		t.Fatalf("failed snapshot=%+v error=%v", failed, err)
	}
	if len(api.calls) != 2 || api.calls[0] != "AAAA-BBBB-CCCC" || api.calls[1] != "AAAA-BBBB-CCCC" {
		t.Fatalf("room code calls=%v", api.calls)
	}
	if codes.value == nil || string(codes.value) != "AAAA-BBBB-CCCC" {
		t.Fatal("refresher altered protected store value")
	}
}

func TestPeerRefresherMarksMissingRoomStaleWithoutCallingAPI(t *testing.T) {
	codes := &memoryRoomCode{}
	api := &fakePeerAPI{}
	refresher := NewPeerRefresher(api, codes)

	snapshot, err := refresher.Refresh(context.Background())
	if !errors.Is(err, securestore.ErrNoProtectedRoomCode) || !snapshot.Stale || len(api.calls) != 0 {
		t.Fatalf("snapshot=%+v error=%v calls=%v", snapshot, err, api.calls)
	}
}

func TestPeerRefresherRefreshStoresSnapshot(t *testing.T) {
	codes := &memoryRoomCode{value: []byte("AAAA-BBBB-CCCC")}
	api := &fakePeerAPI{response: roomapi.PeerList{RoomID: "room-1", Peers: []roomapi.Peer{}}}
	refresher := NewPeerRefresher(api, codes)
	snapshot, err := refresher.Refresh(context.Background())
	if err != nil {
		t.Fatalf("Refresh failed: %v", err)
	}
	if snapshot.Stale {
		t.Fatalf("initial snapshot=%+v", snapshot)
	}
	if snapshot.LastRefreshAt.IsZero() {
		t.Fatal("LastRefreshAt must be recorded after successful refresh")
	}
}
