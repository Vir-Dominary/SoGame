//go:build windows

package civ6

import (
	"net/netip"
	"strings"
	"testing"
)

// ---- IPv6 分享码（方案 A 信令载体） ----

// TestIPv6ShareCodeRoundTrip：多地址 → SGv6 码 → 解回逐个一致，
// 形态合规（前缀/分组/无易混字符）。
func TestIPv6ShareCodeRoundTrip(t *testing.T) {
	addresses := []netip.Addr{
		netip.MustParseAddr("2408:8456:1234:abcd:1111:2222:3333:4444"), // 临时地址（排序第一）
		netip.MustParseAddr("2408:8456:1234:abcd::1"),                   // 接口固定地址
	}
	code, err := EncodeIPv6ShareCode(addresses)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.HasPrefix(code, "SGv6-") {
		t.Fatalf("应以 SGv6- 开头，got %q", code[:8])
	}
	for _, c := range code {
		if c == 'I' || c == 'L' || c == 'O' || c == 'U' {
			t.Fatalf("不得含易混字符 %q（码 %q）", c, code)
		}
	}
	t.Logf("双地址分享码: %s（%d 字符）", code, len(code))

	decoded, err := DecodeIPv6ShareCode(code)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(decoded) != len(addresses) {
		t.Fatalf("解回数量不一致: %d vs %d", len(decoded), len(addresses))
	}
	for i := range addresses {
		if decoded[i] != addresses[i] {
			t.Errorf("地址[%d]不一致: %s vs %s", i, decoded[i], addresses[i])
		}
	}
}

// TestIPv6ShareCodeICV6Compat：injciv6 v1 码（单地址载荷）兼容解析——
// 生态互通：injciv6 用户发的码直接可用。
func TestIPv6ShareCodeICV6Compat(t *testing.T) {
	// 构造一个 injciv6 v1 载荷：ver=1|family=6|addr(16)|crc8。
	addr := netip.MustParseAddr("240e:1234:5678:9abc:def0:1234:5678:9abc")
	raw := addr.As16()
	payload := []byte{1, 6}
	payload = append(payload, raw[:]...)
	payload = append(payload, crc8OfICV6(payload))
	encoded := crockfordEncode32(payload)
	var builder strings.Builder
	builder.WriteString("ICV6-")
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

	decoded, err := DecodeIPv6ShareCode(builder.String())
	if err != nil {
		t.Fatalf("ICV6 v1 兼容解析失败: %v", err)
	}
	if len(decoded) != 1 || decoded[0] != addr {
		t.Fatalf("v1 解回应为单地址 %s，got %v", addr, decoded)
	}
}

// TestIPv6ShareCodeFixups：手打纠错（O/I/L 替换 + 小写）。
func TestIPv6ShareCodeFixups(t *testing.T) {
	addresses := []netip.Addr{netip.MustParseAddr("2408::1")}
	code, err := EncodeIPv6ShareCode(addresses)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	scrambled := strings.ToLower(strings.NewReplacer("0", "O", "1", "L").Replace(code))
	if _, err := DecodeIPv6ShareCode(scrambled); err != nil {
		t.Fatalf("纠错失败: %v\n原码: %s\n手误: %s", err, code, scrambled)
	}
}

// TestIPv6ShareCodeRejectsCorruption：篡改必被 crc 拒绝。
func TestIPv6ShareCodeRejectsCorruption(t *testing.T) {
	addresses := []netip.Addr{
		netip.MustParseAddr("2408:8456:1234:abcd:1111:2222:3333:4444"),
		netip.MustParseAddr("2408:8456:1234:abcd::2"),
	}
	code, err := EncodeIPv6ShareCode(addresses)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	groups := strings.Split(strings.TrimPrefix(code, "SGv6-"), "-")
	if len(groups) < 3 {
		t.Fatal("测试码组数不足")
	}
	runes := []rune(groups[len(groups)-2])
	idx := strings.IndexRune(crockfordEncode32Alphabet, runes[0])
	runes[0] = rune(crockfordEncode32Alphabet[(idx+7)%len(crockfordEncode32Alphabet)])
	groups[len(groups)-2] = string(runes)
	if _, err := DecodeIPv6ShareCode("SGv6-" + strings.Join(groups, "-")); err == nil {
		t.Fatal("篡改的分享码必须被校验拒绝")
	}
}

// TestIPv6ShareCodeRejectsIPv4Legacy：ICV6 v1 的 family=4 码给明确指引。
func TestIPv6ShareCodeRejectsIPv4Legacy(t *testing.T) {
	payload := []byte{1, 4, 192, 168, 1, 100}
	payload = append(payload, crc8OfICV6(payload))
	code := "ICV6-" + crockfordEncode32(payload)
	if _, err := DecodeIPv6ShareCode(code); err == nil || !strings.Contains(err.Error(), "IPv4") {
		t.Fatalf("family=4 应给 IPv4 指引，got %v", err)
	}
}

// ---- 房主地址枚举（真机验证，本机无公网 IPv6 时跳过） ----

// TestEnumerateHostIPv6：真机枚举——有公网 IPv6 时候选全部合法
//（全局单播/非 ULA/非 link-local），数量封顶。
func TestEnumerateHostIPv6(t *testing.T) {
	candidates, err := EnumerateHostIPv6()
	if err != nil {
		t.Skipf("本机无公网 IPv6（%v）——IPv6 直连在该环境不可用", err)
	}
	if len(candidates) == 0 || len(candidates) > maxHostIPv6Candidates {
		t.Fatalf("候选数量异常: %d", len(candidates))
	}
	for i, addr := range candidates {
		addr = addr.Unmap()
		if !addr.IsGlobalUnicast() || addr.IsLinkLocalUnicast() || addr.IsPrivate() || addr.Is4In6() {
			t.Errorf("候选[%d] %s 不合格（须全局单播非 ULA 非 link-local）", i, addr)
		}
	}
	t.Logf("本机候选: %v", candidates)

	// 枚举结果应能直接生成分享码（信令链路最小闭环）。
	if _, err := EncodeIPv6ShareCode(candidates); err != nil {
		t.Fatalf("候选无法生成分享码: %v", err)
	}
}

// ---- 测试辅助（ICV6 v1 载荷构造用的本地小份底座——模拟外部产物的格式） ----

func crc8OfICV6(data []byte) byte {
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

const crockfordEncode32Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

func crockfordEncode32(data []byte) string {
	var builder strings.Builder
	var buf uint32
	bits := 0
	for _, b := range data {
		buf = buf<<8 | uint32(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			builder.WriteByte(crockfordEncode32Alphabet[(buf>>uint(bits))&0x1F])
		}
	}
	if bits > 0 {
		builder.WriteByte(crockfordEncode32Alphabet[(buf<<uint(5-bits))&0x1F])
	}
	return builder.String()
}
