package hook

import (
	"encoding/json"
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
