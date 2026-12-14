//go:build windows

package tap

import (
	"errors"
	"os/exec"
	"testing"
)

// exitCodeErr 启动一个立即以指定码退出的真实子进程并返回其 ExitError
//（exec.ExitError.ProcessState 是具体类型，无法用替身构造）。
func exitCodeErr(t *testing.T, code int) *exec.ExitError {
	t.Helper()
	err := exec.Command("cmd", "/c", "exit", itoa(code)).Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("构造退出码 %d 的子进程失败: %v", code, err)
	}
	return exitErr
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	digits := ""
	for v > 0 {
		digits = string(rune('0'+v%10)) + digits
		v /= 10
	}
	return digits
}

// TestClassifyDriverInstallError：失败分类表驱动（B-3 核心）。
// 文件缺失走退出码（语言无关）；签名拒绝走错误码+双语文本特征；
// 其余落兜底哨兵。
func TestClassifyDriverInstallError(t *testing.T) {
	cases := []struct {
		name   string
		rawErr error
		output string
		want   error
	}{
		{"退出码2=文件缺失", exitCodeErr(t, 2), "任意输出", ErrDriverFilesMissing},
		{"签名错误码0xE000022F", exitCodeErr(t, 1), "Published Name : oem42.inf  失败: 0xE000022F", ErrDriverSignatureRejected},
		{"签名错误码0x800B0109", exitCodeErr(t, 1), "error 0x800B0109: certificate chain", ErrDriverSignatureRejected},
		{"英文签名文本", exitCodeErr(t, 1), "The driver does not contain a valid digital signature", ErrDriverSignatureRejected},
		{"中文签名文本", exitCodeErr(t, 1), "驱动没有包含有效的数字签名", ErrDriverSignatureRejected},
		{"其他失败=兜底拦截", exitCodeErr(t, 1), "Access is denied", ErrDriverInstallBlocked},
		{"非退出错误=兜底", errors.New("exec failed"), "任意", ErrDriverInstallBlocked},
	}
	for _, tc := range cases {
		if got := ClassifyDriverInstallError(tc.rawErr, tc.output); !errors.Is(got, tc.want) {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}
}
