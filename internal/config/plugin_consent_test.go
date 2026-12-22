package config

import (
	"testing"
)

// TestPluginAutoConsentRoundTrip：授权 map 的落盘/读回往返
//（自动注入的持久授权载体——读不回即"用户每次启动都要重新授权"）。
// resetEncryptorCache / isolateConfigDir 复用 recovery_test.go 的既有定义。
func TestPluginAutoConsentRoundTrip(t *testing.T) {
	isolateConfigDir(t)

	cfg := DefaultConfig()
	cfg.PluginAutoConsent = map[string]bool{"civ6.injciv6": true}
	if err := Save(cfg); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := LoadOrCreate()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if !loaded.PluginAutoConsent["civ6.injciv6"] {
		t.Fatal("授权标志落盘后必须可读回（否则用户每次启动都要重新授权）")
	}
	if loaded.PluginAutoConsent["other.plugin"] {
		t.Fatal("未授权的插件不得出现授权标志")
	}
}
