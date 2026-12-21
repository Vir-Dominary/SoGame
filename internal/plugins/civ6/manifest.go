//go:build windows

package civ6

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// runtimeManifest 是 injciv6 v0.4.0 随包运行时的完整性清单（文件名 → SHA256）。
//
// 红线（AGENTS.md"外部产物先校验哈希再执行"）：运行时里的 hookdll64.dll
// 会被注入文明6 进程并在其内打 2 字节引擎热补丁——损坏/被篡改的产物绝不能
// 进入执行链。injciv6 自身的六道闸门保护"找不到/不唯一不出手"，本清单在
// SoGame 侧再保证"进入注入器之前产物字节与构建时一致"。
//
// 版本：injciv6 v0.4.0（commit e005aa7，MinGW x86_64-w64-mingw32-g++ 构建）。
// 升级运行时后必须重新计算并更新本清单（脚本：Get-FileHash <文件> -Algorithm SHA256）。
var runtimeManifest = map[string]string{
	"hookdll64.dll":  "f336e8dddc50c84e7c18c6e9b328f7092fe6f29115c72396c2f53c83677e47db",
	"injciv6.exe":    "a91541003eb1cba478d21491c6ed89c5ee4033d8094d343e8e6e0640c2a0b847",
	"civ6remove.exe": "d6fdb29637d9d2bd03699c71f51c98aefa0967b820d2be9791234b0bd2988e4a",
	"injector64.exe": "129ad253415e8dafedac1b222a3d1740fe3346a9cd836c7b232477098f3634d2",
}

// VerifyRuntime 校验运行时目录内全部清单文件的 SHA256。
// 文件缺失或哈希不符返回人话错误（含文件名），调用方据此拒绝注入。
func VerifyRuntime(dir string) error {
	for name, want := range runtimeManifest {
		if want == "" || len(want) != sha256.Size*2 {
			continue // 清单项未填写时跳过（构建期填齐）
		}
		path := filepath.Join(dir, name)
		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("运行时文件缺失：%s（安装可能不完整，请重新安装 SoGame）", name)
		}
		hasher := sha256.New()
		_, copyErr := io.Copy(hasher, f)
		f.Close()
		if copyErr != nil {
			return fmt.Errorf("读取运行时文件失败：%s（%v）", name, copyErr)
		}
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			return fmt.Errorf("运行时文件校验失败：%s（可能被安全软件改动或版本不符，请重新安装 SoGame）", name)
		}
	}
	return nil
}
