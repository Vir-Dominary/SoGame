//go:build windows

package civ6

import (
	"os"
	"strings"
)

// 日志文件名（injciv6_ipc.h ICV6_LOG_FILE = L"injciv6-log.txt"），
// 位于游戏 exe 目录（fkhook.cpp:1241 config_dir() + ICV6_LOG_FILE）。
const logFileName = "injciv6-log.txt"

// parsePatchStatus 解析注入后新增的 DLL 日志行，归出两个引擎补丁的
// 状态位组合。行样例（enginepatch.cpp LOGI/LOGE）：
//
//	[2026-12-21 14:00:00.123] [INFO] [T123] patch: 'NetIntroduction::Execute PopFront' applied
//	[..] [INFO] [..] patch: '...' signature matched 2 times, skipped (game version not supported)
//	[..] [ERROR] [..] patch: '...' original bytes differ, skipped
//	[..] [ERROR] [..] patch: '...' write failed (5)
//
// 每个补丁名取**最后一条**终态行（applied/匹配跳过/校验失败/写入失败），
// 映射到 ICV6_PATCH_* 位。未知行忽略——向前兼容 DLL 追加的新日志。
func parsePatchStatus(logIncrement string) uint32 {
	var patch uint32
	for _, name := range []struct {
		logName  string
		applied  uint32
		nomatch  uint32
		errState uint32
	}{
		{patchNameNetIntro, patchNetIntroApplied, patchNetIntroNomatch, patchError},
		{patchNameENet, patchENetApplied, patchENetNomatch, patchError},
	} {
		last := parseLastPatchLine(logIncrement, name.logName)
		switch {
		case last == "":
		 // 本次注入窗口内该补丁没有终态行（DLL 还没跑完扫描，或日志未及落盘）——无位。
		case strings.Contains(last, "applied"):
			patch |= name.applied
		case strings.Contains(last, "skipped (game version not supported)"),
			strings.Contains(last, "signature matched"):
			patch |= name.nomatch
		case strings.Contains(last, "original bytes differ"),
			strings.Contains(last, "write failed"):
			patch |= name.errState
		}
	}
	return patch
}

// parseLastPatchLine 返回日志中该补丁名的最后一条 patch 行（终态行优先
// 语义由调用方判定——此处只做"最后一条"提取）。
func parseLastPatchLine(logIncrement, patchLogName string) string {
	var last string
	for _, line := range strings.Split(logIncrement, "\n") {
		// 行格式：[时间] [级别] [T线程] patch: '<名>' ...
		if !strings.Contains(line, "patch: '"+patchLogName+"'") {
			continue
		}
		last = line
	}
	return last
}

// readLogIncrement 读取日志文件从 offset 起的增量（注入前记录的字节位）。
// 文件不存在返回空增量（首次注入前 DLL 尚未写过日志）。
// 文件比 offset 小（日志被外部清空/轮转）返回全文件——增量语义取"新增行"，
// 清空后全文件即新增。
func readLogIncrement(gameDir string, offset int64) (string, int64, error) {
	path := gameDir + `\` + logFileName
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", offset, nil
		}
		return "", offset, err
	}
	if info.Size() <= offset {
		return "", offset, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return "", offset, err
	}
	defer f.Close()
	if _, err := f.Seek(offset, 0); err != nil {
		return "", offset, err
	}
	buf := make([]byte, info.Size()-offset)
	read, err := f.Read(buf)
	if err != nil {
		return "", offset, err
	}
	return string(buf[:read]), info.Size(), nil
}
