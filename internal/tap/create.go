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

package tap

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"sogame/internal/logger"
	"sogame/internal/nic"
)

func ListWindowsAdapters() ([]nic.Info, error) {
	list, err := nic.List()
	if err != nil {
		return nil, err
	}

	var taps []nic.Info
	for _, info := range list {
		if info.IsFilterInterface {
			continue
		}
		if IsWindowsDescription(info.Description) {
			taps = append(taps, info)
		}
	}
	return taps, nil
}

// FindNewWindowsAdapter 在 after 快照中找出 before 不存在的新建 TAP-Windows
// 适配器，返回全部候选（1 个或多个都是正常状态）。
//
// F-5（根治“新建 tap-windows 适配器不唯一”死循环）：多候选不再是错误——
// 上次安装中断/进程强杀/杀软拦截残留的 ghost 设备会让差分看到多个候选，
// 原实现在此报错终止且不清理，导致此后每次重连都重复同一路径（永久死循环，
// 用户只能手动删卡+手动改名）。现在多候选交由 ClaimNewAdapter 甄别认领。
//
// 防御性过滤 IsFilterInterface：正常情况下 ListWindowsAdapters 已排除
// 过滤 miniport，此处兜底防止上游过滤失效时 cFosSpeed 等被选为候选。
func FindNewWindowsAdapter(before, after []nic.Info) ([]nic.Info, error) {
	seen := make(map[uint64]bool, len(before))
	for _, info := range before {
		seen[info.Luid] = true
	}

	var candidates []nic.Info
	for _, info := range after {
		if seen[info.Luid] || info.IsFilterInterface || !IsWindowsDescription(info.Description) {
			continue
		}
		candidates = append(candidates, info)
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("未找到新建的 TAP-Windows 适配器")
	}
	return candidates, nil
}

// ClaimNewAdapter 从新建候选中认领一块作为 SoGame 专属适配器并改名为
// newName，返回更新后的适配器信息。
//
// 多候选场景（ghost 残留 + 真新建）的处理策略：
//   - 按 PnP 稳定性排序：OperStatus/AdminStatus 均 up 的优先（真新建，
//     枚举已完成），未稳定者靠后（ghost/半成品）；
//   - 归属甄别（ownership.go）：其他软件在用/无法判定的候选跳过；
//   - 逐块尝试改名（renameWithRetry 吸收 PnP 未就绪窗口）+ 验证生效，
//     第一个成功者即锁定——改名互斥保证不会重复认领；
//   - 全部失败才报错（列出跳过原因，用户不再需要手动删卡/改名）。
//
// 不删除落选候选（无法判定归属，删除可能弄坏其他软件）：残留 ghost 由
// 下次诊断/设备管理器提示清理。
func ClaimNewAdapter(candidates []nic.Info, newName string, timeout time.Duration) (*nic.Info, error) {
	target := strings.TrimSpace(newName)
	if target == "" {
		return nil, fmt.Errorf("adapter name is empty")
	}

	ordered := make([]nic.Info, len(candidates))
	copy(ordered, candidates)
	sort.SliceStable(ordered, func(i, j int) bool {
		return claimPriority(ordered[i]) < claimPriority(ordered[j])
	})

	var skipped []string
	for i := range ordered {
		info := &ordered[i]
		if info.IsFilterInterface {
			continue
		}
		if shouldSkipForOwnership(info) {
			skipped = append(skipped, fmt.Sprintf("%s(归属跳过)", info.FriendlyName))
			continue
		}
		if err := renameWithRetry(info.Luid, target, 3, 2*time.Second); err != nil {
			logger.Warnf("认领候选 %q 改名失败，尝试下一个: %v", info.FriendlyName, err)
			skipped = append(skipped, fmt.Sprintf("%s(改名失败)", info.FriendlyName))
			continue
		}
		if err := waitFriendlyName(target, timeout); err != nil {
			if rollbackErr := renameConnection(info.Luid, info.FriendlyName); rollbackErr != nil {
				logger.Warnf("认领 %q 验证超时且回滚失败（%v）：下次连接将重新收敛", info.FriendlyName, rollbackErr)
			}
			skipped = append(skipped, fmt.Sprintf("%s(验证超时)", info.FriendlyName))
			continue
		}
		logger.Infof("已从 %d 个新建候选中认领 %q（LUID=%d）并命名为 %q", len(candidates), info.FriendlyName, info.Luid, target)
		info.FriendlyName = target
		return info, nil
	}

	if len(skipped) > 0 {
		return nil, fmt.Errorf("认领新建 TAP 适配器失败，全部候选不可用（跳过: %v）", skipped)
	}
	return nil, fmt.Errorf("认领新建 TAP 适配器失败：无可用候选")
}

// claimPriority 返回认领优先级（小者优先）：
// 0 = Oper/Admin 均稳定（枚举完成的健康新实例）；
// 1 = 仅 Admin 启用（枚举进行中）；
// 2 = 其余（ghost/半成品，最后尝试）。
func claimPriority(info nic.Info) int {
	switch {
	case info.OperStatus == 1 && info.AdminStatus == 1:
		return 0
	case info.AdminStatus == 1:
		return 1
	default:
		return 2
	}
}

func RenameAdapter(luid uint64, newName string) error {
	return renameConnection(luid, newName)
}
