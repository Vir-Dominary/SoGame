//go:build windows

package civ6

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)
// TestVerifyRuntimeValidCurrent（A2 用例）：仓库内 bin/civ6 产物必须全部
// 通过清单校验——产物替换后未同步更新 manifest 会让本测试失败，
// 防止"PENDING/过期哈希"进入发布。（go test 工作目录是包目录，
// 仓库根位于其上三级。）
func TestVerifyRuntimeValidCurrent(t *testing.T) {
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", "civ6"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "hookdll64.dll")); statErr != nil {
		t.Skipf("仓库运行时产物不存在（%v）", statErr)
	}
	if err := VerifyRuntime(dir); err != nil {
		t.Fatalf("仓库运行时校验失败（manifest 未随产物更新？）: %v", err)
	}
}

// TestVerifyRuntimeDetectsCorruption（A2 用例）：全套清单文件在场时，
// 单个文件被篡改必须被精确定位拒绝。
func TestVerifyRuntimeDetectsCorruption(t *testing.T) {
	// 以真实产物铺底（保证哈希全部匹配），再单独篡改 hookdll64.dll。
	source, err := filepath.Abs(filepath.Join("..", "..", "..", "bin", "civ6"))
	if err != nil {
		t.Fatal(err)
	}
	if _, statErr := os.Stat(filepath.Join(source, "hookdll64.dll")); statErr != nil {
		t.Skipf("仓库运行时产物不存在（%v）", statErr)
	}
	dir := t.TempDir()
	for name := range runtimeManifest {
		data, readErr := os.ReadFile(filepath.Join(source, name))
		if readErr != nil {
			t.Fatalf("读取产物 %s: %v", name, readErr)
		}
		if writeErr := os.WriteFile(filepath.Join(dir, name), data, 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
	}
	// 基线：全套真实产物必须通过。
	if err := VerifyRuntime(dir); err != nil {
		t.Fatalf("真实产物基线校验失败: %v", err)
	}
	// 篡改 hookdll64.dll 单文件。
	if writeErr := os.WriteFile(filepath.Join(dir, "hookdll64.dll"), []byte{0x41, 0x42, 0x43, 0x44}, 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	err = VerifyRuntime(dir)
	if err == nil || !strings.Contains(err.Error(), "hookdll64.dll") {
		t.Fatalf("篡改应精确定位到 hookdll64.dll，got %v", err)
	}
}

// TestVerifyRuntimeEmptyDir：空目录报缺失哨兵。
func TestVerifyRuntimeEmptyDir(t *testing.T) {
	err := VerifyRuntime(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "缺失") {
		t.Fatalf("空目录应报缺失哨兵，got %v", err)
	}
}

// TestFindProcessPathSnapshot（A5 用例）：以系统常驻进程 explorer.exe 为靶，
// 原生快照定位必须取到完整路径；不存在进程返回空串。
func TestFindProcessPathSnapshot(t *testing.T) {
	path := findProcessPath("explorer.exe")
	if path == "" {
		t.Skip("explorer.exe 不在本测试会话（服务上下文运行测试时常见）")
	}
	if !strings.HasSuffix(strings.ToLower(path), "explorer.exe") {
		t.Fatalf("路径应以 explorer.exe 结尾，got %q", path)
	}
	if !strings.Contains(path, `\`) {
		t.Fatalf("应为完整路径，got %q", path)
	}

	if got := findProcessPath("definitely-not-running-process-xyz.exe"); got != "" {
		t.Fatalf("不存在的进程应返回空串，got %q", got)
	}
}

// TestFindProcessPathCaseInsensitive：大小写不敏感匹配。
func TestFindProcessPathCaseInsensitive(t *testing.T) {
	if findProcessPath("EXPLORER.EXE") == "" && findProcessPath("explorer.exe") == "" {
		t.Skip("explorer.exe 不在本测试会话")
	}
	// 两种写法应给出一致结果。
	a := findProcessPath("explorer.exe")
	b := findProcessPath("EXPLORER.EXE")
	if a != b {
		t.Fatalf("大小写不敏感失败：%q vs %q", a, b)
	}
}
