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

package roomapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	clientnetbird "sogame/internal/netbird"
	"sogame/internal/logger"
	"sogame/internal/observability"
)

const (
	defaultRequestTimeout   = 10 * time.Second
	defaultPerAttemptTimeout = 5 * time.Second
	defaultResponseLimit    = 64 << 10
	createIntentEntropySize = 16
	joinIntentEntropySize   = 16
	maximumRetryAfter       = 3600
	maximumRetryDelay       = 5 * time.Second
	// rateLimitRetryCap 429 限流的重试延迟上限：服务端的限流窗口为
	// 1 分钟，Retry-After 是窗口重置时间；钳制必须容纳整个窗口。
	rateLimitRetryCap = 60 * time.Second
)

var defaultRetryDelays = []time.Duration{
	250 * time.Millisecond,
	500 * time.Millisecond,
	time.Second,
}

type ErrorCode string

const (
	ErrorInvalidRequest     ErrorCode = "invalid_request"
	ErrorRoomUnavailable    ErrorCode = "room_unavailable"
	ErrorRoomClosed         ErrorCode = "room_closed"
	ErrorOperationConflict  ErrorCode = "operation_conflict"
	ErrorRateLimited        ErrorCode = "rate_limited"
	ErrorServiceUnavailable ErrorCode = "service_unavailable"
	ErrorRequestFailed      ErrorCode = "request_failed"
)

type HTTPError struct {
	StatusCode int
	Code       ErrorCode
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("Room API request failed with status %d (%s)", e.StatusCode, e.Code)
}

func (e *HTTPError) Transient() bool {
	switch e.StatusCode {
	case http.StatusRequestTimeout,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

type ProtocolError struct {
	Reason string
}

func (e *ProtocolError) Error() string {
	return "Room API returned an invalid response: " + e.Reason
}

type Enrollment struct {
	RoomID        string
	RoomCode      string
	ManagementURL string
	// RelayEnabled 表示该房间所属服务器是否允许 Relay 中继。
	// 由服务器（提供服务的控制平面）掌握并随房间下发；客户端被动遵循：
	//   false → 纯 P2P 优先，中继连接不视为已连接
	//   true  → 允许中继回退
	RelayEnabled bool
	// OwnerToken 房主令牌:仅 Create 响应携带(加入者为空),
	// 持有者可调用 CloseRoom 解散房间、Heartbeat 维持房间不被自动回收。
	OwnerToken string
	secret       *enrollmentSecret
}

var ErrSetupKeyConsumed = errors.New("enrollment Setup Key is no longer available")

type enrollmentSecret struct {
	mu       sync.Mutex
	key      *clientnetbird.SetupKey
	consumed bool
}

func (e Enrollment) ConsumeSetupKey(consumer func(*clientnetbird.SetupKey) error) error {
	if consumer == nil {
		return ErrSetupKeyConsumed
	}
	key, err := e.takeSetupKey()
	if err != nil {
		return err
	}
	defer key.Clear()
	return consumer(key)
}

func (e Enrollment) DiscardSetupKey() {
	key, err := e.takeSetupKey()
	if err == nil {
		key.Clear()
	}
}

func (e Enrollment) takeSetupKey() (*clientnetbird.SetupKey, error) {
	if e.secret == nil {
		return nil, ErrSetupKeyConsumed
	}
	e.secret.mu.Lock()
	defer e.secret.mu.Unlock()
	if e.secret.consumed || e.secret.key == nil {
		return nil, ErrSetupKeyConsumed
	}
	key := e.secret.key
	e.secret.key = nil
	e.secret.consumed = true
	return key, nil
}

func (Enrollment) MarshalJSON() ([]byte, error) {
	return nil, errors.New("room enrollment serialization is forbidden")
}

// String/Format/LogValue 与 MarshalJSON 同级的防泄露红线：
// Enrollment 携带明文房间码与房主令牌，任何日志/打印路径都不得展开。
func (e Enrollment) String() string { return "[REDACTED enrollment]" }

func (e Enrollment) Format(state fmt.State, verb rune) {
	_, _ = fmt.Fprint(state, e.String())
}

func (e Enrollment) LogValue() slog.Value { return slog.StringValue("[REDACTED enrollment]") }

type Peer struct {
	ID        string
	Name      string
	NetBirdIP string
	Connected bool
	Hostname  string
}

type PeerList struct {
	RoomID string
	Peers  []Peer
	// OwnerIP 是房主心跳上报的虚拟 IP（房主侧插件会话的发现单播
	// 目标；旧服务端/未上报为空串，调用方按缺失降级）。
	OwnerIP string
}

type Client struct {
	baseURL       *url.URL
	httpClient    *http.Client
	timeout       time.Duration
	responseLimit int64
	retryDelays   []time.Duration
	wait          func(context.Context, time.Duration) error
}

var (
	ErrCreateIntentInFlight = errors.New("room create intent is already in flight")
	ErrCreateIntentComplete = errors.New("room create intent is already complete")
)

type CreateIntent struct {
	mu       sync.Mutex
	key      string
	inFlight bool
	complete bool
}

func NewCreateIntent() (*CreateIntent, error) {
	return newCreateIntent(rand.Reader)
}

func newCreateIntent(source io.Reader) (*CreateIntent, error) {
	entropy := make([]byte, createIntentEntropySize)
	if _, err := io.ReadFull(source, entropy); err != nil {
		for index := range entropy {
			entropy[index] = 0
		}
		return nil, errors.New("generate room create intent")
	}
	key := "sogame-room-" + hex.EncodeToString(entropy)
	for index := range entropy {
		entropy[index] = 0
	}
	return &CreateIntent{key: key}, nil
}

func (i *CreateIntent) begin() (string, error) {
	if i == nil {
		return "", errors.New("room create intent is required")
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.complete {
		return "", ErrCreateIntentComplete
	}
	if i.inFlight {
		return "", ErrCreateIntentInFlight
	}
	i.inFlight = true
	return i.key, nil
}

func (i *CreateIntent) finish(complete bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.inFlight = false
	if complete {
		i.complete = true
		i.key = ""
	}
}

func NewClient(baseURL string, httpClient *http.Client) (*Client, error) {
	return newClient(baseURL, httpClient, defaultRequestTimeout, defaultResponseLimit)
}

func newClient(baseURL string, httpClient *http.Client, timeout time.Duration, responseLimit int64) (*Client, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("invalid Room API base URL")
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return nil, errors.New("Room API base URL must use HTTPS or HTTP")
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if timeout <= 0 || responseLimit <= 0 {
		return nil, errors.New("Room API limits must be positive")
	}
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	clientCopy := *httpClient
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		baseURL:       parsed,
		httpClient:    &clientCopy,
		timeout:       timeout,
		responseLimit: responseLimit,
		retryDelays:   append([]time.Duration(nil), defaultRetryDelays...),
		wait:          waitForRetry,
	}, nil
}

func (c *Client) Create(ctx context.Context, intent *CreateIntent) (Enrollment, error) {
	idempotencyKey, err := intent.begin()
	if err != nil {
		return Enrollment{}, err
	}
	complete := false
	defer func() { intent.finish(complete) }()
	var response enrollmentResponse
	err = c.do(ctx, http.MethodPost, "/rooms", []byte("{}"), map[string]string{
		"Content-Type":    "application/json",
		"Idempotency-Key": idempotencyKey,
	}, &response)
	if err != nil {
		return Enrollment{}, err
	}
	enrollment, err := response.enrollment(true, "")
	if err != nil {
		return Enrollment{}, err
	}
	complete = true
	return enrollment, nil
}

func (c *Client) Join(ctx context.Context, roomCode string) (Enrollment, error) {
	roomCode, err := normalizeRoomCode(roomCode)
	if err != nil {
		return Enrollment{}, err
	}
	idempotencyKey, err := newJoinIdempotencyKey()
	if err != nil {
		return Enrollment{}, err
	}
	body, err := json.Marshal(struct {
		RoomCode string `json:"room_code"`
	}{RoomCode: roomCode})
	if err != nil {
		return Enrollment{}, errors.New("encode room join request")
	}
	defer clearBytes(body)
	var response enrollmentResponse
	if err := c.do(ctx, http.MethodPost, "/rooms/join", body, map[string]string{
		"Content-Type":    "application/json",
		"Idempotency-Key": idempotencyKey,
	}, &response); err != nil {
		return Enrollment{}, err
	}
	return response.enrollment(false, roomCode)
}

// newJoinIdempotencyKey 为 join 请求生成一次性幂等键,
// 使传输层重试不会在服务端重复创建/消费身份。
func newJoinIdempotencyKey() (string, error) {
	entropy := make([]byte, joinIntentEntropySize)
	if _, err := io.ReadFull(rand.Reader, entropy); err != nil {
		clearBytes(entropy)
		return "", errors.New("generate room join idempotency key")
	}
	key := "sogame-join-" + hex.EncodeToString(entropy)
	clearBytes(entropy)
	return key, nil
}

// CloseRoom 房主解散房间：房主令牌校验失败返回 403（HTTPError,码 invalid_request 之外的
// 显式 StatusCode=403）；已关闭视为幂等成功。成员调用无意义，服务端会拒绝。
func (c *Client) CloseRoom(ctx context.Context, roomCode, ownerToken string) error {
	return c.postOwnerAction(ctx, roomCode, "close", ownerToken, "")
}

// Heartbeat 房主心跳：服务端重置房主在线计时；房间已关闭时返回 410（ErrorRoomClosed），
// 客户端应据此本地清理并停止心跳。
// Heartbeat 房主心跳（每 60s）并上报本机虚拟 IP：服务端随 peers 响应
// 下发该地址，极速模式插件会话据此获得"房主发现单播目标"。
// peerIP 为空串时服务端保持已记录值（旧版语义不变）。
func (c *Client) Heartbeat(ctx context.Context, roomCode, ownerToken, peerIP string) error {
	return c.postOwnerAction(ctx, roomCode, "heartbeat", ownerToken, peerIP)
}

func (c *Client) postOwnerAction(ctx context.Context, roomCode, action, ownerToken string, peerIP string) error {
	roomCode, err := normalizeRoomCode(roomCode)
	if err != nil {
		return err
	}
	// peer_ip 仅心跳动作携带（Close 等其他 owner 动作传空——
	// 服务端对该字段 omitempty，空串不更新已记录地址）。
	body, err := json.Marshal(struct {
		OwnerToken string `json:"owner_token"`
		PeerIP     string `json:"peer_ip,omitempty"`
	}{OwnerToken: ownerToken, PeerIP: peerIP})
	if err != nil {
		return errors.New("encode owner action request")
	}
	defer clearBytes(body)
	return c.do(ctx, http.MethodPost, "/rooms/"+roomCode+"/"+action, body, map[string]string{
		"Content-Type": "application/json",
	}, nil)
}

func (c *Client) Peers(ctx context.Context, roomCode string) (PeerList, error) {
	roomCode, err := normalizeRoomCode(roomCode)
	if err != nil {
		return PeerList{}, err
	}
	var response peerListResponse
	path := "/rooms/" + roomCode + "/peers"
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &response); err != nil {
		return PeerList{}, err
	}
	if response.RoomID == "" || response.Peers == nil {
		return PeerList{}, &ProtocolError{Reason: "peer list is incomplete"}
	}
	peers := make([]Peer, 0, len(response.Peers))
	for _, peer := range response.Peers {
		if peer.ID == "" {
			return PeerList{}, &ProtocolError{Reason: "peer identity is missing"}
		}
		peers = append(peers, Peer{
			ID:        peer.ID,
			Name:      peer.Name,
			NetBirdIP: peer.NetBirdIP,
			Connected: peer.Connected,
			Hostname:  peer.Hostname,
		})
	}
	return PeerList{RoomID: response.RoomID, Peers: peers, OwnerIP: response.OwnerIP}, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, headers map[string]string, target any) error {
	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	for attempt := 0; ; attempt++ {
		// 每次尝试有独立的超时预算,避免单次慢请求耗尽整体预算
		// 导致重试机制失效。
		attemptCtx, attemptCancel := context.WithTimeout(requestCtx, defaultPerAttemptTimeout)
		err := c.doAttempt(attemptCtx, method, path, body, headers, target)
		attemptCancel()
		if err == nil || attempt >= len(c.retryDelays) || !isRetryable(err) {
			return err
		}
		delay := c.retryDelays[attempt]
		var httpError *HTTPError
		if errors.As(err, &httpError) && httpError.RetryAfter > delay {
			delay = httpError.RetryAfter
		}
		// 429（限流）单独放宽钳制：服务端 Retry-After 是窗口重置时间，
		// 压到 5s 会让重试持续撞窗口边界，把短暂限流滚成持续限流。
		// 其他错误（如 503）仍按短钳制，防恶意服务端挂起客户端。
		cap := maximumRetryDelay
		if errors.As(err, &httpError) && httpError.StatusCode == 429 {
			cap = rateLimitRetryCap
		}
		if delay > cap {
			delay = cap
		}
		if err := c.wait(requestCtx, delay); err != nil {
			return err
		}
	}
}

func (c *Client) doAttempt(ctx context.Context, method, path string, body []byte, headers map[string]string, target any) error {
	endpoint := *c.baseURL
	endpoint.Path = strings.TrimRight(c.baseURL.Path, "/") + path
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), bodyReader)
	if err != nil {
		return errors.New("build Room API request")
	}
	request.Header.Set("Accept", "application/json")
	for key, value := range headers {
		request.Header.Set(key, value)
	}

	response, err := c.httpClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		c.logFailure(method, endpoint.Path, fmt.Sprintf("连接失败: %v", err))
		return &TransportError{cause: err}
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(response.Body, c.responseLimit+1))
	if err != nil {
		return errors.New("read Room API response")
	}
	defer clearBytes(payload)
	if int64(len(payload)) > c.responseLimit {
		return &ProtocolError{Reason: "response exceeds size limit"}
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		c.logFailure(method, endpoint.Path, fmt.Sprintf("返回状态 %d", response.StatusCode))
		return newHTTPError(response.StatusCode, response.Header.Get("Retry-After"))
	}
	if len(bytes.TrimSpace(payload)) == 0 {
		if target == nil {
			c.logSuccess(method, endpoint.Path, response.StatusCode)
			return nil
		}
		return &ProtocolError{Reason: "response is empty"}
	}
	if json.Unmarshal(payload, target) != nil {
		return &ProtocolError{Reason: "response is not valid JSON"}
	}
	c.logSuccess(method, endpoint.Path, response.StatusCode)
	return nil
}

// logSuccess 记录 create/join 等非轮询请求的成功结果（含服务端地址），
// 便于排查"房间创建在了哪台服务器"之类的问题。peers 轮询成功不记录。
func (c *Client) logSuccess(method, path string, statusCode int) {
	if strings.Contains(path, "/peers") {
		return
	}
	logger.Infof("roomapi: %s %s://%s%s -> %d",
		method, c.baseURL.Scheme, c.baseURL.Host, observability.Redact(path), statusCode)
}

// logFailure 记录一次失败的 Room API 请求（含服务端 scheme://host 与脱敏后的路径）。
// 创建/加入房间的失败是用户可直接感知的错误，记 WARN；
// peers 轮询每 5 秒可能重试一次，记 DEBUG 避免日志刷屏。
func (c *Client) logFailure(method, path, detail string) {
	// path 与 detail 都过 Redact：detail 可能内嵌 *url.Error 文本
	//（如 `Post "https://host/rooms/{code}/heartbeat": dial ...`），含明文房间码。
	message := fmt.Sprintf("roomapi: %s %s://%s%s: %s",
		method, c.baseURL.Scheme, c.baseURL.Host, observability.Redact(path), observability.Redact(detail))
	if strings.Contains(path, "/peers") {
		logger.Debugf("%s", message)
		return
	}
	logger.Warnf("%s", message)
}

type TransportError struct {
	cause error
}

func (e *TransportError) Error() string {
	// 固定文案：cause 多为 *url.Error，其 Error() 含完整 URL（路径可能携带
	// 明文房间码，如 /rooms/{code}/heartbeat），不得经 Error() 文本向上游传播
	// （最终会落到 session 心跳失败 WARN 等日志）。根因经 Unwrap 暴露。
	return "Room API is unavailable"
}

func (e *TransportError) Unwrap() error { return e.cause }

func isRetryable(err error) bool {
	var httpError *HTTPError
	if errors.As(err, &httpError) {
		return httpError.Transient()
	}
	var transportError *TransportError
	return errors.As(err, &transportError)
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type enrollmentResponse struct {
	RoomID        string `json:"room_id"`
	RoomCode      string `json:"room_code"`
	ManagementURL string `json:"management_url"`
	SetupKey      string `json:"setup_key"`
	RelayEnabled  bool   `json:"relay_enabled"`
	OwnerToken    string `json:"owner_token"`
}

func (r *enrollmentResponse) enrollment(requireRoomCode bool, joinedCode string) (Enrollment, error) {
	defer func() { r.SetupKey = "" }()
	roomCode := strings.TrimSpace(r.RoomCode)
	if !requireRoomCode {
		roomCode = joinedCode
	}
	if r.RoomID == "" || roomCode == "" || r.ManagementURL == "" || r.SetupKey == "" {
		return Enrollment{}, &ProtocolError{Reason: "enrollment response is incomplete"}
	}
	managementURL, err := url.Parse(r.ManagementURL)
	if err != nil || (managementURL.Scheme != "https" && managementURL.Scheme != "http") || managementURL.Host == "" || managementURL.User != nil {
		return Enrollment{}, &ProtocolError{Reason: "management URL is invalid"}
	}
	return Enrollment{
		RoomID:        r.RoomID,
		RoomCode:      roomCode,
		ManagementURL: managementURL.String(),
		RelayEnabled:  r.RelayEnabled,
		OwnerToken:    r.OwnerToken,
		secret: &enrollmentSecret{
			key: clientnetbird.NewSetupKey([]byte(r.SetupKey)),
		},
	}, nil
}

type peerListResponse struct {
	RoomID string `json:"room_id"`
	// OwnerIP 房主心跳上报的虚拟 IP（旧服务端无此字段，零值降级）。
	OwnerIP string `json:"owner_ip"`
	Peers   []struct {
		ID        string `json:"id"`
		Name      string `json:"name"`
		NetBirdIP string `json:"netbird_ip"`
		Connected bool   `json:"connected"`
		Hostname  string `json:"hostname"`
	} `json:"peers"`
}

func newHTTPError(statusCode int, retryAfter string) error {
	code := ErrorRequestFailed
	switch {
	case statusCode == http.StatusBadRequest:
		code = ErrorInvalidRequest
	case statusCode == http.StatusNotFound:
		code = ErrorRoomUnavailable
	case statusCode == http.StatusGone:
		code = ErrorRoomClosed
	case statusCode == http.StatusConflict:
		code = ErrorOperationConflict
	case statusCode == http.StatusTooManyRequests:
		code = ErrorRateLimited
	case statusCode >= http.StatusInternalServerError:
		code = ErrorServiceUnavailable
	}
	return &HTTPError{
		StatusCode: statusCode,
		Code:       code,
		RetryAfter: parseRetryAfter(retryAfter, time.Now()),
	}
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 0 {
		// 钳制超大值,防止 duration 乘法在 int64 上溢出并绕过退避上限
		if seconds > maximumRetryAfter {
			seconds = maximumRetryAfter
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil && when.After(now) {
		if seconds := int(when.Sub(now) / time.Second); seconds > maximumRetryAfter {
			return time.Duration(maximumRetryAfter) * time.Second
		}
		return when.Sub(now)
	}
	return 0
}

func clearBytes(value []byte) {
	for index := range value {
		value[index] = 0
	}
}

// ErrInvalidRoomCode 是房间码格式错误的哨兵错误（XXXX-XXXX-XXXX，12 位
// 大写字母数字）。调用方据此向用户展示"格式不正确"而非误导性的
// "稍后重试"——格式错误重试永远无效。
var ErrInvalidRoomCode = errors.New("invalid room code")

func normalizeRoomCode(value string) (string, error) {
	value = strings.ToUpper(strings.TrimSpace(value))
	parts := strings.Split(value, "-")
	if len(parts) != 3 {
		return "", ErrInvalidRoomCode
	}
	for _, part := range parts {
		if len(part) != 4 {
			return "", ErrInvalidRoomCode
		}
		for _, character := range part {
			if (character < 'A' || character > 'Z') && (character < '0' || character > '9') {
				return "", ErrInvalidRoomCode
			}
		}
	}
	return value, nil
}
