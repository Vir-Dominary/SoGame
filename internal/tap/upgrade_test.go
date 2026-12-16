//go:build windows

package tap

import "testing"

// TestNormalizeNetCfgIDForMatch：GUID 匹配归一化（B-1 升级收缩的核心
// 判定——KnownAdapter 记录与设备注册表两侧的形态不保证一致）。
func TestNormalizeNetCfgIDForMatch(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"花括号大写", "{4D36E972-E325-11CE-BFC1-08002BE10318}", "4d36e972-e325-11ce-bfc1-08002be10318"},
		{"无括号大写", "4D36E972-E325-11CE-BFC1-08002BE10318", "4d36e972-e325-11ce-bfc1-08002be10318"},
		{"无括号小写", "4d36e972-e325-11ce-bfc1-08002be10318", "4d36e972-e325-11ce-bfc1-08002be10318"},
		{"带空白", "  {4d36e972-e325-11ce-bfc1-08002be10318} ", "4d36e972-e325-11ce-bfc1-08002be10318"},
		{"空串", "", ""},
		{"仅括号", "{}", ""},
		{"仅空白", "   ", ""},
	}
	for _, tc := range cases {
		if got := normalizeNetCfgIDForMatch(tc.in); got != tc.want {
			t.Errorf("%s: normalize(%q)=%q want %q", tc.name, tc.in, got, tc.want)
		}
	}
	// 归一化后同一 GUID 的各形态必须互等。
	if normalizeNetCfgIDForMatch("{4D36E972-E325-11CE-BFC1-08002BE10318}") != normalizeNetCfgIDForMatch("4d36e972-e325-11ce-bfc1-08002be10318") {
		t.Fatal("同一 GUID 的花括号/裸形态归一化后不相等")
	}
}
