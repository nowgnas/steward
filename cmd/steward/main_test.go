package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/hook"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

// isolate는 사용자 설정·상태 폴더를 읽지 않도록 환경을 임시 경로로 돌린다.
func isolate(t *testing.T) {
	t.Helper()
	// 심볼릭 링크를 푼 경로를 HOME으로 쓴다. macOS의 임시 폴더는 /var → /private/var 링크라서,
	// 풀지 않으면 코드가 푼 경로와 테스트가 기대한 경로가 어긋난다.
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("STEWARD_CONFIG", filepath.Join(home, "none.json"))
	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("TERM", "xterm-256color") // TERM=dumb면 status가 색상·대체 화면을 끈다
}

func runApp(stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

func TestExitCodes(t *testing.T) {
	isolate(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"version", []string{"version"}, exitOK},
		{"help", []string{"help"}, exitOK},
		{"route", []string{"route", "--task", "impl"}, exitOK},
		{"route review agy", []string{"route", "--task", "review", "--impl", "agy"}, exitOK},
		{"route table", []string{"route", "--table", "--markdown"}, exitOK},
		{"인자 없음", nil, exitUsage},
		{"모르는 명령", []string{"deploy"}, exitUsage},
		{"모르는 task", []string{"route", "--task", "deploy"}, exitUsage},
		{"모르는 impl", []string{"route", "--task", "review", "--impl", "gemini"}, exitUsage},
		{"impl에 --impl", []string{"route", "--task", "impl", "--impl", "codex"}, exitUsage},
		{"fix에 --impl", []string{"route", "--task", "fix", "--impl", "claude"}, exitUsage},
		{"read에 --impl", []string{"route", "--task", "read", "--impl", "agy"}, exitUsage},
		{"route design", []string{"route", "--task", "design"}, exitOK},
		{"route docs", []string{"route", "--task", "docs"}, exitOK},
		{"route general", []string{"route", "--task", "general"}, exitOK},
		{"docs에 --impl", []string{"route", "--task", "docs", "--impl", "claude"}, exitUsage},
		{"모르는 옵션", []string{"route", "--bogus"}, exitUsage},
		{"wt 잘못된 slug", []string{"wt", "create", "Bad_Slug"}, exitUsage},
		{"include-fresh는 clean에서만", []string{"wt", "list", "--include-fresh"}, exitUsage},
		{"keep-artifacts는 clean에서만", []string{"wt", "list", "--keep-artifacts"}, exitUsage},
		{"discard-ignored는 clean에서만", []string{"wt", "create", "x", "--discard-ignored"}, exitUsage},
		{"hook 하위 명령 없음", []string{"hook"}, exitUsage},
		{"hook 모르는 하위 명령", []string{"hook", "post-tool-use"}, exitUsage},
		{"hook 하위 명령 뒤 인자", []string{"hook", "session-touch", "x"}, exitUsage},
		{"git 저장소 아님", []string{"wt", "list", "--repo", t.TempDir()}, exitError},
		{"route live", []string{"route", "--task", "impl", "--live"}, exitOK},
		{"route live table", []string{"route", "--table", "--live"}, exitUsage},
		{"route live 모르는 task", []string{"route", "--task", "deploy", "--live"}, exitUsage},
		{"route 모르는 하위 명령", []string{"route", "status"}, exitUsage},
		{"report 인자 없음", []string{"route", "report"}, exitUsage},
		{"report 모르는 cli", []string{"route", "report", "--cli", "gemini", "--status", "ok"}, exitUsage},
		{"report 모르는 상태", []string{"route", "report", "--cli", "claude", "--status", "busy"}, exitUsage},
		{"report ok에 reset", []string{"route", "report", "--cli", "claude", "--status", "ok", "--reset", "2026-12-21T06:00:00Z"}, exitUsage},
		{"report 위치 인자", []string{"route", "report", "x", "--cli", "claude", "--status", "ok"}, exitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runApp("", tc.args...)
			if code != tc.want {
				t.Fatalf("종료 코드 = %d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}

func TestUsageListsAllRouteTasks(t *testing.T) {
	want := "--task <" + strings.Join(route.Tasks(), "|") + ">"
	if !strings.Contains(usageText, want) {
		t.Fatalf("사용법 문구에 %q 없음. route 배정표의 작업 유형과 맞춰 주세요", want)
	}
}

func TestRouteReviewImplAgy(t *testing.T) {
	isolate(t)
	code, out, _ := runApp("", "route", "--task", "review", "--impl", "agy", "--json")
	want := `{"task":"review","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}` + "\n"
	if code != exitOK || out != want {
		t.Fatalf("code=%d out=%q, want %q", code, out, want)
	}
}

func TestHookDenyExitsZero(t *testing.T) {
	isolate(t)
	code, out, _ := runApp(`{"tool_name":"Edit","tool_input":{"file_path":"/tmp/x.go"}}`, "hook", "pre-tool-use")
	if code != exitOK {
		t.Fatalf("hook은 차단해도 종료 코드 0이어야 함: %d", code)
	}
	if out != hook.DenyOutput {
		t.Fatalf("차단 JSON이 아님: %q", out)
	}

	code, out, _ = runApp(`{"tool_name":"Bash","tool_input":{"command":"steward git status"}}`, "hook", "pre-tool-use")
	if code != exitOK || out != "" {
		t.Fatalf("허용은 출력 없이 0이어야 함: code=%d out=%q", code, out)
	}

	code, out, _ = runApp(`not json`, "hook", "pre-tool-use")
	if code != exitOK || out != hook.DenyOutput {
		t.Fatalf("깨진 입력도 0 종료 + 차단이어야 함: code=%d out=%q", code, out)
	}
}

func TestHookRelativeStateDirDenies(t *testing.T) {
	isolate(t)
	t.Setenv("STEWARD_STATE_DIR", "rel")
	code, out, _ := runApp(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`, "hook", "pre-tool-use")
	if code != exitOK || out != hook.DenyOutput {
		t.Fatalf("상대 경로 STEWARD_STATE_DIR이면 0 종료 + 차단이어야 함: code=%d out=%q", code, out)
	}
}

var fixedNow = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC) // 14:00 KST

func runAt(now time.Time, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return now }}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

// TestRouteReportThenLive는 report로 남긴 쿨다운을 --live가 읽어 폴백을 고르고,
// 모든 후보가 쿨다운이면 종료 코드 3, 리셋 시각이 지나면 자동으로 풀리는지 확인한다.
func TestRouteReportThenLive(t *testing.T) {
	isolate(t)
	code, out, stderr := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "limited", "--reset", "2026-12-21T14:10:00+09:00")
	if code != exitOK || out != "claude 쿨다운 기록: 2026-12-21 14:10 KST까지\n" {
		t.Fatalf("report: code=%d out=%q stderr=%q", code, out, stderr)
	}

	code, out, _ = runAt(fixedNow, "route", "--task", "impl", "--live", "--json")
	var rec struct {
		Version     int    `json:"version"`
		CLI         string `json:"cli"`
		ReasonCode  string `json:"reasonCode"`
		Reason      string `json:"reason"`
		ModelSource string `json:"modelSource"`
	}
	if err := json.Unmarshal([]byte(out), &rec); err != nil {
		t.Fatalf("JSON 아님: %q", out)
	}
	if code != exitOK || rec.Version != 1 || rec.CLI != "codex" || rec.ReasonCode != "cooldown" || rec.ModelSource != "default" ||
		rec.Reason != "claude 쿨다운(리셋 2026-12-21 14:10 KST)" {
		t.Fatalf("live: code=%d %+v", code, rec)
	}

	// codex도 막히면 impl 후보가 모두 쿨다운 → 종료 코드 3, 가장 빠른 해제(claude 14:10).
	if code, _, _ := runAt(fixedNow, "route", "report", "--cli", "codex", "--status", "limited"); code != exitOK {
		t.Fatalf("report codex: %d", code)
	}
	code, out, stderr = runAt(fixedNow, "route", "--task", "impl", "--live", "--json")
	if code != exitNoCLI || !strings.Contains(out, `"availableAt":"2026-12-21T05:10:00Z"`) || !strings.Contains(stderr, "2026-12-21 14:10 KST") {
		t.Fatalf("전체 쿨다운: code=%d out=%q stderr=%q", code, out, stderr)
	}
	// 종료 코드를 보지 않는 스크립트가 빈 CLI 이름을 쓰지 않도록 cli·model은 빠진다.
	for _, key := range []string{`"cli":`, `"model":`, `"modelSource":`} {
		if strings.Contains(strings.SplitN(out, `"skipped"`, 2)[0], key) {
			t.Fatalf("전체 쿨다운 JSON에 %s가 있으면 안 됨: %q", key, out)
		}
	}

	// 리셋 시각이 지나면 claude가 다시 고른다(codex는 기본 30분이라 아직 쿨다운).
	code, out, _ = runAt(fixedNow.Add(11*time.Minute), "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: claude") {
		t.Fatalf("리셋 후: code=%d out=%q", code, out)
	}

	// ok 보고는 쿨다운을 푼다.
	code, out, _ = runAt(fixedNow, "route", "report", "--cli", "codex", "--status", "ok", "--json")
	if code != exitOK || out != `{"version":1,"cli":"codex","status":"ok"}`+"\n" {
		t.Fatalf("ok report: code=%d out=%q", code, out)
	}
}

func TestRouteReportBadResetUsesDefault(t *testing.T) {
	isolate(t)
	for _, reset := range []string{"14:10", "2026-12-21T04:00:00Z"} {
		code, out, stderr := runAt(fixedNow, "route", "report", "--cli", "agy", "--status", "limited", "--reset", reset)
		if code != exitOK || out != "agy 쿨다운 기록: 2026-12-21 14:30 KST까지\n" || !strings.Contains(stderr, "기본 쿨다운") {
			t.Fatalf("%s: code=%d out=%q stderr=%q", reset, code, out, stderr)
		}
	}
}

func TestRouteReportUsesConfigCooldown(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"cooldownMinutes": 90, "models": {"codex": "gpt-x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	code, out, _ := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "limited")
	if code != exitOK || out != "claude 쿨다운 기록: 2026-12-21 15:30 KST까지\n" {
		t.Fatalf("code=%d out=%q", code, out)
	}
	code, out, _ = runAt(fixedNow, "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: codex (gpt-x, 모델 출처 config)") {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestRouteLiveCorruptLimitsIsError(t *testing.T) {
	isolate(t)
	dir := os.Getenv("STEWARD_STATE_DIR")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "limits.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runAt(fixedNow, "route", "--task", "impl", "--live"); code != exitError || !strings.Contains(stderr, "corrupt-") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

func TestInvalidModelsConfigFailsAnyCommand(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"models": {"gemini": "x"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	code, _, stderr := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "ok")
	if code != exitError || !strings.Contains(stderr, "models") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

// workerEnv는 git 저장소와 steward worktree 하나를 만들고, 가짜 워커 CLI 스크립트를 쓸 폴더를 돌려준다.
func workerEnv(t *testing.T) (wtPath, binDir string) {
	t.Helper()
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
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
	var res struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	return res.Path, t.TempDir()
}

// TestWtCreateBranch는 wt create의 브랜치 이름 결정(--branch·대화형 프롬프트·비대화형 기본값)을 본다.
func TestWtCreateBranch(t *testing.T) {
	isolate(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := filepath.Join(t.TempDir(), "repo")
	for _, args := range [][]string{
		{"init", "-q", "-b", "main", repo},
		{"-C", repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	// create는 stdin·stderr가 터미널인지와 --json 여부를 정해 wt create를 실행하고 쓴 브랜치 이름을 돌려준다.
	type tty struct{ stdin, stderr bool }
	create := func(t *testing.T, term tty, asJSON bool, stdin string, args ...string) (int, string, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		a := app{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr,
			stdinTTY: func() bool { return term.stdin },
			tty:      func(w io.Writer) bool { return w == io.Writer(&stderr) && term.stderr }}
		argv := []string{"wt", "create", "--repo", repo}
		if asJSON {
			argv = append(argv, "--json")
		}
		code := a.run(append(argv, args...))
		if code != exitOK {
			return code, "", stderr.String()
		}
		if asJSON {
			var res struct {
				Branch string `json:"branch"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
				t.Fatalf("JSON: %v %q", err, stdout.String())
			}
			return code, res.Branch, stderr.String()
		}
		for _, line := range strings.Split(stdout.String(), "\n") {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), "브랜치:"); ok {
				return code, strings.TrimSpace(v), stderr.String()
			}
		}
		t.Fatalf("출력에 브랜치가 없음: %q", stdout.String())
		return code, "", ""
	}
	both := tty{stdin: true, stderr: true}

	// 비대화형: 입력이 있어도 묻지 않고 steward/<slug>를 쓴다.
	code, branch, stderr := create(t, tty{}, false, "ignored\n", "auto")
	if code != exitOK || branch != "steward/auto" || strings.Contains(stderr, "브랜치 이름") {
		t.Fatalf("비대화형: %d %q %q", code, branch, stderr)
	}
	// 대화형 + Enter: 기본값.
	code, branch, stderr = create(t, both, false, "\n", "enter")
	if code != exitOK || branch != "steward/enter" || !strings.Contains(stderr, "브랜치 이름 [steward/enter]") {
		t.Fatalf("대화형 Enter: %d %q %q", code, branch, stderr)
	}
	// 대화형 + 입력: 그 이름을 그대로 쓴다.
	code, branch, stderr = create(t, both, false, "feature/typed\n", "typed")
	if code != exitOK || branch != "feature/typed" {
		t.Fatalf("대화형 입력: %d %q %q", code, branch, stderr)
	}
	// stdin만 터미널이고 stderr가 리다이렉트됐으면 안내가 보이지 않으므로 묻지 않는다.
	code, branch, stderr = create(t, tty{stdin: true}, false, "feature/hidden\n", "hidden")
	if code != exitOK || branch != "steward/hidden" || strings.Contains(stderr, "브랜치 이름") {
		t.Fatalf("stderr 리다이렉트: %d %q %q", code, branch, stderr)
	}
	// --json은 둘 다 터미널이어도 묻지 않는다(pty를 잡은 자동화가 멈추지 않게).
	code, branch, stderr = create(t, both, true, "feature/json\n", "json")
	if code != exitOK || branch != "steward/json" || strings.Contains(stderr, "브랜치 이름") {
		t.Fatalf("--json: %d %q %q", code, branch, stderr)
	}
	// --branch: 묻지 않고 그 이름을 쓴다.
	code, branch, stderr = create(t, both, false, "", "flag", "--branch", "fix/flag")
	if code != exitOK || branch != "fix/flag" || strings.Contains(stderr, "브랜치 이름") {
		t.Fatalf("--branch: %d %q %q", code, branch, stderr)
	}
	// 잘못된 slug는 브랜치 이름을 묻기 전에 사용법 오류로 끝난다(runWorktree가 wtCreate 전에 검사).
	if code, _, stderr := create(t, both, false, "feature/x\n", "Bad_Slug"); code != exitUsage || strings.Contains(stderr, "브랜치 이름 [") {
		t.Fatalf("잘못된 slug: %d %q", code, stderr)
	}
	// 잘못된 브랜치 이름은 사용법 오류다.
	if code, _, stderr := create(t, tty{}, true, "", "bad", "--branch", "a..b"); code != exitUsage {
		t.Fatalf("잘못된 --branch: %d %q", code, stderr)
	}
	// --branch는 wt create 전용이다.
	if code, _, _ := runApp("", "wt", "list", "--repo", repo, "--branch", "x"); code != exitUsage {
		t.Fatalf("wt list --branch: %d", code)
	}
}

// basePath는 git과 시스템 기본 도구(/usr/bin, /bin)만 있는 PATH다.
// 이 PC에 설치된 실제 claude·codex가 테스트에서 실행되지 않게 한다.
// macOS는 sed·awk·grep 같은 도구가 /bin이 아닌 /usr/bin에 있어서 /usr/bin도 넣는다.
func basePath(t *testing.T) string {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	seen := map[string]bool{}
	for _, d := range []string{filepath.Dir(git), "/usr/bin", "/bin"} {
		if !seen[d] {
			seen[d] = true
			dirs = append(dirs, d)
		}
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// stdin을 EOF까지 읽는 워커로, 열린 파이프 때문에 실행이 멈추지 않는지 확인한다.
func TestWorkerRunIgnoresOpenPipeStdin(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", "cat")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	var stdout, stderr bytes.Buffer
	a := app{stdin: reader, stdout: &stdout, stderr: &stderr}
	done := make(chan int, 1)
	go func() {
		done <- a.run([]string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex", "exec", "prompt text"})
	}()
	select {
	case code := <-done:
		if stderr.String() != "steward: stdin(파이프)을 워커에 넘기지 않습니다. 넘기려면 --stdin\n"+missingResultLine("job", 0) {
			t.Fatalf("stderr=%q", stderr.String())
		}
		if code != exitOK || stdout.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
	case <-time.After(5 * time.Second):
		// 회귀 시 파이프를 닫아 워커와 복사 goroutine까지 회수한다.
		writer.Close()
		<-done
		t.Fatal("worker run이 열린 stdin의 EOF를 기다림")
	}
}

func TestWorkerRunStdinPassesPipeInput(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", "cat")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()
	const input = "piped worker instructions\n"
	written := make(chan error, 1)
	go func() {
		_, err := io.WriteString(writer, input)
		writer.Close()
		written <- err
	}()
	var stdout, stderr bytes.Buffer
	a := app{stdin: reader, stdout: &stdout, stderr: &stderr}
	code := a.run([]string{"worker", "run", "--cli", "codex", "--dir", wt, "--stdin", "--", "codex", "exec", "prompt text"})
	reader.Close()
	if err := <-written; err != nil {
		t.Fatal(err)
	}
	if code != exitOK || stdout.String() != input {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestWorkerRunPassesFileStdin(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", "cat")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	const input = "file worker instructions\n"
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	var stdout, stderr bytes.Buffer
	a := app{stdin: reader, stdout: &stdout, stderr: &stderr}
	code := a.run([]string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex", "exec", "prompt text"})
	if code != exitOK || stdout.String() != input || stderr.String() != missingResultLine("job", 0) {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

// TestWorkerRunRecordsLimit는 worker run이 한도 오류를 감지해 limits.json에 기록하고 --live가
// 그 CLI를 건너뛰며, 다음 성공 실행이 쿨다운을 푸는지 확인한다.
func TestWorkerRunRecordsLimit(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "claude", `echo "Claude usage limit reached" >&2; exit 1`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))

	code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "-p", "작업 지시")
	if code != 1 || !strings.Contains(stderr, "2026-12-21 14:30 KST까지 쿨다운") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	code, out, _ := runAt(fixedNow, "route", "--task", "impl", "--live")
	if code != exitOK || !strings.Contains(out, "추천: codex") {
		t.Fatalf("live: code=%d out=%q", code, out)
	}

	okDir := t.TempDir()
	writeScript(t, okDir, "claude", `pwd; exit 0`)
	t.Setenv("PATH", okDir+string(os.PathListSeparator)+basePath(t))
	code, out, stderr = runAt(fixedNow.Add(time.Minute), "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude")
	if code != exitOK || !strings.Contains(stderr, "쿨다운을 풀었습니다") {
		t.Fatalf("성공 실행: code=%d stderr=%q", code, stderr)
	}
	if real, _ := filepath.EvalSymlinks(wt); strings.TrimSpace(out) != real && strings.TrimSpace(out) != wt {
		t.Fatalf("worktree에서 실행해야 함: pwd=%q", out)
	}
	if code, out, _ := runAt(fixedNow.Add(time.Minute), "route", "--task", "impl", "--live"); code != exitOK || !strings.Contains(out, "추천: claude") {
		t.Fatalf("해제 후: code=%d out=%q", code, out)
	}
}

func TestWorkerRunPassesExitCodeWithoutLimit(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", `echo "tests failed" >&2; exit 7`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex")
	if code != 7 || strings.Contains(stderr, "쿨다운") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	limits, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "limits.json"))
	if err == nil && strings.Contains(string(limits), "codex") {
		t.Fatalf("한도가 아니면 기록하지 않아야 함: %s", limits)
	}
}

// TestWorkerRunRejects는 hook 우회(임의 명령, 쓰기 가능한 폴더의 실행 파일)와 worktree 밖 실행을 막는지 확인한다.
func TestWorkerRunRejects(t *testing.T) {
	wt, bin := workerEnv(t)
	claude := writeScript(t, bin, "claude", `exit 0`)
	writeScript(t, bin, "sh-like", `exit 0`)
	notes := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	writeScript(t, notes, "codex", `exit 0`)
	writeScript(t, wt, "agy", `exit 0`)
	path := basePath(t)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	cases := []struct {
		name string
		path string
		args []string
		want int
	}{
		{"하위 명령 없음", bin, []string{"worker"}, exitUsage},
		{"모르는 하위 명령", bin, []string{"worker", "deploy"}, exitUsage},
		{"--cli 없음", bin, []string{"worker", "run", "--", "claude"}, exitUsage},
		{"모르는 cli", bin, []string{"worker", "run", "--cli", "gemini", "--", "claude"}, exitUsage},
		{"명령 없음", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt}, exitUsage},
		{"절대 경로 명령", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", claude}, exitUsage},
		{"다른 실행 파일", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "sh-like"}, exitUsage},
		{"claude --add-dir", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "--add-dir", repo}, exitUsage},
		{"셸로 감싸기", bin, []string{"worker", "run", "--cli", "claude", "--dir", wt, "--", "sh", "-c", "claude"}, exitUsage},
		{"상태 폴더(notes)의 실행 파일", notes, []string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex"}, exitUsage},
		{"worktree 안의 실행 파일", wt, []string{"worker", "run", "--cli", "agy", "--dir", wt, "--", "agy"}, exitUsage},
		{"PATH에 없음", bin, []string{"worker", "run", "--cli", "codex", "--dir", wt, "--", "codex"}, exitError},
		{"상대 --dir", bin, []string{"worker", "run", "--cli", "claude", "--dir", "rel", "--", "claude"}, exitUsage},
		{"메인 체크아웃", bin, []string{"worker", "run", "--cli", "claude", "--dir", repo, "--", "claude"}, exitError},
		{"git 밖", bin, []string{"worker", "run", "--cli", "claude", "--dir", t.TempDir(), "--", "claude"}, exitError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path+string(os.PathListSeparator)+path)
			if code, _, stderr := runAt(fixedNow, tc.args...); code != tc.want {
				t.Fatalf("code=%d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}

func workerJSON(t *testing.T, out string) state.Worker {
	t.Helper()
	var w state.Worker
	if err := json.Unmarshal([]byte(out), &w); err != nil {
		t.Fatalf("JSON 아님: %q", out)
	}
	return w
}

// TestWorkerTracking은 add(상한 → 대기) → update(승격 거부·허용, 완료 역행 거부) → list → stale →
// remove 흐름과, worker run이 기록된 워커의 갱신 시각을 바꾸는지 확인한다.
func TestWorkerTracking(t *testing.T) {
	wt, bin := workerEnv(t) // slug "job" worktree
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"maxWorkers": 1, "staleIdleMinutes": 60}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	if code, _, stderr := runApp("", "wt", "create", "job2", "--repo", repo); code != exitOK {
		t.Fatalf("wt create job2: %s", stderr)
	}

	code, out, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude", "--json")
	if w := workerJSON(t, out); code != exitOK || w.Status != "running" || !samePath(w.Worktree, wt) {
		t.Fatalf("add job: code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runAt(fixedNow, "worker", "add", "job2", "--cli", "codex", "--session", "s-2", "--json")
	if w := workerJSON(t, out); code != exitOK || w.Status != "waiting" || w.Session != "s-2" {
		t.Fatalf("상한(1) 넘으면 대기: code=%d out=%q", code, out)
	}
	if code, _, _ := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitError {
		t.Fatalf("같은 slug 재추가는 실행 오류: %d", code)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "add", "nope", "--cli", "claude"); code != exitError || !strings.Contains(stderr, "wt create nope") {
		t.Fatalf("worktree 없는 slug: code=%d stderr=%q", code, stderr)
	}

	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--status", "running"); code != exitError || !strings.Contains(stderr, "상한") {
		t.Fatalf("상한이면 승격 거부: code=%d stderr=%q", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "job", "--status", "done"); code != exitOK {
		t.Fatal("job 완료")
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--status", "running"); code != exitOK {
		t.Fatalf("자리가 나면 승격: %s", stderr)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job", "--status", "running"); code != exitError || !strings.Contains(stderr, "--force") {
		t.Fatalf("완료 역행 거부: code=%d stderr=%q", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "job", "--status", "paused"); code != exitUsage {
		t.Fatalf("모르는 상태는 사용법 오류: %d", code)
	}
	if code, _, _ := runAt(fixedNow, "worker", "update", "ghost"); code != exitError {
		t.Fatalf("없는 slug update는 실행 오류: %d", code)
	}

	code, out, _ = runAt(fixedNow, "worker", "list")
	if code != exitOK || !strings.Contains(out, "Active 1/1") || !strings.Contains(out, "job2  Running  codex") {
		t.Fatalf("list: %q", out)
	}

	// 90분 뒤: job2(진행)는 60분 기준으로 오래됨, job은 완료라 정리 대상.
	later := fixedNow.Add(90 * time.Minute)
	code, out, _ = runAt(later, "worker", "stale", "--json")
	var st struct {
		Idle    string `json:"idle"`
		Workers []struct {
			Slug   string `json:"slug"`
			Reason string `json:"reason"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || code != exitOK || st.Idle != "1h0m0s" || len(st.Workers) != 2 {
		t.Fatalf("stale: code=%d out=%q", code, out)
	}
	if code, out, _ := runAt(later, "worker", "stale", "--idle", "2h"); code != exitOK || strings.Contains(out, "job2") {
		t.Fatalf("--idle 2h면 job2는 아직: %q", out)
	}

	// worker run은 기록된 워커(job2)의 갱신 시각을 바꾼다.
	job2, _ := filepath.Glob(filepath.Join(filepath.Dir(wt), "job2"))
	writeScript(t, bin, "codex", `exit 0`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(later, "worker", "run", "--cli", "codex", "--dir", job2[0], "--", "codex"); code != exitOK {
		t.Fatalf("worker run: %s", stderr)
	}
	if _, out, _ := runAt(later, "worker", "stale"); strings.Contains(out, "job2") {
		t.Fatalf("worker run 뒤에는 job2가 오래되지 않음: %q", out)
	}

	if code, _, _ := runAt(later, "worker", "remove", "job2"); code != exitError {
		t.Fatal("진행 중 기록 삭제는 --force 필요")
	}
	if code, out, _ := runAt(later, "worker", "remove", "job"); code != exitOK || !strings.Contains(out, "지웠습니다") {
		t.Fatalf("완료 기록 삭제: %q", out)
	}
	if code, out, _ := runAt(later, "worker", "list", "--json"); code != exitOK || strings.Contains(out, `"slug":"job"`) {
		t.Fatalf("삭제 후 list: %q", out)
	}
}

func TestWorkerUsageErrors(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"worker", "add"},
		{"worker", "add", "Bad_Slug", "--cli", "claude"},
		{"worker", "add", "job", "--cli", "gemini"},
		{"worker", "add", "job", "--cli", "claude", "--worktree", "rel"},
		{"worker", "update"},
		{"worker", "list", "x"},
		{"worker", "stale", "--idle", "soon"},
		{"worker", "stale", "--idle", "-1h"},
		{"worker", "remove"},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
}

func TestWriteTableAlignsWideChars(t *testing.T) {
	var b bytes.Buffer
	writeTable(&b, [][]string{{"slug", "상태", "갱신"}, {"a", "진행", "2026"}})
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	// 세 번째 열은 두 줄 모두 같은 표시 위치에서 시작해야 한다.
	col := func(l, word string) int { return displayWidth(l[:strings.Index(l, word)]) }
	if col(lines[0], "갱신") != col(lines[1], "2026") {
		t.Fatalf("열이 어긋남:\n%s", b.String())
	}
}

// TestWorkerRunTouchesByWorktree는 --worktree로 slug가 다른 워커를 연결해도 worker run이
// 그 워커의 갱신 시각을 바꾸는지 확인한다.
func TestWorkerRunTouchesByWorktree(t *testing.T) {
	wt, bin := workerEnv(t) // worktree slug "job"
	if code, _, stderr := runAt(fixedNow, "worker", "add", "alias", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("add alias: %s", stderr)
	}
	later := fixedNow.Add(3 * time.Hour)
	if _, out, _ := runAt(later, "worker", "stale"); !strings.Contains(out, "alias") {
		t.Fatalf("실행 전에는 오래됨: %q", out)
	}
	writeScript(t, bin, "claude", `exit 0`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(later, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude"); code != exitOK {
		t.Fatalf("worker run: %s", stderr)
	}
	if _, out, _ := runAt(later, "worker", "stale"); strings.Contains(out, "alias") {
		t.Fatalf("worker run 뒤에는 갱신됨: %q", out)
	}
}

func runStdinAt(now time.Time, stdin string, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(stdin), stdout: &stdout, stderr: &stderr, now: func() time.Time { return now }}
	code := a.run(args)
	return code, stdout.String(), stderr.String()
}

// TestReviewGate는 record(누적·alias) → check(통과 0·불통과 5·판단 불가 4) → --new 보관 흐름을 확인한다.
func TestReviewGate(t *testing.T) {
	isolate(t)
	if code, out, _ := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus"); code != exitOK || out != "job 구현 모델: claude (claude-opus-5-5)\n" {
		t.Fatalf("record: code=%d out=%q", code, out)
	}
	code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
	if code != exitOK || !strings.Contains(out, "리뷰 게이트: 통과") {
		t.Fatalf("다른 계열 동급: code=%d out=%q", code, out)
	}
	code, out, _ = runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet", "--json")
	var res struct {
		Version int      `json:"version"`
		Verdict string   `json:"verdict"`
		Reasons []string `json:"reasons"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != exitCheckFail || res.Verdict != "fail" || res.Version != 1 || len(res.Reasons) != 2 {
		t.Fatalf("같은 계열·하위 등급: code=%d out=%q", code, out)
	}
	code, _, stderr := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "agy", "--model", "agy-run")
	if code != exitOK || !strings.Contains(stderr, "등급표에 없습니다") {
		t.Fatalf("모르는 모델 기록은 경고: code=%d stderr=%q", code, stderr)
	}
	if code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol"); code != exitUnknownModel || !strings.Contains(out, "판단 불가") {
		t.Fatalf("구현 모델 중 모르는 모델: code=%d out=%q", code, out)
	}
	if code, _, _ := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol", "--new"); code != exitOK {
		t.Fatal("--new")
	}
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "opus"); code != exitOK {
		t.Fatalf("--new 뒤에는 새 기록(codex)만 기준: code=%d", code)
	}
	if code, _, stderr := runAt(fixedNow, "review", "check", "--slug", "other", "--cli", "claude", "--model", "opus"); code != exitError || !strings.Contains(stderr, "review record") {
		t.Fatalf("기록 없는 slug: code=%d stderr=%q", code, stderr)
	}
}

func TestReviewGateUsesConfigGrades(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"modelGrades": [{"name": "agy-pro", "vendor": "google", "tier": 3, "aliases": ["agy-run"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
	if code, out, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "agy", "--model", "agy-run"); code != exitOK || !strings.Contains(out, "agy-pro, google 등급 3") {
		t.Fatalf("설정 등급표·alias: code=%d out=%q", code, out)
	}
}

func TestReviewFormat(t *testing.T) {
	isolate(t)
	in := "## 검토\n### 꼭 고칠 것\n- 없음\n### 개선할 것\n1. 이름 정리\n2. 테스트\n"
	code, out, _ := runStdinAt(fixedNow, in, "review", "format")
	want := "## 꼭 고칠 것\n\n- 없음\n\n## 개선할 것\n\n1. 이름 정리\n2. 테스트\n"
	if code != exitOK || out != want {
		t.Fatalf("code=%d out=%q", code, out)
	}
	file := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(file, []byte(`{"mustFix":["a"],"improve":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runAt(fixedNow, "review", "format", "--file", file, "--json"); code != exitOK || out != `{"version":1,"mustFix":["a"],"improve":[]}`+"\n" {
		t.Fatalf("--file --json: code=%d out=%q", code, out)
	}
	if code, _, _ := runStdinAt(fixedNow, "그냥 글", "review", "format"); code != exitError {
		t.Fatalf("표제어 없으면 실행 오류: %d", code)
	}
}

func TestReviewFormatSavesNote(t *testing.T) {
	isolate(t)
	in := "### 꼭 고칠 것\n- 널 검사\n### 개선할 것\n- 없음\n"
	code, out, stderr := runStdinAt(fixedNow, in, "review", "format", "--slug", "job")
	if code != exitOK || !strings.HasPrefix(out, "## 꼭 고칠 것") || !strings.Contains(stderr, "저장했습니다") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	data, err := os.ReadFile(filepath.Join(stateDir, "notes", "job-review.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "# 리뷰 결과: job\n") || !strings.Contains(string(data), "1. 널 검사") {
		t.Fatalf("메모 = %q", data)
	}
	events, err := state.Open(stateDir).ListEvents(0)
	if err != nil || len(events) != 1 || events[0].Type != state.EventReviewSaved || events[0].Detail != "must fix 1 · improve 0" {
		t.Fatalf("이벤트 = %+v err=%v", events, err)
	}
	entries, _ := os.ReadDir(filepath.Join(stateDir, "notes"))
	if len(entries) != 1 {
		t.Fatalf("임시 파일이 남으면 안 됨: %v", entries)
	}
	if code, _, _ := runStdinAt(fixedNow, in, "review", "format", "--slug", "Bad_Slug"); code != exitUsage {
		t.Fatalf("잘못된 slug: %d", code)
	}
}

func TestReviewUsageErrors(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"review"},
		{"review", "approve"},
		{"review", "record", "--cli", "claude", "--model", "opus"},
		{"review", "record", "--slug", "Bad_Slug", "--cli", "claude", "--model", "opus"},
		{"review", "record", "--slug", "job", "--cli", "gemini", "--model", "x"},
		{"review", "record", "--slug", "job", "--cli", "claude"},
		{"review", "check", "--slug", "job", "--cli", "claude", "--model", " "},
		{"review", "check", "x", "--slug", "job", "--cli", "claude", "--model", "opus"},
		{"review", "format", "extra"},
		{"review", "format", "--file", "rel.md"},
	} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code=%d, want 2", args, code)
		}
	}
}

// statusApp은 status 테스트용 app이다. tty·ctx·Slack 주소를 바꿀 수 있다.
func statusApp(now time.Time, stdout, stderr io.Writer) app {
	return app{stdin: strings.NewReader(""), stdout: stdout, stderr: stderr, now: func() time.Time { return now }}
}

func TestStatusFlagsAndExitCodes(t *testing.T) {
	isolate(t)
	outside := t.TempDir()
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"기본", []string{"status", "--repo", outside}, exitOK},
		{"json", []string{"status", "--json", "--repo", outside}, exitOK},
		{"compact", []string{"status", "--compact", "--repo", outside}, exitOK},
		{"no-color", []string{"status", "--no-color", "--repo", outside}, exitOK},
		{"events 0", []string{"status", "--events", "0", "--repo", outside}, exitOK},
		{"repo 없이(현재 폴더)", []string{"status", "--compact"}, exitOK},
		{"interval 0", []string{"status", "--watch", "--interval", "0s"}, exitUsage},
		{"interval 음수", []string{"status", "-w", "--interval", "-1s"}, exitUsage},
		{"interval 형식 오류", []string{"status", "--watch", "--interval", "fast"}, exitUsage},
		{"interval만", []string{"status", "--interval", "1s"}, exitUsage},
		{"events 음수", []string{"status", "--events", "-1"}, exitUsage},
		{"events 형식 오류", []string{"status", "--events", "many"}, exitUsage},
		{"compact+json", []string{"status", "--compact", "--json"}, exitUsage},
		{"watch+json", []string{"status", "--watch", "--json"}, exitUsage},
		{"watch+compact", []string{"status", "-w", "--compact"}, exitUsage},
		{"위치 인자", []string{"status", "now"}, exitUsage},
		{"모르는 옵션", []string{"status", "--bogus"}, exitUsage},
		{"width", []string{"status", "--width", "140", "--repo", outside}, exitOK},
		{"width 음수", []string{"status", "--width", "-1"}, exitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _, stderr := runAt(fixedNow, tc.args...)
			if code != tc.want {
				t.Fatalf("종료 코드 = %d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}

	t.Setenv("COLUMNS", "")
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"status", "--no-color", "--repo", outside}, 100},
		{[]string{"status", "--no-color", "--width", "130", "--repo", outside}, 130},
	} {
		_, out, _ := runAt(fixedNow, tc.args...)
		if first := strings.SplitN(out, "\n", 2)[0]; status.DisplayWidth(first) != tc.want {
			t.Errorf("%v 머리글 폭 = %d, want %d", tc.args, status.DisplayWidth(first), tc.want)
		}
	}
	t.Setenv("COLUMNS", "120")
	if _, out, _ := runAt(fixedNow, "status", "--no-color", "--repo", outside); status.DisplayWidth(strings.SplitN(out, "\n", 2)[0]) != 120 {
		t.Errorf("파이프 출력은 COLUMNS를 따름: %q", strings.SplitN(out, "\n", 2)[0])
	}

	t.Setenv("STEWARD_CONFIG", filepath.Join(t.TempDir(), "bad.json"))
	os.WriteFile(os.Getenv("STEWARD_CONFIG"), []byte("{"), 0o600)
	if code, _, _ := runAt(fixedNow, "status"); code != exitError {
		t.Fatalf("설정 오류는 실행 오류: %d", code)
	}
}

func TestStatusOutsideGitAndOutputs(t *testing.T) {
	isolate(t)
	outside := t.TempDir()
	code, out, _ := runAt(fixedNow, "status", "--repo", outside)
	if code != exitOK || !strings.Contains(out, "Not inside a git repo") || !strings.Contains(out, "2026-12-21 14:00:00 KST") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatal("터미널이 아니면 색상이 없어야 함")
	}

	code, out, _ = runAt(fixedNow, "status", "--compact", "--repo", outside)
	if code != exitOK || out != "steward | attention 0 | workers 0 | CLI: claude✓ codex✓ agy✓ cursor✓ | wt -\n" {
		t.Fatalf("compact: code=%d out=%q", code, out)
	}

	code, out, _ = runAt(fixedNow, "status", "--json", "--repo", outside)
	var snap struct {
		Version     int       `json:"version"`
		GeneratedAt time.Time `json:"generatedAt"`
		Attention   []any     `json:"attention"`
		Workers     []any     `json:"workers"`
		CLIs        []any     `json:"clis"`
		Worktrees   []any     `json:"worktrees"`
		Events      []any     `json:"events"`
		Repo        struct {
			InRepo bool `json:"inRepo"`
		} `json:"repo"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil || code != exitOK {
		t.Fatalf("json: code=%d out=%q err=%v", code, out, err)
	}
	if snap.Version != 1 || !snap.GeneratedAt.Equal(fixedNow) || len(snap.CLIs) != 4 || snap.Repo.InRepo || snap.Attention == nil || snap.Events == nil {
		t.Fatalf("스냅샷 = %+v", snap)
	}
}

func TestStatusColorRules(t *testing.T) {
	isolate(t)
	outside := t.TempDir()
	run := func(args ...string) string {
		var stdout, stderr bytes.Buffer
		a := statusApp(fixedNow, &stdout, &stderr)
		a.tty = func(io.Writer) bool { return true }
		if code := a.run(append([]string{"status", "--repo", outside}, args...)); code != exitOK {
			t.Fatalf("code=%d stderr=%q", code, stderr.String())
		}
		return stdout.String()
	}
	t.Setenv("NO_COLOR", "")
	if !strings.Contains(run(), "\x1b[") {
		t.Fatal("터미널이면 색상이 켜져야 함")
	}
	if strings.Contains(run("--no-color"), "\x1b[") {
		t.Fatal("--no-color면 색상이 없어야 함")
	}
	t.Setenv("NO_COLOR", "1")
	if strings.Contains(run(), "\x1b[") {
		t.Fatal("NO_COLOR가 있으면 색상이 없어야 함")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "dumb")
	if strings.Contains(run(), "\x1b[") {
		t.Fatal("TERM=dumb면 색상이 없어야 함")
	}
}

// TestStatusWatchDumbTerminal은 TERM=dumb면 터미널이어도 대체 화면·커서 제어 없이 프레임을 차례로 쓰는지 확인한다.
func TestStatusWatchDumbTerminal(t *testing.T) {
	isolate(t)
	t.Setenv("TERM", "dumb")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout lockedBuffer
	var stderr bytes.Buffer
	a := statusApp(fixedNow, &stdout, &stderr)
	a.ctx = ctx
	a.tty = func(io.Writer) bool { return true }
	done := make(chan int, 1)
	go func() { done <- a.run([]string{"status", "--watch", "--interval", "20ms", "--repo", t.TempDir()}) }()
	waitFor(t, func() bool { return strings.Count(stdout.String(), "steward status") >= 2 }, "두 번째 프레임")
	cancel()
	if code := waitExit(t, done); code != exitOK {
		t.Fatalf("취소되면 0으로 끝나야 함: %d %s", code, stderr.String())
	}
	if out := stdout.String(); strings.Contains(out, "\x1b") {
		t.Fatalf("TERM=dumb면 제어 문자가 없어야 함: %q", out)
	}
}

// lockedBuffer는 watch가 쓰는 동안 테스트가 읽어도 경쟁이 없게 한다.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

const (
	termEnter   = "\x1b[?1049h\x1b[?25l"
	termRestore = "\x1b[?25h\x1b[?1049l"
)

func TestStatusWatchContextCancel(t *testing.T) {
	isolate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout lockedBuffer
	var stderr bytes.Buffer
	a := statusApp(fixedNow, &stdout, &stderr)
	a.ctx = ctx
	a.tty = func(io.Writer) bool { return true }
	done := make(chan int, 1)
	go func() {
		done <- a.run([]string{"status", "--watch", "--interval", "20ms", "--no-color", "--repo", t.TempDir()})
	}()
	// 시간이 아니라 출력된 프레임 수로 기다린다(-race 병렬 실행에서 느려도 흔들리지 않게).
	waitFor(t, func() bool { return strings.Count(stdout.String(), "\x1b[H") >= 2 }, "두 번째 프레임")
	cancel()
	code := waitExit(t, done)
	out := stdout.String()
	if code != exitOK {
		t.Fatalf("취소되면 0으로 끝나야 함: %d %s", code, stderr.String())
	}
	if !strings.HasPrefix(out, termEnter) || !strings.HasSuffix(out, termRestore) {
		t.Fatalf("터미널을 되돌려야 함: %q…%q", out[:min(len(out), 20)], out[max(0, len(out)-20):])
	}
	if !strings.Contains(out, "refresh every 20ms · Ctrl+C to quit") {
		t.Fatalf("갱신 안내가 있어야 함: %q", out)
	}
}

// waitFor는 cond가 참이 될 때까지 기다린다. 넉넉한 제한 시간은 멈춘 경우만 잡는다.
func waitFor(t *testing.T, cond func() bool, what string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s가 나오지 않음", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// waitExit는 명령이 끝나기를 기다려 종료 코드를 돌려준다.
func waitExit(t *testing.T, done <-chan int) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("명령이 끝나지 않음")
	}
	return -1
}

func TestStatusWatchSIGINTRestoresTerminal(t *testing.T) {
	isolate(t)
	var stdout lockedBuffer
	var stderr bytes.Buffer
	a := statusApp(fixedNow, &stdout, &stderr)
	a.tty = func(io.Writer) bool { return true }
	done := make(chan int, 1)
	go func() { done <- a.run([]string{"status", "-w", "--interval", "20ms", "--repo", t.TempDir()}) }()

	// 첫 프레임이 나오면 신호 처리가 등록된 뒤다.
	waitFor(t, func() bool { return strings.Contains(stdout.String(), "\x1b[H") }, "첫 프레임")
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, done); code != exitOK {
		t.Fatalf("SIGINT면 0으로 끝나야 함: %d", code)
	}
	if !strings.HasSuffix(stdout.String(), termRestore) {
		t.Fatal("SIGINT 뒤에 커서·화면을 되돌려야 함")
	}
}

func readEvents(t *testing.T) (string, []state.Event) {
	t.Helper()
	dir := os.Getenv("STEWARD_STATE_DIR")
	data, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	events, err := state.Open(dir).ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	return string(data), events
}

func eventTypes(events []state.Event) string {
	types := make([]string, len(events))
	for i, e := range events {
		types[i] = e.Type
	}
	return strings.Join(types, ",")
}

// TestCommandsRecordEvents는 worker·route·review 명령이 이벤트를 남기고, worker run이 실행 중
// PID를 기록했다가 끝나면 지우는지 확인한다. 이벤트에는 경로가 들어가지 않는다.
func TestCommandsRecordEvents(t *testing.T) {
	wt, bin := workerEnv(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	steps := [][]string{
		{"worker", "add", "job", "--cli", "claude", "--model", "opus"},
		{"worker", "update", "job", "--status", "review"},
		{"route", "report", "--cli", "codex", "--status", "limited"},
		{"route", "report", "--cli", "codex", "--status", "ok"},
		{"review", "record", "--slug", "job", "--cli", "claude", "--model", "opus"},
	}
	for _, args := range steps {
		if code, _, stderr := runAt(fixedNow, args...); code != exitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet"); code != exitCheckFail {
		t.Fatal("같은 계열은 불통과")
	}
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol"); code != exitOK {
		t.Fatal("다른 계열 동급은 통과")
	}

	// 워커 스크립트는 PID가 기록될 때까지 잠시 기다린 뒤 workers.json을 출력한다.
	writeScript(t, bin, "claude", `i=0; while [ "$i" -lt 100 ]; do out="$(cat "$STEWARD_STATE_DIR/workers.json")"; case "$out" in *'"pid": '*) printf '%s' "$out"; exit 3 ;; esac; i=$((i+1)); sleep 0.01; done; cat "$STEWARD_STATE_DIR/workers.json"; exit 3`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	code, out, stderr := runAt(fixedNow, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude")
	if code != 3 {
		t.Fatalf("worker run: %d %s", code, stderr)
	}
	if !strings.Contains(out, `"pid": `) {
		t.Fatalf("실행 중에는 PID가 기록돼야 함: %s", out)
	}
	if code, out, _ := runAt(fixedNow, "worker", "list", "--json"); code != exitOK || strings.Contains(out, `"pid"`) || !strings.Contains(out, `"model":"opus"`) {
		t.Fatalf("끝나면 PID를 지워야 함: %s", out)
	}
	if code, _, _ := runAt(fixedNow, "worker", "remove", "job", "--force"); code != exitOK {
		t.Fatal("remove")
	}

	raw, events := readEvents(t)
	want := "worker_added,worker_updated,cli_limited,cli_recovered,review_recorded,review_failed,review_passed," +
		"worker_run_started,worker_run_failed,worker_removed"
	if got := eventTypes(events); got != want {
		t.Fatalf("이벤트 = %s\nwant     %s", got, want)
	}
	if e := events[1]; e.Slug != "job" || e.Status != "review" || e.Detail != "Running → Human review" {
		t.Fatalf("worker_updated = %+v", e)
	}
	if e := events[8]; e.Detail != "exit code 3 · result missing" || e.CLI != "claude" {
		t.Fatalf("worker_run_failed = %+v", e)
	}
	for _, leak := range []string{wt, filepath.Dir(wt), stateDir, os.Getenv("HOME")} {
		if strings.Contains(raw, leak) {
			t.Fatalf("이벤트에 로컬 경로가 들어감(%s): %s", leak, raw)
		}
	}
}

// TestReviewEventsDoNotRecordUnknownModelInput은 등급표에 없는 --model 원문(경로·토큰·제어 문자)을
// events.jsonl에 남기지 않고 일반화된 이름만 남기는지 확인한다.
func TestReviewEventsDoNotRecordUnknownModelInput(t *testing.T) {
	isolate(t)
	secret := "/home/me/.ssh/id_rsa xoxb-1234-SECRET\x1b]0;x\x07"
	if code, _, stderr := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", secret); code != exitOK {
		t.Fatalf("review record: %d %s", code, stderr)
	}
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", secret); code != exitUnknownModel {
		t.Fatalf("표에 없는 모델은 판단 불가여야 함: %d", code)
	}
	raw, events := readEvents(t)
	for _, leak := range []string{"/home/me", "xoxb", "SECRET", "id_rsa", "\\u001b"} {
		if strings.Contains(raw, leak) {
			t.Fatalf("이벤트에 모델 원문이 들어감(%s): %s", leak, raw)
		}
	}
	if got := eventTypes(events); got != "review_recorded,review_unknown" {
		t.Fatalf("이벤트 = %s", got)
	}
	for _, e := range events {
		if !strings.HasSuffix(e.Detail, unknownModelDetail) {
			t.Fatalf("표에 없는 모델은 일반화해 남겨야 함: %+v", e)
		}
	}
	if code, _, _ := runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus"); code != exitOK {
		t.Fatal("review record opus")
	}
	_, events = readEvents(t)
	if last := events[len(events)-1]; !strings.Contains(last.Detail, "opus") || strings.Contains(last.Detail, unknownModelDetail) {
		t.Fatalf("표에 있는 모델은 정식 이름을 남겨야 함: %+v", last)
	}
}

// TestWorkerRunClearsOwnPID는 worker run이 끝날 때 자신이 기록한 PID만 지우고,
// 실행 도중 완료로 바뀐 워커의 PID도 지우는지 확인한다.
func TestWorkerRunClearsOwnPID(t *testing.T) {
	sedPath, err := exec.LookPath("sed")
	if err != nil {
		t.Fatalf("sed를 찾을 수 없음: %v", err)
	}
	wt, bin := workerEnv(t)
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitOK {
		t.Fatalf("worker add: %s", stderr)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	workersJSON := `"$STEWARD_STATE_DIR/workers.json"`
	waitPID := `i=0; while [ "$i" -lt 100 ]; do case "$(cat ` + workersJSON + `)" in *'"pid": '*) break ;; esac; i=$((i+1)); sleep 0.01; done; `

	// 실행 도중 완료로 바뀌어도 이 실행의 PID는 지운다.
	writeScript(t, bin, "claude", waitPID+sedPath+` -i.bak 's/"status": "running"/"status": "done"/' `+workersJSON)
	if code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude"); code != exitOK {
		t.Fatalf("worker run: %d %s", code, stderr)
	}
	if code, out, _ := runAt(fixedNow, "worker", "list", "--json"); code != exitOK || strings.Contains(out, `"pid"`) || !strings.Contains(out, `"status":"done"`) {
		t.Fatalf("완료로 바뀐 워커도 PID를 지워야 함: %s", out)
	}

	// 다른 실행이 PID를 덮어썼으면 그 PID는 남긴다.
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job", "--status", "running", "--force"); code != exitOK {
		t.Fatalf("worker update: %s", stderr)
	}
	writeScript(t, bin, "claude", waitPID+sedPath+` -i.bak 's/"pid": [0-9]*/"pid": 999999/' `+workersJSON)
	if code, _, stderr := runAt(fixedNow, "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude"); code != exitOK {
		t.Fatalf("worker run: %d %s", code, stderr)
	}
	if code, out, _ := runAt(fixedNow, "worker", "list", "--json"); code != exitOK || !strings.Contains(out, `"pid":999999`) {
		t.Fatalf("다른 실행의 PID는 남겨야 함: %s", out)
	}
}

func TestEventWriteFailureDoesNotFailCommand(t *testing.T) {
	isolate(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	if err := os.MkdirAll(filepath.Join(stateDir, "events.jsonl"), 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := runAt(fixedNow, "route", "report", "--cli", "claude", "--status", "limited")
	if code != exitOK || !strings.Contains(out, "쿨다운 기록") {
		t.Fatalf("이벤트 기록이 실패해도 명령은 성공해야 함: code=%d out=%q", code, out)
	}
	if !strings.Contains(stderr, "이벤트를 기록하지 못했습니다") {
		t.Fatalf("경고가 있어야 함: %q", stderr)
	}
	// 상태 뷰는 읽기 실패를 확인 필요로 보여 주고 멈추지 않는다.
	if code, out, _ := runAt(fixedNow, "status", "--repo", t.TempDir()); code != exitOK || !strings.Contains(out, "state error") {
		t.Fatalf("status: code=%d out=%q", code, out)
	}
}

// TestNotifyOnTransition은 허용된 저장소의 워커가 사람 리뷰·완료로 바뀔 때만(에이전트 리뷰 제외) Slack(httptest)에
// slug·상태만 보내고, 허용 목록 밖이면 보내지 않으며, 토큰이 출력·이벤트에 남지 않는지 확인한다.
func TestNotifyOnTransition(t *testing.T) {
	wt, _ := workerEnv(t)
	_ = wt
	wts, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorktrees()
	if err != nil || len(wts) != 1 {
		t.Fatalf("worktree 기록 = %v %v", wts, err)
	}
	const token = "xoxb-cmd-test-token"
	t.Setenv("STEWARD_TEST_SLACK", token)

	var mu sync.Mutex
	var texts, auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]string
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		texts = append(texts, m["text"])
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	writeCfg := func(repos string) {
		cfg := filepath.Join(t.TempDir(), "config.json")
		body := `{"notify": {"enabled": true, "slackTokenEnv": "STEWARD_TEST_SLACK", "slackChannel": "#me", "allowedRepos": ` + repos + `}}`
		if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("STEWARD_CONFIG", cfg)
	}
	run := func(now time.Time, args ...string) (string, string) {
		var stdout, stderr bytes.Buffer
		a := statusApp(now, &stdout, &stderr)
		a.notifyEndpoint, a.notifyClient = srv.URL, srv.Client()
		if code := a.run(args); code != exitOK {
			t.Fatalf("%v: %d %s", args, code, stderr.String())
		}
		return stdout.String(), stderr.String()
	}

	// 허용 목록 밖(비공개 저장소 등)이면 보내지 않고 로컬 이벤트만 남긴다.
	writeCfg(`["github.com/company/*"]`)
	run(fixedNow, "worker", "add", "job", "--cli", "claude")
	run(fixedNow, "worker", "update", "job", "--status", "review")
	if len(texts) != 0 {
		t.Fatalf("허용되지 않은 저장소는 보내면 안 됨: %v", texts)
	}

	writeCfg(`["` + wts[0].RepoRoot + `"]`)
	run(fixedNow.Add(time.Minute), "worker", "update", "job", "--status", "running")
	run(fixedNow.Add(90*time.Second), "worker", "update", "job", "--status", "reviewing") // 에이전트 리뷰는 알리지 않음
	run(fixedNow.Add(2*time.Minute), "worker", "update", "job", "--status", "review")
	run(fixedNow.Add(3*time.Minute), "worker", "update", "job", "--status", "review") // 전이 아님
	_, stderr := run(fixedNow.Add(4*time.Minute), "worker", "update", "job", "--status", "done")

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(texts, "|") != "[steward] job: 사람 리뷰 대기|[steward] job: 완료" {
		t.Fatalf("보낸 알림 = %q", texts)
	}
	if auths[0] != "Bearer "+token {
		t.Fatalf("Authorization = %q", auths[0])
	}
	raw, events := readEvents(t)
	if strings.Contains(raw, token) || strings.Contains(stderr, token) {
		t.Fatal("토큰이 이벤트·출력에 남으면 안 됨")
	}
	if n := strings.Count(eventTypes(events), "notify_sent"); n != 2 {
		t.Fatalf("notify_sent 이벤트 = %d", n)
	}

	// 토큰 환경 변수가 비면 명령은 성공하고 변수 이름만 경고한다.
	t.Setenv("STEWARD_TEST_SLACK", "")
	run(fixedNow.Add(5*time.Minute), "worker", "update", "job", "--status", "blocked", "--force")
	_, stderr = run(fixedNow.Add(6*time.Minute), "worker", "update", "job", "--status", "review", "--force")
	if !strings.Contains(stderr, "STEWARD_TEST_SLACK") {
		t.Fatalf("변수 이름을 알려야 함: %q", stderr)
	}
}

func TestWTBaseFromOverridesConfig(t *testing.T) {
	wt, _ := workerEnv(t)
	// Obtain the actual main root from the existing worktree's common git directory.
	common, err := exec.Command("git", "-C", wt, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo := filepath.Dir(strings.TrimSpace(string(common)))
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	old := git("rev-parse", "main")
	git("-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "--allow-empty", "-m", "new")
	latest := git("rev-parse", "HEAD")
	git("update-ref", "refs/remotes/origin/main", latest)
	git("reset", "--hard", old)
	git("remote", "add", "origin", filepath.Join(t.TempDir(), "missing.git"))
	for i, tc := range []struct{ cfg, flag, want string }{
		{"remote", "local", "main"},
		{"local", "remote", "origin/main"},
		{"local", "", "main"},
		{"remote", "", "origin/main"},
	} {
		writeTestConfig(t, `{"worktreeBase":"`+tc.cfg+`"}`)
		args := []string{"wt", "create", fmt.Sprintf("base-%d", i), "--repo", repo, "--json"}
		if tc.flag != "" {
			args = append(args, "--base-from", tc.flag)
		}
		code, out, stderr := runApp("", args...)
		if code != exitOK {
			t.Fatalf("code=%d: %s", code, stderr)
		}
		var result struct {
			BaseRef, BaseCommit string
			Fetched             bool
			Warnings            []string
		}
		if err := json.Unmarshal([]byte(out), &result); err != nil {
			t.Fatal(err)
		}
		wantCommit := old
		if tc.want == "origin/main" {
			wantCommit = latest
		}
		if len(result.Warnings) != 1 {
			t.Fatalf("warnings: %s", out)
		}
		if result.BaseRef != tc.want || result.BaseCommit != wantCommit || result.Fetched {
			t.Fatalf("result: %s", out)
		}
		args[2] = fmt.Sprintf("base-text-%d", i)
		textArgs := make([]string, 0, len(args))
		for _, arg := range args {
			if arg != "--json" {
				textArgs = append(textArgs, arg)
			}
		}
		code, out, stderr = runApp("", textArgs...)
		if code != exitOK {
			t.Fatalf("text code=%d: %s", code, stderr)
		}
		if tc.want == "main" {
			if !strings.Contains(out, "(local 모드)") || strings.Contains(out, "fetch:") {
				t.Fatalf("local 텍스트 출력: %s", out)
			}
		} else if !strings.Contains(out, "fetch:  false") {
			t.Fatalf("remote fallback 텍스트 출력: %s", out)
		}
	}
	if code, _, _ := runApp("", "wt", "create", "invalid", "--repo", repo, "--base-from", "bad"); code != exitUsage {
		t.Fatalf("invalid flag exit=%d", code)
	}
}

func TestWorkerRunRepoApproval(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "claude", "exit 0")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	rec, err := worktree.LookupWorker(context.Background(), wt, os.Getenv("STEWARD_STATE_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("STEWARD_CONFIG", cfg)
	for _, mode := range []string{"replace", "extend"} {
		for _, pattern := range []string{rec.RepoRoot, rec.RepoRoot + "-other"} {
			body, _ := json.Marshal(map[string]any{
				"workerAllowedTools":       map[string][]string{"claude": {"Bash(curl:*)"}},
				"workerAllowedToolsByRepo": []map[string]any{{"repo": pattern, "mode": mode, "claude": []string{"Bash(bash:*)"}}},
			})
			if err := os.WriteFile(cfg, body, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, tool := range []string{"Bash(curl:*)", "Bash(bash:*)"} {
				code, _, stderr := runApp("", "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "-p", "do the task", "--allowedTools", tool)
				allowed := (pattern == rec.RepoRoot) == (tool == "Bash(bash:*)")
				want := exitUsage
				if allowed {
					want = exitOK
				}
				if code != want || (!allowed && !strings.Contains(stderr, "workerAllowedToolsByRepo")) {
					t.Fatalf("mode=%s pattern=%s tool=%s code=%d want=%d stderr=%s", mode, pattern, tool, code, want, stderr)
				}
			}
		}
	}
}

func TestWorkerRunChecksCommandBeforeWorktree(t *testing.T) {
	isolate(t)
	cfg := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("STEWARD_CONFIG", cfg)
	for _, body := range []string{`{}`, `{"workerAllowedToolsByRepo":[{"repo":"/src/*","claude":["Read"]}]}`} {
		if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, argv := range [][]string{{"sh", "-c", "true"}, {"claude", "--dangerously-skip-permissions", "do the task"}} {
			args := append([]string{"worker", "run", "--cli", "claude", "--dir", t.TempDir(), "--"}, argv...)
			code, _, stderr := runApp("", args...)
			if code != exitUsage {
				t.Fatalf("body=%s argv=%v code=%d stderr=%s", body, argv, code, stderr)
			}
		}
	}
}

// missingResultLine은 헤드리스 실행이 결과 줄 없이 끝났을 때 steward가 stderr에 남기는 안내다.
func missingResultLine(slug string, code int) string {
	return fmt.Sprintf("steward: %s 실행 종료(exit %d) · 작업 결과 줄(%s)이 없어 완료로 보지 않습니다. 결과를 확인한 뒤 steward worker update %s --status <...>\n",
		slug, code, worker.ResultMarker, slug)
}
