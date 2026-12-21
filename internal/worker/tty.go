package worker

import (
	"os"
	"syscall"
	"unsafe"
)

// IsTerminal은 v가 실제 터미널(TTY)인 *os.File인지 본다. /dev/null 같은 다른 문자 장치는
// 터미널이 아니다. 외부 의존성 없이 터미널 속성 조회(ioctl)가 성공하는지로 판단한다.
func IsTerminal(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), ioctlGetTermios, uintptr(unsafe.Pointer(&t)))
	return errno == 0
}
