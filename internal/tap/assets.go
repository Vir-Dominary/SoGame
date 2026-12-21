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
	"os"
	"path/filepath"
)

// driverINFName 是 TAP-Windows 驱动安装使用的 INF 文件名。
// OemVista.inf 是 Windows Vista 及以后版本（64 位）的现代 INF 格式。
const driverINFName = "OemVista.inf"

// driverSubDir 是存放架构相关驱动文件的子目录。
const driverSubDir = "amd64"

// FindDriverDir 查找 TAP 驱动文件所在目录。
// 返回的目录直接包含 OemVista.inf 以及 tap0901.cat/tap0901.sys。
func FindDriverDir(baseDir, wd string) (string, error) {
	candidates := []string{
		filepath.Join(baseDir, "tap"),                          // 生产安装: {app}/tap/amd64
		filepath.Join(baseDir, "installer", "tap"),             // 项目根直接运行
		filepath.Join(baseDir, "..", "installer", "tap"),       // build/bin -> build/installer/tap
		filepath.Join(baseDir, "..", "..", "installer", "tap"), // 开发环境: build/bin -> 项目根/installer/tap
	}
	if wd != "" && wd != baseDir {
		candidates = append(candidates,
			filepath.Join(wd, "tap"),
			filepath.Join(wd, "installer", "tap"),
		)
	}

	for _, p := range candidates {
		abs, _ := filepath.Abs(p)
		driverDir := filepath.Join(abs, driverSubDir)
		if _, err := os.Stat(filepath.Join(driverDir, driverINFName)); err == nil {
			return driverDir, nil
		}
	}
	return "", fmt.Errorf("未找到 TAP 驱动文件目录 (%s/%s)", driverSubDir, driverINFName)
}
