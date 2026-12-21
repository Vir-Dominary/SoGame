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
	"context"
	"errors"
	"testing"
)

// TestFindBestRouteLocalHasRoute：本机对自身回环必有路由——查询通道
//（PowerShell + JSON 解析）端到端验证。
func TestFindBestRouteLocalHasRoute(t *testing.T) {
	decision, err := FindBestRoute(context.Background(), "127.0.0.1")
	if err != nil {
		t.Skipf("powershell query unavailable in this environment: %v", err)
	}
	if !decision.Found || decision.InterfaceAlias == "" {
		t.Fatalf("route to loopback must exist, got %+v", decision)
	}
}

// TestQueryFirewallRuleMissingIsNotError：规则不存在（Found=false）不是
// 错误——F1/F3 联动判定的前提（缺失时看默认策略，而非报错）。
func TestQueryFirewallRuleMissingIsNotError(t *testing.T) {
	state, err := QueryFirewallRule(context.Background(), "SoGame-Definitely-Missing-Rule")
	if err != nil && !errors.Is(err, ErrPSQueryUnavailable) {
		t.Fatalf("query missing rule: %v", err)
	}
	if err == nil && state.Found {
		t.Fatalf("rule must not be found, got %+v", state)
	}
}

// TestQueryNetworkProfileReturnsCategory：活动网络类别必为已知数字
//（实测 ConvertTo-Json 对枚举输出数字：0/1/2），语言无关性验证。
func TestQueryNetworkProfileReturnsCategory(t *testing.T) {
	profile, err := QueryNetworkProfile(context.Background())
	if err != nil {
		t.Skipf("network profile query unavailable: %v", err)
	}
	if profile.Category < 0 || profile.Category > 2 {
		t.Fatalf("category must be 0/1/2, got %d", profile.Category)
	}
}

// TestPSEnumIs：枚举数字/字符串双兼容判定表驱动。
func TestPSEnumIs(t *testing.T) {
	cases := []struct {
		raw     string
		numeric int
		words   []string
		want    bool
	}{
		{`1`, 1, []string{"true"}, true},
		{`2`, 1, []string{"true"}, false},
		{`"true"`, 1, []string{"true"}, true},
		{`"Allow"`, 1, []string{"allow"}, true},
		{`"allow"`, 1, []string{"allow"}, true},
		{`"Block"`, 1, []string{"allow"}, false},
		{``, 1, []string{"true"}, false},
	}
	for _, tc := range cases {
		if got := psEnumIs([]byte(tc.raw), tc.numeric, tc.words...); got != tc.want {
			t.Errorf("psEnumIs(%s, %d, %v)=%v want %v", tc.raw, tc.numeric, tc.words, got, tc.want)
		}
	}
}
