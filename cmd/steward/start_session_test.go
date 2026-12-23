package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// startApp은 worker start 테스트용 app이다(설정 명령 실행 안 함, 시계 고정, 세션 id 고정).
func startApp(stdout, stderr *bytes.Buffer) app {
	return app{stdin: strings.NewReader(""), stdout: stdout, stderr: stderr, now: func() time.Time { return fixedNow },
		dirCommand: noDirCommand, newSessionID: fixedSessionID, sessionPoll: 20 * time.Millisecond}
}

func runWith(a app, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a.stdout, a.stderr = &stdout, &stderr
	code := a.run(append([]string{"worker", "start"}, args...))
	return code, stdout.String(), stderr.String()
}

func workerRecord(t *testing.T, slug string) state.Worker {
	t.Helper()
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Slug == slug {
			return w
		}
	}
	t.Fatalf("워커 기록 %s 없음", slug)
	return state.Worker{}
}

// fakeClaude는 받은 인자를 한 줄씩 찍고, --session-id 값 이름으로 STEWARD_TEST_CLAUDE_DIR에 transcript를 남긴다.
const fakeClaude = `id=""; prev=""
for a in "$@"; do printf '[%s]\n' "$a"; [ "$prev" = "--session-id" ] && id="$a"; prev="$a"; done
if [ -n "$STEWARD_TEST_CLAUDE_DIR" ] && [ -n "$id" ]; then
  mkdir -p "$STEWARD_TEST_CLAUDE_DIR"
  printf '%s\n' '{"type":"assistant","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":40000}}}' > "$STEWARD_TEST_CLAUDE_DIR/$id.jsonl"
fi`

// fakeCodex는 STEWARD_TEST_DELAY초 뒤 오늘 날짜 폴더에 session_meta.id가 STEWARD_TEST_CODEX_ID이고 cwd가 작업 폴더인
// rollout을 원자적으로 만들고, STEWARD_TEST_LINGER초 더 돈 뒤 끝난다.
const fakeCodex = `d="$STEWARD_TEST_CODEX_ROOT/$(date +%Y/%m/%d)"; mkdir -p "$d"
sleep "${STEWARD_TEST_DELAY:-0}"
f="$d/rollout-$(date +%Y-%m-%dT%H-%M-%S)-$STEWARD_TEST_CODEX_ID.jsonl"
{ printf '%s\n' '{"type":"session_meta","payload":{"id":"'"$STEWARD_TEST_CODEX_ID"'","cwd":"'"$(pwd -P)"'"}}'
  printf '%s\n' '{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":54321},"model_context_window":272000}}}'
} > "$f.tmp" && mv "$f.tmp" "$f"
sleep "${STEWARD_TEST_LINGER:-0}"`

const newCodexID = "0199bbbb-0000-7000-8000-00000000cafe"

// codexRoot는 isolate한 HOME 아래 codex 세션 기록 기본 루트다.
func codexRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(os.Getenv("HOME"), ".codex", "sessions")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_TEST_CODEX_ROOT", root)
	t.Setenv("STEWARD_TEST_CODEX_ID", newCodexID)
	return root
}

// writeOldRollout은 실행 전부터 있던 같은 worktree의 이전 codex 세션 기록을 오늘 날짜 폴더에 만든다.
func writeOldRollout(t *testing.T, root, wt string) string {
	t.Helper()
	real, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root, time.Now().Format("2006/01/02"), "rollout-2000-01-01T00-00-00-old-id.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	data := `{"type":"session_meta","payload":{"id":"old-id","cwd":"` + real + `"}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":99999},"model_context_window":272000}}}` + "\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// TestWorkerStartSessionDryRun은 dry-run이 세션 id와 --session-id가 든 명령을 보여 주고 workers.json을 바꾸지 않는지 확인한다.
func TestWorkerStartSessionDryRun(t *testing.T) {
	_, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	before, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "workers.json"))
	if err != nil {
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"claude headless", []string{"job2", "--prompt-file", prompt, "--dry-run"}, []string{
			"세션:      " + testSessionID + " (--session-id로 지정, 실행하면 workers.json에 기록)\n",
			"--permission-mode acceptEdits --session-id " + testSessionID + " --allowedTools '",
		}},
		{"claude terminal", []string{"job2", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
			"세션:      " + testSessionID + " (",
			`-- claude --model claude-sonnet-5-5 "$(cat '`,
			`.md')" --session-id ` + testSessionID + "\n",
		}},
		{"codex headless", []string{"job", "--prompt-file", prompt, "--dry-run"}, []string{
			"세션:      실행 후 새 rollout의 session_meta.id를 찾아 workers.json에 자동 기록\n",
		}},
		{"codex terminal", []string{"job", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
			"세션:      실행 후 새 rollout의 session_meta.id를 찾아 workers.json에 자동 기록\n",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runStart(all, tc.args...)
			if code != exitOK {
				t.Fatalf("code=%d stderr=%q", code, stderr)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("출력에 %q 없음:\n%s", w, out)
				}
			}
			if strings.HasPrefix(tc.name, "codex") && strings.Contains(out, "--session-id") {
				t.Errorf("codex에 --session-id:\n%s", out)
			}
		})
	}
	after, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "workers.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("dry-run이 workers.json을 바꿈(err %v):\n%s\n->\n%s", err, before, after)
	}
}

// TestWorkerStartClaudeSessionHeadless는 claude headless 실행이 --session-id <id>를 넘기고, 시작하면 그 id를
// 워커 기록에 남기되 상태 등 다른 값은 그대로 두는지 확인한다.
func TestWorkerStartClaudeSessionHeadless(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "claude", fakeClaude)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job2", "--status", "blocked"); code != exitOK {
		t.Fatal(stderr)
	}

	code, out, stderr := runWith(startApp(nil, nil), "job2", "--prompt-file", prompt)
	if code != exitOK || strings.Contains(stderr, "세션") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(out, "워커 job2 세션 id "+testSessionID+"를 기록했습니다\n") {
		t.Fatalf("stdout=%q", out)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "logs", "job2.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[acceptEdits]\n[--session-id]\n["+testSessionID+"]\n[--allowedTools]\n") {
		t.Fatalf("로그에 --session-id 없음:\n%s", data)
	}
	w := workerRecord(t, "job2")
	if w.Session != testSessionID || w.Status != "blocked" || w.PID != 0 || w.Model != "claude-sonnet-5-5" {
		t.Fatalf("워커 기록 = %+v", w)
	}

	// 실행 파일 확인에서 막혀(상태 폴더 안의 claude) 워커를 시작하지 못하면 id를 기록하지 않는다.
	bad := startApp(nil, nil)
	bad.newSessionID = func() (string, error) { return "123e4567-e89b-42d3-a456-426614174999", nil }
	untrusted := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "bin")
	os.MkdirAll(untrusted, 0o700)
	writeScript(t, untrusted, "claude", fakeClaude)
	t.Setenv("PATH", untrusted+string(os.PathListSeparator)+basePath(t))
	if code, _, _ := runWith(bad, "job2", "--prompt-file", prompt); code != exitUsage {
		t.Fatalf("상태 폴더의 claude인데 code=%d", code)
	}
	if got := workerRecord(t, "job2").Session; got != testSessionID {
		t.Fatalf("시작하지 못한 실행이 세션을 바꿈: %q", got)
	}
	// id를 만들지 못하면 띄우지 않는다.
	bad.newSessionID = func() (string, error) { return "", errors.New("난수 실패") }
	if code, _, stderr := runWith(bad, "job2", "--prompt-file", prompt, "--dry-run"); code != exitError || !strings.Contains(stderr, "난수 실패") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
}

// TestWorkerStartClaudeSessionTerminal은 claude terminal 탭 명령에 --session-id가 들어가고, 탭을 연 뒤에만
// 그 id를 기록하는지 확인한다.
func TestWorkerStartClaudeSessionTerminal(t *testing.T) {
	_, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	a := startApp(nil, nil)
	a.appExists = func(string) bool { return true }
	launchErr := errors.New("osascript 실패")
	var launched []string
	a.launch = func(argv []string) ([]byte, error) {
		launched = argv
		return nil, launchErr
	}
	if code, _, _ := runWith(a, "job2", "--prompt-file", prompt, "--mode", "terminal"); code != exitError {
		t.Fatalf("탭 실패인데 code=%d", code)
	}
	if got := workerRecord(t, "job2").Session; got != "" {
		t.Fatalf("탭을 열지 못했는데 세션 기록: %q", got)
	}
	if script := strings.Join(launched, " "); !strings.Contains(script, `-- claude --model claude-sonnet-5-5 \"$(cat `) ||
		!strings.Contains(script, `)\" --session-id `+testSessionID) {
		t.Fatalf("탭 명령에 --session-id 없음: %s", script)
	}

	launchErr = nil
	code, out, stderr := runWith(a, "job2", "--prompt-file", prompt, "--mode", "terminal")
	if code != exitOK || !strings.Contains(out, "세션 id "+testSessionID+"를 기록했습니다") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	if w := workerRecord(t, "job2"); w.Session != testSessionID || w.Status != "running" {
		t.Fatalf("워커 기록 = %+v", w)
	}
}

// TestWorkerStartCodexSessionHeadless는 codex headless 실행 중(또는 끝난 직후) 새로 생긴 rollout의 session_meta.id를
// 기록하고, 실행 전부터 있던 같은 worktree의 rollout은 고르지 않는지 확인한다.
func TestWorkerStartCodexSessionHeadless(t *testing.T) {
	for _, tc := range []struct{ name, delay, linger string }{
		{"실행 중 폴링", "0.2", "1"},
		{"종료 직후 최종 확인", "0", "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wt, bin, prompt := startEnv(t)
			root := codexRoot(t)
			old := writeOldRollout(t, root, wt)
			writeScript(t, bin, "codex", fakeCodex)
			t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
			t.Setenv("STEWARD_TEST_DELAY", tc.delay)
			t.Setenv("STEWARD_TEST_LINGER", tc.linger)
			a := startApp(nil, nil)
			if tc.linger == "0" {
				a.sessionPoll = time.Hour // 실행 중에는 처음 한 번만 찾게 해 최종 확인 경로를 탄다
			}
			// 실행 중 이전 rollout이 다시 쓰여도 고르지 않는다.
			future := time.Now().Add(time.Minute)
			os.Chtimes(old, future, future)

			code, out, stderr := runWith(a, "job", "--prompt-file", prompt)
			if code != exitOK || strings.Contains(stderr, "세션") {
				t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
			}
			if !strings.Contains(out, "워커 job 세션 id "+newCodexID+"를 기록했습니다\n") {
				t.Fatalf("stdout=%q", out)
			}
			if w := workerRecord(t, "job"); w.Session != newCodexID || w.Status != "running" || w.PID != 0 {
				t.Fatalf("워커 기록 = %+v", w)
			}
		})
	}
}

// TestWorkerStartCodexSessionNotFound는 새 rollout이 없으면 기록하지 않고 안내만 하며 종료 코드도 바꾸지 않는지 확인한다.
func TestWorkerStartCodexSessionNotFound(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	root := codexRoot(t)
	writeOldRollout(t, root, wt)
	writeScript(t, bin, "codex", "exit 3")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	code, out, _ := runWith(startApp(nil, nil), "job", "--prompt-file", prompt)
	if code != 3 || !strings.Contains(out, "codex 세션 id를 찾지 못했습니다") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	if got := workerRecord(t, "job").Session; got != "" {
		t.Fatalf("이전 rollout을 기록함: %q", got)
	}
}

// TestWorkerStartCodexSessionTerminal은 탭을 연 뒤 짧은 시간 동안 새 rollout을 찾아 기록하고,
// 시간 안에 못 찾으면 실패로 보지 않는지 확인한다.
func TestWorkerStartCodexSessionTerminal(t *testing.T) {
	wt, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	root := codexRoot(t)
	writeOldRollout(t, root, wt)
	real, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(nil, nil)
	a.appExists = func(string) bool { return true }
	a.sessionWait = 300 * time.Millisecond
	a.launch = func([]string) ([]byte, error) { return nil, nil }
	code, out, _ := runWith(a, "job", "--prompt-file", prompt, "--mode", "terminal")
	if code != exitOK || !strings.Contains(out, "codex 세션 id를 찾지 못했습니다") || workerRecord(t, "job").Session != "" {
		t.Fatalf("못 찾음: code=%d out=%q", code, out)
	}

	// 탭의 codex가 조금 뒤에 rollout을 만든다.
	a.sessionWait = 10 * time.Second
	done := make(chan struct{})
	a.launch = func([]string) ([]byte, error) {
		go func() {
			defer close(done)
			time.Sleep(150 * time.Millisecond)
			p := filepath.Join(root, time.Now().Format("2006/01/02"), "rollout-2026-12-22T00-00-00-"+newCodexID+".jsonl")
			os.WriteFile(p+".tmp", []byte(`{"type":"session_meta","payload":{"id":"`+newCodexID+`","cwd":"`+real+`"}}`+"\n"), 0o600)
			os.Rename(p+".tmp", p)
		}()
		return nil, nil
	}
	code, out, stderr := runWith(a, "job", "--prompt-file", prompt, "--mode", "terminal")
	<-done
	if code != exitOK || !strings.Contains(out, "워커 job 세션 id "+newCodexID+"를 기록했습니다") {
		t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
	}
	if got := workerRecord(t, "job").Session; got != newCodexID {
		t.Fatalf("세션 = %q", got)
	}
}

// onWrite는 match가 든 쓰기를 처음 받을 때 fn을 한 번 부르는 writer다(steward가 무언가를 알리는 순간을 잡는 데 씀).
type onWrite struct {
	bytes.Buffer
	match string
	fn    func()
	done  bool
}

func (w *onWrite) Write(p []byte) (int, error) {
	if !w.done && strings.Contains(string(p), w.match) {
		w.done = true
		w.fn()
	}
	return w.Buffer.Write(p)
}

// TestWorkerStartCodexSessionNotStarted는 실행 잠금에 막혀 codex 워커를 시작하지 못하면, 그 사이 같은 worktree에
// 다른 프로세스의 새 rollout이 생겨도 기록하거나 알리지 않는지 확인한다.
func TestWorkerStartCodexSessionNotStarted(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	root := codexRoot(t)
	writeScript(t, bin, "codex", fakeCodex)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	real, err := filepath.EvalSymlinks(wt)
	if err != nil {
		t.Fatal(err)
	}

	// 실행 확인(checkNotRunning)을 통과한 뒤 다른 worker run이 잠금을 잡고, steward가 잠금 오류를 알리는 순간
	// (스냅샷 뒤) 그 프로세스가 같은 worktree의 rollout을 만든다.
	var lock *state.RunLock
	defer func() { lock.Release() }()
	stdout := &onWrite{match: "헤드리스로 실행합니다", fn: func() {
		if lock, err = state.Open(os.Getenv("STEWARD_STATE_DIR")).TryRunLock(wt); err != nil {
			t.Error(err)
		}
	}}
	stderr := &onWrite{match: "다른 워커가 이미 실행 중", fn: func() {
		p := filepath.Join(root, time.Now().Format("2006/01/02"), "rollout-2026-12-22T00-00-00-"+newCodexID+".jsonl")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(`{"type":"session_meta","payload":{"id":"`+newCodexID+`","cwd":"`+real+`"}}`+"\n"), 0o600)
	}}
	a := startApp(nil, nil)
	a.stdout, a.stderr = stdout, stderr
	code := a.run([]string{"worker", "start", "job", "--prompt-file", prompt})
	if code == exitOK || !stdout.done || !stderr.done {
		t.Fatalf("잠금에 막혀야 함: code=%d stderr=%q", code, stderr.String())
	}
	if out := stdout.String(); strings.Contains(out, "세션 id") {
		t.Fatalf("시작하지 못했는데 세션 안내: %q", out)
	}
	if got := workerRecord(t, "job").Session; got != "" {
		t.Fatalf("다른 프로세스의 rollout을 기록함: %q", got)
	}
}

// TestRecordWorkerSessionGuards는 늦게 찾은 세션 id를 다시 만들어진 워커(생성 시각이 다름)나 이미 완료된 워커에
// 덮어쓰지 않는지 확인한다.
func TestRecordWorkerSessionGuards(t *testing.T) {
	startEnv(t)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a := startApp(nil, nil)
	w := workerRecord(t, "job")

	stale := w
	stale.CreatedAt = w.CreatedAt.Add(-time.Hour)
	if ok, err := a.recordWorkerSession(cfg, stale, "id-stale"); ok || err != nil {
		t.Fatalf("생성 시각이 다른 기록에 씀: ok=%v err=%v", ok, err)
	}
	if ok, err := a.recordWorkerSession(cfg, w, "id-live"); !ok || err != nil {
		t.Fatalf("같은 기록에 못 씀: ok=%v err=%v", ok, err)
	}
	if code, _, stderr := runAt(fixedNow, "worker", "update", "job", "--status", "done"); code != exitOK {
		t.Fatal(stderr)
	}
	if ok, err := a.recordWorkerSession(cfg, w, "id-late"); ok || err != nil {
		t.Fatalf("완료된 기록에 씀: ok=%v err=%v", ok, err)
	}
	if got := workerRecord(t, "job").Session; got != "id-live" {
		t.Fatalf("세션 = %q", got)
	}
}
