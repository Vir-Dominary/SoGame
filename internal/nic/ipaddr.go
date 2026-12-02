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

package nic

import (
	"fmt"
	"net/netip"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ipAdapterDHCPEnabled 是 IP_ADAPTER_ADDRESSES.Flags 的 DHCP 位
//（MSDN IP_ADAPTER_DHCP_ENABLED；x/sys 未映射，值稳定）。
const ipAdapterDHCPEnabled = 0x0004

// AdapterIPInfo 是一块网卡的 IPv4 配置快照（诊断 A 组检查的数据源）。
type AdapterIPInfo struct {
	// IPv4Addrs 是该适配器上全部单播 IPv4 地址。
	IPv4Addrs []netip.Addr
	// DHCPEnabled 表示该适配器是否启用了 IPv4 DHCP
	//（诊断 A5：DHCP 残余提示——连接流程使用静态配置，DHCP 启用
	// 且地址来自 DHCP 说明配置被外部篡改或流程未完成）。
	DHCPEnabled bool
}

// IPv4InfoByLuid 返回指定 LUID 适配器的 IPv4 配置。
// luid 不存在时返回 ErrNotFound。
func IPv4InfoByLuid(luid uint64) (AdapterIPInfo, error) {
	buf, first, err := adapterAddresses()
	if err != nil {
		return AdapterIPInfo{}, err
	}
	defer runtime.KeepAlive(buf)

	for adapter := first; adapter != nil; adapter = adapter.Next {
		if adapter.Luid != luid {
			continue
		}
		info := AdapterIPInfo{DHCPEnabled: adapter.Flags&ipAdapterDHCPEnabled != 0}
		for ua := adapter.FirstUnicastAddress; ua != nil; ua = ua.Next {
			if family(ua) != windows.AF_INET {
				continue
			}
			addr, ok := sockaddrIPv4(ua)
			if !ok {
				continue
			}
			info.IPv4Addrs = append(info.IPv4Addrs, addr)
		}
		return info, nil
	}
	return AdapterIPInfo{}, fmt.Errorf("%w: luid=%d", ErrNotFound, luid)
}

// family 返回 unicast address 条目的地址族（跨平台安全的读法）。
func family(ua *windows.IpAdapterUnicastAddress) uint16 {
	return *(*uint16)(unsafe.Pointer(ua.Address.Sockaddr))
}

// sockaddrIPv4 从 sockaddr 存储中解出 IPv4 地址。
func sockaddrIPv4(ua *windows.IpAdapterUnicastAddress) (netip.Addr, bool) {
	// sockaddr_in 布局：family(2) + port(2) + addr(4)。
	if ua.Length < 8 {
		return netip.Addr{}, false
	}
	raw := (*[8]byte)(unsafe.Pointer(ua.Address.Sockaddr))
	return netip.AddrFrom4([4]byte{raw[4], raw[5], raw[6], raw[7]}), true
}
