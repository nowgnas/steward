package worker

import (
	"os"
	"strings"
	"testing"
)

func TestIsTerminal(t *testing.T) {
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if IsTerminal(null) {
		t.Error("/dev/null은 문자 장치지만 터미널이 아님")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(r) || IsTerminal(w) {
		t.Error("파이프는 터미널이 아님")
	}
	if IsTerminal(strings.NewReader("")) || IsTerminal(nil) {
		t.Error("*os.File이 아니면 터미널이 아님")
	}
	// 실제 TTY는 /dev/tty를 열 수 있을 때만 확인한다(CI에는 없음).
	if tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err == nil {
		defer tty.Close()
		if !IsTerminal(tty) {
			t.Error("/dev/tty는 터미널이어야 함")
		}
	}
}
