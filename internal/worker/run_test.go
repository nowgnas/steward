package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeCLI는 name이라는 이름의 셸 스크립트를 만든다. 워커 CLI 대신 출력·종료 코드를 흉내 낸다.
func fakeCLI(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func runFake(t *testing.T, body string, interactive bool) (Result, string, string) {
	t.Helper()
	pats, err := Patterns("claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	res, err := Run(context.Background(), Options{
		Argv: []string{fakeCLI(t, "claude", body)}, Dir: t.TempDir(),
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errOut,
		Interactive: interactive, Patterns: pats,
	})
	if err != nil {
		t.Fatal(err)
	}
	return res, out.String(), errOut.String()
}

func TestRunDetectsLimit(t *testing.T) {
	cases := []struct {
		name        string
		body        string
		wantCode    int
		wantChecked bool
		wantLimited bool
	}{
		{"stderr 한도 메시지", `echo working; echo "Error: usage limit reached, resets 3pm" >&2; exit 1`, 1, true, true},
		{"stdout 마지막 줄의 429", `echo "API error 429 Too Many Requests"; exit 2`, 2, true, true},
		{"성공이면 검사 안 함", `echo "implementing rate limit middleware" >&2; exit 0`, 0, false, false},
		{"실패지만 한도 아님", `echo "test failed" >&2; exit 1`, 1, true, false},
		{"오래전 stdout 줄은 무시", `echo "rate limit"; i=0; while [ $i -lt 30 ]; do echo line $i; i=$((i+1)); done; exit 1`, 1, true, false},
		{"4290 같은 숫자는 아님", `echo "processed 4290 rows" >&2; exit 1`, 1, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, _, _ := runFake(t, tc.body, false)
			if res.ExitCode != tc.wantCode || res.Checked != tc.wantChecked || res.Limited != tc.wantLimited {
				t.Fatalf("결과 = %+v", res)
			}
			if tc.wantLimited && res.Match == "" {
				t.Fatal("감지한 줄이 비어 있음")
			}
		})
	}
}

// TestRunDetectsUnsupportedModel은 모델 미지원 오류를 한도와 구분해 감지하는지 확인한다.
// 같은 출력에 한도 문구가 함께 있어도 쿨다운(Limited)으로 보지 않는다.
func TestRunDetectsUnsupportedModel(t *testing.T) {
	msg := `The 'gpt-6-sol' model is not supported when using Codex with a ChatGPT account.`
	res, _, _ := runFake(t, `echo "rate limit info: ok" >&2; echo "`+msg+`" >&2; exit 1`, false)
	if !res.ModelUnsupported || res.Limited || res.Match != msg {
		t.Fatalf("결과 = %+v", res)
	}
	if res, _, _ := runFake(t, `echo "`+msg+`"; exit 0`, false); res.ModelUnsupported {
		t.Fatalf("성공 종료면 검사하지 않아야 함: %+v", res)
	}
}

func TestRunPassesOutputThrough(t *testing.T) {
	_, out, errOut := runFake(t, `echo hello; echo oops >&2; exit 0`, false)
	if out != "hello\n" || errOut != "oops\n" {
		t.Fatalf("out=%q err=%q", out, errOut)
	}
}

func TestRunInteractiveSkipsDetection(t *testing.T) {
	res, out, _ := runFake(t, `echo "usage limit"; exit 1`, true)
	if res.ExitCode != 1 || res.Checked || res.Limited {
		t.Fatalf("결과 = %+v", res)
	}
	if out != "usage limit\n" {
		t.Fatalf("대화형도 출력은 넘겨야 함: %q", out)
	}
}

func TestRunSignalExitCode(t *testing.T) {
	res, _, _ := runFake(t, `kill -TERM $$`, false)
	if res.ExitCode != 128+15 {
		t.Fatalf("종료 코드 = %d, want 143", res.ExitCode)
	}
}

func TestRunStartFailure(t *testing.T) {
	_, err := Run(context.Background(), Options{
		Argv: []string{filepath.Join(t.TempDir(), "claude")}, Dir: t.TempDir(),
		Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{},
	})
	if err == nil {
		t.Fatal("없는 실행 파일은 시작 오류여야 함")
	}
}

func TestCheckCommand(t *testing.T) {
	aliases := map[string]string{"agy": "agy-run"}
	ok := [][]string{
		{"claude", "claude", "-p", "x"},
		{"codex", "codex", "exec", "--full-auto", "x"},
		{"codex", "codex", "exec", "--sandbox", "workspace-write", "x"},
		{"claude", "claude", "-p", "x", "--permission-mode", "acceptEdits"},
		{"claude", "claude", "-c"},
		{"agy", "agy"},
		{"agy", "agy-run", "-p", "x"},
	}
	for _, c := range ok {
		if err := CheckCommand(c[0], c[1:], aliases); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := [][]string{
		{"claude", "/opt/bin/claude"},
		{"claude", "./claude"},
		{"claude", "sh", "-c", "claude"},
		{"claude", "codex"},
		{"claude", "rm", "-rf", "/"},
		{"codex", "agy-run"},
		{"claude"},
		{"codex", "codex", "--cd", "/main", "exec", "x"},
		{"codex", "codex", "--cd=/main", "exec"},
		{"codex", "codex", "-C", "/main"},
		{"codex", "codex", "-C/main"},
		{"codex", "codex", "exec", "--add-dir", "/main"},
		{"claude", "claude", "-p", "x", "--add-dir", "/main"},
		{"claude", "claude", "--add-dir=/main"},
		// 샌드박스·권한 경계 해제 옵션
		{"claude", "claude", "-p", "x", "--dangerously-skip-permissions"},
		{"claude", "claude", "-p", "x", "--permission-mode", "bypassPermissions"},
		{"claude", "claude", "-p", "x", "--permission-mode=bypassPermissions"},
		{"claude", "claude", "-p", "x", "--settings", "/notes/evil.json"},
		{"claude", "claude", "-p", "x", "--mcp-config=/notes/evil.json"},
		{"codex", "codex", "exec", "--dangerously-bypass-approvals-and-sandbox", "x"},
		{"codex", "codex", "exec", "--sandbox", "danger-full-access", "x"},
		{"codex", "codex", "exec", "-c", `sandbox_mode="danger-full-access"`, "x"},
		{"codex", "codex", "exec", "--config=sandbox_mode=danger-full-access", "x"},
	}
	for _, c := range bad {
		if err := CheckCommand(c[0], c[1:], aliases); err == nil {
			t.Errorf("%v는 거부해야 함", c)
		}
	}
	if err := CheckCommand("claude", []string{"bash"}, nil); !errors.Is(err, ErrCommandNotAllowed) {
		t.Errorf("err = %v", err)
	}
	if err := CheckCommand("gemini", []string{"gemini"}, nil); err == nil {
		t.Error("모르는 CLI는 거부")
	}
}

func TestResolveCommand(t *testing.T) {
	trusted := t.TempDir()
	notes := t.TempDir()
	good := fakeCLI(t, "claude", "exit 0")
	if err := os.Rename(good, filepath.Join(trusted, "claude")); err != nil {
		t.Fatal(err)
	}
	planted := filepath.Join(notes, "claude")
	if err := os.WriteFile(planted, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 신뢰하는 폴더에 있지만 관리 세션 쓰기 폴더의 파일을 가리키는 링크
	linkDir := t.TempDir()
	if err := os.Symlink(planted, filepath.Join(linkDir, "codex")); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", trusted)
	got, err := ResolveCommand("claude", []string{notes}, nil)
	if err != nil || got != filepath.Join(trusted, "claude") {
		t.Fatalf("got %q, %v", got, err)
	}

	t.Setenv("PATH", notes+string(os.PathListSeparator)+trusted)
	if _, err := ResolveCommand("claude", []string{notes}, nil); !errors.Is(err, ErrCommandNotAllowed) {
		t.Fatalf("쓰기 폴더의 실행 파일은 거부: %v", err)
	}
	t.Setenv("PATH", linkDir)
	if _, err := ResolveCommand("codex", []string{notes}, nil); !errors.Is(err, ErrCommandNotAllowed) {
		t.Fatalf("쓰기 폴더를 가리키는 링크는 거부: %v", err)
	}
	t.Setenv("PATH", trusted)
	if _, err := ResolveCommand("agy", nil, nil); err == nil {
		t.Fatal("PATH에 없으면 오류")
	}
	rel := func(string) (string, error) { return "bin/claude", nil }
	if _, err := ResolveCommand("claude", nil, rel); !errors.Is(err, ErrCommandNotAllowed) {
		t.Fatalf("상대 경로는 거부: %v", err)
	}
}

func TestPatternsUsesConfig(t *testing.T) {
	pats, err := Patterns("claude", map[string][]string{"claude": {`(?i)usage cap`}})
	if err != nil {
		t.Fatal(err)
	}
	if len(pats) != 1 || !pats[0].MatchString("Usage cap hit") || pats[0].MatchString("rate limit") {
		t.Fatalf("설정 정규식이 기본값을 대신해야 함: %v", pats)
	}
	if pats, _ := Patterns("codex", map[string][]string{"claude": {"x"}}); len(pats) != len(DefaultLimitPatterns) {
		t.Fatal("설정이 없는 CLI는 기본값")
	}
}

func TestTailBuffer(t *testing.T) {
	tb := newTailBuffer(10)
	tb.Write([]byte("aaaa\nbbbb\ncccc\n"))
	if got := tb.String(); got != "cccc\n" {
		t.Fatalf("tail = %q", got)
	}
	small := newTailBuffer(100)
	small.Write([]byte("x\ny"))
	if small.String() != "x\ny" {
		t.Fatalf("tail = %q", small.String())
	}
}

func TestWorkerEnvDropsGitRepoVars(t *testing.T) {
	got := workerEnv([]string{"PATH=/bin", "GIT_DIR=/main/.git", "GIT_WORK_TREE=/main", "GIT_INDEX_FILE=/i",
		"GIT_COMMON_DIR=/c", "GIT_OBJECT_DIRECTORY=/o", "GIT_AUTHOR_NAME=a", "HOME=/h",
		"CLAUDECODE=1", "CLAUDE_CODE_SESSION_ID=s", "CLAUDE_CODE_MESSAGING_TOKEN=t", "CLAUDE_PID=1",
		"CLAUDE_CODE_USE_BEDROCK=1"})
	want := "PATH=/bin,GIT_AUTHOR_NAME=a,HOME=/h,CLAUDE_CODE_USE_BEDROCK=1"
	if strings.Join(got, ",") != want {
		t.Fatalf("env = %v, want %s", got, want)
	}
}

// TestRunDoesNotLeakGitDir는 부모의 GIT_DIR·CLAUDECODE가 워커에 전달되지 않는지 실제 실행으로 확인한다.
func TestRunDoesNotLeakGitDir(t *testing.T) {
	t.Setenv("GIT_DIR", "/should/not/leak")
	t.Setenv("CLAUDECODE", "1")
	_, out, _ := runFake(t, `echo "GIT_DIR=${GIT_DIR-unset} CLAUDECODE=${CLAUDECODE-unset}"`, false)
	if out != "GIT_DIR=unset CLAUDECODE=unset\n" {
		t.Fatalf("out = %q", out)
	}
}

// TestRunForwardsDirectSigint는 터미널이 아니라 steward 프로세스에만 보낸 SIGINT도
// 헤드리스 워커를 멈추는지 확인한다.
func TestRunForwardsDirectSigint(t *testing.T) {
	pats, _ := Patterns("claude", nil)
	script := fakeCLI(t, "claude", `trap 'exit 130' INT; echo ready; while :; do sleep 0.05; done`)
	pr, pw := io.Pipe()
	ready := make(chan struct{})
	go func() {
		buf := make([]byte, 64)
		n, _ := pr.Read(buf)
		if strings.Contains(string(buf[:n]), "ready") {
			close(ready)
		}
		_, _ = io.Copy(io.Discard, pr)
	}()
	type result struct {
		res Result
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := Run(context.Background(), Options{
			Argv: []string{script}, Dir: t.TempDir(), Stdin: strings.NewReader(""),
			Stdout: pw, Stderr: io.Discard, Patterns: pats,
		})
		pw.Close()
		done <- result{res, err}
	}()
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("워커가 시작되지 않음")
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-done:
		if r.err != nil || r.res.ExitCode != 130 {
			t.Fatalf("결과 = %+v, %v", r.res, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("SIGINT를 받고도 워커가 끝나지 않음")
	}
}

// TestRunDoesNotHangOnLeftoverChild는 워커가 출력을 물려받은 백그라운드 자식을 남기고 끝나도
// Run이 워커의 종료 코드로 곧 돌아오는지 확인한다.
func TestRunDoesNotHangOnLeftoverChild(t *testing.T) {
	old := outputDrainTimeout
	outputDrainTimeout = 200 * time.Millisecond
	defer func() { outputDrainTimeout = old }()
	for _, code := range []int{0, 3} {
		start := time.Now()
		res, _, _ := runFake(t, fmt.Sprintf(`sleep 30 & echo started; exit %d`, code), false)
		if res.ExitCode != code {
			t.Fatalf("종료 코드 = %d, want %d", res.ExitCode, code)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Fatalf("남은 자식 때문에 %v 동안 기다림", d)
		}
	}
}

func TestRunReportsStartedPID(t *testing.T) {
	var got int
	res, err := Run(context.Background(), Options{
		Argv: []string{fakeCLI(t, "claude", `echo $$`)}, Dir: t.TempDir(),
		Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
		Started: func(pid int) { got = pid },
	})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if got <= 0 {
		t.Fatalf("Started가 PID로 불려야 함: %d", got)
	}
}

func TestCheckCommandCursor(t *testing.T) {
	for _, argv := range [][]string{{"cursor-agent", "-p", "x"}, {"cursor", "-p", "x"}} {
		if err := CheckCommand("cursor", argv, nil); err != nil {
			t.Errorf("%v: %v", argv, err)
		}
	}
	if err := CheckCommand("cursor", []string{"my-agent", "-p", "x"}, map[string]string{"cursor": "my-agent"}); err != nil {
		t.Errorf("설정 cliCommands가 기본 실행 파일을 덮어씀: %v", err)
	}
	for _, argv := range [][]string{
		{"claude", "-p", "x"},
		{"cursor-agent", "--workspace", "/repo"},
		{"cursor-agent", "--workspace=/repo"},
		{"cursor-agent", "--add-dir", "/x"},
		{"cursor-agent", "-w"},
		{"cursor-agent", "--worktree", "other"},
		{"cursor-agent", "-p", "x", "--force"},
		{"cursor-agent", "-p", "x", "--yolo"},
		{"cursor-agent", "-p", "x", "--sandbox", "disabled"},
	} {
		if err := CheckCommand("cursor", argv, nil); !errors.Is(err, ErrCommandNotAllowed) {
			t.Errorf("%v는 거부돼야 함: %v", argv, err)
		}
	}
}
