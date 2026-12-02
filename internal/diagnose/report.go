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

package diagnose

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// verdictSymbol 是四态符号（docs §8.4：绿勾/黄圈/红差/灰圈——
// 前端渲染用样式，复制文本用 Unicode）。
func verdictSymbol(verdict Verdict) string {
	switch verdict {
	case VerdictPass:
		return "[正常]"
	case VerdictWarn:
		return "[隐患]"
	case VerdictFail:
		return "[异常]"
	default:
		return "[未检]"
	}
}

// validateItems 是文案句式的机制化防线（docs §10）：
// FAIL 项必有非空解决方法（2026-12-02 拍板：原因与解决方案成对出现）；
// advisory WARN 必含消解语（防"假失败"误导）。返回违规清单（空 = 合规）。
// 违规只告警不阻断——新检查项接入时立即暴露。
func validateItems(items []CheckItem) []string {
	var problems []string
	for _, item := range items {
		if item.Verdict == VerdictFail && strings.TrimSpace(item.FixSuggestion) == "" {
			problems = append(problems, item.ID+"：FAIL 项缺少解决方法")
		}
		if item.Verdict == VerdictWarn && item.Impact == ImpactAdvisory {
			relief := strings.Contains(item.Detail, "不影响联机") ||
				strings.Contains(item.Detail, "可忽略") ||
				strings.Contains(item.FixSuggestion, "不影响联机") ||
				strings.Contains(item.FixSuggestion, "可忽略")
			if !relief {
				problems = append(problems, item.ID+"：advisory WARN 缺少消解语")
			}
		}
	}
	return problems
}

// buildSummary 生成结论区（docs §8.3，2026-12-02 二次拍板精简）：
// 每个问题项的条目内已各自携带"原因 + 解决方法"，结论区不重复——
// 有 blocking 问题时一句话指引到对应项；全绿/仅提示时一句话收尾。
// 禁止出现"一切正常"（全绿只陈述"本机检测范围内通过"）。
func buildSummary(items []CheckItem) string {
	failCount, warnCount := 0, 0
	for _, item := range items {
		switch {
		case item.Verdict == VerdictFail && item.Impact == ImpactBlocking:
			failCount++
		case item.Verdict == VerdictWarn:
			warnCount++
		}
	}
	switch {
	case failCount > 0:
		return "发现 " + strconv.Itoa(failCount) + " 个影响联机的问题，解决方法见上方对应项；处理后点「重新诊断」复检。"
	case warnCount > 0:
		return "本机检查通过；" + strconv.Itoa(warnCount) + " 个提示项不影响联机，可按需处理。"
	default:
		return "本机各项检查通过。"
	}
}

// buildMeta 生成报告头（模式/版本/时间/汇总）。
func buildMeta(deps *Deps, items []CheckItem) string {
	pass, warn, fail, skip := 0, 0, 0, 0
	for _, item := range items {
		switch item.Verdict {
		case VerdictPass:
			pass++
		case VerdictWarn:
			warn++
		case VerdictFail:
			fail++
		default:
			skip++
		}
	}
	mode := "经典模式"
	if deps.Mode == ModeExpress {
		mode = "极速模式"
	}
	stamp := deps.now().Format("2006-01-02 15:04:05")
	header := fmt.Sprintf("SoGame 联机诊断报告 · %s · %s", mode, stamp)
	if deps.AppVersion != "" {
		header += " · v" + deps.AppVersion
	}
	if deps.EdgeInfo != "" {
		header += " · " + deps.EdgeInfo
	}
	return fmt.Sprintf("%s（正常 %d · 隐患 %d · 异常 %d · 未检 %d）", header, pass, warn, fail, skip)
}

// ipv4Mask 把 IPv4 掩码为前两段（docs §8.6 脱敏红线：报告可安全分享）。
var ipv4Pattern = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.\d{1,3}\.\d{1,3}\b`)

// maskIPs 把文本中的完整 IPv4 掩码为前两段（100.66.*.*）。
func maskIPs(text string) string {
	return ipv4Pattern.ReplaceAllString(text, "$1.$2.*.*")
}

// RenderText 把报告渲染为可复制的纯文本（分层分组 + 结论 + 脱敏）。
func RenderText(report Report) string {
	var builder strings.Builder
	builder.WriteString(report.Meta)
	builder.WriteString("\n")
	for _, item := range report.Items {
		builder.WriteString("\n")
		builder.WriteString(verdictSymbol(item.Verdict))
		builder.WriteString(" ")
		builder.WriteString(item.Title)
		builder.WriteString("：")
		builder.WriteString(maskIPs(item.Detail))
		if item.Evidence != "" {
			builder.WriteString("\n    证据：")
			builder.WriteString(maskIPs(item.Evidence))
		}
		if item.FixSuggestion != "" {
			builder.WriteString("\n    ")
			builder.WriteString(maskIPs(item.FixSuggestion))
		}
	}
	builder.WriteString("\n\n结论：")
	builder.WriteString(maskIPs(report.Summary))
	return builder.String()
}
