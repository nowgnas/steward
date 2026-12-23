package status

import (
	"os"
	"strconv"
	"syscall"
	"testing"
	"unsafe"
)

// openPTY는 의사 터미널을 열어 (주, 부) 파일을 돌려준다. 열 수 없는 환경이면 테스트를 건너뛴다.
func openPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	m, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		t.Skipf("의사 터미널을 열 수 없음: %v", err)
	}
	t.Cleanup(func() { m.Close() })
	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		t.Skipf("unlockpt: %v", errno)
	}
	var n uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, m.Fd(), syscall.TIOCGPTN, uintptr(unsafe.Pointer(&n))); errno != 0 {
		t.Skipf("ptsname: %v", errno)
	}
	s, err := os.OpenFile("/dev/pts/"+strconv.Itoa(int(n)), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("부 터미널을 열 수 없음: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return m, s
}

// TestRawInputRestores는 실제 터미널에서 한 글자 모드가 ICANON·ECHO만 끄고(ISIG·OPOST 유지) 원래대로 되돌리는지 확인한다.
func TestRawInputRestores(t *testing.T) {
	_, pts := openPTY(t)
	fd := int(pts.Fd())
	var before syscall.Termios
	if err := termios(fd, ioctlGetTermios, &before); err != nil {
		t.Fatal(err)
	}
	if before.Lflag&syscall.ICANON == 0 || before.Lflag&syscall.ECHO == 0 {
		t.Skip("새 의사 터미널이 기본(줄 단위·메아리) 모드가 아님")
	}
	restore, err := RawInput(fd)
	if err != nil {
		t.Fatal(err)
	}
	var during syscall.Termios
	if err := termios(fd, ioctlGetTermios, &during); err != nil {
		t.Fatal(err)
	}
	if during.Lflag&(syscall.ICANON|syscall.ECHO) != 0 {
		t.Fatalf("ICANON·ECHO가 꺼져야 함: %#x", during.Lflag)
	}
	if during.Lflag&syscall.ISIG != before.Lflag&syscall.ISIG || during.Oflag != before.Oflag {
		t.Fatal("ISIG·출력 설정은 바꾸지 않아야 함")
	}
	if during.Cc[syscall.VMIN] != 1 || during.Cc[syscall.VTIME] != 0 {
		t.Fatalf("VMIN=1, VTIME=0이어야 함: %d %d", during.Cc[syscall.VMIN], during.Cc[syscall.VTIME])
	}
	if err := restore(); err != nil {
		t.Fatal(err)
	}
	if err := restore(); err != nil { // 두 번 불러도 괜찮다
		t.Fatal(err)
	}
	var after syscall.Termios
	if err := termios(fd, ioctlGetTermios, &after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatalf("되돌린 설정이 원래와 달라짐:\n%+v\n%+v", after, before)
	}
}

func TestRawInputNotTerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "x")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := RawInput(int(f.Fd())); err == nil {
		t.Fatal("터미널이 아니면 오류여야 함")
	}
}
