package app

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"sogame/internal/crockford"
)

// v3 邀请码编解码测试（2026-12-22 标准化）。

// TestEncodeInviteV3RoundTrip：标准数据 → v3 分组码 → 解回逐字段一致，
// 且形态合规（SG- 前缀、4 字符一组、无易混字符）。
func TestEncodeInviteV3RoundTrip(t *testing.T) {
	data := inviteData{
		Community: "community-开黑小队",
		Key:       "0123456789abcdef0123456789abcdef",
		Supernode: "8.148.244.159:10090",
		HostIP:    "10.10.10.42",
	}
	code, err := encodeInvite(data)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	if !strings.HasPrefix(code, "SG-") {
		t.Fatalf("v3 码应以 SG- 开头，got %q", code[:8])
	}
	// 分组规则（与 injciv6 分享码一致）：4 字符一组，尾组可短（无填充）。
	groups := strings.Split(strings.TrimPrefix(code, "SG-"), "-")
	for i, group := range groups {
		if len(group) > 4 {
			t.Fatalf("v3 码组不得超 4 字符，got %q（码 %q）", group, code)
		}
		if i < len(groups)-1 && len(group) != 4 {
			t.Fatalf("v3 码非尾组必须 4 字符，got 组 %q（码 %q）", group, code)
		}
	}
	for _, c := range code {
		if c == 'I' || c == 'L' || c == 'O' || c == 'U' {
			t.Fatalf("v3 码不得含易混字符 %q（码 %q）", c, code)
		}
	}

	decoded, err := decodeInvite(code)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if *decoded != data {
		t.Fatalf("往返不一致:\n got %+v\nwant %+v", *decoded, data)
	}

	// 长度对比：比 v2 短（省略默认节点形态）。
	t.Logf("v3 码（显式节点）: %s（%d 字符）", code, len(code))
}

// TestEncodeInviteV3OmitsDefaultSupernode：默认节点省略编码——码更短，
// 解码后回填当前默认（语义等价：节点废弃由 NormalizeSupernode 迁移兜底）。
func TestEncodeInviteV3OmitsDefaultSupernode(t *testing.T) {
	withDefault := inviteData{
		Community: "community-test",
		Key:       "0123456789abcdef0123456789abcdef",
		Supernode: "8.148.244.159:10090", // == config.DefaultSupernode
		HostIP:    "10.10.10.1",
	}
	codeExplicit, err := encodeInvite(withDefault)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	withCustom := withDefault
	withCustom.Supernode = "1.2.3.4:10090" // 非默认：显式编码
	codeCustom, err := encodeInvite(withCustom)
	if err != nil {
		t.Fatalf("encode custom: %v", err)
	}
	if len(codeCustom) <= len(codeExplicit) {
		t.Fatalf("省略默认节点应显著短于显式节点：默认 %d vs 自定义 %d 字符",
			len(codeExplicit), len(codeCustom))
	}
	t.Logf("v3 码（默认节点省略）: %s（%d 字符；自定义节点 %d 字符）", codeExplicit, len(codeExplicit), len(codeCustom))

	decoded, err := decodeInvite(codeExplicit)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if decoded.Supernode != withDefault.Supernode {
		t.Fatalf("省略形态解码后应回填默认节点 %q，got %q", withDefault.Supernode, decoded.Supernode)
	}
}

// TestDecodeInviteV3HandTypoFixups：手打纠错映射（O→0、I/L→1、U→V）
// 与大小写不敏感。
func TestDecodeInviteV3HandTypoFixups(t *testing.T) {
	data := inviteData{
		Community: "community-team",
		Key:       "00112233445566778899aabbccddeeff",
		Supernode: "8.148.244.159:10090",
		HostIP:    "10.10.10.7",
	}
	code, err := encodeInvite(data)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	// 注入两类易混手误 + 全小写（保留 '-'/空格分隔，模拟用户照抄结构只抄错字形）。
	scrambled := strings.ToLower(code)
	scrambled = strings.NewReplacer("0", "O", "1", "L").Replace(scrambled)
	if _, err := decodeInvite(scrambled); err != nil {
		t.Fatalf("纠错映射失败（用户手打场景）: %v\n原码: %s\n手误: %s", err, code, scrambled)
	}
}

// TestDecodeInviteLegacyFormats：v1（JSON+base64）与 v2（紧凑 base64url）
// 存量码兼容——用户手里的旧码永不过期。
func TestDecodeInviteLegacyFormats(t *testing.T) {
	data := inviteData{
		Community: "community-legacy",
		Key:       "0123456789abcdef0123456789abcdef",
		Supernode: "8.148.244.159:10090",
		HostIP:    "10.10.10.9",
	}

	// v1
	v1, err := encodeInviteV1ForTest(data)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := decodeInvite(v1); err != nil || *decoded != data {
		t.Fatalf("v1 解析失败: %v / %+v", err, decoded)
	}

	// v2
	v2, err := encodeInviteV2ForTest(data)
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := decodeInvite(v2); err != nil || *decoded != data {
		t.Fatalf("v2 解析失败: %v / %+v", err, decoded)
	}
}

// TestDecodeInviteV3RejectsCorruption：篡改任意数据位的码必须被 crc8 拒绝
//（防止用户把抄错的码连进错误的社区/节点）。
func TestDecodeInviteV3RejectsCorruption(t *testing.T) {
	data := inviteData{
		Community: "community-integrity",
		Key:       "0123456789abcdef0123456789abcdef",
		Supernode: "8.148.244.159:10090",
		HostIP:    "10.10.10.3",
	}
	code, err := encodeInvite(data)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}

	// 篡改最后一个数据字符（跳过校验位所在的最后组，改前一组）。
	groups := strings.Split(strings.TrimPrefix(code, "SG-"), "-")
	if len(groups) < 3 {
		t.Fatal("测试码组数不足")
	}
	runes := []rune(groups[len(groups)-2])
	runes[0] = runeShift(runes[0])
	groups[len(groups)-2] = string(runes)
	tampered := "SG-" + strings.Join(groups, "-")
	if _, err := decodeInvite(tampered); err == nil {
		t.Fatal("篡改的码必须被校验拒绝")
	}
}

// runeShift 在 Crockford 字符集内换一个字符（保证篡改后仍是合法字符，
// 测的是 crc 拦截而非字符集拒绝）。
func runeShift(c rune) rune {
	idx := strings.IndexRune(crockford.Alphabet, c)
	if idx < 0 {
		return c
	}
	return rune(crockford.Alphabet[(idx+7)%len(crockford.Alphabet)])
}

// ---- 测试辅助：显式构造 v1/v2（生产端已不再生成 v2，解码兼容需锁定） ----

func encodeInviteV1ForTest(data inviteData) (string, error) {
	jsonBytes, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(jsonBytes), nil
}

func encodeInviteV2ForTest(data inviteData) (string, error) {
	keyBytes, err := hex.DecodeString(data.Key)
	if err != nil {
		return "", err
	}
	inner := strings.TrimPrefix(data.Community, communityPrefix) + "|" +
		base64.RawURLEncoding.EncodeToString(keyBytes) + "|" + data.Supernode + "|" + data.HostIP
	return base64.RawURLEncoding.EncodeToString([]byte(inner)), nil
}
