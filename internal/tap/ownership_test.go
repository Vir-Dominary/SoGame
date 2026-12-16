//go:build windows

package tap

import (
	"errors"
	"net/netip"
	"testing"

	"sogame/internal/nic"
)

// withOwnershipProbe 替换 IPv4 查询注入点并返回恢复闭包。
func withOwnershipProbe(fake func(luid uint64) (nic.AdapterIPInfo, error)) (restore func()) {
	original := ipv4InfoByLuid
	ipv4InfoByLuid = fake
	return func() { ipv4InfoByLuid = original }
}

func mustAddr(value string) netip.Addr { return netip.MustParseAddr(value) }

// TestClassifyOwnershipMatrix：归属判定四形态矩阵（B-2 核心）。
func TestClassifyOwnershipMatrix(t *testing.T) {
	cases := []struct {
		name string
		luid uint64
		info nic.AdapterIPInfo
		err  error
		want adapterOwnership
	}{
		{"裸卡（无 IP）", 1, nic.AdapterIPInfo{}, nil, ownershipClaimable},
		{"仅 APIPA（169.254）", 2, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("169.254.1.5")}}, nil, ownershipClaimable},
		{"游戏网段（旧 SoGame 卡）", 3, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("10.10.10.7")}}, nil, ownershipClaimable},
		{"游戏段+APIPA 混合", 4, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("169.254.9.9"), mustAddr("10.10.10.4")}}, nil, ownershipClaimable},
		{"其他网段（OpenVPN 10.8.0.x）", 5, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("10.8.0.6")}}, nil, ownershipInUse},
		{"常见家用段（192.168）", 6, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("192.168.31.20")}}, nil, ownershipInUse},
		{"多地址含其他段", 7, nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("10.10.10.2"), mustAddr("172.16.5.4")}}, nil, ownershipInUse},
		{"查询失败（从严）", 8, nic.AdapterIPInfo{}, errors.New("probe failed"), ownershipUnknown},
	}
	restore := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		for _, tc := range cases {
			if tc.luid == luid {
				return tc.info, tc.err
			}
		}
		return nic.AdapterIPInfo{}, nil
	})
	defer restore()

	for _, tc := range cases {
		if got := classifyOwnership(tc.luid); got != tc.want {
			t.Errorf("%s: classifyOwnership=%v want %v", tc.name, got, tc.want)
		}
	}
}

// TestShouldSkipForOwnership：跳过决策与日志联动（claimable 不跳，其余跳）。
func TestShouldSkipForOwnership(t *testing.T) {
	restore := withOwnershipProbe(func(luid uint64) (nic.AdapterIPInfo, error) {
		switch luid {
		case 1:
			return nic.AdapterIPInfo{}, nil // 裸卡
		case 2:
			return nic.AdapterIPInfo{IPv4Addrs: []netip.Addr{mustAddr("10.8.0.2")}}, nil // 在用
		default:
			return nic.AdapterIPInfo{}, errors.New("failed")
		}
	})
	defer restore()

	if shouldSkipForOwnership(&nic.Info{Luid: 1, FriendlyName: "bare"}) {
		t.Error("裸卡不应被跳过")
	}
	if !shouldSkipForOwnership(&nic.Info{Luid: 2, FriendlyName: "openvpn"}) {
		t.Error("在用卡必须被跳过")
	}
	if !shouldSkipForOwnership(&nic.Info{Luid: 3, FriendlyName: "unknown"}) {
		t.Error("无法判定的卡应从严跳过")
	}
}
