//go:build windows

package civ6

import (
	"fmt"
	"net"
	"net/netip"
	"sort"

	"sogame/internal/logger"
)

// 房主 IPv6 地址枚举（方案 A 信令的"分享码生成"侧）。
//
// 设计要点（2026-12-22 用户经验确认）：Windows 对外通信实际使用
// SLAAC 临时地址（RFC 6724 源地址选择把临时地址排最高优先级），
// 客机连临时地址可达是结构性行为——候选排序必须"临时地址第一"。
// 地址轮换（~24h/前缀变化）经分享码的时效性体现：失效后房主重新
// 生成分享码即可（方案 A 无服务器，无自动信令通道——这是选择 A 时
// 已接受的体验边界）。

// maxHostIPv6Candidates 限制分享码容量与枚举噪音（多前缀/多网卡环境
// 常见 2-6 个候选，超量时截断保留排序最前的）。
const maxHostIPv6Candidates = 4

// EnumerateHostIPv6 枚举本机适合做直连房主的全局 IPv6 候选地址：
//   - 仅全局单播（排除 fe80:: link-local、ULA fc00::/7——后者不可公网路由）；
//   - 临时地址优先（Windows 实际出站源地址）；
//   - 去重 + 稳定排序。
// 完全没有候选时返回错误（无公网 IPv6 的环境，IPv6 直连不可用——
// 调用方据此提示用户改走虚拟网模式）。
func EnumerateHostIPv6() ([]netip.Addr, error) {
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, fmt.Errorf("枚举网络接口失败: %w", err)
	}

	seen := map[netip.Addr]bool{}
	var candidates []netip.Addr
	for _, iface := range interfaces {
		if iface.Flags&net.FlagLoopback != 0 || iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, addr := range addrs {
			prefix, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(prefix.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if !ip.Is6() || ip.Is4In6() ||
				!ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() || ip.IsPrivate() {
				continue
			}
			if seen[ip] {
				continue
			}
			seen[ip] = true
			candidates = append(candidates, ip)
		}
	}

	if len(candidates) == 0 {
		return nil, fmt.Errorf("本机没有公网 IPv6 地址。解决方法：IPv6 直连需要运营商分配 IPv6；不具备时请改用经典/极速虚拟网模式联机")
	}

	// 临时地址优先。Go net 包不暴露 temporary 标志——用接口绑定性
	// PowerShell 查询（Get-NetIPAddress 的 SuffixOrigin=Random 即临时地址）。
	preferTemporary(candidates)

	if len(candidates) > maxHostIPv6Candidates {
		candidates = candidates[:maxHostIPv6Candidates]
	}
	for i, addr := range candidates {
		logger.Debugf("IPv6 房主候选[%d]: %s", i, addr.String())
	}
	return candidates, nil
}

// preferTemporary 把 SuffixOrigin=Random（SLAAC 临时地址）的候选排到
// 最前（原相对顺序保持稳定）。PowerShell 查询失败时保持原序并记录——
// 枚举结果仍可用，只是排序退化为接口序。
func preferTemporary(candidates []netip.Addr) {
	temporary, err := queryTemporaryIPv6Set()
	if err != nil {
		logger.Debugf("临时地址识别不可用（保持接口序）: %v", err)
		return
	}
	if len(temporary) == 0 {
		return
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		return temporary[candidates[i]] && !temporary[candidates[j]]
	})
}

// queryTemporaryIPv6Set 经 PowerShell JSON 通道查询本机 SuffixOrigin=Random
// 的 IPv6 地址集合（临时地址识别；Get-NetIPAddress 是语言无关字段值）。
// PowerShell 的 ConvertTo-Json 对单元素不包数组（输出裸字符串），
// 双形态依次尝试。
func queryTemporaryIPv6Set() (map[netip.Addr]bool, error) {
	const script = `try {
  Get-NetIPAddress -AddressFamily IPv6 -SuffixOrigin Random -ErrorAction Stop |
    Select-Object -ExpandProperty IPAddress |
    ConvertTo-Json -Compress
} catch { Write-Output '[]' }`
	var addresses []string
	if err := runPowerShellJSONQuery(script, &addresses); err != nil {
		var single string
		if singleErr := runPowerShellJSONQuery(script, &single); singleErr != nil {
			return nil, err
		}
		addresses = []string{single}
	}
	set := map[netip.Addr]bool{}
	for _, raw := range addresses {
		if addr, parseErr := netip.ParseAddr(raw); parseErr == nil {
			set[addr.Unmap()] = true
		}
	}
	return set, nil
}
