//go:build windows

package civ6

import (
	"fmt"
	"net/netip"
	"strings"

	"sogame/internal/crockford"
)

// IPv6 分享码（方案 A 信令载体，2026-12-22 拍板）。
//
// 生成：SGv6-XXXX-XXXX-...（v2 载荷：多候选地址，临时地址优先排序编码）
// 解析：兼容两种前缀——
//   SGv6-  SoGame v2（本包生成：多地址，客机按序试连）
//   ICV6-  injciv6 v1（单地址，生态互通：injciv6 用户发的码直接可用）
//
// 字符集/纠错/crc8/分组与经典邀请码 v3 及 injciv6 sharecode 完全一致：
// 同一项目族内所有码的手打体验统一。

// ipv6ShareCodePrefixes 是解析端接受的合法前缀（生成端只产出 SGv6-）。
var ipv6ShareCodePrefixes = []string{"SGV6-", "ICV6-"}

const ipv6ShareCodeVersion = byte(2)

// EncodeIPv6ShareCode 把房主候选地址数组编码为 SGv6 分享码。
// 至少 1 个候选；最多 maxHostIPv6Candidates 个（超量由枚举端截断）。
func EncodeIPv6ShareCode(addresses []netip.Addr) (string, error) {
	if len(addresses) == 0 {
		return "", fmt.Errorf("没有可编码的 IPv6 地址")
	}

	payload := []byte{ipv6ShareCodeVersion, byte(len(addresses))}
	for _, addr := range addresses {
		addr = addr.Unmap().WithZone("")
		if !addr.Is6() || addr.Is4In6() {
			return "", fmt.Errorf("地址 %s 不是合法 IPv6", addr)
		}
		raw := addr.As16()
		payload = append(payload, raw[:]...)
	}
	payload = append(payload, crockford.CRC8(payload))

	encoded := crockford.Encode(payload)
	var builder strings.Builder
	builder.WriteString("SGv6-")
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

// DecodeIPv6ShareCode 解析 IPv6 分享码（SGv6/ICV6 双前缀兼容）。
// 返回按房主排序（临时地址优先）的候选数组。
func DecodeIPv6ShareCode(code string) ([]netip.Addr, error) {
	s := strings.ToUpper(strings.TrimSpace(code))
	var prefix string
	for _, candidate := range ipv6ShareCodePrefixes {
		if strings.HasPrefix(s, candidate) {
			prefix = candidate
			break
		}
	}
	if prefix == "" {
		return nil, fmt.Errorf("不是有效的 IPv6 分享码（应以 SGv6- 或 ICV6- 开头）")
	}

	s = crockford.Fixup.Replace(strings.ReplaceAll(s[len(prefix):], "-", ""))
	if len(s) == 0 {
		return nil, fmt.Errorf("分享码内容为空")
	}
	payload, err := crockford.Decode(s)
	if err != nil {
		return nil, fmt.Errorf("分享码有误：%v", err)
	}

	switch payload[0] {
	case ipv6ShareCodeVersion:
		return decodeIPv6ShareV2Payload(payload)
	case 1:
		// injciv6 v1 载荷：ver(1)|family(1)|addr(4/16)|crc8(1)
		return decodeIPv6ShareV1Payload(payload)
	default:
		return nil, fmt.Errorf("分享码版本不兼容，请双方升级到同一版本")
	}
}

// decodeIPv6ShareV2Payload：ver=2|count|addr×16|crc8。
func decodeIPv6ShareV2Payload(payload []byte) ([]netip.Addr, error) {
	if len(payload) < 3 { // ver+count+crc 最小
		return nil, fmt.Errorf("分享码太短，可能没有复制完整")
	}
	body := payload[:len(payload)-1]
	if crockford.CRC8(body) != payload[len(payload)-1] {
		return nil, fmt.Errorf("分享码校验失败，可能抄错了某个字符，请直接复制粘贴")
	}
	count := int(body[1])
	if count == 0 || count > maxHostIPv6Candidates {
		return nil, fmt.Errorf("分享码内容损坏")
	}
	if len(body) < 2+count*16 {
		return nil, fmt.Errorf("分享码地址不完整")
	}
	addresses := make([]netip.Addr, 0, count)
	for i := 0; i < count; i++ {
		var raw [16]byte
		copy(raw[:], body[2+i*16:2+(i+1)*16])
		addresses = append(addresses, netip.AddrFrom16(raw))
	}
	return addresses, nil
}

// decodeIPv6ShareV1Payload：兼容 injciv6 的 v1 单地址载荷。
func decodeIPv6ShareV1Payload(payload []byte) ([]netip.Addr, error) {
	if len(payload) < 3 {
		return nil, fmt.Errorf("分享码太短")
	}
	switch payload[1] {
	case 6:
		if len(payload) < 2+16+1 {
			return nil, fmt.Errorf("分享码不完整，请重新复制")
		}
		body := payload[:2+16]
		if crockford.CRC8(body) != payload[2+16] {
			return nil, fmt.Errorf("分享码校验失败，可能抄错了某个字符")
		}
		var raw [16]byte
		copy(raw[:], payload[2:18])
		return []netip.Addr{netip.AddrFrom16(raw)}, nil
	case 4:
		// IPv4 地址的 ICV6 码：非 IPv6 直连语义，返回空并提示。
		return nil, fmt.Errorf("这是 IPv4 分享码——IPv6 直连模式只接受 IPv6 地址码")
	default:
		return nil, fmt.Errorf("分享码内容损坏")
	}
}
