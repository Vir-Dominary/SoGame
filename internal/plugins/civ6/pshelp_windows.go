//go:build windows

package civ6

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"time"

	"sogame/internal/platform"
	"sogame/internal/syspath"
)

// runPowerShellJSONQuery 执行只读 PowerShell 查询并解析 JSON 输出。
// 红线沿用：System32 绝对路径、-NoProfile -NonInteractive、HideWindow
//（防 GUI 程序弹控制台黑框）、超时预算；失败返回错误由调用方降级。
func runPowerShellJSONQuery(script string, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, syspath.System32(`WindowsPowerShell\v1.0\powershell.exe`),
		"-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = platform.HiddenSysProcAttr()
	output, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("powershell 查询失败: %w", err)
	}
	return json.Unmarshal(output, out)
}
