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
	"syscall"

	"golang.org/x/sys/windows"
)

// HiddenSysProcAttr 返回隐藏子进程控制台窗口的 SysProcAttr。
//
// SoGame 主程序是 windowsgui 子系统：exec 启动控制台程序（powershell/
// ping/netsh/pnputil/tasklist…）时 Windows 会为它分配一个新的控制台
// 窗口——用户会看到随诊断/测速/连接流程反复闪现的黑框。
// 全部系统程序子进程必须挂此属性（CREATE_NO_WINDOW 且不继承父控制台）。
func HiddenSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
}
