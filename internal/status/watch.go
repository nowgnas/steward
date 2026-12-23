package status

import (
	"context"
	"fmt"
	"io"
	"os"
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
	// 자동 줄바꿈을 끄면 화면 폭보다 긴 줄이 다음 행으로 넘어가지 않아 프레임 한 줄이 화면 한 행이 된다.
	autoWrapOff = "\x1b[?7l"
	autoWrapOn  = "\x1b[?7h"
)

// View는 키로 바꾸는 표시 상태다. WatchView가 프레임을 만들 때 넘긴다.
type View struct {
	// ShowDone이 거짓이면 Done 워커를 한 줄로 접는다.
	ShowDone bool
}

// WatchOptions는 WatchView의 동작이다.
type WatchOptions struct {
	Interval time.Duration
	// TTY면 대체 화면과 커서 숨김을 쓴다. 아니면 제어 문자 없이 프레임을 차례로 쓴다.
	TTY bool
	// Keys가 nil이 아니고 TTY면 키 입력을 받는다: 줄 단위로 자른 프레임을 터미널 높이만큼 보여 주고,
	// j/k·↓/↑(한 줄), space/b·PgDn/PgUp(한 화면), g/G(처음/끝)로 스크롤, d로 Done 접기/펼치기, q로 끝낸다.
	Keys io.Reader
	// Raw는 키를 읽기 전에 터미널 입력을 한 글자 모드로 바꾸고, 되돌리는 함수를 돌려준다(nil이면 바꾸지 않음).
	// 되돌리는 함수는 끝날 때(취소·q·패닉 포함) 반드시 부른다.
	Raw func() (restore func() error, err error)
	// Height는 터미널 행 수다. nil이거나 0이면 높이를 몰라 스크롤하지 않고 프레임 전체를 쓴다.
	Height func() int
	// Resize로 알림이 오면(SIGWINCH) 다음 갱신을 기다리지 않고 바로 다시 그린다.
	Resize <-chan os.Signal
	// ShowDone은 처음 View.ShowDone 값이다.
	ShowDone bool
}

// Watch는 interval마다 frame을 다시 그린다. ctx가 취소되면(SIGINT·SIGTERM 포함) nil로 끝난다.
// tty면 대체 화면과 커서 숨김을 쓰고, 끝날 때(패닉 포함) 원래 화면과 커서를 되돌린다.
// tty가 아니면(파이프·파일) 제어 문자 없이 프레임을 차례로 쓴다.
func Watch(ctx context.Context, w io.Writer, interval time.Duration, tty bool, frame func() string) error {
	return WatchView(ctx, w, WatchOptions{Interval: interval, TTY: tty}, func(View) string { return frame() })
}

// WatchView는 Watch에 키 스크롤과 Done 접기를 더한 것이다(WatchOptions.Keys 참고).
// 끝날 때(ctx 취소·q·패닉) 입력 모드·자동 줄바꿈·커서·원래 화면을 모두 되돌린다.
func WatchView(ctx context.Context, w io.Writer, o WatchOptions, frame func(View) string) (err error) {
	interactive := o.TTY && o.Keys != nil
	if interactive && o.Raw != nil {
		restore, rerr := o.Raw()
		if rerr != nil {
			return fmt.Errorf("터미널 입력 모드를 바꾸지 못했습니다: %w", rerr)
		}
		defer func() {
			if rerr := restore(); err == nil && rerr != nil {
				err = fmt.Errorf("터미널 입력 모드를 되돌리지 못했습니다: %w", rerr)
			}
		}()
	}
	if o.TTY {
		enter, leave := altScreenOn+cursorHide, cursorShow+altScreenOff
		if interactive {
			enter, leave = enter+autoWrapOff, autoWrapOn+leave
		}
		if _, err := io.WriteString(w, enter); err != nil {
			return err
		}
		defer func() {
			if _, rerr := io.WriteString(w, leave); err == nil {
				err = rerr
			}
		}()
	}

	var keys <-chan key
	if interactive {
		stop := make(chan struct{})
		defer close(stop)
		keys = readKeys(o.Keys, stop)
	}
	height := func() int {
		if o.Height == nil {
			return 0
		}
		return o.Height()
	}

	ticker := time.NewTicker(o.Interval)
	defer ticker.Stop()
	view := View{ShowDone: o.ShowDone}
	var sc scroll
	var lines []string
	first := true
	render := func() error {
		f := frame(view)
		if !interactive {
			err := draw(w, f, o.TTY, first)
			first = false
			return err
		}
		lines = frameLines(f)
		return sc.draw(w, lines, height())
	}

	if ctx.Err() != nil {
		return nil
	}
	if err := render(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if ctx.Err() != nil {
				return nil
			}
			if err := render(); err != nil {
				return err
			}
		case <-o.Resize:
			if err := render(); err != nil {
				return err
			}
		case k, ok := <-keys:
			if !ok {
				keys = nil // 입력이 끝나면(EOF) 키 없이 갱신만 계속한다.
				continue
			}
			switch k {
			case keyQuit:
				return nil
			case keyToggleDone:
				view.ShowDone = !view.ShowDone
				if err := render(); err != nil {
					return err
				}
			default:
				sc.move(k, height())
				if err := sc.draw(w, lines, height()); err != nil {
					return err
				}
			}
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

// frameLines는 프레임을 줄 단위로 자른다. 끝의 줄바꿈 하나는 빈 줄로 세지 않는다.
func frameLines(f string) []string {
	return strings.Split(strings.TrimSuffix(f, "\n"), "\n")
}

// scroll은 키 스크롤 위치다. 프레임을 다시 그려도(갱신·Done 접기) 위치를 유지하고,
// 프레임이 짧아지면 볼 수 있는 끝으로 맞춘다.
type scroll struct {
	offset int
}

// bodyRows는 높이 height에서 프레임 줄을 보여 줄 행 수다. 넘치면 마지막 행은 안내 줄이다.
func bodyRows(height int) int {
	if height <= 1 {
		return 1
	}
	return height - 1
}

func (s *scroll) move(k key, height int) {
	page := bodyRows(height)
	switch k {
	case keyDown:
		s.offset++
	case keyUp:
		s.offset--
	case keyPageDown:
		s.offset += page
	case keyPageUp:
		s.offset -= page
	case keyTop:
		s.offset = 0
	case keyEnd:
		s.offset = 1 << 30 // visible이 끝 위치로 맞춘다
	}
	if s.offset < 0 {
		s.offset = 0
	}
}

// visible은 lines 중 height 행에 보일 줄과 맨 아래 안내 줄을 돌려주고 위치를 범위 안으로 맞춘다.
// 프레임이 화면에 다 들어가거나 높이를 모르면 전체를 보여 주고 안내 줄은 없다.
func (s *scroll) visible(lines []string, height int) ([]string, string) {
	if height <= 0 || len(lines) <= height {
		s.offset = 0
		return lines, ""
	}
	body := bodyRows(height)
	last := len(lines) - body
	if s.offset > last {
		s.offset = last
	}
	if s.offset < 0 {
		s.offset = 0
	}
	hint := fmt.Sprintf("↑ %d · ↓ %d more lines · j/k scroll · space/b page · g/G top/end · q quit", s.offset, last-s.offset)
	return lines[s.offset : s.offset+body], hint
}

func (s *scroll) draw(w io.Writer, lines []string, height int) error {
	shown, hint := s.visible(lines, height)
	var b strings.Builder
	b.WriteString(cursorHome)
	// 마지막 행 뒤에는 줄바꿈을 쓰지 않는다. 맨 아래 행에서 줄을 바꾸면 화면이 한 줄 밀린다.
	b.WriteString(strings.Join(shown, clearLineEnd+"\n"))
	b.WriteString(clearLineEnd)
	if hint != "" {
		b.WriteString("\n" + hint + clearLineEnd)
	}
	b.WriteString(clearDown)
	_, err := io.WriteString(w, b.String())
	return err
}

// key는 watch가 받는 키 동작이다.
type key int

const (
	keyUp key = iota + 1
	keyDown
	keyPageUp
	keyPageDown
	keyTop
	keyEnd
	keyToggleDone
	keyQuit
)

// maxEscape보다 긴 ESC 순서는 알 수 없는 입력으로 보고 버린다.
const maxEscape = 16

// parseKeys는 읽은 바이트를 키 동작으로 바꾼다. 끝에서 잘린 ESC 순서는 rest로 돌려 다음 읽기와 이어 붙인다.
// 모르는 글자와 순서는 무시한다.
func parseKeys(b []byte) (keys []key, rest []byte) {
	for i := 0; i < len(b); {
		c := b[i]
		if c != 0x1b {
			switch c {
			case 'j':
				keys = append(keys, keyDown)
			case 'k':
				keys = append(keys, keyUp)
			case ' ':
				keys = append(keys, keyPageDown)
			case 'b':
				keys = append(keys, keyPageUp)
			case 'g':
				keys = append(keys, keyTop)
			case 'G':
				keys = append(keys, keyEnd)
			case 'd':
				keys = append(keys, keyToggleDone)
			case 'q', 'Q', 0x03: // 0x03은 신호로 바뀌지 않고 들어온 Ctrl+C
				keys = append(keys, keyQuit)
			}
			i++
			continue
		}
		if i+1 >= len(b) {
			return keys, b[i:]
		}
		if b[i+1] != '[' && b[i+1] != 'O' {
			i++ // ESC 하나만 누른 것
			continue
		}
		// CSI(ESC [)·SS3(ESC O)는 0x40~0x7E 글자에서 끝난다.
		j := i + 2
		for j < len(b) && (b[j] < 0x40 || b[j] > 0x7e) {
			j++
		}
		if j >= len(b) {
			if len(b)-i > maxEscape {
				return keys, nil
			}
			return keys, b[i:]
		}
		switch string(b[i+2 : j+1]) {
		case "A":
			keys = append(keys, keyUp)
		case "B":
			keys = append(keys, keyDown)
		case "5~":
			keys = append(keys, keyPageUp)
		case "6~":
			keys = append(keys, keyPageDown)
		case "H", "1~", "7~":
			keys = append(keys, keyTop)
		case "F", "4~", "8~":
			keys = append(keys, keyEnd)
		}
		i = j + 1
	}
	return keys, nil
}

// readKeys는 r에서 읽은 키를 보낸다. 읽기가 끝나면(EOF·오류) 채널을 닫는다. stop이 닫히면 더 보내지 않는다.
func readKeys(r io.Reader, stop <-chan struct{}) <-chan key {
	ch := make(chan key, 16)
	go func() {
		defer close(ch)
		buf := make([]byte, 64)
		var pending []byte
		for {
			n, err := r.Read(buf)
			if n > 0 {
				var ks []key
				ks, pending = parseKeys(append(pending, buf[:n]...))
				pending = append([]byte(nil), pending...)
				for _, k := range ks {
					select {
					case ch <- k:
					case <-stop:
						return
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return ch
}
