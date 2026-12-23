package status

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeLauncher는 PATH에 있는 것으로 볼 실행 파일과 실행 결과를 정해 두고 실행한 argv를 모은다.
type fakeLauncher struct {
	found map[string]string
	fail  map[string]error // argv에 이 글자가 있으면 그 오류로 실패
	ran   [][]string
}

func (f *fakeLauncher) launcher(goos string) IDELauncher {
	return IDELauncher{
		GOOS: goos,
		LookPath: func(name string) (string, error) {
			if p, ok := f.found[name]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		},
		Start: func(argv []string) error {
			f.ran = append(f.ran, argv)
			for k, err := range f.fail {
				if strings.Contains(strings.Join(argv, " "), k) {
					return err
				}
			}
			return nil
		},
	}
}

func TestIDELauncherOpen(t *testing.T) {
	dir := t.TempDir()
	idea, rider, cursor := IDEs[0], IDEs[1], IDEs[2]

	// PATH의 CLI를 쓴다(앞 이름이 없으면 다음 이름).
	f := &fakeLauncher{found: map[string]string{"idea.sh": "/opt/idea/bin/idea.sh", "open": "/usr/bin/open"}}
	if err := f.launcher("linux").Open(idea, dir); err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{"/opt/idea/bin/idea.sh", dir}}; !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("idea 실행 = %v", f.ran)
	}

	// Linux에서 CLI가 없으면 설치 안내가 붙은 오류.
	f = &fakeLauncher{found: map[string]string{}}
	err := f.launcher("linux").Open(rider, dir)
	if err == nil || !strings.Contains(err.Error(), "rider·rider.sh") || !strings.Contains(err.Error(), "Command-line Launcher") || len(f.ran) != 0 {
		t.Fatalf("Linux CLI 없음: %v %v", err, f.ran)
	}

	// macOS에서 CLI가 없으면 open -a로 앱 이름을 차례로 시도한다.
	f = &fakeLauncher{found: map[string]string{"open": "/usr/bin/open"},
		fail: map[string]error{"-a IntelliJ IDEA /": errors.New("Unable to find application")}}
	if err := f.launcher("darwin").Open(idea, dir); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"/usr/bin/open", "-a", "IntelliJ IDEA", dir}, {"/usr/bin/open", "-a", "IntelliJ IDEA Ultimate", dir}}
	if !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("open -a 시도 = %v", f.ran)
	}

	// macOS에서 앱도 없으면 시도한 이유를 모두 담는다.
	f = &fakeLauncher{found: map[string]string{"open": "/usr/bin/open"}, fail: map[string]error{"Cursor": errors.New("Unable to find application named 'Cursor'")}}
	err = f.launcher("darwin").Open(cursor, dir)
	if err == nil || !strings.Contains(err.Error(), "Unable to find application named 'Cursor'") || !strings.Contains(err.Error(), "Install 'cursor' command") {
		t.Fatalf("macOS 앱 없음: %v", err)
	}

	// CLI 실행이 곧바로 실패하면 이유를 돌려준다.
	f = &fakeLauncher{found: map[string]string{"cursor": "/usr/local/bin/cursor"}, fail: map[string]error{"cursor": errors.New("exit status 1: boom")}}
	if err := f.launcher("linux").Open(cursor, dir); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("실행 실패: %v", err)
	}

	// 경로가 없거나 상대 경로면 실행하지 않는다.
	f = &fakeLauncher{found: map[string]string{"cursor": "/usr/local/bin/cursor"}}
	for _, p := range []string{filepath.Join(dir, "gone"), "relative/path", "-rf"} {
		if err := f.launcher("linux").Open(cursor, p); err == nil {
			t.Errorf("%q: 오류여야 함", p)
		}
	}
	if len(f.ran) != 0 {
		t.Fatalf("잘못된 경로로 실행함: %v", f.ran)
	}
}

func TestStartDetached(t *testing.T) {
	bin := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(bin, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	marker := filepath.Join(bin, "args")
	ok := script("ok", `printf '%s' "$1" > '`+marker+`'`)
	if err := startDetached([]string{ok, "/some/path"}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(marker); string(got) != "/some/path" {
		t.Fatalf("인자 = %q", got)
	}
	fail := script("fail", "echo 'first line' >&2; printf 'Unable to open \\033[31mpath\\033[0m\\n' >&2; exit 3")
	err := startDetached([]string{fail}, 5*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "Unable to open") || strings.Contains(err.Error(), "\x1b") {
		t.Fatalf("곧바로 실패: %v", err)
	}
	// 오래 떠 있는 앱은 기다리지 않고 실행된 것으로 본다.
	slow := script("slow", "sleep 5")
	start := time.Now()
	if err := startDetached([]string{slow}, 50*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("떠 있는 앱을 기다리면 안 됨")
	}
	if err := startDetached([]string{filepath.Join(bin, "missing")}, time.Second); err == nil {
		t.Fatal("없는 실행 파일은 오류여야 함")
	}
}

func TestIDEMenu(t *testing.T) {
	wts := []Worktree{{Slug: "alpha", Path: "/wt/alpha"}, {Slug: "beta-long", Path: "/wt/beta"}}
	m := &ideMenu{worktrees: wts, ides: IDEs}
	lines := m.lines(0)
	if lines[0] != "Open in IDE — choose a worktree" || lines[2] != "> alpha      /wt/alpha" || lines[3] != "  beta-long  /wt/beta" || lines[len(lines)-1] != menuHint {
		t.Fatalf("worktree 단계 = %q", lines)
	}
	// 위로 가면 끝으로 돈다.
	if c, closed := m.handle(keyUp); c != nil || closed || m.sel != 1 {
		t.Fatalf("↑ = %v %v %d", c, closed, m.sel)
	}
	m.handle(keyEnter)
	lines = m.lines(0)
	if !strings.HasPrefix(lines[0], "Open beta-long (/wt/beta)") || lines[2] != "> IntelliJ IDEA" || lines[4] != "  Cursor" {
		t.Fatalf("앱 단계 = %q", lines)
	}
	m.handle(keyDown)
	c, closed := m.handle(keyEnter)
	if !closed || c == nil || c.slug != "beta-long" || c.path != "/wt/beta" || c.ide.Name != "Rider" {
		t.Fatalf("확정 = %+v %v", c, closed)
	}
	for _, k := range []key{keyEscape, keyQuit} {
		m := &ideMenu{worktrees: wts, ides: IDEs}
		if c, closed := m.handle(k); c != nil || !closed {
			t.Fatalf("%v는 취소여야 함", k)
		}
	}
	// 화면보다 항목이 많으면 고른 항목이 보이게 자르고 위치를 보여 준다.
	var many []Worktree
	for i := 0; i < 10; i++ {
		many = append(many, Worktree{Slug: string(rune('a' + i)), Path: "/wt"})
	}
	m = &ideMenu{worktrees: many, ides: IDEs}
	m.handle(keyEnd)
	lines = m.lines(6)
	if len(lines) != 6 || lines[2] != "  h  /wt" || lines[4] != "> j  /wt" || !strings.HasPrefix(lines[5], "10/10 · ") {
		t.Fatalf("잘린 메뉴 = %q", lines)
	}
	// 제어 문자는 지운다.
	m = &ideMenu{worktrees: []Worktree{{Slug: "x\x1b[2Jy", Path: "/wt/x"}}, ides: IDEs}
	if strings.Contains(strings.Join(m.lines(0), "\n"), "\x1b") {
		t.Fatal("제어 문자가 남음")
	}
}

func TestReadKeysLoneEscape(t *testing.T) {
	r, w := io.Pipe()
	stop := make(chan struct{})
	defer close(stop)
	ch := readKeys(r, stop)
	w.Write([]byte("\x1b"))
	if k := <-ch; k != keyEscape {
		t.Fatalf("ESC 하나 = %v", k)
	}
	w.Write([]byte("\x1b[B"))
	if k := <-ch; k != keyDown {
		t.Fatalf("↓ = %v", k)
	}
	w.Close()
}

// watchIDE는 o 메뉴가 켜진 WatchView를 띄운다. 키는 keysW로 쓰고, 연 요청은 calls로 받는다.
type watchIDE struct {
	keysW *io.PipeWriter
	out   *syncBuffer
	done  chan error
	mu    sync.Mutex
	calls []ideChoice
}

func startWatchIDE(t *testing.T, ctx context.Context, wts []Worktree, open func(IDE, string) error) *watchIDE {
	t.Helper()
	keysR, keysW := io.Pipe()
	t.Cleanup(func() { keysW.Close() })
	h := &watchIDE{keysW: keysW, out: &syncBuffer{}, done: make(chan error, 1)}
	frames := 0
	go func() {
		h.done <- WatchView(ctx, h.out, WatchOptions{
			Interval: 10 * time.Millisecond, TTY: true, Keys: keysR, Height: func() int { return 20 },
			Worktrees: func() []Worktree { return wts },
			OpenIDE: func(ide IDE, path string) error {
				h.mu.Lock()
				h.calls = append(h.calls, ideChoice{path: path, ide: ide})
				h.mu.Unlock()
				return open(ide, path)
			},
		}, func(v View) string {
			frames++
			return "dashboard showDone=" + map[bool]string{true: "on", false: "off"}[v.ShowDone] + "\n"
		})
	}()
	waitUntil(t, "첫 프레임", func() bool { return strings.Contains(h.out.String(), "dashboard") })
	return h
}

func (h *watchIDE) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := h.keysW.Write([]byte(keys)); err != nil {
		t.Fatal(err)
	}
}

func (h *watchIDE) screen() string { return strings.Join(lastScreen(h.out.String()), "\n") }

func (h *watchIDE) quit(t *testing.T) {
	t.Helper()
	h.press(t, "q")
	select {
	case err := <-h.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("q로 끝나야 함")
	}
}

// TestWatchViewOpenIDE는 이슈 #47 수용 기준이다: o로 메뉴를 열고 키보드로 worktree와 앱을 골라 열고,
// 결과 안내를 본 뒤 기존 키(d, q)가 그대로 동작한다.
func TestWatchViewOpenIDE(t *testing.T) {
	wts := []Worktree{{Slug: "alpha", Path: "/wt/alpha"}, {Slug: "beta", Path: "/wt/beta"}}
	h := startWatchIDE(t, context.Background(), wts, func(IDE, string) error { return nil })
	h.press(t, "o")
	waitUntil(t, "worktree 메뉴", func() bool { return strings.Contains(h.screen(), "choose a worktree") })
	if s := h.screen(); !strings.Contains(s, "> alpha") || !strings.Contains(s, menuHint) || strings.Contains(s, "dashboard") {
		t.Fatalf("메뉴 화면 = %q", s)
	}
	// 메뉴 동안에는 갱신 주기가 대시보드를 다시 그리지 않는다.
	time.Sleep(50 * time.Millisecond)
	if !strings.Contains(h.screen(), "choose a worktree") {
		t.Fatalf("갱신이 메뉴를 덮음: %q", h.screen())
	}
	h.press(t, "j\r")
	waitUntil(t, "앱 메뉴", func() bool { return strings.Contains(h.screen(), "Open beta (/wt/beta) — choose an app") })
	h.press(t, "jj\r") // Cursor
	waitUntil(t, "결과 안내", func() bool { return strings.Contains(h.screen(), "Opened beta in Cursor (/wt/beta)") })
	if s := h.screen(); !strings.Contains(s, "dashboard showDone=off") {
		t.Fatalf("대시보드로 돌아와야 함: %q", s)
	}
	h.mu.Lock()
	calls := h.calls
	h.mu.Unlock()
	if len(calls) != 1 || calls[0].path != "/wt/beta" || calls[0].ide.Name != "Cursor" {
		t.Fatalf("연 요청 = %+v", calls)
	}
	// 다음 키는 안내를 지우고 원래 동작을 한다.
	h.press(t, "d")
	waitUntil(t, "d 펼침", func() bool { return strings.Contains(h.screen(), "dashboard showDone=on") })
	if strings.Contains(h.screen(), "Opened") {
		t.Fatalf("안내가 남음: %q", h.screen())
	}
	h.quit(t)
}

// TestWatchViewOpenIDECancelAndErrors는 취소·worktree 없음·실행 실패 뒤에도 대시보드를 계속 쓸 수 있는지 본다.
func TestWatchViewOpenIDECancelAndErrors(t *testing.T) {
	wts := []Worktree{{Slug: "alpha", Path: "/wt/alpha"}}
	h := startWatchIDE(t, context.Background(), wts, func(ide IDE, _ string) error {
		return errors.New("rider 실행 파일을 PATH에서 찾지 못했습니다")
	})
	// ESC로 취소하면 대시보드를 그대로 다시 그린다.
	h.press(t, "o")
	waitUntil(t, "메뉴", func() bool { return strings.Contains(h.screen(), "choose a worktree") })
	h.press(t, "\x1b")
	waitUntil(t, "ESC 취소", func() bool { return strings.HasPrefix(h.screen(), "dashboard showDone=off") })
	// 앱 단계에서 q는 메뉴만 닫는다.
	h.press(t, "o\r")
	waitUntil(t, "앱 메뉴", func() bool { return strings.Contains(h.screen(), "choose an app") })
	h.press(t, "q")
	waitUntil(t, "q 취소", func() bool { return strings.HasPrefix(h.screen(), "dashboard showDone=off") })
	// 실행 실패는 안내로 보이고 끝나지 않는다.
	h.press(t, "o\rj\r")
	waitUntil(t, "실패 안내", func() bool {
		return strings.Contains(h.screen(), "Could not open alpha in Rider: rider 실행 파일을 PATH에서 찾지 못했습니다")
	})
	h.press(t, "d")
	waitUntil(t, "d 동작", func() bool { return strings.Contains(h.screen(), "dashboard showDone=on") })
	h.quit(t)

	// worktree가 없으면 메뉴 대신 안내를 보인다.
	h = startWatchIDE(t, context.Background(), nil, func(IDE, string) error { t.Fatal("열면 안 됨"); return nil })
	h.press(t, "o")
	waitUntil(t, "없음 안내", func() bool { return strings.Contains(h.screen(), "No steward/ worktrees to open.") })
	h.press(t, "\r")
	waitUntil(t, "안내 지움", func() bool { return strings.HasPrefix(h.screen(), "dashboard") })
	h.quit(t)
}

// TestWatchViewOpenDisabled는 OpenIDE가 없으면 o가 아무것도 하지 않는지 본다.
func TestWatchViewOpenDisabled(t *testing.T) {
	keysR, keysW := io.Pipe()
	defer keysW.Close()
	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- WatchView(context.Background(), &out, WatchOptions{Interval: time.Hour, TTY: true, Keys: keysR}, func(View) string {
			return "dashboard\n"
		})
	}()
	waitUntil(t, "첫 프레임", func() bool { return strings.Contains(out.String(), "dashboard") })
	keysW.Write([]byte("oq"))
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "choose a worktree") {
		t.Fatal("OpenIDE 없이 메뉴가 열림")
	}
}
