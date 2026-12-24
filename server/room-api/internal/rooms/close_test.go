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

package rooms

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"sogame/server/room-api/internal/netbird"
	"sogame/server/room-api/internal/store"
)

// fakeNetBird 记录所有 NetBird 管理调用,模拟最小可用的管理平面。
type fakeNetBird struct {
	groups   map[string]netbird.Group
	policies map[string]netbird.Policy
	keys     map[string]netbird.SetupKeyClear
	peers    map[string]netbird.Peer

	deletedPolicies []string
	deletedKeys     []string
	revokedKeys     []string
	deletedPeers    []string
	deletedGroups   []string

	// failDeletePeer 为真时 DeletePeer 一律失败,用于验证"成员下线失败不阻塞房间关闭"。
	failDeletePeer bool
	// failListPeers 为真时 ListPeers 一律失败,用于验证"无法确定成员在线必须硬失败"。
	failListPeers bool
	// failDeletePolicy 为真时 DeletePolicy 一律失败,用于验证 teardown 失败回滚 active。
	failDeletePolicy bool
	// notFoundOnDelete 为真时,删除/吊销类调用一律返回 netbird.ErrNotFound,
	// 模拟"资源已被管理员在 NetBird dashboard 手动删除"。
	notFoundOnDelete bool
}

func newFakeNetBird() *fakeNetBird {
	return &fakeNetBird{
		groups:   map[string]netbird.Group{},
		policies: map[string]netbird.Policy{},
		keys:     map[string]netbird.SetupKeyClear{},
		peers:    map[string]netbird.Peer{},
	}
}

func sha256Hex(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

func (f *fakeNetBird) ListGroups(context.Context) ([]netbird.Group, error) {
	groups := make([]netbird.Group, 0, len(f.groups))
	for _, g := range f.groups {
		groups = append(groups, g)
	}
	return groups, nil
}

func (f *fakeNetBird) CreateGroup(_ context.Context, name string) (netbird.Group, error) {
	group := netbird.Group{ID: "grp-" + name, Name: name}
	f.groups[group.ID] = group
	return group, nil
}

func (f *fakeNetBird) DeleteGroup(_ context.Context, id string) error {
	if f.notFoundOnDelete {
		return netbird.ErrNotFound
	}
	delete(f.groups, id)
	f.deletedGroups = append(f.deletedGroups, id)
	return nil
}

func (f *fakeNetBird) ListSetupKeys(context.Context) ([]netbird.SetupKey, error) {
	keys := make([]netbird.SetupKey, 0, len(f.keys))
	for _, k := range f.keys {
		keys = append(keys, k.SetupKey)
	}
	return keys, nil
}

func (f *fakeNetBird) CreateSetupKey(_ context.Context, name, groupID string) (netbird.SetupKeyClear, error) {
	key := netbird.SetupKeyClear{
		Key:      "key-" + name,
		SetupKey: netbird.SetupKey{ID: "keyid-" + name, Name: name, AutoGroups: []string{groupID}},
	}
	f.keys[key.ID] = key
	return key, nil
}

func (f *fakeNetBird) RevokeSetupKey(_ context.Context, id string, _ []string) error {
	if f.notFoundOnDelete {
		return netbird.ErrNotFound
	}
	f.revokedKeys = append(f.revokedKeys, id)
	return nil
}

func (f *fakeNetBird) DeleteSetupKey(_ context.Context, id string) error {
	if f.notFoundOnDelete {
		return netbird.ErrNotFound
	}
	delete(f.keys, id)
	f.deletedKeys = append(f.deletedKeys, id)
	return nil
}

func (f *fakeNetBird) ListPolicies(context.Context) ([]netbird.Policy, error) {
	policies := make([]netbird.Policy, 0, len(f.policies))
	for _, p := range f.policies {
		policies = append(policies, p)
	}
	return policies, nil
}

func (f *fakeNetBird) CreateRoomPolicy(_ context.Context, name, groupID string) (netbird.Policy, error) {
	policy := netbird.Policy{ID: "pol-" + name, Name: name}
	f.policies[policy.ID] = policy
	return policy, nil
}

func (f *fakeNetBird) DeletePolicy(_ context.Context, id string) error {
	if f.failDeletePolicy {
		return errors.New("delete policy failed")
	}
	if f.notFoundOnDelete {
		return netbird.ErrNotFound
	}
	delete(f.policies, id)
	f.deletedPolicies = append(f.deletedPolicies, id)
	return nil
}

func (f *fakeNetBird) DisablePolicy(context.Context, netbird.Policy) error { return nil }

func (f *fakeNetBird) ListPeers(context.Context) ([]netbird.Peer, error) {
	if f.failListPeers {
		return nil, errors.New("list peers failed")
	}
	peers := make([]netbird.Peer, 0, len(f.peers))
	for _, p := range f.peers {
		peers = append(peers, p)
	}
	return peers, nil
}

func (f *fakeNetBird) DeletePeer(_ context.Context, id string) error {
	if f.failDeletePeer {
		return errors.New("delete peer failed")
	}
	if _, ok := f.peers[id]; !ok {
		return nil
	}
	delete(f.peers, id)
	f.deletedPeers = append(f.deletedPeers, id)
	return nil
}

func newTestService(t *testing.T) (*Service, *store.Store, *fakeNetBird) {
	t.Helper()
	database, err := store.Open(filepath.Join(t.TempDir(), "room-api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	fake := newFakeNetBird()
	return New(database, fake, Config{ManagementURL: "http://mgmt.test", EncryptionKey: []byte("01234567890123456789012345678901")}), database, fake
}

func TestCreateReturnsOwnerToken(t *testing.T) {
	service, _, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if response.OwnerToken == "" {
		t.Fatal("expected owner token in create response")
	}
	// 幂等重放必须再次返回同一令牌(客户端重试场景)
	replay, err := service.Create(context.Background(), "ik-1")
	if err != nil {
		t.Fatalf("first idempotent create: %v", err)
	}
	replay2, err := service.Create(context.Background(), "ik-1")
	if err != nil {
		t.Fatalf("idempotent replay: %v", err)
	}
	if replay.RoomCode != replay2.RoomCode || replay.OwnerToken != replay2.OwnerToken {
		t.Fatal("idempotent replay must return identical room and owner token")
	}
}

func TestCloseRequiresOwnerToken(t *testing.T) {
	service, _, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := service.Close(context.Background(), response.RoomCode, "wrong-token"); !errors.Is(err, ErrCloseForbidden) {
		t.Fatalf("expected ErrCloseForbidden, got %v", err)
	}
	if _, err := service.Join(context.Background(), response.RoomCode); err != nil {
		t.Fatalf("wrong token must not close the room: %v", err)
	}
}

func TestCloseDissolvesRoomAndKicksPeers(t *testing.T) {
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("load room: %v", err)
	}
	// 模拟两个成员已进入組
	fake.peers["peer-owner"] = netbird.Peer{ID: "peer-owner", Groups: []netbird.GroupMinimum{{ID: room.GroupID}}}
	fake.peers["peer-member"] = netbird.Peer{ID: "peer-member", Groups: []netbird.GroupMinimum{{ID: room.GroupID}}}
	fake.peers["peer-outsider"] = netbird.Peer{ID: "peer-outsider", Groups: []netbird.GroupMinimum{{ID: "someone-else"}}}

	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("close: %v", err)
	}
	// 状态与审计字段
	closed, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload room: %v", err)
	}
	if closed.Status != "closed" || closed.ClosedReason != "owner_left" || closed.ClosedAt == nil {
		t.Fatalf("unexpected closed room state: %+v", closed)
	}
	// peer 强制下线:组内全删,组外不动
	if len(fake.deletedPeers) != 2 {
		t.Fatalf("expected 2 deleted peers, got %v", fake.deletedPeers)
	}
	for _, id := range fake.deletedPeers {
		if id == "peer-outsider" {
			t.Fatal("peer outside the room must NOT be deleted")
		}
	}
	// 资源回收
	if len(fake.deletedGroups) != 1 || len(fake.deletedPolicies) != 1 || len(fake.deletedKeys) != 1 || len(fake.revokedKeys) != 1 {
		t.Fatalf("resource teardown incomplete: %+v", fake)
	}
	// 幂等
	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("repeated close must be idempotent: %v", err)
	}
	// 加入与查询都应返回已关闭
	if _, err := service.Join(context.Background(), response.RoomCode); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("join closed room must be ErrRoomClosed, got %v", err)
	}
	if _, err := service.Peers(context.Background(), response.RoomCode); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("peers of closed room must be ErrRoomClosed, got %v", err)
	}
}

func TestHeartbeatRefreshesLifetimeAndWatchdogClosesOfflineRoom(t *testing.T) {
	service, database, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 心跳立即续命
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, ""); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	room, _ := database.GetRoom(context.Background(), response.RoomID)
	if room.LastOwnerHeartbeat == nil {
		t.Fatal("heartbeat timestamp not stored")
	}
	// 心跳过的房间此刻不应被清扫:cutoff 设为 1 分钟前
	service.sweepOwnerOffline(context.Background(), time.Minute)
	room, _ = database.GetRoom(context.Background(), response.RoomID)
	if room.Status != "active" {
		t.Fatalf("freshened room must stay active, got %s", room.Status)
	}
	// 把时间戳推到 10 分钟前 → 应被关闭
	old := time.Now().UTC().Add(-10 * time.Minute)
	if err := database.TouchOwnerHeartbeat(context.Background(), response.RoomID, "", old); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}
	service.sweepOwnerOffline(context.Background(), 5*time.Minute)
	room, _ = database.GetRoom(context.Background(), response.RoomID)
	if room.Status != "closed" || room.ClosedReason != "owner_offline" {
		t.Fatalf("offline room must be closed by watchdog, got %+v", room)
	}
	// 已关房间上的心跳应返回 ErrRoomClosed(驱动房主端停止心跳)
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, ""); !errors.Is(err, ErrRoomClosed) {
		t.Fatalf("heartbeat on closed room must be ErrRoomClosed, got %v", err)
	}
}

func TestWatchdogSkipsLegacyRoomsWithoutOwner(t *testing.T) {
	service, database, fake := newTestService(t)
	// 手写一间老房间(无 owner_token_hash、创建时间在很久以前)
	key, err := fake.CreateSetupKey(context.Background(), "room-legacy", "grp-legacy")
	if err != nil {
		t.Fatalf("seed: %v", err)
	}
	_ = key
	database.CreateRoom(context.Background(), store.Room{
		ID: "legacy-1", CodeHash: []byte("hash-legacy"), CodeCiphertext: []byte("x"),
		Status: "active", CreatedAt: time.Now().UTC().Add(-24 * time.Hour),
	})
	service.sweepOwnerOffline(context.Background(), 5*time.Minute)
	room, _ := database.GetRoom(context.Background(), "legacy-1")
	if room.Status != "active" {
		t.Fatalf("legacy room must NOT be swept, got %s", room.Status)
	}
}

func TestCloseTeardownFailureKeepsActiveAndRetryable(t *testing.T) {
	// NetBird 删除失败时：房间必须回滚 active（可重试）且记录 last_error；
	// 故障恢复后重试必须成功关闭。
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	fake.failDeletePolicy = true
	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err == nil {
		t.Fatal("close must fail when NetBird delete fails")
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload room: %v", err)
	}
	if room.Status != "active" {
		t.Fatalf("failed teardown must keep room active, got %s", room.Status)
	}
	if room.LastError == "" {
		t.Fatal("last_error must record the teardown failure")
	}
	// 恢复后重试成功
	fake.failDeletePolicy = false
	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("retry after recovery must succeed: %v", err)
	}
	room, _ = database.GetRoom(context.Background(), response.RoomID)
	if room.Status != "closed" {
		t.Fatalf("retried close must reach closed, got %s", room.Status)
	}
}

// TestCompensateProvisioningNeverDeletesReusedGroup 回归（H-6）：
// 复用的既有 group（createdGroup=false）绝不在补偿范围内被删除；
// setup key 必须 Revoke+Delete 双管齐下（H-7）。
func TestCompensateProvisioningNeverDeletesReusedGroup(t *testing.T) {
	service, _, fake := newTestService(t)

	service.compensateProvisioning(context.Background(), "pol-1", "key-1", "grp-reused", false)
	if len(fake.deletedGroups) != 0 {
		t.Fatalf("reused group must NOT be deleted, got %v", fake.deletedGroups)
	}
	if len(fake.revokedKeys) != 1 || len(fake.deletedKeys) != 1 {
		t.Fatalf("setup key must be revoked AND deleted, got revoked=%v deleted=%v", fake.revokedKeys, fake.deletedKeys)
	}
	if len(fake.deletedPolicies) != 1 {
		t.Fatalf("policy must be deleted, got %v", fake.deletedPolicies)
	}

	service.compensateProvisioning(context.Background(), "", "", "grp-owned", true)
	if len(fake.deletedGroups) != 1 || fake.deletedGroups[0] != "grp-owned" {
		t.Fatalf("created group must be deleted, got %v", fake.deletedGroups)
	}
}

// TestResetOperationCAS 回归（H-5）：只有 error 状态的 operation 能被重置；
// creating 状态的重置必须失败（防止并发重试双重建房）。
func TestResetOperationCAS(t *testing.T) {
	_, database, _ := newTestService(t)
	ctx := context.Background()

	if _, err := database.BeginOperation(ctx, "ik-cas", "room-x"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	// creating 状态不可重置
	reset, err := database.ResetOperation(ctx, "ik-cas", "room-y")
	if err != nil {
		t.Fatalf("reset: %v", err)
	}
	if reset {
		t.Fatal("creating operation must not be resettable")
	}
	// error 状态可重置一次；重置后回到 creating，再次重置失败（模拟并发竞争）
	if err := database.SaveOperation(ctx, "ik-cas", nil, "error"); err != nil {
		t.Fatalf("save error: %v", err)
	}
	reset, err = database.ResetOperation(ctx, "ik-cas", "room-y")
	if err != nil || !reset {
		t.Fatalf("error operation must be resettable, reset=%v err=%v", reset, err)
	}
	reset, err = database.ResetOperation(ctx, "ik-cas", "room-z")
	if err != nil {
		t.Fatalf("second reset: %v", err)
	}
	if reset {
		t.Fatal("concurrent retry must lose the CAS race")
	}
}

// TestReconcileRequeuesClosingRooms 回归（M-S7）：closing 僵尸被拨回 active
// 且心跳置 0，看门狗下拍即可回收。
func TestReconcileRequeuesClosingRooms(t *testing.T) {
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 手动把房间卡进 closing（模拟 teardown 中途进程退出）
	if _, err := database.BeginClosing(context.Background(), response.RoomID); err != nil {
		t.Fatalf("begin closing: %v", err)
	}
	if err := service.Reconcile(context.Background()); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "active" {
		t.Fatalf("closing room must be requeued to active, got %s", room.Status)
	}
	if room.LastOwnerHeartbeat == nil || room.LastOwnerHeartbeat.Unix() != 0 {
		t.Fatalf("heartbeat must be zeroed for immediate sweep, got %+v", room.LastOwnerHeartbeat)
	}
	// 看门狗下拍回收（心跳为 0 ≤ cutoff）
	service.sweepOwnerOffline(context.Background(), 5*time.Minute)
	room, _ = database.GetRoom(context.Background(), response.RoomID)
	if room.Status != "closed" {
		t.Fatalf("requeued room must be swept to closed, got %s", room.Status)
	}
	_ = fake
}

// TestCloseSucceedsWhenPeerKickFails 验证 DeletePeer 失败被降级为警告、
// 不阻塞房间关闭(删 policy + 吊销 key 已切断数据面,成员靠轮询 410 自行退出)。
func TestCloseSucceedsWhenPeerKickFails(t *testing.T) {
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("load room: %v", err)
	}
	fake.peers["peer-member"] = netbird.Peer{ID: "peer-member", Groups: []netbird.GroupMinimum{{ID: room.GroupID}}}
	fake.failDeletePeer = true

	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("close must succeed despite peer kick failure: %v", err)
	}
	closed, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if closed.Status != "closed" {
		t.Fatalf("room must be closed despite DeletePeer failure, got %s", closed.Status)
	}
}

// TestCloseFailsWhenPeerListingFails 验证 ListPeers 失败仍是硬失败:
// 无法确定成员是否在线时,房间保持 active 可重试。
func TestCloseFailsWhenPeerListingFails(t *testing.T) {
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	fake.failListPeers = true

	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err == nil {
		t.Fatal("close must fail when peer listing fails")
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "active" {
		t.Fatalf("room must stay active when peer listing fails, got %s", room.Status)
	}
}

// B2 回归：看门狗持过期快照（房间状态还是 active 时的拷贝）执行回收时，
// 房间已被并发 Close 关闭——BeginClosing CAS 必须幂等返回，
// 绝不能把 closed 覆盖复活为 active（历史上的永久僵尸竞态）。
func TestTeardownDoesNotResurrectClosedRoom(t *testing.T) {
	service, database, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 看门狗快照：关闭前拍摄，状态为 active。
	staleSnapshot, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	// 房主并发 Close 成功，资源已删、状态已 closed。
	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("close: %v", err)
	}
	// 看门狗持过期快照执行回收：所有 NetBird 删除在真实环境会返回 404，
	// CAS 必须在走到那一步之前就幂等退出。
	if err := service.teardownRoom(context.Background(), staleSnapshot, "owner_offline", 0); err != nil {
		t.Fatalf("stale teardown must be a no-op success: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "closed" {
		t.Fatalf("closed room must NOT be resurrected, got %s", room.Status)
	}
}

// B2 回归：NetBird 资源已被管理员在 dashboard 手动删除（404）时，
// Close 仍应成功闭环为 closed，而不是被 404 卡住永远无法关闭。
func TestCloseToleratesNetBirdNotFound(t *testing.T) {
	service, database, fake := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	fake.notFoundOnDelete = true

	if err := service.Close(context.Background(), response.RoomCode, response.OwnerToken); err != nil {
		t.Fatalf("NetBird 404 must be treated as idempotent success: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "closed" {
		t.Fatalf("room must reach closed despite 404s, got %s", room.Status)
	}
}

// M-S1 回归：看门狗 worker 持旧快照排队期间房主恢复心跳——
// 带心跳复查的 CAS（BeginClosingIfStale）必须拒绝回收，
// 不得误杀刚恢复心跳的在线房间（成员全踢 + 终态 closed）。
func TestSweepDoesNotKillRoomWhoseOwnerResumedHeartbeat(t *testing.T) {
	service, database, _ := newTestService(t)
	response, err := service.Create(context.Background(), "")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 房主心跳一次后离线（心跳时间被回拨到 1 小时前，制造"过期"快照）。
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, ""); err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if err := database.TouchOwnerHeartbeat(context.Background(), response.RoomID, "", time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}
	// 看门狗快照（此刻房间确实过期）。
	staleSnapshot, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	// worker 排队期间房主恢复心跳。
	if err := service.Heartbeat(context.Background(), response.RoomCode, response.OwnerToken, ""); err != nil {
		t.Fatalf("owner resumed heartbeat: %v", err)
	}
	// worker 现在持旧快照执行回收（cutoff 早于已恢复的心跳）：
	// 必须被 CAS 心跳复查拒绝，房间保持 active。
	oldCutoff := time.Now().UTC().Add(-30 * time.Minute).UnixNano()
	if err := service.teardownRoom(context.Background(), staleSnapshot, "owner_offline", oldCutoff); err != nil {
		t.Fatalf("teardown with stale cutoff must be a no-op success: %v", err)
	}
	room, err := database.GetRoom(context.Background(), response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "active" {
		t.Fatalf("room with resumed heartbeat must stay active, got %s", room.Status)
	}
}

// B3 回归：ListStaleActiveRooms 与看门狗保持同一兼容语义——
// 从不心跳的房间（旧版客户端无心跳能力）不在启动回收之列，
// 避免每次重启/发版批量误杀混部期间的正常房间。
func TestListStaleActiveRoomsSkipsNeverHeartbeated(t *testing.T) {
	_, database, _ := newTestService(t)
	ctx := context.Background()
	// 从未心跳的 legacy 房间（创建已超 30 分钟）。
	if err := database.CreateRoom(ctx, store.Room{
		ID: "legacy-never-heartbeat", CodeHash: []byte("hash-legacy"), CodeCiphertext: []byte("x"),
		Status: "active", CreatedAt: time.Now().UTC().Add(-24 * time.Hour),
	}); err != nil {
		t.Fatalf("seed legacy: %v", err)
	}
	// 心跳过但已超时的房间（应在回收之列）。
	if err := database.CreateRoom(ctx, store.Room{
		ID: "stale-heartbeat", CodeHash: []byte("hash-stale"), CodeCiphertext: []byte("y"),
		Status: "active", CreatedAt: time.Now().UTC().Add(-24 * time.Hour),
	}); err != nil {
		t.Fatalf("seed stale: %v", err)
	}
	if err := database.TouchOwnerHeartbeat(ctx, "stale-heartbeat", "", time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatalf("backdate heartbeat: %v", err)
	}

	before := time.Now().Add(-30 * time.Minute).UnixNano()
	staleRooms, err := database.ListStaleActiveRooms(ctx, before)
	if err != nil {
		t.Fatalf("list stale: %v", err)
	}
	ids := map[string]bool{}
	for _, room := range staleRooms {
		ids[room.ID] = true
	}
	if ids["legacy-never-heartbeat"] {
		t.Fatal("从未心跳的 legacy 房间不得被启动回收选中")
	}
	if !ids["stale-heartbeat"] {
		t.Fatal("心跳超时的房间应被启动回收选中")
	}
}

// H10 回归：Create 尾部 SaveOperation/Seal 失败会留下"active 房间 + creating
// operation"残留。Reconcile 遇到这种组合时只能把 operation 标记为 error，
// 绝不能删除仍在服役的 NetBird 资源。
func TestReconcileKeepsActiveRoomResources(t *testing.T) {
	service, database, fake := newTestService(t)
	ctx := context.Background()
	response, err := service.Create(ctx, "ik-h10")
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	// 模拟 Create 尾部失败残留：房间已 active，operation 停留 creating。
	if err := database.SaveOperation(ctx, "ik-h10", nil, "creating"); err != nil {
		t.Fatalf("rewind operation: %v", err)
	}

	if err := service.Reconcile(ctx); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	room, err := database.GetRoom(ctx, response.RoomID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if room.Status != "active" {
		t.Fatalf("active room must stay active, got %s", room.Status)
	}
	if len(fake.deletedGroups) != 0 || len(fake.deletedKeys) != 0 || len(fake.revokedKeys) != 0 || len(fake.deletedPolicies) != 0 {
		t.Fatalf("Reconcile must NOT touch resources of an active room: %+v", fake)
	}
	operation, err := database.GetOperation(ctx, "ik-h10")
	if err != nil {
		t.Fatalf("load operation: %v", err)
	}
	if operation.Status != "error" {
		t.Fatalf("stale creating operation must be marked error, got %s", operation.Status)
	}
}
