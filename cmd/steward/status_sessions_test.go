package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
