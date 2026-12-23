package status

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseKeys(t *testing.T) {
	cases := []struct {
		in   string
		keys []key
		rest string
	}{
		{"jkgGdq", []key{keyDown, keyUp, keyTop, keyEnd, keyToggleDone, keyQuit}, ""},
		{" b\x03Q", []key{keyPageDown, keyPageUp, keyInterrupt, keyQuit}, ""},
		{"o\r\n", []key{keyOpen, keyEnter, keyEnter}, ""},
		{"\x1b[A\x1b[B\x1bOA\x1bOB", []key{keyUp, keyDown, keyUp, keyDown}, ""},
		{"\x1b[5~\x1b[6~\x1b[H\x1b[F\x1b[1~\x1b[4~", []key{keyPageUp, keyPageDown, keyTop, keyEnd, keyTop, keyEnd}, ""},
		// 잘린 순서는 다음 읽기로 넘긴다.
		{"j\x1b", []key{keyDown}, "\x1b"},
		{"j\x1b[6", []key{keyDown}, "\x1b[6"},
		// ESC 하나 뒤에 다른 글자가 오면 ESC 키로 보고, 모르는 글자·순서는 무시한다.
		{"\x1bjx\x1b[Zk", []key{keyEscape, keyDown, keyOther, keyUp}, ""},
		// 끝나지 않는 긴 순서는 버린다.
		{"\x1b[" + strings.Repeat("1", maxEscape), nil, ""},
	}
	for _, c := range cases {
		keys, rest := parseKeys([]byte(c.in))
		if !reflect.DeepEqual(keys, c.keys) || string(rest) != c.rest {
			t.Errorf("parseKeys(%q) = %v %q, 기대 %v %q", c.in, keys, rest, c.keys, c.rest)
		}
	}
	// 나뉘어 들어온 순서를 이어 붙이면 한 키가 된다.
	_, rest := parseKeys([]byte("\x1b["))
	if keys, _ := parseKeys(append(rest, '6', '~')); !reflect.DeepEqual(keys, []key{keyPageDown}) {
		t.Fatalf("이어 붙인 PgDn = %v", keys)
	}
}

func numbered(n int) []string {
	lines := make([]string, n)
	for i := range lines {
		lines[i] = fmt.Sprintf("line%02d", i)
	}
	return lines
}

func TestScrollVisible(t *testing.T) {
	var s scroll
	lines := numbered(40)
	shown, hint := s.visible(lines, 20)
	if len(shown) != 19 || shown[0] != "line00" || !strings.Contains(hint, "↓ 21 more lines") {
		t.Fatalf("처음 = %d줄 %q %q", len(shown), shown[0], hint)
	}
	s.move(keyDown, 20)
	s.move(keyPageDown, 20)
	if shown, _ = s.visible(lines, 20); shown[0] != "line20" {
		t.Fatalf("j 한 번 + 한 화면 뒤 첫 줄 = %q", shown[0])
	}
	s.move(keyEnd, 20)
	shown, hint = s.visible(lines, 20)
	if shown[len(shown)-1] != "line39" || !strings.Contains(hint, "↑ 21 · ↓ 0") {
		t.Fatalf("G 뒤 = %q %q", shown[len(shown)-1], hint)
	}
	// 프레임이 짧아지면 볼 수 있는 끝으로 맞춘다.
	shown, _ = s.visible(lines[:30], 20)
	if shown[len(shown)-1] != "line29" || s.offset != 11 {
		t.Fatalf("짧아진 프레임 = %q offset %d", shown[len(shown)-1], s.offset)
	}
	// 화면에 다 들어가면 안내 없이 전체를 보여 주고 위치를 처음으로 돌린다.
	if shown, hint = s.visible(lines[:20], 20); len(shown) != 20 || hint != "" || s.offset != 0 {
		t.Fatalf("다 들어가는 프레임 = %d줄 %q", len(shown), hint)
	}
	s.move(keyUp, 20)
	s.move(keyPageUp, 20)
	if s.offset != 0 {
		t.Fatalf("위로 넘어가면 0에 머물러야 함: %d", s.offset)
	}
	// 높이를 모르면 자르지 않는다.
	if shown, hint = s.visible(lines, 0); len(shown) != 40 || hint != "" {
		t.Fatal("높이를 모르면 전체를 보여야 함")
	}
}

// lastScreen은 마지막으로 그린 화면(커서 홈 뒤)의 행들을 돌려준다.
func lastScreen(out string) []string {
	i := strings.LastIndex(out, cursorHome)
	if i < 0 {
		return nil
	}
	s := out[i+len(cursorHome):]
	if j := strings.Index(s, clearDown); j >= 0 {
		s = s[:j]
	}
	rows := strings.Split(s, "\n")
	for k, r := range rows {
		rows[k] = strings.TrimSuffix(r, clearLineEnd)
	}
	return rows
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: 시간 초과", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// fakeRaw는 입력 모드 전환과 되돌리기 횟수를 센다.
type fakeRaw struct {
	mu                sync.Mutex
	entered, restored int
}

func (f *fakeRaw) raw() (func() error, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entered++
	return func() error {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.restored++
		return nil
	}, nil
}

func (f *fakeRaw) counts() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.entered, f.restored
}

// TestWatchViewScrollKeepsPosition은 이슈 수용 기준이다: 높이 20줄 터미널에서 G로 끝까지 보고,
// 갱신 뒤에도 위치가 유지되며, q로 끝나면 입력 모드·줄바꿈·커서·화면을 되돌린다.
func TestWatchViewScrollKeepsPosition(t *testing.T) {
	keysR, keysW := io.Pipe()
	defer keysW.Close()
	var out syncBuffer
	var raw fakeRaw
	var mu sync.Mutex
	frames := 0
	lines := strings.Join(numbered(40), "\n") + "\n"
	frameCount := func() int { mu.Lock(); defer mu.Unlock(); return frames }
	done := make(chan error, 1)
	go func() {
		done <- WatchView(context.Background(), &out, WatchOptions{
			Interval: 10 * time.Millisecond, TTY: true, Keys: keysR, Raw: raw.raw,
			Height: func() int { return 20 },
		}, func(View) string {
			mu.Lock()
			frames++
			mu.Unlock()
			return lines
		})
	}()
	waitUntil(t, "첫 프레임", func() bool { return strings.Contains(out.String(), "line00") })
	screen := lastScreen(out.String())
	if len(screen) != 20 || screen[0] != "line00" || screen[18] != "line18" || !strings.HasPrefix(screen[19], "↑ 0 · ↓ 21 more lines") {
		t.Fatalf("첫 화면 = %q", screen)
	}
	if _, err := keysW.Write([]byte("G")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "G 뒤 끝 화면", func() bool { return strings.Contains(out.String(), "line39") })
	after := frameCount()
	waitUntil(t, "갱신 두 번", func() bool { return frameCount() >= after+2 })
	screen = lastScreen(out.String())
	if screen[0] != "line21" || screen[18] != "line39" || !strings.HasPrefix(screen[19], "↑ 21 · ↓ 0") {
		t.Fatalf("갱신 뒤에도 끝 위치여야 함: %q", screen)
	}
	if _, err := keysW.Write([]byte("gj")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "g·j 뒤 화면", func() bool {
		s := lastScreen(out.String())
		return len(s) > 0 && s[0] == "line01"
	})
	if _, err := keysW.Write([]byte("q")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q로 끝나야 함")
	}
	got := out.String()
	if !strings.HasPrefix(got, altScreenOn+cursorHide+autoWrapOff) {
		t.Fatalf("대체 화면·커서 숨김·줄바꿈 끔으로 시작해야 함: %q", got[:30])
	}
	if !strings.HasSuffix(got, autoWrapOn+cursorShow+altScreenOff) {
		t.Fatalf("줄바꿈·커서·화면을 되돌리고 끝나야 함: %q", got[len(got)-30:])
	}
	if e, r := raw.counts(); e != 1 || r != 1 {
		t.Fatalf("입력 모드 전환 %d번, 되돌리기 %d번", e, r)
	}
}

func TestWatchViewToggleDone(t *testing.T) {
	keysR, keysW := io.Pipe()
	defer keysW.Close()
	var out syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var seen []bool
	done := make(chan error, 1)
	go func() {
		done <- WatchView(ctx, &out, WatchOptions{Interval: time.Hour, TTY: true, Keys: keysR}, func(v View) string {
			mu.Lock()
			seen = append(seen, v.ShowDone)
			mu.Unlock()
			return fmt.Sprintf("showDone=%v\n", v.ShowDone)
		})
	}()
	waitUntil(t, "첫 프레임", func() bool { return strings.Contains(out.String(), "showDone=false") })
	keysW.Write([]byte("d"))
	waitUntil(t, "펼친 프레임", func() bool { return strings.Contains(out.String(), "showDone=true") })
	keysW.Write([]byte("d"))
	waitUntil(t, "다시 접은 프레임", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(seen) == 3
	})
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(seen, []bool{false, true, false}) {
		t.Fatalf("d 토글 = %v", seen)
	}
}

func TestWatchViewRestoresOnCancelAndPanic(t *testing.T) {
	// 취소: 입력 모드를 한 번 되돌린다. 입력이 EOF여도(파이프 닫힘) 갱신은 계속된다.
	var raw fakeRaw
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	n := 0
	err := WatchView(ctx, &out, WatchOptions{Interval: time.Millisecond, TTY: true, Keys: strings.NewReader(""), Raw: raw.raw}, func(View) string {
		n++
		if n == 3 {
			cancel()
		}
		return "x\n"
	})
	if err != nil || n != 3 {
		t.Fatalf("err=%v 프레임 %d", err, n)
	}
	if e, r := raw.counts(); e != 1 || r != 1 {
		t.Fatalf("취소: 전환 %d번, 되돌리기 %d번", e, r)
	}
	if !strings.HasSuffix(out.String(), autoWrapOn+cursorShow+altScreenOff) {
		t.Fatal("취소 뒤 화면을 되돌려야 함")
	}

	// 패닉: 패닉을 그대로 올리되 입력 모드와 화면은 되돌린다.
	var raw2 fakeRaw
	var out2 syncBuffer
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("패닉이 올라와야 함")
			}
		}()
		_ = WatchView(context.Background(), &out2, WatchOptions{Interval: time.Hour, TTY: true, Keys: strings.NewReader(""), Raw: raw2.raw}, func(View) string {
			panic("boom")
		})
	}()
	if e, r := raw2.counts(); e != 1 || r != 1 {
		t.Fatalf("패닉: 전환 %d번, 되돌리기 %d번", e, r)
	}
	if got := out2.String(); got != altScreenOn+cursorHide+autoWrapOff+autoWrapOn+cursorShow+altScreenOff {
		t.Fatalf("패닉 뒤 출력 = %q", got)
	}
}

func TestWatchViewRawError(t *testing.T) {
	var out syncBuffer
	err := WatchView(context.Background(), &out, WatchOptions{Interval: time.Hour, TTY: true, Keys: strings.NewReader(""),
		Raw: func() (func() error, error) { return nil, errors.New("not a tty") }}, func(View) string { return "x\n" })
	if err == nil || !strings.Contains(err.Error(), "not a tty") {
		t.Fatalf("err = %v", err)
	}
	if out.String() != "" {
		t.Fatalf("모드를 못 바꾸면 화면을 건드리지 않아야 함: %q", out.String())
	}
}

// TestWatchViewKeysIgnoredWithoutTTY는 터미널이 아니면 키 입력이 있어도 지금처럼 프레임 전체를 차례로 쓰는지 확인한다.
func TestWatchViewKeysIgnoredWithoutTTY(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	n := 0
	called := false
	err := WatchView(ctx, &out, WatchOptions{Interval: time.Millisecond, Keys: strings.NewReader("G"), Height: func() int { return 2 },
		Raw: func() (func() error, error) { called = true; return func() error { return nil }, nil }}, func(View) string {
		n++
		if n == 2 {
			cancel()
		}
		return "a\nb\nc\n"
	})
	if err != nil || called {
		t.Fatalf("err=%v 모드 전환=%v", err, called)
	}
	if out.String() != "a\nb\nc\n\na\nb\nc\n" {
		t.Fatalf("비-TTY 출력 = %q", out.String())
	}
}
