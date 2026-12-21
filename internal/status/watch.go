package status

import (
	"context"
	"io"
	"strings"
	"time"
)

// 터미널 제어 순서.
const (
	altScreenOn  = "\x1b[?1049h"
	altScreenOff = "\x1b[?1049l"
	cursorHide   = "\x1b[?25l"
	cursorShow   = "\x1b[?25h"
	cursorHome   = "\x1b[H"
	clearLineEnd = "\x1b[K"
	clearDown    = "\x1b[J"
)

// Watch는 interval마다 frame을 다시 그린다. ctx가 취소되면(SIGINT·SIGTERM 포함) nil로 끝난다.
// tty면 대체 화면과 커서 숨김을 쓰고, 끝날 때(패닉 포함) 원래 화면과 커서를 되돌린다.
// tty가 아니면(파이프·파일) 제어 문자 없이 프레임을 차례로 쓴다.
func Watch(ctx context.Context, w io.Writer, interval time.Duration, tty bool, frame func() string) (err error) {
	if tty {
		if _, err := io.WriteString(w, altScreenOn+cursorHide); err != nil {
			return err
		}
		defer func() {
			if _, rerr := io.WriteString(w, cursorShow+altScreenOff); err == nil {
				err = rerr
			}
		}()
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	first := true
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := draw(w, frame(), tty, first); err != nil {
			return err
		}
		first = false
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func draw(w io.Writer, f string, tty, first bool) error {
	if !tty {
		if !first {
			f = "\n" + f
		}
		_, err := io.WriteString(w, f)
		return err
	}
	// 화면을 지우지 않고 덮어써 깜빡임을 줄인다. 줄 끝과 화면 아래 남은 이전 내용은 지운다.
	f = strings.ReplaceAll(f, "\n", clearLineEnd+"\n")
	_, err := io.WriteString(w, cursorHome+f+clearDown)
	return err
}
