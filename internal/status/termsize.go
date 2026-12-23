package status

import (
	"os"
	"strconv"
	"syscall"
	"unsafe"
)

// winsize는 f가 터미널이면 그 행·열 수를 돌려준다. 아니면 0, 0.
func winsize(f *os.File) (rows, cols int) {
	if f == nil {
		return 0, 0
	}
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return 0, 0
	}
	return int(ws.Row), int(ws.Col)
}

// TerminalWidth는 f가 터미널이면 그 열 수를, 아니면 COLUMNS 환경 변수를, 둘 다 없으면 0을 돌려준다.
func TerminalWidth(f *os.File) int {
	if _, cols := winsize(f); cols > 0 {
		return cols
	}
	return envSize("COLUMNS")
}

// TerminalHeight는 f가 터미널이면 그 행 수를, 아니면 LINES 환경 변수를, 둘 다 없으면 0을 돌려준다.
func TerminalHeight(f *os.File) int {
	if rows, _ := winsize(f); rows > 0 {
		return rows
	}
	return envSize("LINES")
}

func envSize(name string) int {
	if n, err := strconv.Atoi(os.Getenv(name)); err == nil && n > 0 {
		return n
	}
	return 0
}
