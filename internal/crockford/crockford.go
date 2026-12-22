// Package crockford 提供 SoGame 全部"手打码"共享的编码底座：
// Crockford Base32 + 纠错映射 + CRC-8。
//
// 使用方：经典模式邀请码 v3（webui/invite_codec.go）、IPv6 分享码
// （plugins/civ6/sharecode.go）；与 injciv6 的 netx/sharecode.go 保持
// 字节级一致（同一项目族的码手打体验统一）。
//
// 字符集剔除 I/L/O/U 易混字符；解码端经 Fixup 纠错（O→0、I/L→1、U→V）
// 后进入严格解码。分组与前后缀由调用方自理——本包只管字节流。
package crockford

import (
	"fmt"
	"strings"
)

// Alphabet 是 Crockford Base32 字符集（32 字符，5 bit/字符）。
const Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// Fixup 是手打纠错映射（解码前应用：O→0、I/L→1、U→V）。
var Fixup = strings.NewReplacer("O", "0", "I", "1", "L", "1", "U", "V")

// Encode 把字节流编码为 Crockford Base32 字符串（MSB 先行，无填充）。
func Encode(data []byte) string {
	var builder strings.Builder
	var buf uint32
	bits := 0
	for _, b := range data {
		buf = buf<<8 | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			builder.WriteByte(Alphabet[(buf>>uint(bits))&0x1F])
		}
	}
	if bits > 0 {
		builder.WriteByte(Alphabet[(buf<<uint(5-bits))&0x1F])
	}
	return builder.String()
}

// Decode 解码 Crockford Base32 字符串（输入须已经过 Fixup 纠错与
// 分隔符剥离；非法字符报错）。
func Decode(s string) ([]byte, error) {
	var out []byte
	var buf uint32
	bits := 0
	for _, c := range s {
		idx := strings.IndexRune(Alphabet, c)
		if idx < 0 {
			return nil, fmt.Errorf("包含非法字符 %q", c)
		}
		buf = buf<<5 | uint32(idx)
		bits += 5
		if bits >= 8 {
			bits -= 8
			out = append(out, byte(buf>>uint(bits)))
		}
	}
	return out, nil
}

// CRC8 是校验多项式 0x07 的 CRC-8（与 injciv6 分享码一致）。
func CRC8(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for i := 0; i < 8; i++ {
			if crc&0x80 != 0 {
				crc = crc<<1 ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
