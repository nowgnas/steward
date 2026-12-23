package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/session"
)

// hook이 등록한 관리 세션이 status의 Sessions·compact·json에 나오는지 명령 단위로 확인한다.
func TestHookRegisteredSessionShowsInStatus(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	transcript := filepath.Join(home, ".claude", "projects", "-work-steward", "sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"BODY"}],"usage":{"input_tokens":150000}}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	in, _ := json.Marshal(map[string]string{"tool_name": "Read", "session_id": "sess-1", "transcript_path": transcript, "cwd": "/work/steward"})
	if code, out, _ := runApp(string(in), "hook", "pre-tool-use"); code != exitOK || out != "" {
		t.Fatalf("hook 판정이 바뀜: code=%d out=%q", code, out)
	}

	outside := t.TempDir()
	code, out, _ := runApp("", "status", "--repo", outside, "--events", "0")
	if code != exitOK || !strings.Contains(out, "Sessions (1)") || !strings.Contains(out, "[███████░░░] 75% (150k/200k)") || strings.Contains(out, "BODY") {
		t.Fatalf("status: code=%d out=%s", code, out)
	}
	if code, out, _ := runApp("", "status", "--compact", "--repo", outside); code != exitOK || !strings.HasSuffix(out, " | ctx 75%\n") {
		t.Fatalf("compact: code=%d out=%q", code, out)
	}
	code, out, _ = runApp("", "status", "--json", "--repo", outside)
	var snap struct {
		Sessions []struct {
			Role           string `json:"role"`
			Slug           string `json:"slug"`
			Percent        *int   `json:"percent"`
			TranscriptPath string `json:"transcriptPath"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil || code != exitOK {
		t.Fatalf("json: code=%d err=%v", code, err)
	}
	if len(snap.Sessions) != 1 || snap.Sessions[0].Role != "manager" || snap.Sessions[0].Slug != "steward" ||
		*snap.Sessions[0].Percent != 75 || snap.Sessions[0].TranscriptPath != "~/.claude/projects/-work-steward/sess-1.jsonl" {
		t.Fatalf("sessions = %+v", snap.Sessions)
	}
}

// workerSessionsJSON은 status --json의 워커 세션 항목을 slug별로 돌려준다.
func workerSessionsJSON(t *testing.T) map[string]statusSessionJSON {
	t.Helper()
	code, out, stderr := runApp("", "status", "--json", "--repo", t.TempDir())
	if code != exitOK {
		t.Fatalf("status: code=%d stderr=%q", code, stderr)
	}
	var snap struct {
		Sessions []statusSessionJSON `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	got := map[string]statusSessionJSON{}
	for _, s := range snap.Sessions {
		if s.Role == "worker" {
			got[s.Slug] = s
		}
	}
	return got
}

type statusSessionJSON struct {
	Role           string `json:"role"`
	Slug           string `json:"slug"`
	SessionID      string `json:"sessionId"`
	ContextTokens  *int   `json:"contextTokens"`
	TranscriptPath string `json:"transcriptPath"`
}

// TestWorkerStartSessionShowsInStatus는 worker start가 기록한 세션 id로 status가 추정 없이 그 세션 기록의
// 컨텍스트 사용량을 읽는지 확인한다. 같은 worktree에 더 최근에 수정된 다른 기록(이전 세션)이 있어도 고르지 않는다.
func TestWorkerStartSessionShowsInStatus(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	wt2 := filepath.Join(filepath.Dir(wt), "job2")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	future := time.Now().Add(time.Minute)

	// claude: 실제 생성기(UUID v4)로 띄운다. 같은 폴더의 다른 transcript가 더 최근이어도 기록된 id의 것을 읽는다.
	claudeDir := filepath.Join(os.Getenv("HOME"), ".claude", "projects", session.ProjectDirName(wt2))
	t.Setenv("STEWARD_TEST_CLAUDE_DIR", claudeDir)
	writeScript(t, bin, "claude", fakeClaude)
	a := startApp(nil, nil)
	a.newSessionID = nil
	if code, _, stderr := runWith(a, "job2", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("claude: code=%d stderr=%q", code, stderr)
	}
	claudeID := workerRecord(t, "job2").Session
	if !uuidV4.MatchString(claudeID) {
		t.Fatalf("claude 세션 id가 UUID v4가 아님: %q", claudeID)
	}
	decoy := filepath.Join(claudeDir, "decoy.jsonl")
	os.WriteFile(decoy, []byte(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","usage":{"input_tokens":190000}}}`+"\n"), 0o600)
	os.Chtimes(decoy, future, future)

	// codex: 실행 전부터 있던 rollout이 실행 뒤 더 최근이 되어도 새 세션 기록을 읽는다.
	root := codexRoot(t)
	old := writeOldRollout(t, root, wt)
	writeScript(t, bin, "codex", fakeCodex)
	if code, _, stderr := runWith(startApp(nil, nil), "job", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("codex: code=%d stderr=%q", code, stderr)
	}
	os.Chtimes(old, future, future)
	if got := workerRecord(t, "job").Session; got != newCodexID {
		t.Fatalf("codex 세션 = %q", got)
	}

	got := workerSessionsJSON(t)
	c, x := got["job2"], got["job"]
	if c.SessionID != claudeID || c.ContextTokens == nil || *c.ContextTokens != 40000 ||
		c.TranscriptPath != "~/.claude/projects/"+session.ProjectDirName(wt2)+"/"+claudeID+".jsonl" {
		t.Fatalf("claude 세션 = %+v", c)
	}
	if x.SessionID != newCodexID || x.ContextTokens == nil || *x.ContextTokens != 54321 ||
		!strings.HasSuffix(x.TranscriptPath, "-"+newCodexID+".jsonl") {
		t.Fatalf("codex 세션 = %+v", x)
	}

	// 기록된 id가 없으면(1단계 추정) 더 최근의 다른 기록을 읽는다 — 위 결과가 id 덕분임을 확인한다.
	for _, slug := range []string{"job", "job2"} {
		if code, _, stderr := runAt(fixedNow, "worker", "update", slug, "--session", ""); code != exitOK {
			t.Fatal(stderr)
		}
	}
	got = workerSessionsJSON(t)
	if *got["job2"].ContextTokens != 190000 || *got["job"].ContextTokens != 99999 {
		t.Fatalf("id 없이 추정 = job2 %d, job %d", *got["job2"].ContextTokens, *got["job"].ContextTokens)
	}
}

// hook 없이 연 관리 세션이 session-touch(PostToolUse)로 등록되어 status에 구분되어 나오는지 확인한다.
func TestSessionTouchShowsInStatus(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	transcript := filepath.Join(home, ".claude", "projects", "-work-steward", "sess-2.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"assistant","message":{"model":"claude-sonnet-4-5","content":[{"type":"text","text":"BODY"}],"usage":{"input_tokens":150000}}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := func(tool, command string) string {
		in, _ := json.Marshal(map[string]any{"tool_name": tool, "tool_input": map[string]string{"command": command},
			"session_id": "sess-2", "transcript_path": transcript, "cwd": "/work/steward"})
		return string(in)
	}
	outside := t.TempDir()

	// steward가 아닌 명령·다른 도구는 등록하지 않는다.
	for _, in := range []string{payload("Bash", "ls"), payload("Bash", "git status"), payload("Read", "steward status")} {
		if code, out, stderr := runApp(in, "hook", "session-touch"); code != exitOK || out != "" || stderr != "" {
			t.Fatalf("session-touch: code=%d out=%q stderr=%q", code, out, stderr)
		}
	}
	if _, out, _ := runApp("", "status", "--repo", outside, "--events", "0"); !strings.Contains(out, "Sessions (0)") {
		t.Fatalf("등록되면 안 됨:\n%s", out)
	} else if !strings.Contains(out, "steward hook session-touch") || !strings.Contains(out, "steward hook codex-session") {
		// 빈 Sessions 안내는 Claude Code와 Codex의 등록 경로를 모두 알려 준다(줄바꿈과 관계없이 명령 이름으로 확인).
		t.Fatalf("빈 Sessions 안내에 등록 경로가 없음:\n%s", out)
	}

	if code, out, stderr := runApp(payload("Bash", "steward status"), "hook", "session-touch"); code != exitOK || out != "" || stderr != "" {
		t.Fatalf("session-touch: code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ := runApp("", "status", "--repo", outside, "--events", "0")
	if code != exitOK || !strings.Contains(out, "Sessions (1)") || !strings.Contains(out, "manager (no hook)") ||
		!strings.Contains(out, "[███████░░░] 75% (150k/200k)") || strings.Contains(out, "BODY") {
		t.Fatalf("status: code=%d out=%s", code, out)
	}
	if code, out, _ := runApp("", "status", "--compact", "--repo", outside); code != exitOK || !strings.HasSuffix(out, " | ctx 75% no-hook\n") {
		t.Fatalf("compact: code=%d out=%q", code, out)
	}
	_, out, _ = runApp("", "status", "--json", "--repo", outside)
	var snap struct {
		Sessions []struct {
			Role     string `json:"role"`
			Percent  *int   `json:"percent"`
			Enforced *bool  `json:"enforced"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal([]byte(out), &snap); err != nil {
		t.Fatal(err)
	}
	if len(snap.Sessions) != 1 || snap.Sessions[0].Role != "manager" || snap.Sessions[0].Enforced == nil || *snap.Sessions[0].Enforced ||
		*snap.Sessions[0].Percent != 75 {
		t.Fatalf("json sessions = %s", out)
	}

	// 같은 세션이 PreToolUse hook으로도 오면 enforced가 이기고 한 줄로만 보인다. 이후 session-touch가 와도 그대로다.
	if code, out, _ := runApp(payload("Bash", "steward status"), "hook", "pre-tool-use"); code != exitOK || out != "" {
		t.Fatalf("pre-tool-use: code=%d out=%q", code, out)
	}
	runApp(payload("Bash", "steward status"), "hook", "session-touch")
	code, out, _ = runApp("", "status", "--repo", outside, "--events", "0")
	if code != exitOK || !strings.Contains(out, "Sessions (1)") || strings.Contains(out, "no hook") {
		t.Fatalf("enforced 우선: code=%d out=%s", code, out)
	}
}

func TestSessionTouchExitsZeroSilently(t *testing.T) {
	isolate(t)
	file := filepath.Join(os.Getenv("HOME"), "state-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ stdin, stateDir, config string }{
		"깨진 JSON":         {stdin: `not json`},
		"빈 입력":            {stdin: ``},
		"루트 밖 transcript": {stdin: `{"tool_name":"Bash","tool_input":{"command":"steward status"},"session_id":"s","transcript_path":"/etc/passwd","cwd":"/w"}`},
		"상태 폴더 쓰기 불가":     {stdin: `{"tool_name":"Bash","tool_input":{"command":"steward status"},"session_id":"s","transcript_path":"/x.jsonl","cwd":"/w"}`, stateDir: file},
		"상대 상태 폴더":        {stdin: `{"tool_name":"Bash","tool_input":{"command":"steward status"}}`, stateDir: "rel"},
		"깨진 설정 파일":        {stdin: `{"tool_name":"Bash","tool_input":{"command":"steward status"}}`, config: "{"},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.stateDir != "" {
				t.Setenv("STEWARD_STATE_DIR", tc.stateDir)
			}
			if tc.config != "" {
				cfg := filepath.Join(t.TempDir(), "config.json")
				os.WriteFile(cfg, []byte(tc.config), 0o600)
				t.Setenv("STEWARD_CONFIG", cfg)
			}
			if code, out, stderr := runApp(tc.stdin, "hook", "session-touch"); code != exitOK || out != "" || stderr != "" {
				t.Fatalf("code=%d out=%q stderr=%q", code, out, stderr)
			}
		})
	}
}

// Codex SessionStart처럼 transcript가 아직 없을 때도 관리 세션이 바로 보이고(context unknown),
// 다음 hook에서 rollout이 생기면 사용량이 채워진다.
func TestCodexSessionPendingTranscriptShowsInStatus(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	rollout := filepath.Join(home, ".codex", "sessions", "2026", "12", "23", "rollout-x.jsonl")
	payload := func() string {
		in, _ := json.Marshal(map[string]any{"session_id": "thread-9", "transcript_path": rollout, "cwd": "/work/steward"})
		return string(in)
	}
	outside := t.TempDir()
	if code, out, stderr := runApp(payload(), "hook", "codex-session"); code != exitOK || out != "" || stderr != "" {
		t.Fatalf("codex-session: code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ := runApp("", "status", "--repo", outside, "--events", "0")
	if code != exitOK || !strings.Contains(out, "Sessions (1)") || !strings.Contains(out, "codex") || !strings.Contains(out, "unknown") {
		t.Fatalf("파일 생성 전 status: code=%d out=%s", code, out)
	}

	if err := os.MkdirAll(filepath.Dir(rollout), 0o755); err != nil {
		t.Fatal(err)
	}
	lines := `{"type":"turn_context","payload":{"cwd":"/work/steward","model":"gpt-test"}}` + "\n" +
		`{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100000},"model_context_window":200000}}}` + "\n"
	if err := os.WriteFile(rollout, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, stderr := runApp(payload(), "hook", "codex-session"); code != exitOK || out != "" || stderr != "" {
		t.Fatalf("codex-session: code=%d out=%q stderr=%q", code, out, stderr)
	}
	code, out, _ = runApp("", "status", "--repo", outside, "--events", "0")
	if code != exitOK || !strings.Contains(out, "Sessions (1)") || !strings.Contains(out, "50%") {
		t.Fatalf("파일 생성 후 status: code=%d out=%s", code, out)
	}
}
