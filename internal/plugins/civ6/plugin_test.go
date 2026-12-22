//go:build windows

package civ6

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sogame/internal/plugin"
)

// ---- A1：配置 json 生成矩阵 ----

// TestBuildRuntimeConfigMatrix：房主/客机 × 地址字段 → role/host_address
// 与 §4.1 定义逐项一致。
func TestBuildRuntimeConfigMatrix(t *testing.T) {
	client := BuildRuntimeConfig("10.10.10.1", false)
	if client.Role != icv6RoleClient {
		t.Errorf("客机 role=%d，期望 %d（CLIENT）", client.Role, icv6RoleClient)
	}
	if client.HostAddress != "10.10.10.1" {
		t.Errorf("客机 host_address=%q", client.HostAddress)
	}
	if !client.EnableEnginePatch {
		t.Error("EnableEnginePatch 必须默认开启（两个引擎缺陷的修复载体）")
	}
	if client.Mode != icv6ModeIPv4 {
		t.Errorf("Mode=%d，期望 IPV4（SoGame 虚拟网为 IPv4 单播）", client.Mode)
	}
	if client.Version != 2 {
		t.Errorf("Version=%d，期望 2（injciv6 v0.4.0 json schema）", client.Version)
	}

	host := BuildRuntimeConfig("", true)
	if host.Role != icv6RoleHost {
		t.Errorf("房主 role=%d，期望 %d（HOST）", host.Role, icv6RoleHost)
	}
	if host.HostAddress != "" {
		t.Errorf("房主 host_address 必须留空（不指向自己），got %q", host.HostAddress)
	}
}

// TestWriteRuntimeConfigValidation：非法输入不落盘（客机缺地址拒绝）。
func TestWriteRuntimeConfigValidation(t *testing.T) {
	dir := t.TempDir()
	_, err := writeRuntimeConfig(dir, BuildRuntimeConfig("", false))
	if err == nil {
		t.Fatal("客机缺 host_address 必须拒绝落盘")
	}
	if _, statErr := os.Stat(filepath.Join(dir, configFileName)); statErr == nil {
		t.Fatal("被拒绝的配置不得写盘")
	}

	if _, err := writeRuntimeConfig(dir, BuildRuntimeConfig("10.10.10.1", false)); err != nil {
		t.Fatalf("合法客机配置应落盘成功: %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(dir, configFileName))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(payload, &parsed); err != nil {
		t.Fatalf("生成的 json 必须可解析: %v\n%s", err, payload)
	}
	// key 名与 injciv6 解析器逐项核对（icv6_config.cpp:227-249 大小写敏感）。
	for _, key := range []string{"version", "role", "mode", "host_address", "enable_engine_patch", "config_seq"} {
		if _, ok := parsed[key]; !ok {
			t.Errorf("json 缺少 key %q（解析器将忽略未知/缺失字段）", key)
		}
	}
}

// ---- A3：补丁状态解码（日志行 → 状态位 → 人话文案） ----

func patchLogLines(lines ...string) string {
	prefix := "[2026-12-21 14:00:00.123] [INFO] [T123] "
	errPrefix := "[2026-12-21 14:00:00.123] [ERROR] [T123] "
	var builder strings.Builder
	for _, line := range lines {
		if strings.Contains(line, "differ") || strings.Contains(line, "write failed") {
			builder.WriteString(errPrefix + line + "\n")
		} else {
			builder.WriteString(prefix + line + "\n")
		}
	}
	return builder.String()
}

// TestParsePatchStatusScenarios：日志行 → 状态位 → DescribePatchStatus 文案
// 三段联测（§7.1 A3 契约：每状态组合唯一人话）。
func TestParsePatchStatusScenarios(t *testing.T) {
	cases := []struct {
		name   string
		log    string
		want   uint32
		expect string
	}{
		{
			name: "双双生效",
			log: patchLogLines(
				"patch: 'NetIntroduction::Execute PopFront' signature found at RVA 0x80fd10",
				"patch: 'NetIntroduction::Execute PopFront' applied",
				"patch: 'enet_protocol_check_timeouts switch' applied",
			),
			want:   patchNetIntroApplied | patchENetApplied,
			expect: "已生效",
		},
		{
			name: "双未匹配（版本漂移安全降级）",
			log: patchLogLines(
				"patch: 'NetIntroduction::Execute PopFront' signature matched 2 times, skipped (game version not supported)",
				"patch: 'enet_protocol_check_timeouts switch' signature matched 0 times, skipped (game version not supported)",
			),
			want:   patchNetIntroNomatch | patchENetNomatch,
			expect: "未写入任何字节",
		},
		{
			name: "一成一败",
			log: patchLogLines(
				"patch: 'NetIntroduction::Execute PopFront' applied",
				"patch: 'enet_protocol_check_timeouts switch' signature matched 0 times, skipped (game version not supported)",
			),
			want:   patchNetIntroApplied | patchENetNomatch,
			expect: "部分生效",
		},
		{
			name: "写前校验失败",
			log: patchLogLines(
				"patch: 'NetIntroduction::Execute PopFront' original bytes differ, skipped",
			),
			want:   patchError,
			expect: "写入失败",
		},
		{
			name:   "空日志（DLL 未上报）",
			log:    "",
			want:   0,
			expect: "未知",
		},
	}
	for _, tc := range cases {
		got := parsePatchStatus(tc.log)
		if got != tc.want {
			t.Errorf("%s: parsePatchStatus=0x%X want 0x%X", tc.name, got, tc.want)
		}
		if summary := DescribePatchStatus(got); !strings.Contains(summary, tc.expect) {
			t.Errorf("%s: 文案应含 %q，got %q", tc.name, tc.expect, summary)
		}
	}
}

// TestParsePatchStatusTakesLastLine：同名补丁取最后一条终态行
//（found 与 applied 同名时 applied 为准）。
func TestParsePatchStatusTakesLastLine(t *testing.T) {
	got := parsePatchStatus(patchLogLines(
		"patch: 'NetIntroduction::Execute PopFront' signature found at RVA 0x80fd10",
		"patch: 'NetIntroduction::Execute PopFront' applied",
	))
	if got&patchNetIntroApplied == 0 {
		t.Fatalf("应取最后一条 applied 行，got 0x%X", got)
	}
}

// ---- A4：注入器哨兵分类 ----

// TestClassifyInjectorError：输出特征 → 人话哨兵表驱动。
func TestClassifyInjectorError(t *testing.T) {
	cases := []struct {
		name   string
		output string
		expect string
	}{
		{"拒绝访问", "OpenProcess 失败: 拒绝访问", "管理员身份运行"},
		{"英文拒绝", "error: Access is denied.", "信任区"},
		{"未找到进程", "inject: process not found", "确认文明6 已启动"},
		{"兜底（Defender）", "some unknown failure", "Windows Defender"},
	}
	for _, tc := range cases {
		got := classifyInjectorError(nil, tc.output).Error()
		if !strings.Contains(got, tc.expect) {
			t.Errorf("%s: 哨兵应含 %q，got %q", tc.name, tc.expect, got)
		}
	}
}

// ---- 自动注入（AutoInjector） ----

// withGameProbe 替换游戏进程探测注入点并返回恢复闭包。
// running=true 时模拟游戏在跑（返回伪 PID），false 模拟未启动。
func withGameProbe(running bool) (restore func()) {
	original := gameProcessProbe
	gameProcessProbe = func() (uint32, string, string, error) {
		if running {
			return 4242, `C:\Games\CivilizationVI\CivilizationVI_DX12.exe`, "CivilizationVI_DX12.exe", nil
		}
		return 0, "", "", fmt.Errorf("未检测到文明6 进程，请先启动游戏")
	}
	return func() { gameProcessProbe = original }
}

// TestAutoTriggerMatrix：自动注入条件矩阵（plugin.AutoInjector 契约）。
func TestAutoTriggerMatrix(t *testing.T) {
	restoreReady := withReadyStub(true)
	defer restoreReady()
	restoreGame := withGameProbe(true)
	defer restoreGame()

	connected := plugin.Session{Connected: true, IsHost: true, HostIP: "10.10.10.1"}

	// 全条件满足 → 触发（房主）。
	p := New()
	if ok, reason := p.AutoTrigger(connected); !ok {
		t.Fatalf("全条件满足应触发，got %q", reason)
	}

	// 已注入 → 不触发。
	p.injected = true
	if ok, _ := p.AutoTrigger(connected); ok {
		t.Fatal("已注入不得重复触发")
	}
	p.injected = false

	// 执行中 → 不触发（轮询防重入的第一道）。
	if !p.beginActivate() {
		t.Fatal("beginActivate 首次必须成功")
	}
	if ok, reason := p.AutoTrigger(connected); ok {
		_ = reason
		t.Fatal("执行中不得触发")
	}
	// 并发第二个 beginActivate 必须被互斥挡下。
	if p.beginActivate() {
		t.Fatal("并发 beginActivate 必须失败（互斥）")
	}
	p.endActivate()

	// 游戏未运行 → 不触发。
	restoreGameNotRunning := withGameProbe(false)
	defer restoreGameNotRunning()
	if ok, _ := p.AutoTrigger(connected); ok {
		t.Fatal("游戏未运行不得触发")
	}
	restoreGame()

	// 未连接房间 → 不触发。
	if ok, _ := p.AutoTrigger(plugin.Session{}); ok {
		t.Fatal("未连接不得触发")
	}
}

// TestStatusExposesAutoInject：满足条件时 Status.Details 必须带 auto_inject
// 标记（前端轮询的判定通道），失败原因经 last_error 透出。
func TestStatusExposesAutoInject(t *testing.T) {
	restoreReady := withReadyStub(true)
	defer restoreReady()
	restoreGame := withGameProbe(true)
	defer restoreGame()

	p := New()
	status := p.Status(plugin.Session{Connected: true, IsHost: true, HostIP: "10.10.10.1"})
	if status.Details["auto_inject"] != "1" {
		t.Fatalf("满足条件时 Details.auto_inject 应为 1，got %q（前端无法触发自动注入）", status.Details["auto_inject"])
	}

	// 注入失败原因透出。
	p.mu.Lock()
	p.lastAutoError = "注入被安全软件拦截"
	p.mu.Unlock()
	status = p.Status(plugin.Session{Connected: true, IsHost: true, HostIP: "10.10.10.1"})
	if status.Details["last_error"] != "注入被安全软件拦截" {
		t.Fatalf("last_error 应透出，got %q", status.Details["last_error"])
	}
}

// withReadyStub 替换就绪检查注入点并返回恢复闭包。
func withReadyStub(ready bool) (restore func()) {
	original := runtimeReadyFn
	runtimeReadyFn = func() bool { return ready }
	return func() { runtimeReadyFn = original }
}

// TestStatusLifecycle：未连接 → 已连接（房主可注入） → 注入后（房主也可见）
// 状态机走查（房主注入行为变更 §4.2 的回归锁）。
func TestStatusLifecycle(t *testing.T) {
	restore := withReadyStub(true)
	defer restore()

	p := New()
	session := plugin.Session{Connected: true, IsHost: true, HostIP: "10.10.10.1"}

	// 房主也可注入（旧版此处返回"房主无需注入"——行为变更点）。
	can, reason := p.CanActivate(session)
	if !can {
		t.Fatalf("房主必须可注入（引擎补丁在房主进程内生效），got 拒绝：%s", reason)
	}

	// 客机缺 HostIP 拒绝。
	if can, _ := p.CanActivate(plugin.Session{Connected: true}); can {
		t.Fatal("客机缺 HostIP 必须拒绝")
	}

	// 未连接拒绝。
	if can, _ := p.CanActivate(plugin.Session{}); can {
		t.Fatal("未连接必须拒绝")
	}

	// 运行时缺失拒绝。
	restoreNotReady := withReadyStub(false)
	defer restoreNotReady()
	if can, reason := p.CanActivate(session); can {
		_ = reason
		t.Fatal("运行时缺失必须拒绝")
	}
}
