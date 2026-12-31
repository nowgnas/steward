package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
)

// seedWorkers는 활성 3개와 Done 7개, 모두 10개의 워커를 기록한다.
func seedWorkers(t *testing.T) {
	t.Helper()
	ws := []state.Worker{
		{Slug: "act-run", CLI: "claude", Status: "running"},
		{Slug: "act-review", CLI: "codex", Status: "review"},
		{Slug: "act-blocked", CLI: "claude", Status: "blocked"},
	}
	for i := 1; i <= 7; i++ {
		ws = append(ws, state.Worker{Slug: fmt.Sprintf("done-%d", i), CLI: "claude", Status: "done"})
	}
	for i := range ws {
		ws[i].CreatedAt = fixedNow.Add(-time.Hour)
		ws[i].UpdatedAt = fixedNow.Add(-time.Minute)
	}
	err := state.Open(os.Getenv("STEWARD_STATE_DIR")).UpdateWorkers(func([]state.Worker) ([]state.Worker, error) { return ws, nil })
	if err != nil {
		t.Fatal(err)
	}
}

// screenAfter는 마지막으로 그린 화면(커서 홈 뒤, 화면 아래 지우기 전)이다.
func screenAfter(out string) string {
	i := strings.LastIndex(out, "\x1b[H")
	if i < 0 {
		return ""
	}
	s := out[i:]
	if j := strings.Index(s, "\x1b[J"); j >= 0 {
		s = s[:j]
	}
	return s
}

// TestStatusWatchKeysScrollAndDone은 이슈 #42 수용 기준을 명령 단위로 확인한다:
// 높이 20줄·워커 10개에서 Done은 접혀 있고, d로 펼치며, G로 끝까지 보고, q로 끝나면 터미널을 되돌린다.
func TestStatusWatchKeysScrollAndDone(t *testing.T) {
	isolate(t)
	seedWorkers(t)
	keysR, keysW := io.Pipe()
	defer keysW.Close()
	var stdout lockedBuffer
	var stderr bytes.Buffer
	a := statusApp(fixedNow, &stdout, &stderr)
	a.tty = func(io.Writer) bool { return true }
	a.watchInput = keysR
	a.termHeight = func() int { return 20 }
	done := make(chan int, 1)
	go func() {
		done <- a.run([]string{"status", "-w", "--interval", "20ms", "--no-color", "--width", "100", "--repo", t.TempDir()})
	}()
	waitFor(t, func() bool { return strings.Contains(stdout.String(), "Done 7 collapsed") }, "접힌 Done")
	screen := screenAfter(stdout.String())
	if strings.Count(screen, "\n") != 19 {
		t.Fatalf("화면은 20행이어야 함: %d\n%s", strings.Count(screen, "\n")+1, screen)
	}
	for _, want := range []string{"j/k scroll · d done · o open in IDE · q quit", "act-run", "act-review", "act-blocked", "more lines"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("첫 화면에 %q가 있어야 함:\n%s", want, screen)
		}
	}
	if strings.Contains(stdout.String(), "done-1") {
		t.Fatal("Done 워커는 기본으로 접혀야 함")
	}

	keysW.Write([]byte("d"))
	waitFor(t, func() bool { return strings.Contains(stdout.String(), "done-1") }, "펼친 Done")
	keysW.Write([]byte("G"))
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "↓ 0 more lines") }, "끝 화면")
	// 갱신 뒤에도 끝 위치가 유지된다.
	n := strings.Count(stdout.String(), "\x1b[H")
	waitFor(t, func() bool { return strings.Count(stdout.String(), "\x1b[H") >= n+2 }, "두 번 갱신")
	if screen = screenAfter(stdout.String()); !strings.Contains(screen, "↓ 0 more lines") || !strings.Contains(screen, "Recent events") {
		t.Fatalf("갱신 뒤에도 끝 화면이어야 함:\n%s", screen)
	}

	keysW.Write([]byte("q"))
	if code := waitExit(t, done); code != exitOK {
		t.Fatalf("q로 0이어야 함: %d %s", code, stderr.String())
	}
	if out := stdout.String(); !strings.HasPrefix(out, termEnter+"\x1b[?7l") || !strings.HasSuffix(out, "\x1b[?7h"+termRestore) {
		t.Fatalf("줄바꿈·커서·화면을 되돌려야 함: %q…%q", out[:20], out[len(out)-20:])
	}
}

// TestStatusWatchAllStartsExpanded는 --all이면 Done을 펼친 채 시작하고, --watch 없이 쓰면 사용법 오류인지 확인한다.
func TestStatusWatchAllStartsExpanded(t *testing.T) {
	isolate(t)
	seedWorkers(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout lockedBuffer
	var stderr bytes.Buffer
	a := statusApp(fixedNow, &stdout, &stderr)
	a.ctx = ctx
	a.tty = func(io.Writer) bool { return true }
	a.watchInput = strings.NewReader("")
	a.termHeight = func() int { return 200 }
	done := make(chan int, 1)
	go func() { done <- a.run([]string{"status", "-w", "--all", "--interval", "20ms", "--repo", t.TempDir()}) }()
	waitFor(t, func() bool { return strings.Contains(stdout.String(), "done-7") }, "펼친 Done")
	cancel()
	if code := waitExit(t, done); code != exitOK {
		t.Fatalf("code=%d %s", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "collapsed") {
		t.Fatal("--all이면 접기 줄이 없어야 함")
	}

	var out, errb bytes.Buffer
	if code := statusApp(fixedNow, &out, &errb).run([]string{"status", "--all"}); code != exitUsage || !strings.Contains(errb.String(), "--all은 --watch") {
		t.Fatalf("--watch 없는 --all = %d %q", code, errb.String())
	}
}

// TestStatusOneShotAndJSONShowDone은 한 번 출력과 --json은 지금처럼 Done 워커를 모두 보여 주는지 확인한다.
func TestStatusOneShotAndJSONShowDone(t *testing.T) {
	isolate(t)
	seedWorkers(t)
	for _, args := range [][]string{{"status"}, {"status", "--json"}} {
		var out, errb bytes.Buffer
		a := statusApp(fixedNow, &out, &errb)
		a.tty = func(io.Writer) bool { return true }
		a.watchInput = strings.NewReader("G")
		if code := a.run(append(args, "--repo", t.TempDir())); code != exitOK {
			t.Fatalf("%v: code=%d %s", args, code, errb.String())
		}
		if !strings.Contains(out.String(), "done-7") || strings.Contains(out.String(), "collapsed") {
			t.Fatalf("%v는 Done을 모두 보여야 함:\n%s", args, out.String())
		}
	}
}

// TestStatusWatchOpenIDE는 이슈 #47 수용 기준을 명령 단위로 확인한다: status --watch에서 o로 worktree 메뉴를 열고
// Enter 두 번으로 첫 worktree를 IntelliJ IDEA로 연 뒤, 결과 안내를 보고 q로 끝낸다.
func TestStatusWatchOpenIDE(t *testing.T) {
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// worktree는 <repo의 부모>/repo-wt/job에 생긴다. 임시 폴더 길이와 상관없이 폭 120에서 앱 단계 제목
	// "Open job (<경로>) — choose an app"이 넘치도록 긴 폴더를 끼워, 경로를 줄이는 처리를 늘 거치게 한다(이슈 #98).
	repo := filepath.Join(t.TempDir(), strings.Repeat("long-parent-folder-", 6), "repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	code, out, stderr := runApp("", "wt", "create", "job", "--repo", repo, "--json")
	if code != exitOK {
		t.Fatalf("wt create: %d %s", code, stderr)
	}
	var wt struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &wt); err != nil {
		t.Fatal(err)
	}
	if title := "Open job (" + wt.Path + ") — choose an app"; status.DisplayWidth(title) <= 120 {
		t.Fatalf("앱 단계 제목이 폭 120을 넘어야 함: %d %q", status.DisplayWidth(title), title)
	}

	keysR, keysW := io.Pipe()
	defer keysW.Close()
	var stdout lockedBuffer
	var errb bytes.Buffer
	a := statusApp(fixedNow, &stdout, &errb)
	a.tty = func(io.Writer) bool { return true }
	a.watchInput = keysR
	a.termHeight = func() int { return 60 }
	opened := make(chan string, 1)
	a.openIDE = func(ide status.IDE, path string) error {
		opened <- ide.Name + " " + path
		return nil
	}
	done := make(chan int, 1)
	go func() {
		done <- a.run([]string{"status", "-w", "--interval", "20ms", "--no-color", "--width", "120", "--repo", repo})
	}()
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "o open in IDE") }, "o 안내")
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "job") }, "worktree 표")
	keysW.Write([]byte("o"))
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "choose a worktree") }, "worktree 메뉴")
	keysW.Write([]byte("\r"))
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "choose an app") }, "앱 메뉴")
	keysW.Write([]byte("\r"))
	select {
	case got := <-opened:
		if got != "IntelliJ IDEA "+wt.Path {
			t.Fatalf("연 요청 = %q, 기대 worktree %s", got, wt.Path)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("IDE를 열지 않음")
	}
	waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "Opened job in IntelliJ IDEA") }, "결과 안내")
	keysW.Write([]byte("q"))
	if code := waitExit(t, done); code != exitOK {
		t.Fatalf("q로 0이어야 함: %d %s", code, errb.String())
	}
}

// TestStatusWatchOpenWorkerOtherRepo는 이슈 #81 수용 기준을 명령 단위로 확인한다: --repo로 고른 저장소와 다른
// 저장소에 있는 완료 워커의 worktree도, Git 저장소 밖에서 띄워도, o 메뉴에 상태·저장소 이름과 함께 보이고 그 폴더를 열 수 있다.
func TestStatusWatchOpenWorkerOtherRepo(t *testing.T) {
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	base := t.TempDir()
	here, other := filepath.Join(base, "here"), filepath.Join(base, "other")
	for _, repo := range []string{here, other} {
		for _, args := range [][]string{
			{"init", "-q", "-b", "main", repo},
			{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		} {
			if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v %s", args, err, out)
			}
		}
	}
	code, out, stderr := runApp("", "wt", "create", "far", "--repo", other, "--json")
	if code != exitOK {
		t.Fatalf("wt create: %d %s", code, stderr)
	}
	var wt struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &wt); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"worker", "add", "far", "--cli", "claude", "--worktree", wt.Path},
		{"worker", "update", "far", "--status", "done"},
	} {
		if code, _, stderr := runApp("", args...); code != exitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}

	// 저장소 안(here)과 Git 저장소가 아닌 폴더(plain) 양쪽에서 같은 메뉴가 나와야 한다.
	plain := filepath.Join(base, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{here, plain} {
		keysR, keysW := io.Pipe()
		t.Cleanup(func() { keysW.Close() })
		var stdout lockedBuffer
		var errb bytes.Buffer
		a := statusApp(fixedNow, &stdout, &errb)
		a.tty = func(io.Writer) bool { return true }
		a.watchInput = keysR
		a.termHeight = func() int { return 60 }
		opened := make(chan string, 1)
		a.openIDE = func(ide status.IDE, path string) error {
			opened <- ide.Name + " " + path
			return nil
		}
		done := make(chan int, 1)
		go func() {
			done <- a.run([]string{"status", "-w", "--interval", "20ms", "--no-color", "--width", "160", "--repo", dir})
		}()
		waitFor(t, func() bool { return strings.Contains(screenAfter(stdout.String()), "o open in IDE") }, "o 안내")
		keysW.Write([]byte("o"))
		waitFor(t, func() bool {
			s := screenAfter(stdout.String())
			return strings.Contains(s, "choose a worktree") && strings.Contains(s, "> far  done  other  ")
		}, "다른 저장소의 완료 워커")
		keysW.Write([]byte("\r\r"))
		select {
		case got := <-opened:
			if got != "IntelliJ IDEA "+wt.Path {
				t.Fatalf("연 요청 = %q, 기대 %s", got, wt.Path)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("IDE를 열지 않음")
		}
		keysW.Write([]byte("q"))
		if code := waitExit(t, done); code != exitOK {
			t.Fatalf("q로 0이어야 함: %d %s", code, errb.String())
		}
	}
}
