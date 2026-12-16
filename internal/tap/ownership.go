//go:build windows

package tap

import (
	"net/netip"

	"sogame/internal/logger"
	"sogame/internal/nic"
)

// 归属甄别（B-2 修复）：认领一块 TAP 适配器前必须确认它没有被其他
// 软件占用。系统中的 TAP-Windows 实例可能属于 OpenVPN/游侠加速器等
// 软件——盲认领会把对方正在使用的网卡改名并接管配置（10.10.10.x），
// 对方软件随即故障；且当对方软件被卸载时会连带删除被认领的网卡，
// 使 SoGame 的记录失效并引发交叉污染。
//
// 判定采用从严原则：候选卡只要持有"非 link-local 且非游戏网段"的
// IPv4 地址即视为在用、跳过。漏认领的代价只是多创建一块裸卡（无害：
// 无 IP 无路由），抢卡的代价是弄坏其他软件——两害相权取其轻。
// 不做 IP 段启发白名单：启发提高认领率的收益远小于误判抢卡的风险。
var ipv4InfoByLuid = nic.IPv4InfoByLuid

// gamePrefix 是 SoGame 经典模式的虚拟网段（静态 IP 配置目标）。
var gamePrefix = netip.MustParsePrefix("10.10.10.0/24")

// adapterOwnership 是一块 TAP 适配器的归属判定结果。
type adapterOwnership int

const (
	// ownershipClaimable 可认领：裸卡 / 仅 APIPA / 持有游戏网段地址
	//（最后一种即改名丢失的旧 SoGame 卡——正是认领目标）。
	ownershipClaimable adapterOwnership = iota
	// ownershipInUse 被其他软件占用：持有非游戏网段的正式 IPv4 地址，
	// 认领会破坏对方软件，必须跳过。
	ownershipInUse
	// ownershipUnknown 无法判定（IPv4 查询失败）：从严跳过。
	ownershipUnknown
)

// classifyOwnership 判定一块 TAP 适配器的归属。
// luid 为适配器 LUID；classify 是纯判定入口，实际 IPv4 查询经包级
// ipv4InfoByLuid 注入（测试替身用）。
func classifyOwnership(luid uint64) adapterOwnership {
	info, err := ipv4InfoByLuid(luid)
	if err != nil {
		return ownershipUnknown
	}
	for _, addr := range info.IPv4Addrs {
		addr = addr.Unmap()
		if !addr.IsValid() {
			continue
		}
		// 169.254.x.x 是 APIPA（自动私有地址）：未配置/半成品卡的特征，
		// 不构成"在用"证据。
		if addr.IsLinkLocalUnicast() {
			continue
		}
		// 游戏网段地址 = 旧 SoGame 卡（改名丢失/重装后记录失效），
		// 正是认领目标。
		if gamePrefix.Contains(addr) {
			continue
		}
		// 其余任意正式地址都视为其他软件在用。
		return ownershipInUse
	}
	return ownershipClaimable
}

// ownershipText 返回归属判定的人话描述（日志用）。
func (o adapterOwnership) ownershipText() string {
	switch o {
	case ownershipClaimable:
		return "可认领"
	case ownershipInUse:
		return "被其他软件占用"
	default:
		return "无法判定"
	}
}

// shouldSkipForOwnership 报告候选是否应因归属问题被跳过，
// 跳过时记录原因。
func shouldSkipForOwnership(info *nic.Info) bool {
	ownership := classifyOwnership(info.Luid)
	if ownership != ownershipClaimable {
		logger.Debugf("认领甄别：%q（LUID=%d）%s，跳过", info.FriendlyName, info.Luid, ownership.ownershipText())
		return true
	}
	return false
}
