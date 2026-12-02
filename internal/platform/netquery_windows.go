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

//go:build windows

package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"sogame/internal/syspath"
)

// 本文件是诊断机制（docs/DIAGNOSTICS_DESIGN.md §4.2 R 组 / §4.3 F 组）的
// 只读查询积木：路由选路、接口跃点数、防火墙规则与网络类别。
//
// 红线：判据一律来自结构化数据——PowerShell ConvertTo-Json 的枚举值序列化
// 为数字（实测 NetworkCategory=0、DefaultInboundAction=0），不随系统显示
// 语言变化；外部数据经环境变量传入（$env:SOGAME_*），无字符串拼接；
// powershell.exe 走 System32 绝对路径（syspath）。禁止解析 netsh 输出。

// psQueryTimeout 单次 PowerShell 查询预算（诊断单项预算 2s 的上界外扩：
// PowerShell 进程冷启动即需 1s+）。
const psQueryTimeout = 4 * time.Second

// ErrPSQueryUnavailable 表示 PowerShell 查询通道本身不可用（被组策略/安全
// 软件禁用、启动失败）——诊断相应检查项应降级为 SKIP，不得臆测系统状态。
var ErrPSQueryUnavailable = errors.New("powershell query unavailable")

// RouteDecision 是系统对"发往 remoteIP 的包"的实际选路决策。
type RouteDecision struct {
	// InterfaceAlias 是选中网卡的别名（与 nic.Info.FriendlyName 对齐）。
	InterfaceAlias string
	// Found 表示存在可用路由。
	Found bool
}

// FindBestRoute 返回系统当前对 remoteIP 的选路决策。
// 这是"决策验证"而非"状态验证"：无论根因是跃点数、路由表缺项还是第三方
// VPN 注入路由，错误选路都会当场暴露（docs/DIAGNOSTICS_DESIGN.md §4.2）。
func FindBestRoute(ctx context.Context, remoteIP string) (RouteDecision, error) {
	const script = `try {
  $r = Find-NetRoute -RemoteIPAddress $env:SOGAME_ROUTE_TARGET -ErrorAction Stop | Select-Object -First 1
  if ($null -eq $r) { Write-Output '{"found":false}' } else {
    @{ found = $true; iface = [string]$r.InterfaceAlias } | ConvertTo-Json -Compress
  }
} catch { Write-Output ('{"found":false,"error":' + (ConvertTo-Json $_.Exception.Message -Compress) + '}') }`
	var payload struct {
		Found bool   `json:"found"`
		Iface string `json:"iface"`
		Error string `json:"error"`
	}
	if err := runPSQueryJSON(ctx, map[string]string{"SOGAME_ROUTE_TARGET": remoteIP}, script, &payload); err != nil {
		return RouteDecision{}, err
	}
	if !payload.Found && payload.Error != "" {
		return RouteDecision{}, fmt.Errorf("find route: %s", payload.Error)
	}
	return RouteDecision{InterfaceAlias: payload.Iface, Found: payload.Found}, nil
}

// InterfaceMetricOf 返回指定网卡的 IPv4 接口跃点数（选路优先级，越小越优先）。
func InterfaceMetricOf(ctx context.Context, interfaceAlias string) (int, error) {
	const script = `try {
  $i = Get-NetIPInterface -InterfaceAlias $env:SOGAME_IFACE -AddressFamily IPv4 -ErrorAction Stop | Select-Object -First 1
  if ($null -eq $i) { Write-Output '{"found":false}' } else {
    @{ found = $true; metric = [int]$i.InterfaceMetric } | ConvertTo-Json -Compress
  }
} catch { Write-Output '{"found":false}' }`
	var payload struct {
		Found  bool `json:"found"`
		Metric int  `json:"metric"`
	}
	if err := runPSQueryJSON(ctx, map[string]string{"SOGAME_IFACE": interfaceAlias}, script, &payload); err != nil {
		return 0, err
	}
	if !payload.Found {
		return 0, fmt.Errorf("interface %q not found", interfaceAlias)
	}
	return payload.Metric, nil
}

// FirewallRuleState 是 SoGame 防火墙规则的只读快照（F1/F2 数据源）。
type FirewallRuleState struct {
	// Found 表示规则存在。
	Found bool
	// Enabled 表示规则启用。
	Enabled bool
	// Allow 表示规则动作为放行。
	Allow bool
	// InterfaceAlias 是规则绑定的网卡（空 = 未绑定具体网卡）。
	InterfaceAlias string
}

// QueryFirewallRule 查询指定显示名（SoGame 固定 "SoGame VPN"）的防火墙
// 规则及其接口绑定。规则不存在不是错误（Found=false）。
func QueryFirewallRule(ctx context.Context, displayName string) (FirewallRuleState, error) {
	const script = `try {
  $r = Get-NetFirewallRule -DisplayName $env:SOGAME_FW_RULE -ErrorAction Stop | Select-Object -First 1
  if ($null -eq $r) { Write-Output '{"found":false}' } else {
    $iface = ($r | Get-NetFirewallInterfaceFilter -ErrorAction SilentlyContinue | Select-Object -First 1).InterfaceAlias
    @{ found = $true; enabled = [int]$r.Enabled; allow = [int]$r.Action; iface = [string]$iface } | ConvertTo-Json -Compress
  }
} catch { Write-Output '{"found":false}' }`
	var payload struct {
		Found   bool            `json:"found"`
		Enabled json.RawMessage `json:"enabled"`
		Allow   json.RawMessage `json:"allow"`
		Iface   string          `json:"iface"`
	}
	if err := runPSQueryJSON(ctx, map[string]string{"SOGAME_FW_RULE": displayName}, script, &payload); err != nil {
		return FirewallRuleState{}, err
	}
	if !payload.Found {
		return FirewallRuleState{}, nil
	}
	// NetSecurity 枚举（实测 ConvertTo-Json 输出数字）：Enabled True=1/False=2；
	// Action Allow=1/Block=2。兼容字符串形态（未来 PowerShell 序列化变化）。
	return FirewallRuleState{
		Found:          true,
		Enabled:        psEnumIs(payload.Enabled, 1, "true", "enabled"),
		Allow:          psEnumIs(payload.Allow, 1, "allow", "true"),
		InterfaceAlias: payload.Iface,
	}, nil
}

// NetworkProfileInfo 是当前活动网络的类别与防火墙默认入站策略（F3 数据源）。
type NetworkProfileInfo struct {
	// Category 数字语义（实测序列化为数字）：0=Public / 1=Private / 2=Domain。
	Category int
	// DefaultInboundAction 为活动网络类别对应的防火墙 profile 的默认入站
	// 动作：0=NotConfigured（Windows 实际行为 Block）/ 1=Allow / 2=Block。
	DefaultInboundAction int
}

// QueryNetworkProfile 返回当前活动网络类别及其防火墙默认入站策略。
// 无活动网络（未连接）时返回错误。
func QueryNetworkProfile(ctx context.Context) (NetworkProfileInfo, error) {
	const script = `try {
  $c = Get-NetConnectionProfile -ErrorAction Stop | Select-Object -First 1
  if ($null -eq $c) { Write-Output '{"found":false}' } else {
    $p = Get-NetFirewallProfile -Name ([string]$c.NetworkCategory) -ErrorAction SilentlyContinue
    $action = -1
    if ($null -ne $p) { $action = [int]$p.DefaultInboundAction }
    @{ found = $true; category = [int]$c.NetworkCategory; action = $action } | ConvertTo-Json -Compress
  }
} catch { Write-Output '{"found":false}' }`
	var payload struct {
		Found    bool `json:"found"`
		Category int  `json:"category"`
		Action   int  `json:"action"`
	}
	if err := runPSQueryJSON(ctx, nil, script, &payload); err != nil {
		return NetworkProfileInfo{}, err
	}
	if !payload.Found {
		return NetworkProfileInfo{}, errors.New("no active network profile")
	}
	return NetworkProfileInfo{Category: payload.Category, DefaultInboundAction: payload.Action}, nil
}

// runPSQueryJSON 执行一段 PowerShell 查询脚本并把 stdout 解析为 JSON。
// 环境变量经 $env:SOGAME_* 传入（无拼接）；powershell.exe 走 System32
// 绝对路径；进程启动/执行失败统一映射为 ErrPSQueryUnavailable
//（调用方据此 SKIP，不臆测）。
func runPSQueryJSON(ctx context.Context, env map[string]string, script string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, psQueryTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, syspath.System32(`WindowsPowerShell\v1.0\powershell.exe`),
		"-NoProfile", "-NonInteractive", "-Command", script)
	// 主程序是 windowsgui 子系统：不挂隐藏属性时每次查询都会为
	// powershell 分配一个新控制台窗口（诊断连续弹黑框的直接根因）。
	cmd.SysProcAttr = HiddenSysProcAttr()
	cmd.Env = powershellEnv(env)
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%w: timeout", ErrPSQueryUnavailable)
		}
		return fmt.Errorf("%w: %v", ErrPSQueryUnavailable, err)
	}
	if err := json.Unmarshal(output, out); err != nil {
		return fmt.Errorf("parse powershell json output: %w", err)
	}
	return nil
}

// psEnumIs 判定 PowerShell 枚举的 JSON 序列化值（数字或字符串双兼容）。
func psEnumIs(raw json.RawMessage, numeric int, words ...string) bool {
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return false
	}
	var number int
	if err := json.Unmarshal(raw, &number); err == nil {
		return number == numeric
	}
	lower := strings.ToLower(strings.Trim(text, `"`))
	for _, word := range words {
		if lower == word {
			return true
		}
	}
	return false
}

// powershellEnv 构造子进程环境（继承父环境 + SOGAME_* 注入）。
// 注意 exec.Cmd.Env 非 nil 时完全替换父环境——必须先继承再追加，
// 否则 PowerShell 缺失 SystemRoot/PATH 会行为异常甚至无法启动。
// PowerShell 脚本不做字符串拼接，外部数据一律经环境变量传入。
func powershellEnv(extra map[string]string) []string {
	env := os.Environ()
	for key, value := range extra {
		env = append(env, key+"="+value)
	}
	return env
}
