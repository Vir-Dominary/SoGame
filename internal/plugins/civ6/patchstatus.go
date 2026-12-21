//go:build windows

package civ6

import "fmt"

// ICV6_PATCH_* 状态位（injciv6_ipc.h:96-102，跨项目契约不得改名）。
// SoGame 侧的来源是 DLL 日志（injciv6-log.txt）增量解析（logparse.go），
// 而非共享内存——后者需 uintptr→unsafe.Pointer 转换（违反 Go unsafe
// 规则且无法通过 vet），日志通道语义等价且与 injected 生命周期一致。
const (
	patchNetIntroApplied = 1 << 0
	patchENetApplied     = 1 << 1
	patchNetIntroNomatch = 1 << 2
	patchENetNomatch     = 1 << 3
	patchDisabled        = 1 << 4
	patchNotCiv6         = 1 << 5
	patchError           = 1 << 6
)

// patchNameNetIntro / patchNameENet 与 enginepatch.cpp kPatches 的 name
// 字段一致（日志行按名归属到两个补丁）。
const (
	patchNameNetIntro = "NetIntroduction::Execute PopFront"
	patchNameENet     = "enet_protocol_check_timeouts switch"
)

// DescribePatchStatus 把补丁状态位翻译为面板文案（§7.1 A3：每状态组合
// 唯一人话；NOMATCH 必须如实说明"未写入任何字节"——跳过是安全降级而非
// 成功，用户有权知道防卡死补丁这次没有生效）。
func DescribePatchStatus(patch uint32) string {
	applied, nomatch := 0, 0
	if patch&patchNetIntroApplied != 0 {
		applied++
	}
	if patch&patchENetApplied != 0 {
		applied++
	}
	if patch&patchNetIntroNomatch != 0 {
		nomatch++
	}
	if patch&patchENetNomatch != 0 {
		nomatch++
	}

	switch {
	case patch&patchError != 0:
		return "补丁写入失败（可能被安全软件拦截）。解决方法：检查安全软件设置并将游戏目录加入信任区后重新注入"
	case patch&patchNotCiv6 != 0:
		return "宿主进程不是文明6，补丁未应用（注入器可能被其他程序加载）"
	case patch&patchDisabled != 0:
		return "引擎补丁已被配置关闭（enable_engine_patch=false），4 人以上联机可能出现加入卡死"
	case nomatch > 0 && applied == 0:
		return fmt.Sprintf("引擎补丁未匹配（%d/2）——游戏版本可能已更新，本次未写入任何字节；4 人以上联机与掉线卡死可能复现，请反馈游戏版本", nomatch)
	case nomatch > 0 && applied > 0:
		return fmt.Sprintf("引擎补丁部分生效（%d/2）；%d 项签名未匹配（游戏版本可能已更新），对应保护不生效", applied, nomatch)
	case applied == 2:
		return "引擎补丁已生效（防加入卡死 + 防掉线卡死）"
	case applied == 1:
		return "引擎补丁部分生效（1/2）——请反馈此状态"
	default:
		return "补丁状态未知（DLL 尚未上报）"
	}
}
