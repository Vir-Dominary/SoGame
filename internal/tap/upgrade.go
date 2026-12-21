//go:build windows

package tap

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"sogame/internal/logger"
	"sogame/internal/syspath"

	"golang.org/x/sys/windows"
)

// driverInstallTimeout 是 pnputil 驱动安装的预算（B-4）。
const driverInstallTimeout = 90 * time.Second

// RemoveOwnedAdapter 移除 SoGame 记忆 GUID 对应的 TAP-Windows 适配器实例，
// 用于驱动升级流程中解绑自己设备上的旧驱动。
//
// 红线（B-1 修复）：绝不移除非 SoGame 的 TAP 设备。系统中的其他 tap0901
// 实例可能属于 OpenVPN/游侠加速器等软件——"升级自己的驱动"没有任何理由
// 拔掉别人的网卡；原 RemoveAllTapAdapters 会在用户点一次"升级"后把全机
// TAP 网卡全部移除，其他软件立即断联且无法自愈。
//
// 无记忆记录、或记录的 GUID 与现存设备均不匹配时为 no-op
//（调用方随后创建新实例，残留判定交由连接流程的差分/认领逻辑处理）。
func RemoveOwnedAdapter() error {
	known, err := LoadKnownAdapter()
	if err != nil {
		return fmt.Errorf("读取 SoGame 网卡记录失败: %w", err)
	}
	if known == nil || known.NetCfgInstanceID == "" {
		logger.Infof("无 SoGame 网卡记录，升级流程跳过设备移除")
		return nil
	}
	target := normalizeNetCfgIDForMatch(known.NetCfgInstanceID)
	if target == "" {
		logger.Infof("SoGame 网卡记录缺少 GUID，升级流程跳过设备移除")
		return nil
	}

	devInfo, err := windows.SetupDiGetClassDevsEx(setupapiNetClassGUID, "", 0, windows.DIGCF_PRESENT, 0, "")
	if err != nil {
		return fmt.Errorf("SetupDiGetClassDevsEx: %w", err)
	}
	defer devInfo.Close()

	// 先收集匹配的 TAP 设备，避免在枚举过程中修改设备列表导致索引错乱。
	var owned []*windows.DevInfoData
	for i := 0; ; i++ {
		devInfoData, err := devInfo.EnumDeviceInfo(i)
		if err == windows.ERROR_NO_MORE_ITEMS {
			break
		}
		if err != nil {
			continue
		}
		hwID, err := getDeviceHardwareID(devInfo, devInfoData)
		if err != nil {
			continue
		}
		if !strings.Contains(strings.ToLower(hwID), "tap0901") {
			continue
		}
		netCfgID, err := getDeviceNetCfgID(devInfo, devInfoData)
		if err != nil {
			continue
		}
		if normalizeNetCfgIDForMatch(netCfgID) == target {
			owned = append(owned, devInfoData)
		}
	}

	if len(owned) == 0 {
		logger.Infof("记录的 SoGame 网卡（NetCfg %s）无现存设备，无需移除", known.NetCfgInstanceID)
		return nil
	}

	removed := 0
	for _, devInfoData := range owned {
		if err := removeRegisteredDevice(devInfo, devInfoData); err != nil {
			return fmt.Errorf("移除 SoGame 网卡设备失败: %w", err)
		}
		removed++
	}
	logger.Infof("已移除 SoGame 专属 TAP 设备 %d 个（其余 TAP 网卡不受影响）", removed)
	return nil
}

// getDeviceNetCfgID 读取设备驱动注册表键（DIREG_DRV）中的 NetCfgInstanceId 值，
// 即网卡与网络配置关联的 GUID——它是 KnownAdapter 记录用于跨重装识别
// 适配器的身份标识。
func getDeviceNetCfgID(devInfo windows.DevInfo, devInfoData *windows.DevInfoData) (string, error) {
	key, err := devInfo.OpenDevRegKey(devInfoData, windows.DICS_FLAG_GLOBAL, 0, windows.DIREG_DRV, windows.KEY_READ)
	if err != nil {
		return "", fmt.Errorf("SetupDiOpenDevRegKey(DIREG_DRV): %w", err)
	}
	defer windows.RegCloseKey(key)

	name, err := windows.UTF16PtrFromString("NetCfgInstanceId")
	if err != nil {
		return "", err
	}
	var valueType uint32
	var buf [512]byte
	bufLen := uint32(len(buf))
	if err := windows.RegQueryValueEx(key, name, nil, &valueType, &buf[0], &bufLen); err != nil {
		return "", fmt.Errorf("RegQueryValueEx(NetCfgInstanceId): %w", err)
	}
	if bufLen < 2 || bufLen%2 != 0 {
		return "", nil
	}
	return windows.UTF16ToString((*[256]uint16)(unsafe.Pointer(&buf[0]))[:bufLen/2]), nil
}

// normalizeNetCfgIDForMatch 把 NetCfgInstanceId 归一化为小写无大括号形式，
// 用于跨来源比对（KnownAdapter 记录与设备注册表两侧的花括号/大小写/空白
// 形态不保证一致）。
func normalizeNetCfgIDForMatch(id string) string {
	trimmed := strings.TrimSpace(id)
	trimmed = strings.Trim(trimmed, "{}")
	return strings.ToLower(strings.TrimSpace(trimmed))
}

// InstallDriverToStore 将随程序分发的 TAP 驱动安装到 Windows 驱动存储。
// 使用 pnputil /add-driver /install，会自动替换同硬件 ID 的旧版本驱动。
// 失败经 classifyDriverInstallError 分类为哨兵错误（B-3）：
// 文件缺失/签名拒绝不再盲目重试（对它们重试毫无价值），哨兵错误文本
// 自带人话解决方法。
func InstallDriverToStore() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("获取可执行文件路径失败: %w", err)
	}
	baseDir := filepath.Dir(exePath)
	wd, _ := os.Getwd()

	tapDir, err := FindDriverDir(baseDir, wd)
	if err != nil {
		// 驱动目录不存在：文件缺失形态，直接给哨兵（不重试）。
		return fmt.Errorf("%w: %v", ErrDriverFilesMissing, err)
	}

	infPath := filepath.Join(tapDir, "OemVista.inf")
	logger.Infof("正在安装 TAP 驱动到驱动存储: %s", infPath)

	// System32 绝对路径（防 PATH 劫持提权面）+ 90s 预算（B-4：杀软
	// 挂住 pnputil 时必须可超时返回）。
	ctx, cancel := context.WithTimeout(context.Background(), driverInstallTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, syspath.System32("pnputil.exe"), "/add-driver", infPath, "/install")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("安装 TAP 驱动超时（安全软件可能在扫描驱动文件，请稍后重试或将其加入信任区）: %w", ctx.Err())
		}
		return fmt.Errorf("%w（原始输出: %s）", ClassifyDriverInstallError(err, string(output)), strings.TrimSpace(string(output)))
	}
	logger.Infof("TAP 驱动安装到驱动存储成功")
	return nil
}

// UpgradeTapDriver 执行完整的 TAP 驱动升级流程：
//  1. 先安装新驱动到驱动存储（不影响现有适配器，失败时系统仍可正常使用旧适配器）
//  2. 仅移除 SoGame 记忆 GUID 对应的自有适配器实例（解绑旧驱动；
//     其他软件的 TAP 网卡不受任何影响）
//  3. 通过 SetupAPI 创建新适配器实例（自动绑定新驱动）
//
// 升级后新适配器的友好名仍为默认名（如 "TAP-Windows Adapter V9"），
// 调用方应随后调用 platform.EnsureSoGameAdapter() 完成重命名和配置。
//
// 步骤 2 成功而步骤 3 失败的中间态可自愈：旧适配器虽已移除，但新驱动
// 已在驱动存储中，下次连接时 EnsureSoGameAdapter 会直接创建新实例。
func UpgradeTapDriver() error {
	logger.Infof("开始 TAP 驱动升级流程")

	// 步骤 1：先安装新驱动到驱动存储。
	// 此操作仅向驱动库添加新版本，不会影响已存在的适配器实例，
	// 即使失败也不会破坏现有网络环境。
	if err := InstallDriverToStore(); err != nil {
		return fmt.Errorf("安装新 TAP 驱动失败: %w", err)
	}

	// 步骤 2：仅移除 SoGame 自有适配器实例，解绑旧驱动。
	if err := RemoveOwnedAdapter(); err != nil {
		return fmt.Errorf("移除 SoGame 旧网卡失败: %w", err)
	}

	// 步骤 3：创建新适配器实例，将自动绑定已安装的最新驱动。
	if err := CreateAdapterViaSetupAPI(); err != nil {
		return fmt.Errorf("创建新 TAP 适配器失败: %w；下次连接时会自动重新创建，若持续失败请重启电脑后重试", err)
	}

	logger.Infof("TAP 驱动升级流程完成")
	return nil
}
