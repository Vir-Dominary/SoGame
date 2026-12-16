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

package tap

import (
	"errors"
	"net/netip"
	"testing"
	"time"

	"sogame/internal/nic"
)

func TestFindNewWindowsAdapter(t *testing.T) {
	before := []nic.Info{
		tapInfo(1, "Old TAP"),
		{Luid: 2, FriendlyName: "Ethernet", Description: "Ethernet Adapter"},
	}
	after := []nic.Info{
		tapInfo(1, "Old TAP"),
		{Luid: 2, FriendlyName: "Ethernet", Description: "Ethernet Adapter"},
		tapInfo(3, "New TAP"),
	}

	found, err := FindNewWindowsAdapter(before, after)
	if err != nil {
		t.Fatalf("FindNewWindowsAdapter: %v", err)
	}
	if len(found) != 1 || found[0].Luid != 3 {
		t.Fatalf("candidates = %+v, want 1 项且 LUID=3", found)
	}
}

func TestFindNewWindowsAdapterNone(t *testing.T) {
	_, err := FindNewWindowsAdapter([]nic.Info{tapInfo(1, "Old TAP")}, []nic.Info{tapInfo(1, "Old TAP")})
	if err == nil {
		t.Fatal("expected error")
	}
}

// TestFindNewWindowsAdapterMultiple（F-5 契约变更）：多候选是正常状态——
// ghost 残留 + 真新建时差分必然看到多个，交由 ClaimNewAdapter 甄别，
// 不再在此报"不唯一"（那是用户被迫手动删卡的死循环根因）。
func TestFindNewWindowsAdapterMultiple(t *testing.T) {
	found, err := FindNewWindowsAdapter(nil, []nic.Info{tapInfo(1, "New TAP 1"), tapInfo(2, "New TAP 2")})
	if err != nil {
		t.Fatalf("多候选应返回全部而非报错: %v", err)
	}
	if len(found) != 2 {
		t.Fatalf("candidates = %d, want 2", len(found))
	}
}

func TestFindNewWindowsAdapterIgnoresNonTap(t *testing.T) {
	_, err := FindNewWindowsAdapter(nil, []nic.Info{{Luid: 1, FriendlyName: "Ethernet", Description: "Ethernet Adapter"}})
	if err == nil {
		t.Fatal("expected error")
	}
}

// TestFindNewWindowsAdapterFiltersLeakedMiniport：上游 ListWindowsAdapters
// 过滤失效导致 miniport 漏入时，FindNewWindowsAdapter 兜底排除（F-5
// 把原"报错不唯一"改为防御性过滤 + 候选下沉）。
func TestFindNewWindowsAdapterFiltersLeakedMiniport(t *testing.T) {
	before := []nic.Info{tapInfo(1, "Old TAP")}
	after := []nic.Info{
		tapInfo(1, "Old TAP"),
		tapInfo(3, "New TAP"),
		{Luid: 4, FriendlyName: "New TAP-cFosSpeed-0000", Description: "TAP-Windows Adapter V9", IsFilterInterface: true},
	}

	found, err := FindNewWindowsAdapter(before, after)
	if err != nil {
		t.Fatalf("miniport 漏入不应导致报错: %v", err)
	}
	if len(found) != 1 || found[0].Luid != 3 {
		t.Fatalf("candidates = %+v, want 仅 LUID=3（miniport 被兜底过滤）", found)
	}
}

// ---- ClaimNewAdapter（F-5 认领甄别） ----

// claimEnv 封装认领测试的注入替身。
type claimEnv struct {
	renameFailures map[uint64]bool // LUID → 改名是否失败
	renameAttempts map[uint64]int
	verifyNames    map[string]bool // waitFriendlyName 的可见名字集
	restore        func()
}

func newClaimEnv(t *testing.T, renameFailures map[uint64]bool, verifyNames []string) *claimEnv {
	t.Helper()
	originalRename, originalFind := renameConnection, findByFriendlyName
	renameConnection = func(luid uint64, name string) error {
		if renameFailures[luid] {
			return errors.New("Incorrect function")
		}
		return nil
	}
	findByFriendlyName = func(name string) (*nic.Info, error) {
		for _, visible := range verifyNames {
			if visible == name {
				return &nic.Info{FriendlyName: name}, nil
			}
		}
		return nil, nic.ErrNotFound
	}
	return &claimEnv{restore: func() { renameConnection, findByFriendlyName = originalRename, originalFind }}
}

// TestClaimNewAdapterPrefersStableCandidate：多候选按稳定性排序，
// ghost（OperStatus 非 1）排在健康新实例之后，认领健壮者。
func TestClaimNewAdapterPrefersStableCandidate(t *testing.T) {
	env := newClaimEnv(t, nil, []string{"SoGame-VPN"})
	defer env.restore()
	restoreOwnership := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		return nic.AdapterIPInfo{}, nil // 全部裸卡
	})
	defer restoreOwnership()

	candidates := []nic.Info{
		tapInfo(1, "ghost"),                     // OperStatus=0：半成品
		{Luid: 2, FriendlyName: "fresh", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
	}
	claimed, err := ClaimNewAdapter(candidates, "SoGame-VPN", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("认领失败: %v", err)
	}
	if claimed.Luid != 2 {
		t.Fatalf("应认领稳定候选 LUID=2，got %d", claimed.Luid)
	}
	if claimed.FriendlyName != "SoGame-VPN" {
		t.Fatalf("认领后名字应为 SoGame-VPN，got %q", claimed.FriendlyName)
	}
}

// TestClaimNewAdapterFallsBackOnUnstable：健康候选改名失败时退而认领
// 次稳候选（顺序逻辑验证）。
func TestClaimNewAdapterFallsBackOnUnstable(t *testing.T) {
	env := newClaimEnv(t, map[uint64]bool{2: true}, []string{"SoGame-VPN"})
	defer env.restore()
	restoreOwnership := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		return nic.AdapterIPInfo{}, nil
	})
	defer restoreOwnership()

	candidates := []nic.Info{
		{Luid: 2, FriendlyName: "fresh", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
		{Luid: 3, FriendlyName: "mid", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 0},
	}
	claimed, err := ClaimNewAdapter(candidates, "SoGame-VPN", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("认领失败: %v", err)
	}
	if claimed.Luid != 3 {
		t.Fatalf("首候选失败应认领次稳候选 LUID=3，got %d", claimed.Luid)
	}
}

// TestClaimNewAdapterSkipsInUseCandidates：在用候选被归属甄别跳过。
func TestClaimNewAdapterSkipsInUseCandidates(t *testing.T) {
	env := newClaimEnv(t, nil, []string{"SoGame-VPN"})
	defer env.restore()
	restoreOwnership := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		if luid == 1 {
			return nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("10.8.0.6")}}, nil // OpenVPN 在用
		}
		return nic.AdapterIPInfo{}, nil
	})
	defer restoreOwnership()

	candidates := []nic.Info{
		{Luid: 1, FriendlyName: "openvpn-owned", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
		{Luid: 2, FriendlyName: "fresh", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
	}
	claimed, err := ClaimNewAdapter(candidates, "SoGame-VPN", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("认领失败: %v", err)
	}
	if claimed.Luid != 2 {
		t.Fatalf("应跳过在用候选认领 LUID=2，got %d", claimed.Luid)
	}
}

// TestClaimNewAdapterAllFail：全部候选不可用时报错并列出跳过原因
//（替代原"不唯一"终止——信息可诊断，流程可重试收敛）。
func TestClaimNewAdapterAllFail(t *testing.T) {
	env := newClaimEnv(t, map[uint64]bool{1: true, 2: true}, []string{})
	defer env.restore()
	restoreOwnership := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		return nic.AdapterIPInfo{}, nil
	})
	defer restoreOwnership()

	candidates := []nic.Info{
		{Luid: 1, FriendlyName: "a", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
		{Luid: 2, FriendlyName: "b", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
	}
	_, err := ClaimNewAdapter(candidates, "SoGame-VPN", 100*time.Millisecond)
	if err == nil {
		t.Fatal("全部候选失败应报错")
	}
	if !containsAll(err.Error(), "a(改名失败)", "b(改名失败)") {
		t.Fatalf("错误应列出全部跳过原因，got: %v", err)
	}
}

// TestClaimNewAdapterMiniportFiltered：miniport 候选不参与认领。
func TestClaimNewAdapterMiniportFiltered(t *testing.T) {
	env := newClaimEnv(t, nil, []string{"SoGame-VPN"})
	defer env.restore()
	restoreOwnership := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		return nic.AdapterIPInfo{}, nil
	})
	defer restoreOwnership()

	candidates := []nic.Info{
		{Luid: 1, FriendlyName: "mini", Description: "TAP-Windows Adapter V9", IsFilterInterface: true},
		{Luid: 2, FriendlyName: "fresh", Description: "TAP-Windows Adapter V9", AdminStatus: 1, OperStatus: 1},
	}
	claimed, err := ClaimNewAdapter(candidates, "SoGame-VPN", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("认领失败: %v", err)
	}
	if claimed.Luid != 2 {
		t.Fatalf("miniport 不应被认领，got LUID=%d", claimed.Luid)
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if !contains(haystack, needle) {
			return false
		}
	}
	return true
}

func contains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
