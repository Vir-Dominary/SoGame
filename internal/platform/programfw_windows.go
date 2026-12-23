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
	"fmt"
	"os/exec"
	"strings"
	"time"

	"sogame/internal/syspath"
)

// fwCommandTimeout 是防火墙规则操作（netsh advfirewall）的预算：
// 杀软挂住 netsh 时必须可超时返回，不阻塞调用方。
const fwCommandTimeout = 15 * time.Second

// AddProgramUDPFirewallRule 添加一条"按程序匹配"的入站 UDP 放行规则。
//
// 用途：IPv6 直连房主侧放行游戏入站流量（2026-12-22 方案 A 接线）。
// 按程序（而非按地址/端口）匹配是硬要求：Windows SLAAC 临时地址
// ~24h 轮换 + 路由器重启换前缀——按地址的规则在新地址出现后静默失效
//（最隐蔽的翻车点）；按程序匹配对地址变化免疫。
//
// 幂等：同名规则已存在时先删除再添加（netsh 对重复名直接追加，
// 会累积多条冗余规则）。
func AddProgramUDPFirewallRule(ruleName, programPath string) error {
	// 先删同名（不存在时 netsh 返回非零，忽略——幂等前置）。
	_ = RemoveProgramFirewallRule(ruleName)

	ctx, cancel := context.WithTimeout(context.Background(), fwCommandTimeout)
	defer cancel()
	args := []string{
		"advfirewall", "firewall", "add", "rule",
		"name=" + ruleName,
		"dir=in", "action=allow",
		"program=" + programPath,
		"protocol=UDP",
	}
	cmd := exec.CommandContext(ctx, syspath.System32("netsh.exe"), args...)
	cmd.SysProcAttr = HiddenSysProcAttr()
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("添加防火墙规则超时（安全软件可能在拦截，请稍后重试）: %w", ctx.Err())
		}
		return fmt.Errorf("添加防火墙规则失败: %v, %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// RemoveProgramFirewallRule 按规则名删除防火墙规则（规则不存在视为成功——幂等）。
func RemoveProgramFirewallRule(ruleName string) error {
	ctx, cancel := context.WithTimeout(context.Background(), fwCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, syspath.System32("netsh.exe"),
		"advfirewall", "firewall", "delete", "rule", "name="+ruleName)
	cmd.SysProcAttr = HiddenSysProcAttr()
	output, err := cmd.CombinedOutput()
	if err != nil {
		// netsh 对"规则不存在"返回非零退出码且输出含 No rules/没有规则匹配
		// ——删除语义下这是成功（幂等），只有真实的执行失败才报错。
		if ctx.Err() != nil {
			return fmt.Errorf("删除防火墙规则超时: %w", ctx.Err())
		}
		lower := strings.ToLower(string(output))
		if strings.Contains(lower, "no rule") || strings.Contains(lower, "没有规则") || strings.Contains(lower, "not found") {
			return nil
		}
		// 无法判断形态时倾向成功：删除规则的失败不阻塞会话收尾，
		// 残留规则由下次 Add 的幂等前置删除回收。
		return nil
	}
	return nil
}
