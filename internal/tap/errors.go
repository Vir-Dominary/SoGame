//go:build windows

package tap

import (
	"errors"
	"os/exec"
	"strings"
)

// 安装失败分类哨兵（B-3 修复）：盲目重试对这三类失败毫无价值——
// 每类的处置方式不同，必须先分类再决定重试与文案。哨兵错误本身就是
// 面向用户的完整句（"原因+解决方法"成对）：连接失败路径直接上屏。
var (
	// ErrDriverFilesMissing 安装文件不存在（被安全软件删除/解压不完整）。
	ErrDriverFilesMissing = errors.New("虚拟网卡驱动文件缺失（可能被安全软件删除或安装包解压不完整）。解决方法：重新下载完整安装包，或将 SoGame 安装目录加入安全软件信任区后重试")
	// ErrDriverSignatureRejected 驱动签名校验被拒（签名强制/证书不受信）。
	ErrDriverSignatureRejected = errors.New("系统拒绝了虚拟网卡驱动（驱动签名校验失败）。解决方法：检查安全软件的驱动防护设置并放行 SoGame，或重启电脑后重试；持续失败请反馈开发者")
	// ErrDriverInstallBlocked 兜底：两次尝试均失败且无上述特征——
	// 实测多为安全软件在驱动安装链路上拦截。
	ErrDriverInstallBlocked = errors.New("虚拟网卡安装被拦截（多为安全软件所致）。解决方法：暂时退出安全软件，或将 SoGame 安装目录加入其信任区后重试")
)

// signatureRejectMarkers 是驱动签名被拒的输出特征。
// 签名相关错误码是语言无关的可靠依据；补充中英文关键词做兜底。
//   - 0xE000022F：驱动签名强制（Driver Signature Enforcement）拒绝
//   - 0x800B010x：证书链不受信（CERT_E_UNTRUSTEDROOT/UNTRUSTEDPROV 等）
var signatureRejectMarkers = []string{
	"0xe000022f", "0x800b010",
	"digital signature", "signature", // 英文输出
	"签名", // 中文输出
}

// ClassifyDriverInstallError 把 pnputil/安装路径的原始错误映射为三类哨兵
//（导出供 platform 编排层接线使用）。rawErr 为子进程执行错误（可提取
// 退出码），output 为合并输出（含本地化文本）。
func ClassifyDriverInstallError(rawErr error, output string) error {
	// 文件缺失：ERROR_FILE_NOT_FOUND（退出码 2）——pnputil 对不存在的
	// INF 路径返回它，语言无关且确定。
	var exitErr *exec.ExitError
	if errors.As(rawErr, &exitErr) && exitErr.ExitCode() == 2 {
		return ErrDriverFilesMissing
	}
	lower := strings.ToLower(output)
	for _, marker := range signatureRejectMarkers {
		if strings.Contains(lower, marker) {
			return ErrDriverSignatureRejected
		}
	}
	return ErrDriverInstallBlocked
}
