package app

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
)

// 经典模式邀请码 v3：分组式紧凑格式（2026-12-22 标准化）。
//
// 形态：SG-XXXX-XXXX-XXXX-...（Crockford Base32，4 字符一组，全大写）
// 生成条件：标准 "community-" 前缀 + hex 密钥；否则回退 v1/v2。
//
// 对旧格式的改进（用户反馈"太长且不规则"）：
//   - v1：JSON+base64（~180 字符）；v2：整串 base64url（~78 字符）
//     —— 二者均无分组、含易混字符（0/O、1/I/l）、无校验，不可手打；
//   - v3：二进制载荷压缩（密钥 hex 32 字符→16 字节、IPv4 点分→4 字节）
//     + 分组 + Crockford 纠错 + crc8。默认节点省略形态约 59 字符（12 组）。
//
// 字符集与编码风格与 injciv6 分享码（netx/sharecode.go）保持一致：
// 同一项目族内两套码的手打体验与纠错规则统一。

// v3 前缀与版本。
const (
	inviteV3Prefix    = "SG-"
	inviteV3Version   = byte(3)
	inviteKeyRawSize  = 16 // 社区密钥固定 16 字节（生成端 rand 16B → hex 32 字符）
	communityMaxBytes = 64 // community_short 长度上限（防越界分配）
	supernodeMaxBytes = 64 // supernode 长度上限
)

// crockfordAlphabet 是 Crockford Base32 字符集：剔除 I/L/O/U 易混字符。
const crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// crockfordFixup 是手打纠错映射（与 injciv6 分享码一致：O→0、I/L→1、U→V）。
var crockfordFixup = strings.NewReplacer("O", "0", "I", "1", "L", "1", "U", "V")

// encodeInviteV3 将邀请数据编码为 v3 分组格式。
// supernode 等于默认节点时省略（bit0=0，加入方跟随当前默认；
// 节点废弃场景由 NormalizeSupernode 迁移机制兜底，语义等价）。
func encodeInviteV3(data inviteData, defaultSupernode string) (string, error) {
	if !strings.HasPrefix(data.Community, communityPrefix) {
		return "", fmt.Errorf("v3 需要标准社区名前缀")
	}
	keyBytes, err := hex.DecodeString(data.Key)
	if err != nil || len(keyBytes) != inviteKeyRawSize {
		return "", fmt.Errorf("v3 密钥须为 16 字节 hex")
	}

	short := data.Community[len(communityPrefix):]
	if len(short) == 0 || len(short) > communityMaxBytes {
		return "", fmt.Errorf("社区名长度超限")
	}

	var flags byte
	supernode := data.Supernode
	if supernode != "" && supernode != defaultSupernode {
		flags |= 1 << 0
	} else {
		supernode = "" // 默认节点省略编码
	}
	if data.HostIP != "" {
		flags |= 1 << 1
	}

	payload := []byte{inviteV3Version, flags, byte(len(short))}
	payload = append(payload, short...)
	payload = append(payload, keyBytes...)
	if supernode != "" {
		if len(supernode) > supernodeMaxBytes {
			return "", fmt.Errorf("节点地址长度超限")
		}
		payload = append(payload, byte(len(supernode)))
		payload = append(payload, supernode...)
	}
	if data.HostIP != "" {
		addr, addrErr := netip.ParseAddr(data.HostIP)
		if addrErr != nil || !addr.Is4() {
			return "", fmt.Errorf("v3 需要合法 IPv4 房主地址")
		}
		addrBytes := addr.As4()
		payload = append(payload, addrBytes[:]...)
	}
	payload = append(payload, crc8(payload))

	encoded := crockfordEncode(payload)
	var builder strings.Builder
	builder.WriteString(inviteV3Prefix)
	for i := 0; i < len(encoded); i += 4 {
		if i > 0 {
			builder.WriteByte('-')
		}
		end := i + 4
		if end > len(encoded) {
			end = len(encoded)
		}
		builder.WriteString(encoded[i:end])
	}
	return builder.String(), nil
}

// decodeInviteV3 解析 SG- 前缀的 v3 邀请码。
// supernode 省略形态返回空串（调用方跟随默认节点）。
func decodeInviteV3(code string) (*inviteData, error) {
	s := strings.ToUpper(strings.TrimSpace(code))
	if !strings.HasPrefix(s, inviteV3Prefix) {
		return nil, fmt.Errorf("v3 邀请码应以 SG- 开头")
	}
	s = crockfordFixup.Replace(strings.ReplaceAll(s[len(inviteV3Prefix):], "-", ""))
	if len(s) == 0 {
		return nil, fmt.Errorf("邀请码内容为空")
	}

	payload, err := crockfordDecode(s)
	if err != nil {
		return nil, fmt.Errorf("邀请码有误：%v", err)
	}
	if len(payload) < 3+inviteKeyRawSize+1 { // ver+flags+len + key + crc 的最小省略形态
		return nil, fmt.Errorf("邀请码太短，可能没有复制完整")
	}
	if payload[0] != inviteV3Version {
		return nil, fmt.Errorf("邀请码版本不兼容（%d），请双方升级到同一版本", payload[0])
	}
	body := payload[:len(payload)-1]
	if crc8(body) != payload[len(payload)-1] {
		return nil, fmt.Errorf("邀请码校验失败，可能抄错了某个字符，请直接复制粘贴")
	}

	flags := body[1]
	shortLen := int(body[2])
	if shortLen == 0 || shortLen > communityMaxBytes || 3+shortLen+inviteKeyRawSize > len(body) {
		return nil, fmt.Errorf("邀请码内容损坏")
	}
	short := string(body[3 : 3+shortLen])

	offset := 3 + shortLen
	if offset+inviteKeyRawSize > len(body) {
		return nil, fmt.Errorf("邀请码密钥不完整")
	}
	key := hex.EncodeToString(body[offset : offset+inviteKeyRawSize])
	offset += inviteKeyRawSize

	data := &inviteData{
		Community: communityPrefix + short,
		Key:       key,
	}
	if flags&(1<<0) != 0 {
		if offset >= len(body) {
			return nil, fmt.Errorf("邀请码节点信息不完整")
		}
		nodeLen := int(body[offset])
		offset++
		if nodeLen == 0 || nodeLen > supernodeMaxBytes || offset+nodeLen > len(body) {
			return nil, fmt.Errorf("邀请码节点信息损坏")
		}
		data.Supernode = string(body[offset : offset+nodeLen])
		offset += nodeLen
	}
	if flags&(1<<1) != 0 {
		if offset+4 > len(body) {
			return nil, fmt.Errorf("邀请码房主地址不完整")
		}
		data.HostIP = netip.AddrFrom4([4]byte{body[offset], body[offset+1], body[offset+2], body[offset+3]}).String()
	}
	return data, nil
}

// crockfordEncode 是 Crockford Base32 编码（5 bit 一字符，MSB 先行）。
func crockfordEncode(data []byte) string {
	var builder strings.Builder
	var buf uint32
	bits := 0
	for _, b := range data {
		buf = buf<<8 | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			builder.WriteByte(crockfordAlphabet[(buf>>uint(bits))&0x1F])
		}
	}
	if bits > 0 {
		builder.WriteByte(crockfordAlphabet[(buf<<uint(5-bits))&0x1F])
	}
	return builder.String()
}

// crockfordDecode 是 Crockford Base32 解码（输入须已过纠错映射）。
func crockfordDecode(s string) ([]byte, error) {
	var out []byte
	var buf uint32
	bits := 0
	for _, c := range s {
		idx := strings.IndexRune(crockfordAlphabet, c)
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

// crc8（poly 0x07，与 injciv6 分享码一致）。
func crc8(data []byte) byte {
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
