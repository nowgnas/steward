package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// sessionEnv는 claude 세션 기록 루트와 그 아래 transcript 하나를 만든다.
func sessionEnv(t *testing.T) (fixtureEnv, string) {
	t.Helper()
	env := newEnv(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(root, "-work-app", "sess-1.jsonl")
	if err := os.MkdirAll(filepath.Dir(transcript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transcript, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env.cfg.SessionLogRoots = map[string]string{config.CLIClaude: root}
	return env, transcript
}

func sessionPayload(tool, id, transcript, cwd string) []byte {
	in := map[string]any{"tool_name": tool, "tool_input": map[string]string{"file_path": "/repo/x.go"},
		"session_id": id, "transcript_path": transcript, "cwd": cwd}
	b, _ := json.Marshal(in)
	return b
}

func listSessions(t *testing.T, dir string) []state.Session {
	t.Helper()
	list, err := state.Open(dir).ListSessions()
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestHookRegistersManagerSession(t *testing.T) {
	env, transcript := sessionEnv(t)
	if out := runHook(sessionPayload("Read", "sess-1", transcript, "/work/app"), env.cfg, nil); out != "" {
		t.Fatalf("판정이 바뀜: %q", out)
	}
	if out := runHook(sessionPayload("Edit", "sess-1", transcript, "/work/app"), env.cfg, nil); out != DenyOutput {
		t.Fatalf("판정이 바뀜: %q", out)
	}
	list := listSessions(t, env.stateDir)
	if len(list) != 1 {
		t.Fatalf("세션 기록 = %+v", list)
	}
	got := list[0]
	if got.ID != "sess-1" || got.Role != "manager" || got.CLI != "claude" || got.TranscriptPath != transcript || got.Cwd != "/work/app" ||
		got.FirstSeen.IsZero() || got.LastSeen.IsZero() {
		t.Fatalf("세션 기록 = %+v", got)
	}
}

func TestCodexSessionTouchRegistersManagerSession(t *testing.T) {
	env, transcript := sessionEnv(t)
	env.cfg.SessionLogRoots = map[string]string{config.CLICodex: filepath.Dir(filepath.Dir(transcript))}
	raw, err := json.Marshal(map[string]string{
		"session_id": "thread-123", "transcript_path": transcript, "cwd": "/work/app", "model": "gpt-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	CodexSessionTouch(bytes.NewReader(raw), &out, func() (config.Config, error) { return env.cfg, nil })
	if out.Len() != 0 {
		t.Fatalf("hook 출력 = %q", out.String())
	}
	list := listSessions(t, env.stateDir)
	if len(list) != 1 || list[0].ID != "thread-123" || list[0].CLI != config.CLICodex || list[0].TranscriptPath != transcript || list[0].Cwd != "/work/app" || list[0].Enforced {
		t.Fatalf("세션 기록 = %+v", list)
	}
}

func TestHookSessionSkipsRewriteWithin60s(t *testing.T) {
	env, transcript := sessionEnv(t)
	raw := sessionPayload("Read", "sess-1", transcript, "/work/app")
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	registerSession(env.cfg, raw, t0)
	path := filepath.Join(env.stateDir, "sessions.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	registerSession(env.cfg, raw, t0.Add(30*time.Second))
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("60초 안에는 다시 쓰지 않아야 함")
	}
	registerSession(env.cfg, raw, t0.Add(90*time.Second))
	if list := listSessions(t, env.stateDir); !list[0].LastSeen.Equal(t0.Add(90 * time.Second)) {
		t.Fatalf("60초 뒤에는 lastSeen 갱신 = %+v", list[0])
	}
}

func TestHookIgnoresTranscriptOutsideRoot(t *testing.T) {
	env, transcript := sessionEnv(t)
	outside := filepath.Join(t.TempDir(), "evil.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(filepath.Dir(transcript), "link.jsonl")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"루트 밖":          sessionPayload("Read", "sess-1", outside, "/work"),
		"링크 탈출":         sessionPayload("Read", "sess-1", link, "/work"),
		"상대 경로":         sessionPayload("Read", "sess-1", "-work-app/sess-1.jsonl", "/work"),
		"transcript 없음": sessionPayload("Read", "sess-1", "", "/work"),
		"안전하지 않은 id":    sessionPayload("Read", "../x", transcript, "/work"),
		"id 없음":         sessionPayload("Read", "", transcript, "/work"),
	} {
		if out := runHook(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: 판정이 바뀜 %q", name, out)
		}
		if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
			t.Fatalf("%s: 기록하면 안 됨 (%v)", name, err)
		}
	}
}

func TestHookSessionFailureKeepsDecision(t *testing.T) {
	env, transcript := sessionEnv(t)
	file := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := env.cfg
	broken.StateDir = file
	for _, tool := range []string{"Read", "Edit", "Monitor"} {
		raw := sessionPayload(tool, "sess-1", transcript, "/work/app")
		want := runHook(raw, env.cfg, nil)
		if got := runHook(raw, broken, nil); got != want {
			t.Fatalf("%s: 상태 폴더에 쓸 수 없을 때 판정이 바뀜: %q != %q", tool, got, want)
		}
	}
	// 잠금 중이어도 기다리지 않고 판정한다.
	lockDir := t.TempDir()
	locked := env.cfg
	locked.StateDir = lockDir
	lf, err := os.OpenFile(filepath.Join(lockDir, ".sessions.json.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- runHook(sessionPayload("Read", "sess-1", transcript, "/w"), locked, nil) }()
	select {
	case out := <-done:
		if out != "" {
			t.Fatalf("판정이 바뀜: %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("잠금을 기다리면 안 됨")
	}
}

// runTouch는 session-touch를 실행하고 stdout을 돌려준다(항상 비어 있어야 한다).
func runTouch(input []byte, cfg config.Config, cfgErr error) string {
	var out bytes.Buffer
	SessionTouch(bytes.NewReader(input), &out, func() (config.Config, error) { return cfg, cfgErr })
	return out.String()
}

func bashPayload(command, id, transcript, cwd string) []byte {
	in := map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": command},
		"session_id": id, "transcript_path": transcript, "cwd": cwd}
	b, _ := json.Marshal(in)
	return b
}

func rawPayload(in map[string]any) []byte {
	b, _ := json.Marshal(in)
	return b
}

func TestSessionTouchRegistersStewardCommand(t *testing.T) {
	for _, cmd := range []string{"steward status", "steward", "  steward worker list --json", "steward\tstatus --compact"} {
		env, transcript := sessionEnv(t)
		if out := runTouch(bashPayload(cmd, "sess-1", transcript, "/work/app"), env.cfg, nil); out != "" {
			t.Fatalf("%q: stdout은 비어야 함: %q", cmd, out)
		}
		list := listSessions(t, env.stateDir)
		if len(list) != 1 {
			t.Fatalf("%q: 세션 기록 = %+v", cmd, list)
		}
		got := list[0]
		if got.ID != "sess-1" || got.Role != "manager" || got.CLI != "claude" || got.TranscriptPath != transcript ||
			got.Cwd != "/work/app" || got.Enforced {
			t.Fatalf("%q: 세션 기록 = %+v", cmd, got)
		}
	}
}

func TestSessionTouchIgnoresOtherCalls(t *testing.T) {
	env, transcript := sessionEnv(t)
	cases := map[string][]byte{
		"ls":              bashPayload("ls -la", "sess-1", transcript, "/work"),
		"git status":      bashPayload("git status", "sess-1", transcript, "/work"),
		"환경 변수 대입":        bashPayload("STEWARD_STATE_DIR=/tmp/x steward status", "sess-1", transcript, "/work"),
		"env 명령":          bashPayload("env steward status", "sess-1", transcript, "/work"),
		"이름이 비슷한 명령":      bashPayload("stewardx status", "sess-1", transcript, "/work"),
		"연산자가 붙은 첫 단어":    bashPayload("steward;ls", "sess-1", transcript, "/work"),
		"뒤에 오는 steward":   bashPayload("cd /x && steward status", "sess-1", transcript, "/work"),
		"빈 명령":            bashPayload("", "sess-1", transcript, "/work"),
		"Read 도구":         sessionPayload("Read", "sess-1", transcript, "/work"),
		"Edit 도구":         sessionPayload("Edit", "sess-1", transcript, "/work"),
		"command가 문자열 아님": rawPayload(map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": []string{"steward", "status"}}, "session_id": "sess-1", "transcript_path": transcript, "cwd": "/work"}),
		"tool_input 없음":   []byte(`{"tool_name":"Bash","session_id":"sess-1","cwd":"/work"}`),
	}
	for name, raw := range cases {
		if out := runTouch(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", name, out)
		}
		if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
			t.Fatalf("%s: 기록하면 안 됨 (%v)", name, err)
		}
	}
}

func TestSessionTouchQuietOnBadInput(t *testing.T) {
	env, transcript := sessionEnv(t)
	outside := filepath.Join(t.TempDir(), "evil.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"깨진 JSON":          []byte(`{"tool_name":`),
		"빈 입력":             nil,
		"너무 큰 입력":          bytes.Repeat([]byte("x"), maxInput+10),
		"루트 밖 transcript":  bashPayload("steward status", "sess-1", outside, "/work"),
		"상대 경로 transcript": bashPayload("steward status", "sess-1", "-work-app/sess-1.jsonl", "/work"),
		"안전하지 않은 id":       bashPayload("steward status", "../x", transcript, "/work"),
	} {
		if out := runTouch(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", name, out)
		}
		if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
			t.Fatalf("%s: 기록하면 안 됨 (%v)", name, err)
		}
	}

	raw := bashPayload("steward status", "sess-1", transcript, "/work/app")
	// 설정 오류: 조용히 건너뛴다.
	if out := runTouch(raw, env.cfg, errors.New("broken config")); out != "" {
		t.Fatalf("설정 오류: %q", out)
	}
	if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
		t.Fatalf("설정 오류에서 기록하면 안 됨 (%v)", err)
	}
	// 상태 폴더에 쓸 수 없음.
	file := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := env.cfg
	broken.StateDir = file
	if out := runTouch(raw, broken, nil); out != "" {
		t.Fatalf("상태 폴더 쓰기 불가: %q", out)
	}
	// 상대 경로 cwd는 비워서 남긴다(registerSession과 같은 검증).
	if out := runTouch(bashPayload("steward status", "sess-2", transcript, "rel"), env.cfg, nil); out != "" {
		t.Fatalf("상대 cwd: %q", out)
	}
	if list := listSessions(t, env.stateDir); len(list) != 1 || list[0].Cwd != "" {
		t.Fatalf("상대 cwd는 비워야 함 = %+v", list)
	}
	// 잠금 중이면 기다리지 않는다.
	lockDir := t.TempDir()
	locked := env.cfg
	locked.StateDir = lockDir
	lf, err := os.OpenFile(filepath.Join(lockDir, ".sessions.json.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() { done <- runTouch(raw, locked, nil) }()
	select {
	case out := <-done:
		if out != "" {
			t.Fatalf("잠금 중: %q", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("잠금을 기다리면 안 됨")
	}
}

// TestSessionTouchKeepsEnforced는 PreToolUse hook으로 방금 등록된 세션을 session-touch가 false로 덮지 않고,
// 그 기록이 오래된 뒤(hook 없이 claude --resume으로 이어 연 세션) 오면 hook 없는 세션으로 바꾸는지 본다.
func TestSessionTouchKeepsEnforced(t *testing.T) {
	env, transcript := sessionEnv(t)
	raw := bashPayload("steward status", "sess-1", transcript, "/work/app")
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	registerSession(env.cfg, raw, t0)
	if list := listSessions(t, env.stateDir); len(list) != 1 || !list[0].Enforced {
		t.Fatalf("pre-tool-use 등록은 enforced여야 함 = %+v", list)
	}
	touchSessionAt(env.cfg, raw, t0.Add(90*time.Second))
	if list := listSessions(t, env.stateDir); len(list) != 1 || !list[0].Enforced || !list[0].LastSeen.Equal(t0) {
		t.Fatalf("session-touch가 최근 enforced를 덮으면 안 됨 = %+v", list)
	}
	resumed := t0.Add(10 * time.Minute)
	touchSessionAt(env.cfg, raw, resumed)
	if list := listSessions(t, env.stateDir); len(list) != 1 || list[0].Enforced || !list[0].LastSeen.Equal(resumed) {
		t.Fatalf("resume한 hook 없는 세션은 enforced=false여야 함 = %+v", list)
	}
}

// TestSessionTouchSkipsWorkers는 진행 중인 워커의 세션(기록된 session id 또는 worktree 안의 cwd)을
// 관리 세션으로 등록하지 않는지 본다. 완료된 워커와 워커 기록을 읽지 못하는 경우는 지금처럼 등록한다.
func TestSessionTouchSkipsWorkers(t *testing.T) {
	env, transcript := sessionEnv(t)
	wt := filepath.Join(t.TempDir(), "repo-wt", "fix-login")
	done := filepath.Join(t.TempDir(), "repo-wt", "shipped")
	store := state.Open(env.stateDir)
	err := store.UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		now := time.Now()
		return []state.Worker{
			{Slug: "fix-login", CLI: "claude", Status: "running", Worktree: wt, CreatedAt: now, UpdatedAt: now},
			{Slug: "by-id", CLI: "claude", Status: "reviewing", Worktree: "/elsewhere/by-id", Session: "worker-sess", CreatedAt: now, UpdatedAt: now},
			{Slug: "shipped", CLI: "claude", Status: "done", Worktree: done, Session: "done-sess", CreatedAt: now, UpdatedAt: now},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"worktree 루트":    bashPayload("steward status", "w-1", transcript, wt),
		"worktree 하위":    bashPayload("steward status", "w-2", transcript, filepath.Join(wt, "internal", "x")),
		"기록된 session id": bashPayload("steward status", "worker-sess", transcript, "/work/app"),
	} {
		if out := runTouch(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", name, out)
		}
		if list := listSessions(t, env.stateDir); len(list) != 0 {
			t.Fatalf("%s: 워커 세션은 등록하면 안 됨 = %+v", name, list)
		}
	}
	for _, raw := range [][]byte{
		bashPayload("steward status", "m-1", transcript, wt+"-other"), // 이름만 비슷한 옆 폴더
		bashPayload("steward status", "done-sess", transcript, done),  // 완료된 워커
	} {
		runTouch(raw, env.cfg, nil)
	}
	if list := listSessions(t, env.stateDir); len(list) != 2 {
		t.Fatalf("워커가 아닌 세션은 등록해야 함 = %+v", list)
	}

	// 워커 기록이 깨져 읽을 수 없으면 거르지 않고 등록한다.
	if err := os.WriteFile(filepath.Join(env.stateDir, "workers.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	runTouch(bashPayload("steward status", "m-2", transcript, wt), env.cfg, nil)
	if list := listSessions(t, env.stateDir); len(list) != 3 {
		t.Fatalf("워커 기록을 못 읽으면 등록 = %+v", list)
	}
}

// codexPayload는 Codex lifecycle hook 입력이다. transcript가 nil이면 필드를 null로 보낸다.
func codexPayload(t *testing.T, id string, transcript any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"session_id": id, "transcript_path": transcript, "cwd": "/work/app"})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// SessionStart 때 transcript가 비었거나 아직 없으면 기록 경로 없이 등록하고, 다음 hook에서 파일이 생기면 채운다.
// 루트 밖 경로는 있든 없든 등록하지 않는다.
func TestCodexSessionTouchPendingTranscript(t *testing.T) {
	env, transcript := sessionEnv(t)
	root := filepath.Dir(filepath.Dir(transcript))
	env.cfg.SessionLogRoots = map[string]string{config.CLICodex: root}
	load := func() (config.Config, error) { return env.cfg, nil }
	touch := func(raw []byte) {
		t.Helper()
		var out bytes.Buffer
		CodexSessionTouch(bytes.NewReader(raw), &out, load)
		if out.Len() != 0 {
			t.Fatalf("hook 출력 = %q", out.String())
		}
	}
	find := func(id string) *state.Session {
		for _, s := range listSessions(t, env.stateDir) {
			if s.ID == id {
				s := s
				return &s
			}
		}
		return nil
	}

	for id, tp := range map[string]any{"empty": "", "null": nil} {
		touch(codexPayload(t, "thread-"+id, tp))
		if s := find("thread-" + id); s == nil || s.TranscriptPath != "" || s.CLI != config.CLICodex || s.Role != state.SessionRoleManager {
			t.Fatalf("%s transcript: 세션 = %+v", id, s)
		}
	}

	pending := filepath.Join(root, "2026", "12", "rollout-new.jsonl")
	touch(codexPayload(t, "thread-pending", pending))
	if s := find("thread-pending"); s == nil || s.TranscriptPath != "" {
		t.Fatalf("아직 없는 transcript: 세션 = %+v", s)
	}
	// 파일이 생긴 뒤의 hook은 60초 안이어도 경로를 채운다(경로가 바뀌면 다시 씀).
	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pending, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	touch(codexPayload(t, "thread-pending", pending))
	if s := find("thread-pending"); s == nil || s.TranscriptPath != pending {
		t.Fatalf("파일이 생긴 뒤: 세션 = %+v", s)
	}
	// 경로가 채워진 뒤 빈 값·null이 오거나 파일이 잠시 안 보여도 기록된 경로를 지우지 않는다.
	touch(codexPayload(t, "thread-pending", ""))
	touch(codexPayload(t, "thread-pending", nil))
	if err := os.Rename(pending, pending+".moved"); err != nil {
		t.Fatal(err)
	}
	touch(codexPayload(t, "thread-pending", pending))
	if s := find("thread-pending"); s == nil || s.TranscriptPath != pending {
		t.Fatalf("빈 값 hook 뒤: 세션 = %+v", s)
	}

	outsideDir := t.TempDir()
	existing := filepath.Join(outsideDir, "a.jsonl")
	if err := os.WriteFile(existing, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	touch(codexPayload(t, "thread-out1", existing))
	touch(codexPayload(t, "thread-out2", filepath.Join(outsideDir, "new.jsonl")))
	touch(codexPayload(t, "thread-out3", "relative.jsonl"))
	for _, id := range []string{"thread-out1", "thread-out2", "thread-out3"} {
		if s := find(id); s != nil {
			t.Fatalf("루트 밖 transcript %s가 등록됨: %+v", id, s)
		}
	}
}

// codexRaw는 cwd를 정할 수 있는 Codex hook 입력이다.
func codexRaw(t *testing.T, id, transcript, cwd string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"session_id": id, "transcript_path": transcript, "cwd": cwd})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// codexEnv는 codex 세션 기록 루트와 그 아래 rollout 하나를 만든다.
func codexEnv(t *testing.T) (fixtureEnv, string) {
	t.Helper()
	env, transcript := sessionEnv(t)
	env.cfg.SessionLogRoots = map[string]string{config.CLICodex: filepath.Dir(filepath.Dir(transcript))}
	return env, transcript
}

func runCodexTouch(raw []byte, cfg config.Config, loadErr error) string {
	var out bytes.Buffer
	CodexSessionTouch(bytes.NewReader(raw), &out, func() (config.Config, error) { return cfg, loadErr })
	return out.String()
}

// Codex 경로도 진행 중인 워커의 세션(기록된 session id 또는 worktree 안의 cwd)은 manager로 등록하지 않는다.
func TestCodexSessionTouchSkipsWorkers(t *testing.T) {
	env, transcript := codexEnv(t)
	wt := filepath.Join(t.TempDir(), "repo-wt", "fix-login")
	done := filepath.Join(t.TempDir(), "repo-wt", "shipped")
	err := state.Open(env.stateDir).UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
		now := time.Now()
		return []state.Worker{
			{Slug: "fix-login", CLI: "codex", Status: "running", Worktree: wt, CreatedAt: now, UpdatedAt: now},
			{Slug: "by-id", CLI: "codex", Status: "reviewing", Worktree: "/elsewhere/by-id", Session: "worker-thread", CreatedAt: now, UpdatedAt: now},
			{Slug: "shipped", CLI: "codex", Status: "done", Worktree: done, Session: "done-thread", CreatedAt: now, UpdatedAt: now},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"worktree 루트":    codexRaw(t, "w-1", transcript, wt),
		"worktree 하위":    codexRaw(t, "w-2", transcript, filepath.Join(wt, "internal", "x")),
		"기록된 session id": codexRaw(t, "worker-thread", transcript, "/work/app"),
		"빈 transcript":   codexRaw(t, "w-3", "", wt),
	} {
		if out := runCodexTouch(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", name, out)
		}
		if list := listSessions(t, env.stateDir); len(list) != 0 {
			t.Fatalf("%s: 워커 세션은 등록하면 안 됨 = %+v", name, list)
		}
	}
	runCodexTouch(codexRaw(t, "m-1", transcript, wt+"-other"), env.cfg, nil)  // 이름만 비슷한 옆 폴더
	runCodexTouch(codexRaw(t, "done-thread", transcript, done), env.cfg, nil) // 완료된 워커
	if list := listSessions(t, env.stateDir); len(list) != 2 {
		t.Fatalf("워커가 아닌 세션은 등록해야 함 = %+v", list)
	}
}

// Codex 경로는 어떤 잘못된 입력·설정에도 출력 없이 끝나고 기록하지 않는다.
func TestCodexSessionTouchQuietOnBadInput(t *testing.T) {
	env, transcript := codexEnv(t)
	outside := filepath.Join(t.TempDir(), "evil.jsonl")
	if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"깨진 JSON":          []byte(`{"session_id":`),
		"빈 입력":             nil,
		"너무 큰 입력":          bytes.Repeat([]byte("x"), maxInput+10),
		"루트 밖 transcript":  codexRaw(t, "thread-1", outside, "/work"),
		"상대 경로 transcript": codexRaw(t, "thread-1", "2026/rollout.jsonl", "/work"),
		"안전하지 않은 id":       codexRaw(t, "../x", transcript, "/work"),
		"빈 id":             codexRaw(t, "", transcript, "/work"),
	} {
		if out := runCodexTouch(raw, env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", name, out)
		}
		if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
			t.Fatalf("%s: 기록하면 안 됨 (%v)", name, err)
		}
	}
	raw := codexRaw(t, "thread-1", transcript, "/work/app")
	if out := runCodexTouch(raw, env.cfg, errors.New("broken config")); out != "" {
		t.Fatalf("설정 오류: %q", out)
	}
	if _, err := os.Stat(filepath.Join(env.stateDir, "sessions.json")); !os.IsNotExist(err) {
		t.Fatalf("설정 오류에서 기록하면 안 됨 (%v)", err)
	}
	file := filepath.Join(t.TempDir(), "state-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	broken := env.cfg
	broken.StateDir = file
	if out := runCodexTouch(raw, broken, nil); out != "" {
		t.Fatalf("상태 폴더 쓰기 불가: %q", out)
	}
	// 상대 경로 cwd는 비워서 남긴다.
	if out := runCodexTouch(codexRaw(t, "thread-2", transcript, "rel"), env.cfg, nil); out != "" {
		t.Fatalf("상대 cwd: %q", out)
	}
	if list := listSessions(t, env.stateDir); len(list) != 1 || list[0].Cwd != "" || list[0].CLI != config.CLICodex {
		t.Fatalf("상대 cwd는 비워야 함 = %+v", list)
	}
}

// Codex 경로에도 60초 스로틀이 적용된다(PostToolUse마다 다시 쓰지 않음).
func TestCodexSessionTouchSkipsRewriteWithin60s(t *testing.T) {
	env, transcript := codexEnv(t)
	raw := codexRaw(t, "thread-1", transcript, "/work/app")
	t0 := time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)
	touchCodexSession(env.cfg, raw, t0)
	path := filepath.Join(env.stateDir, "sessions.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	touchCodexSession(env.cfg, raw, t0.Add(30*time.Second))
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("60초 안에는 다시 쓰지 않아야 함")
	}
	touchCodexSession(env.cfg, raw, t0.Add(90*time.Second))
	if list := listSessions(t, env.stateDir); len(list) != 1 || !list[0].LastSeen.Equal(t0.Add(90*time.Second)) {
		t.Fatalf("60초 뒤에는 lastSeen 갱신 = %+v", list)
	}
}

// Codex hook은 전역이라 steward와 관계없는 프로젝트의 Codex 세션도 manager로 등록한다(#66: 모두 보여 주기).
// 같은 cwd가 아니면 서로 밀어내지 않고 각각 남는다.
func TestCodexSessionTouchRegistersEveryProject(t *testing.T) {
	env, transcript := codexEnv(t)
	for _, c := range []struct{ id, cwd string }{
		{"thread-manager", "/work/steward-manager"},
		{"thread-other", "/home/me/unrelated-app"},
		{"thread-blank", ""},
	} {
		if out := runCodexTouch(codexRaw(t, c.id, transcript, c.cwd), env.cfg, nil); out != "" {
			t.Fatalf("%s: stdout은 비어야 함: %q", c.id, out)
		}
	}
	list := listSessions(t, env.stateDir)
	if len(list) != 3 {
		t.Fatalf("모든 Codex 세션이 등록돼야 함 = %+v", list)
	}
	for _, s := range list {
		if s.Role != state.SessionRoleManager || s.CLI != config.CLICodex {
			t.Fatalf("manager/codex로 등록돼야 함 = %+v", s)
		}
	}
}
