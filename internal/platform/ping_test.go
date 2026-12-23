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
	"errors"
	"testing"
	"time"
)

// TestPingHostLoopbackSucceeds：系统 ping.exe 对本机回环必然可达
//（ping.exe 是系统豁免组件，不受 EDR 拦截影响）——ping 功能核心路径验证。
func TestPingHostLoopbackSucceeds(t *testing.T) {
	rtt, err := PingHost("127.0.0.1", 2*time.Second)
	if err != nil {
		t.Fatalf("loopback ping failed: %v", err)
	}
	if rtt < 0 {
		t.Fatalf("negative rtt: %v", rtt)
	}
}

// TestPingHostToleratesCIDRSuffix：Room API 成员快照的 NetBirdIP 带 CIDR
// 后缀（如 100.66.41.22/16），PingHost 必须先剥后缀再解析。
func TestPingHostToleratesCIDRSuffix(t *testing.T) {
	if _, err := PingHost("127.0.0.1/32", 2*time.Second); err != nil {
		t.Fatalf("cidr-suffixed loopback ping failed: %v", err)
	}
}

// TestPingHostRejectsInvalidTargets：非法输入一律 ErrInvalidPingTarget，
// 不得落到子进程。（注意：IPv6 目标自 2026-12-22 起是合法目标，不再拒绝。）
func TestPingHostRejectsInvalidTargets(t *testing.T) {
	for _, host := range []string{"", "not-an-ip", "10.0.0.256", "nbt://x"} {
		if _, err := PingHost(host, time.Second); !errors.Is(err, ErrInvalidPingTarget) {
			t.Fatalf("host %q: want ErrInvalidPingTarget, got %v", host, err)
		}
	}
}

// TestPingHostIPv6LoopbackSucceeds：IPv6 回环必须可达（ping -6 分支的
// 核心路径验证——IPv6 直连预检的数据源）。
func TestPingHostIPv6LoopbackSucceeds(t *testing.T) {
	rtt, err := PingHost("::1", 2*time.Second)
	if err != nil {
		t.Fatalf("IPv6 loopback ping failed: %v", err)
	}
	if rtt < 0 {
		t.Fatalf("negative rtt: %v", rtt)
	}
	// 方括号包裹形态（分享码/用户输入的宽容格式）。
	if _, err := PingHost("[::1]", 2*time.Second); err != nil {
		t.Fatalf("bracketed IPv6 loopback ping failed: %v", err)
	}
}

// TestPingHostUnreachableReturnsTimeout：不可达地址返回 ErrPingTimeout
//（"探测结果"语义：上层据此显示"超时"而非报错）。
func TestPingHostUnreachableReturnsTimeout(t *testing.T) {
	// TEST-NET-1（RFC 5737 保留地址，绝不应路由）。
	if _, err := PingHost("192.0.2.1", 500*time.Millisecond); !errors.Is(err, ErrPingTimeout) {
		t.Fatalf("want ErrPingTimeout, got %v", err)
	}
}

// TestParsePingRTT：本地化无关的延迟提取表驱动验证（中英文输出均含
// "Nms" 单位；GBK 字节直接匹配无需转码）。
func TestParsePingRTT(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   int
	}{
		{"english", "Reply from 10.10.10.2: bytes=32 time=119ms TTL=128", 119},
		{"english-sub1ms", "Reply from 127.0.0.1: bytes=32 time<1ms TTL=128", 1},
		{"chinese", "\xd7\xb4\xcc\xac: \xc0\xb4\xd7\xd4 10.10.10.2 \xb5\xc4\xbb\xd8\xb8\xb4: \xd7\xd6\xbd\xda=32 \xca\xb1\xbc\xe4=56ms TTL=128", 56},
		{"no-match", "some localized output without unit", 0},
		{"empty", "", 0},
	}
	for _, tc := range cases {
		if got := parsePingRTT([]byte(tc.output)); got != tc.want {
			t.Errorf("%s: parsePingRTT=%d want %d", tc.name, got, tc.want)
		}
	}
}
