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

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

var ErrNotFound = errors.New("not found")

type Room struct {
	ID                 string
	CodeHash           []byte
	CodeCiphertext     []byte
	GroupID            string
	SetupKeyID         string
	SetupKeyCiphertext []byte
	PolicyID           string
	Status             string
	CreatedAt          time.Time
	DisabledAt         *time.Time
	LastError          string
	// 房主机制（房间回收）:
	// OwnerTokenHash 是创建者令牌的 SHA256(hex),空串表示老房间(无房主能力)。
	OwnerTokenHash     string
	LastOwnerHeartbeat *time.Time
	ClosedAt           *time.Time
	ClosedReason       string
}

type Operation struct {
	IdempotencyKey string
	RoomID         string
	Response       []byte
	Status         string
}

type RoomOperation struct {
	RoomID string
	Operation
}

type Store struct{ DB *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=5000&_journal_mode=WAL")
	if err != nil {
		return nil, err
	}
	// SQLite 单写者模型：多连接并发写只会撞 SQLITE_BUSY 后等 busy_timeout
	// 再报错。限制为单连接让 database/sql 自己排队，消除看门狗 worker 与
	// HTTP 写并发导致的偶发 busy 失败；WAL 下读吞吐仍足够当前规模。
	db.SetMaxOpenConns(1)
	s := &Store{DB: db}
	if err := s.migrate(context.Background()); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.DB.Close() }

func (s *Store) migrate(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS rooms (
  id TEXT PRIMARY KEY,
  code_hash BLOB NOT NULL UNIQUE,
  code_ciphertext BLOB NOT NULL,
  group_id TEXT NOT NULL DEFAULT '',
  setup_key_id TEXT NOT NULL DEFAULT '',
  setup_key_ciphertext BLOB NOT NULL DEFAULT '',
  policy_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  disabled_at INTEGER,
  last_error TEXT NOT NULL DEFAULT '',
  owner_token_hash TEXT NOT NULL DEFAULT '',
  last_owner_heartbeat INTEGER,
  closed_at INTEGER,
  closed_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_rooms_status ON rooms(status);
CREATE TABLE IF NOT EXISTS operations (
  idempotency_key TEXT PRIMARY KEY,
  room_id TEXT NOT NULL,
  response_ciphertext BLOB NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  created_at INTEGER NOT NULL
);
`)
	if err != nil {
		return err
	}
	// 房主机制列:SQLite 不支持 IF NOT EXISTS 的 ADD COLUMN,先查再加。
	for _, column := range []struct{ name, ddl string }{
		{"owner_token_hash", "ALTER TABLE rooms ADD COLUMN owner_token_hash TEXT NOT NULL DEFAULT ''"},
		{"last_owner_heartbeat", "ALTER TABLE rooms ADD COLUMN last_owner_heartbeat INTEGER"},
		{"closed_at", "ALTER TABLE rooms ADD COLUMN closed_at INTEGER"},
		{"closed_reason", "ALTER TABLE rooms ADD COLUMN closed_reason TEXT NOT NULL DEFAULT ''"},
		// owner_ip 是房主上报的本机虚拟 IP：极速模式插件会话据此下发
		// "房主发现单播目标"（客户端 owner-IP 通道，方案 1 极速接入）。
		{"owner_ip", "ALTER TABLE rooms ADD COLUMN owner_ip TEXT NOT NULL DEFAULT ''"},
	} {
		if err := s.ensureRoomColumn(ctx, column.name, column.ddl); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) ensureRoomColumn(ctx context.Context, name, ddl string) error {
	rows, err := s.DB.QueryContext(ctx, `PRAGMA table_info(rooms)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var columnName, columnType string
		var notNull int
		var defaultValue any
		var pk int
		if err := rows.Scan(&cid, &columnName, &columnType, &notNull, &defaultValue, &pk); err != nil {
			return err
		}
		if columnName == name {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, ddl)
	return err
}

func (s *Store) BeginOperation(ctx context.Context, key, roomID string) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `INSERT OR IGNORE INTO operations(idempotency_key, room_id, status, created_at) VALUES(?, ?, 'creating', ?)`, key, roomID, time.Now().UnixNano())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (s *Store) GetOperation(ctx context.Context, key string) (Operation, error) {
	var op Operation
	err := s.DB.QueryRowContext(ctx, `SELECT idempotency_key, room_id, response_ciphertext, status FROM operations WHERE idempotency_key=?`, key).Scan(&op.IdempotencyKey, &op.RoomID, &op.Response, &op.Status)
	if errors.Is(err, sql.ErrNoRows) {
		return Operation{}, ErrNotFound
	}
	return op, err
}

func (s *Store) SaveOperation(ctx context.Context, key string, response []byte, status string) error {
	if response == nil {
		response = []byte{}
	}
	_, err := s.DB.ExecContext(ctx, `UPDATE operations SET response_ciphertext=?, status=? WHERE idempotency_key=?`, response, status, key)
	return err
}

// ResetOperation 把 error 状态的幂等操作原子重置为 creating 以便重试。
// WHERE status='error' 是必要的 CAS：两个并发请求同时看到 error 时，
// 只有一个能抢到重置权（返回 true），另一个必须放弃——否则两者都会
// 继续执行完整建房流程，产出双份房间与 NetBird 孤儿资源。
func (s *Store) ResetOperation(ctx context.Context, key, roomID string) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE operations SET room_id=?, response_ciphertext='', status='creating' WHERE idempotency_key=? AND status='error'`, roomID, key)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return affected == 1, nil
}

func (s *Store) CreateRoom(ctx context.Context, room Room) error {
	_, err := s.DB.ExecContext(ctx, `INSERT INTO rooms(id, code_hash, code_ciphertext, status, created_at, owner_token_hash) VALUES(?, ?, ?, ?, ?, ?)`, room.ID, room.CodeHash, room.CodeCiphertext, room.Status, room.CreatedAt.UnixNano(), room.OwnerTokenHash)
	return err
}

func (s *Store) UpdateExternalIDs(ctx context.Context, roomID, groupID, setupKeyID, policyID string, setupKeyCiphertext []byte) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET group_id=?, setup_key_id=?, setup_key_ciphertext=?, policy_id=? WHERE id=?`, groupID, setupKeyID, setupKeyCiphertext, policyID, roomID)
	return err
}

func (s *Store) SetStatus(ctx context.Context, roomID, status, lastError string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status=?, last_error=? WHERE id=?`, status, lastError, roomID)
	return err
}

func (s *Store) Disable(ctx context.Context, roomID string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status='disabled', disabled_at=?, last_error='' WHERE id=?`, time.Now().UnixNano(), roomID)
	return err
}

func (s *Store) GetRoomByCodeHash(ctx context.Context, hash []byte) (Room, error) {
	return s.scanRoom(s.DB.QueryRowContext(ctx, `SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason FROM rooms WHERE code_hash=?`, hash))
}

// UpdateCodeHash 重算房间的查询键（旧版无盐 SHA256 → HMAC 的在线迁移）。
func (s *Store) UpdateCodeHash(ctx context.Context, roomID string, hash []byte) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET code_hash=? WHERE id=?`, hash, roomID)
	return err
}

func (s *Store) GetRoom(ctx context.Context, id string) (Room, error) {
	return s.scanRoom(s.DB.QueryRowContext(ctx, `SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason FROM rooms WHERE id=?`, id))
}

// SetOwnerTokenHash 记录房主令牌哈希（只在创建阶段调用一次）。
func (s *Store) SetOwnerTokenHash(ctx context.Context, roomID, tokenHash string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET owner_token_hash=? WHERE id=?`, tokenHash, roomID)
	return err
}

// TouchOwnerHeartbeat 记录房主心跳时间。
// TouchOwnerHeartbeat 记录房主心跳并同步其上报的虚拟 IP（owner_ip）。
// ownerIP 为空串时保持原值（旧版客户端心跳不带 IP，不应清空已记录地址）。
func (s *Store) TouchOwnerHeartbeat(ctx context.Context, roomID, ownerIP string, at time.Time) error {
	_, err := s.DB.ExecContext(ctx,
		`UPDATE rooms SET last_owner_heartbeat=?, owner_ip=CASE WHEN ?='' THEN owner_ip ELSE ? END WHERE id=?`,
		at.UnixNano(), ownerIP, ownerIP, roomID)
	return err
}

// OwnerIP 返回房主上报的虚拟 IP（未上报为空串；房间不存在返回错误）。
func (s *Store) OwnerIP(ctx context.Context, roomID string) (string, error) {
	var ownerIP string
	err := s.DB.QueryRowContext(ctx, `SELECT owner_ip FROM rooms WHERE id=?`, roomID).Scan(&ownerIP)
	if err != nil {
		return "", err
	}
	return ownerIP, nil
}

// MarkRoomClosed 将房间标记为已关闭（含原因与时刻）。
func (s *Store) MarkRoomClosed(ctx context.Context, roomID, reason string, at time.Time) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status='closed', closed_reason=?, closed_at=? WHERE id=?`, reason, at.UnixNano(), roomID)
	return err
}

// BeginClosing 将房间从 active 原子切入 closing（条件更新，CAS）。
// 返回 false 表示房间已不在 active（已 closed/closing/disabled 等），
// 调用方应视为"已被并发关闭"的幂等成功直接返回——避免持过期快照的
// 看门狗/Close 竞态把已关闭房间复活为 active。
func (s *Store) BeginClosing(ctx context.Context, roomID string) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status='closing', last_error='' WHERE id=? AND status='active'`, roomID)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// BeginClosingIfStale 是看门狗/Reconcile 回收路径专用的 CAS：除状态外
// 同时复查"房主心跳仍然过期"。持有过期快照的回收 worker 在排队期间，
// 房主可能已恢复心跳（TouchOwnerHeartbeat 把 last_owner_heartbeat 更新为
// 当前时刻）；仅查状态的 CAS 会把刚恢复心跳的在线房间误杀（成员全踢、
// 终态 closed）。心跳条件不满足时返回 false，调用方按"已被并发关闭"
// 幂等跳过。房主主动 Close 走 BeginClosing（不带心跳复查）。
func (s *Store) BeginClosingIfStale(ctx context.Context, roomID string, heartbeatBeforeNanos int64) (bool, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status='closing', last_error='' WHERE id=? AND status='active' AND last_owner_heartbeat IS NOT NULL AND last_owner_heartbeat <= ?`, roomID, heartbeatBeforeNanos)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected == 1, err
}

// ListOwnerSweepCandidates 返回需要被清扫的 active 房间：
// 有房主令牌，且房主有过心跳但已超时。
// 注：从不心跳的房间不扫描——旧版客户端建房后没有心跳能力，
// 混部期间不能把用户正常房间误杀；这些例外由客户端 24h 本地过期兜底。
func (s *Store) ListOwnerSweepCandidates(ctx context.Context, cutoff time.Time) ([]Room, error) {
	rows, err := s.DB.QueryContext(ctx, `
SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason
FROM rooms
WHERE status='active' AND owner_token_hash <> ''
  AND last_owner_heartbeat IS NOT NULL AND last_owner_heartbeat <= ?`,
		cutoff.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []Room
	for rows.Next() {
		room, err := s.scanRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

func (s *Store) ListRoomsByStatus(ctx context.Context, status string) ([]Room, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason FROM rooms WHERE status=?`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []Room
	for rows.Next() {
		room, err := s.scanRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

func (s *Store) ListOperationsByStatus(ctx context.Context, status string) ([]RoomOperation, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT idempotency_key, room_id, response_ciphertext, status FROM operations WHERE status=?`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var operations []RoomOperation
	for rows.Next() {
		var operation RoomOperation
		if err := rows.Scan(&operation.IdempotencyKey, &operation.RoomID, &operation.Response, &operation.Status); err != nil {
			return nil, err
		}
		operations = append(operations, operation)
	}
	return operations, rows.Err()
}

type rowScanner interface{ Scan(dest ...any) error }

func (s *Store) scanRoom(row rowScanner) (Room, error) {
	var room Room
	var created int64
	var disabled, heartbeat, closed sql.NullInt64
	err := row.Scan(&room.ID, &room.CodeHash, &room.CodeCiphertext, &room.GroupID, &room.SetupKeyID, &room.SetupKeyCiphertext, &room.PolicyID, &room.Status, &created, &disabled, &room.LastError, &room.OwnerTokenHash, &heartbeat, &closed, &room.ClosedReason)
	if errors.Is(err, sql.ErrNoRows) {
		return Room{}, ErrNotFound
	}
	if err != nil {
		return Room{}, err
	}
	room.CreatedAt = time.Unix(0, created).UTC()
	if disabled.Valid {
		t := time.Unix(0, disabled.Int64).UTC()
		room.DisabledAt = &t
	}
	if heartbeat.Valid {
		t := time.Unix(0, heartbeat.Int64).UTC()
		room.LastOwnerHeartbeat = &t
	}
	if closed.Valid {
		t := time.Unix(0, closed.Int64).UTC()
		room.ClosedAt = &t
	}
	return room, nil
}

func (s *Store) MustHealthy(ctx context.Context) error {
	// 轻量探活：integrity_check 是全库扫描，DB 增大后单次会议即超过
	// 容器 healthcheck 的 5s 超时，会把健康实例误判为 unhealthy 引发
	// 重启循环。SELECT 1 足够证明"库可打开、连接可用"。
	var result int
	if err := s.DB.QueryRowContext(ctx, `SELECT 1`).Scan(&result); err == nil && result == 1 {
		return nil
	}
	return fmt.Errorf("store health check failed")
}

// ListZombieRooms 返回"卡在 creating / error 状态且创建时间早于阈值"的房间。
// 这些房间从未交付给任何客户端：
//   - 无幂等键的 Create 在 NetBird 调用中途崩溃 → 无 operation 记录，
//     启动恢复前两阶段看不到它；
//   - Create 补偿后落为 error 的房间（重试会生成新 roomID，旧的永不触碰）。
// 其 NetBird 资源（group/setup key/policy）需要被回收。
func (s *Store) ListZombieRooms(ctx context.Context, createdBefore int64) ([]Room, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason FROM rooms WHERE status IN ('creating','error') AND created_at <= ?`, createdBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []Room
	for rows.Next() {
		room, err := s.scanRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

// RequeueClosingRooms 把卡在 closing 的房间拨回 active 并使其心跳立即可回收：
// 进程重启意味着此前在途 teardown 已随进程死亡（closing 不可能是活跃状态），
// 拨回 active + heartbeat 置 0 后由看门狗按标准路径重跑 teardown——
// teardown 的删除类调用容忍 404，重跑幂等安全。
// 注：OwnerOfflineAfter<=0（看门狗关闭）时这些房间退化为"无心跳 legacy 房间"，
// 由客户端 24h 本地过期兜底。
func (s *Store) RequeueClosingRooms(ctx context.Context) (int64, error) {
	result, err := s.DB.ExecContext(ctx, `UPDATE rooms SET status='active', last_error='teardown interrupted, re-queued for watchdog', last_owner_heartbeat=0 WHERE status='closing'`)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// ListStaleActiveRooms 返回需要被启动时 Reconcile 清理的 active 房间：
// 有过房主心跳但已超时。与 ListOwnerSweepCandidates 保持同一兼容语义——
// 从不心跳的房间（旧版客户端建房后没有心跳能力）不在启动回收之列，
// 避免每次重启/发版批量误杀混部期间仍在正常使用的房间；
// 这些例外由客户端 24h 本地过期兜底。
// 列名与 ListOwnerSweepCandidates 一致(last_owner_heartbeat)。
func (s *Store) ListStaleActiveRooms(ctx context.Context, before int64) ([]Room, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, code_hash, code_ciphertext, group_id, setup_key_id, setup_key_ciphertext, policy_id, status, created_at, disabled_at, last_error, owner_token_hash, last_owner_heartbeat, closed_at, closed_reason FROM rooms WHERE status='active' AND last_owner_heartbeat IS NOT NULL AND last_owner_heartbeat < ?`, before)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rooms []Room
	for rows.Next() {
		room, err := s.scanRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, room)
	}
	return rooms, rows.Err()
}

// DeleteClosedRoomsBefore 删除 closed_at 早于 before（Unix nanos）的已关闭
// 房间行，返回删除行数。终态房间只对"离线成员下次轮询取 410"有短暂价值
//（成员收到 410 即自行清理本地状态），无期限保留会让匿名端点可无界
// 灌入 create 请求撑大 DB（closed 行不可再被业务复用）。
func (s *Store) DeleteClosedRoomsBefore(ctx context.Context, before int64) (int64, error) {
	result, err := s.DB.ExecContext(ctx, `DELETE FROM rooms WHERE status='closed' AND closed_at IS NOT NULL AND closed_at < ?`, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

// DeleteOperationsBefore 删除 created_at 早于 before（Unix nanos）的
// 幂等操作行，返回删除行数。operations 记录 Join 幂等响应缓存，
// 超过幂等窗口（客户端重试链路分钟级）后无保留价值。
func (s *Store) DeleteOperationsBefore(ctx context.Context, before int64) (int64, error) {
	result, err := s.DB.ExecContext(ctx, `DELETE FROM operations WHERE created_at < ?`, before)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}