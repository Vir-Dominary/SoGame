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

package platform

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"sogame/internal/syspath"
)

var (
	// ErrPingTimeout 表示探测在超时窗口内未收到响应（目标不可达或链路不通）。
	// 它是"探测结果"而非调用错误：上层据此显示"超时"而不是报错。
	ErrPingTimeout = errors.New("ping timeout")
	// ErrInvalidPingTarget 表示目标不是合法的 IPv4/IPv6 地址。
	ErrInvalidPingTarget = errors.New("invalid ping target")
	// ErrPingToolUnavailable 表示探测工具本身不可用（ping.exe 无法执行——
	// 被安全软件拦截/系统策略禁用等）。实测存在这类环境（2026-12-01：
	// IcmpSendEcho/raw socket/子进程三案对比），必须与"目标不可达"
	// 严格区分——工具失败不得误报为对端故障（诊断 D1 的 SKIP 判定依据）。
	ErrPingToolUnavailable = errors.New("ping tool unavailable")
)

// rttPattern 从 ping 输出提取往返延迟。中英文（及绝大多数本地化）系统的
// ping 输出里延迟单位都是 "ms"（中文系统为 "时间=32ms"/"时间<1ms"），且唯一；
// 直接在原始字节上匹配（(\d+)ms），无编码转换问题。
var rttPattern = regexp.MustCompile(`(\d+)ms`)

// PingHost 用系统 ping.exe（System32 绝对路径）对目标发一次 ICMP echo，
// 返回往返延迟（毫秒）。
//
// 为什么走子进程而非 IcmpSendEcho/raw socket：实测部分环境（EDR/主机安全
// 软件）会拦截非系统进程的 ICMP echo 及其回包（IcmpSendEcho/IcmpSendEcho2/
// raw ip4:icmp 三种实现全部超时，而系统 ping.exe 正常——它作为系统二进制
// 被安全策略豁免）。ping.exe 是 Windows 全量预装且长期稳定的系统组件。
//
// host 容忍 "ip/prefix" 形式（Room API 成员快照的 NetBirdIP 带 CIDR 后缀）。
// IPv4 与 IPv6 双栈支持：IPv6 目标经 "ping -6" 强制 IPv6 探测
//（IPv6 直连预检的数据源，2026-12-22 方案 A 接线）。
// 目标不可达（超时/主机不可达）返回 ErrPingTimeout——它是"探测结果"而非
// 调用错误；探测工具本身被拦截返回 ErrPingToolUnavailable；非法目标返回
// ErrInvalidPingTarget。
func PingHost(host string, timeout time.Duration) (time.Duration, error) {
	if index := strings.IndexByte(host, '/'); index >= 0 {
		host = host[:index]
	}
	host = strings.TrimSpace(host)
	host = strings.Trim(host, "[]") // 方括号包裹的 IPv6 字面量
	ip := net.ParseIP(host)
	if ip == nil {
		return 0, ErrInvalidPingTarget
	}

	timeoutMs := int(timeout / time.Millisecond)
	if timeoutMs < 500 {
		timeoutMs = 500
	}
	// 参数经数组传给 exec（无 shell 拼接）；-w 控制单请求等待时长；
	// IPv6 目标显式 -6（ping.exe 对裸 IPv6 字面量自动选 v6，但对
	// 特殊形态主机名可能歧义——显式声明消除不确定性）。
	args := []string{"-n", "1", "-w", strconv.Itoa(timeoutMs)}
	if ip.To4() == nil {
		args = append([]string{"-6"}, args...)
	}
	args = append(args, host)
	cmd := exec.Command(syspath.System32("ping.exe"), args...)
	// 主程序是 windowsgui 子系统：必须隐藏子进程控制台，否则每次探测
	// 都会闪现一个 ping 的黑框（诊断 D1/S1 与房间 ping 按钮共用此路径）。
	cmd.SysProcAttr = HiddenSysProcAttr()
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	// ping 输出语种跟随系统显示语言，但不影响退出码语义。
	// 三态区分（诊断 D1 的 SKIP 判定依据）：
	//   *exec.ExitError（ping 跑了但目标无响应）→ ErrPingTimeout（探测结果）；
	//   其余错误（ping.exe 无法启动/被安全软件拦截）→ ErrPingToolUnavailable
	//   ——工具失败不得误报为对端不可达。
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return 0, ErrPingTimeout
		}
		return 0, fmt.Errorf("%w: %v", ErrPingToolUnavailable, err)
	}
	rttMs := parsePingRTT(stdout.Bytes())
	return time.Duration(rttMs) * time.Millisecond, nil
}

// parsePingRTT 从 ping 输出提取首个 "Nms" 延迟值；找不到（极端本地化输出
// 或 <1ms 被截断）时返回 0——可达性已由退出码确认，0 表示"小于 1ms 或未知"。
func parsePingRTT(output []byte) int {
	match := rttPattern.FindSubmatch(output)
	if match == nil {
		return 0
	}
	value, err := strconv.Atoi(string(match[1]))
	if err != nil || value < 0 {
		return 0
	}
	return value
}
