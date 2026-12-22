package status

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// TerminalWidth는 f가 터미널이면 그 열 수를, 아니면 COLUMNS 환경 변수를, 둘 다 없으면 0을 돌려준다.
func TerminalWidth(f *os.File) int {
	if f != nil {
		var ws struct{ Row, Col, X, Y uint16 }
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
		if errno == 0 && ws.Col > 0 {
			return int(ws.Col)
		}
	}
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 0 {
		return n
	}
	return 0
}
