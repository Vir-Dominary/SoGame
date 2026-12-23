//go:build windows

package civ6

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// configFileName 是 injciv6 v0.4.0 的配置文件名（json，version=2）。
// 旧版 txt 单行格式不再生成（运行时随包分发、版本自控，直接 json）。
const configFileName = "injciv6-config.json"

// injciv6 角色与模式枚举（inc/injciv6_ipc.h ICV6Role / ICV6Mode）。
const (
	icv6RoleClient = 0 // ICV6_ROLE_CLIENT
	icv6RoleHost   = 1 // ICV6_ROLE_HOST

	icv6ModeIPv6 = 1 // ICV6_MODE_IPV6：公网 IPv6 直连（方案 A 第三入口）
	icv6ModeIPv4 = 2 // ICV6_MODE_IPV4：SoGame 虚拟网是 IPv4 单播场景
)

// RuntimeConfig 是写入游戏目录的 injciv6-config.json 结构。
// 字段名与 inc/icv6_config.h 的 Config 一一对应（解析器 key 见
// src/icv6_config.cpp:227-249，大小写敏感）。
type RuntimeConfig struct {
	Version             int    `json:"version"`
	Role                int    `json:"role"`
	Mode                int    `json:"mode"`
	HostAddress         string `json:"host_address"`
	HostPort            int    `json:"host_port"`
	GamePort            int    `json:"game_port"`
	EnableP2P           bool   `json:"enable_p2p"`
	EnableEnginePatch   bool   `json:"enable_engine_patch"`
	VlanBroadcastFanout bool   `json:"vlan_broadcast_fanout"`
	ConfigSeq           uint32 `json:"config_seq"`
}

// 引擎端口默认值（icv6_config.h Config 的字段默认值）。
const (
	icv6DefaultPort = 62056
)

// BuildRuntimeConfig 按会话角色生成配置。
//
// 房主（IsHost）：role=HOST、host_address 留空——本次注入的意义是吃
// 引擎防卡死补丁（Bug 1 的坏队列在房主进程内，房主不注入则 4 人加入
// 卡死依旧，见 docs/CIV6_ENGINE_PATCH_INTEGRATION.md §4.2）。
// 客机：role=CLIENT、host_address=房主虚拟 IP（游戏发现单播目标）。
func BuildRuntimeConfig(sessionHostIP string, isHost bool) RuntimeConfig {
	config := RuntimeConfig{
		Version:             2,
		Mode:                icv6ModeIPv4,
		HostPort:            icv6DefaultPort,
		GamePort:            icv6DefaultPort,
		EnableP2P:           true,
		EnableEnginePatch:   true,
		VlanBroadcastFanout: true, // 虚网多网卡定向广播扇出，兼容经典/极速两种 overlay
		ConfigSeq:           uint32(time.Now().Unix()), // 单调递增：DLL 热更新检测依据
	}
	if isHost {
		config.Role = icv6RoleHost
	} else {
		config.Role = icv6RoleClient
		config.HostAddress = sessionHostIP
	}
	return config
}

// BuildIPv6RuntimeConfig 生成 IPv6 直连会话形态的配置（方案 A，mode:1）。
//
// 房主：host_address 填 "::0"（injciv6 Readme:109 惯例——服务端注入
// 时地址字段无实义但建议显式 ::0）；vlan_broadcast_fanout 关闭
//（该开关服务于 IPv4 虚网多网卡扇出，IPv6 直连无虚网）。
// 客机：host_address=预检选定的房主 IPv6。
func BuildIPv6RuntimeConfig(hostAddress string, isHost bool) RuntimeConfig {
	config := RuntimeConfig{
		Version:           2,
		Mode:              icv6ModeIPv6,
		HostPort:          icv6DefaultPort,
		GamePort:          icv6DefaultPort,
		EnableP2P:         true,
		EnableEnginePatch: true,
		ConfigSeq:         uint32(time.Now().Unix()),
	}
	if isHost {
		config.Role = icv6RoleHost
		config.HostAddress = "::0"
	} else {
		config.Role = icv6RoleClient
		config.HostAddress = hostAddress
	}
	return config
}

// writeRuntimeConfig 把配置序列化为 json 写入游戏目录。
func writeRuntimeConfig(gameDir string, config RuntimeConfig) (string, error) {
	if err := validateConfig(config); err != nil {
		return "", err
	}
	payload, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return "", fmt.Errorf("生成配置失败: %w", err)
	}
	path := filepath.Join(gameDir, configFileName)
	if err := os.WriteFile(path, append(payload, '\n'), 0o644); err != nil {
		return "", fmt.Errorf("写入配置文件失败: %w", err)
	}
	return path, nil
}

// validateConfig 落盘前校验（非法输入不写盘，设计 §7.1 A1）。
func validateConfig(config RuntimeConfig) error {
	if config.Role != icv6RoleClient && config.Role != icv6RoleHost {
		return fmt.Errorf("无效的注入角色: %d", config.Role)
	}
	if config.Role == icv6RoleClient && config.HostAddress == "" {
		return fmt.Errorf("客机注入缺少房主地址")
	}
	return nil
}
