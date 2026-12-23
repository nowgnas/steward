package status

import (
	"sync"
	"syscall"
	"unsafe"
)

// RawInput은 fd 터미널의 입력을 Enter 없이 한 글자씩 바로 읽게(ICANON·ECHO 끔) 바꾸고, 원래 설정으로 되돌리는 함수를 돌려준다.
// ISIG는 그대로 두어 Ctrl+C가 계속 SIGINT를 보내고, 출력 설정(OPOST 등)은 바꾸지 않는다.
// 되돌리는 함수는 여러 번 불러도 한 번만 되돌린다.
func RawInput(fd int) (restore func() error, err error) {
	var old syscall.Termios
	if err := termios(fd, ioctlGetTermios, &old); err != nil {
		return nil, err
	}
	raw := rawInputTermios(old)
	if err := termios(fd, ioctlSetTermios, &raw); err != nil {
		return nil, err
	}
	var once sync.Once
	var rerr error
	return func() error {
		once.Do(func() { rerr = termios(fd, ioctlSetTermios, &old) })
		return rerr
	}, nil
}

// rawInputTermios는 t에서 정규 입력(줄 단위)과 입력 메아리만 끄고 한 글자씩 기다리게 한 값을 돌려준다.
func rawInputTermios(t syscall.Termios) syscall.Termios {
	t.Lflag &^= syscall.ICANON | syscall.ECHO
	t.Cc[syscall.VMIN] = 1
	t.Cc[syscall.VTIME] = 0
	return t
}

func termios(fd int, req uintptr, t *syscall.Termios) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), req, uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
}
