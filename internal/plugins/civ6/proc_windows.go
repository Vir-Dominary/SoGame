//go:build windows

package civ6

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// findProcessPath 按进程名（大小写不敏感）查找正在运行的可执行文件完整路径。
//
// 实现为原生 Toolhelp32 快照遍历——替代旧实现的 PowerShell Get-CimInstance +
// WMIC 双子进程方案（两条红线整改点：① 免子进程开销与本地化输出解析；
// ② 免裸名 powershell/wmic 的 System32 绝对路径与 PATH 劫持问题）。
// 未找到返回空串。
func findProcessPath(exeName string) string {
	pid, path, _ := findProcess(exeName)
	_ = pid
	return path
}

// findGameProcess 在运行进程中定位文明6（DX12 版优先，回退 DX11 版）。
// 返回 (pid, exePath, exeName)；未运行返回错误（人话哨兵）。
// pid 供注入后读取 Local\InjCiv6State_<pid> 共享内存。
func findGameProcess() (uint32, string, string, error) {
	for _, name := range []string{gameProcessDX12, gameProcessDX11} {
		if pid, path, hit := findProcess(name); hit {
			return pid, path, name, nil
		}
	}
	return 0, "", "", fmt.Errorf("未检测到文明6 进程，请先启动游戏")
}

// 文明6 的两个宿主进程名（引擎补丁白名单：civilizationvi_dx12.exe /
// civilizationvi.exe，injciv6 detect_game_kind 严格小写匹配）。
const (
	gameProcessDX12 = "CivilizationVI_DX12.exe"
	gameProcessDX11 = "CivilizationVI.exe"
)

// findProcess 按进程名查找（大小写不敏感），返回 PID 与完整路径。
// hit=false 表示未找到。
func findProcess(exeName string) (pid uint32, path string, hit bool) {
	want := strings.ToLower(exeName)

	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, "", false
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snapshot, &entry); err != nil {
		return 0, "", false
	}
	for {
		name := windows.UTF16ToString(entry.ExeFile[:])
		if strings.EqualFold(name, want) {
			if path, ok := processImagePath(entry.ProcessID); ok {
				return entry.ProcessID, path, true
			}
		}
		entry.Size = uint32(unsafe.Sizeof(entry))
		if err := windows.Process32Next(snapshot, &entry); err != nil {
			return 0, "", false
		}
	}
}

// processImagePath 取指定进程的完整可执行文件路径（按进程名命中后调用，
// SoGame 与目标进程同为管理员完整性级别，PROCESS_QUERY_LIMITED_INFORMATION
// 可及）。
func processImagePath(pid uint32) (string, bool) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(handle)

	var buf [windows.MAX_PATH]uint16
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(handle, 0, &buf[0], &size); err != nil {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}
