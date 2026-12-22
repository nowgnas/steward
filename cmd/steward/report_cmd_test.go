package main

import (
	"os"
	"strings"
	"testing"
)

func TestIntervene(t *testing.T) {
	workerEnv(t)
	if code, _, err := runApp("", "worker", "add", "job", "--cli", "claude"); code != 0 {
		t.Fatal(err)
	}
	if code, _, err := runApp("", "worker", "intervene", "job", "--kind", "fix", "--note", " a\n\x00b"+strings.Repeat("x", 130)); code != 0 {
		t.Fatal(err)
	}
	_, events := readEvents(t)
	e := events[len(events)-1]
	if e.Kind != "fix" || e.Type != "worker_intervened" || strings.ContainsAny(e.Detail, "\n\x00") || len([]rune(e.Detail)) != 121 {
		t.Fatalf("%+v", e)
	}
	for _, args := range [][]string{{"worker", "intervene", "job", "--kind", "bad"}, {"worker", "intervene", "absent", "--kind", "test"}} {
		if code, _, _ := runApp("", args...); code == 0 {
			t.Fatal(args)
		}
	}
	for _, args := range [][]string{{"report", "--since", "2d", "--json"}, {"report", "--since", "2h"}} {
		if code, _, err := runApp("", args...); code != 0 {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"report", "--since", "0h"}, {"report", "--from", "bad"}, {"report", "--since", "1h", "--to", "bad"}} {
		if code, _, _ := runApp("", args...); code == 0 {
			t.Fatal(args)
		}
	}
}
func TestRunDurationEvent(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "claude", "exit 0")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, err := runApp("", "worker", "run", "--cli", "claude", "--dir", wt, "--", "claude", "--version"); code != 0 {
		t.Fatal(err)
	}
	_, events := readEvents(t)
	for _, e := range events {
		if e.Type == "worker_run_completed" {
			if e.DurationSec <= 0 {
				t.Fatal(e)
			}
			return
		}
	}
	t.Fatal("missing completion")
}

func TestCleanEvent(t *testing.T) {
	wt, _ := workerEnv(t)
	for _, apply := range []bool{false, true} {
		args := []string{"wt", "clean", "--include-fresh", "--repo", wt, "--json"}
		if apply {
			args = append(args, "--apply")
		}
		if code, _, err := runApp("", args...); code != 0 {
			t.Fatal(err)
		}
		_, events := readEvents(t)
		found := false
		for _, e := range events {
			if e.Type == "worktree_cleaned" {
				found = true
				if e.Slug != "job" || e.Detail != "fresh" {
					t.Fatal(e)
				}
			}
		}
		if found != apply {
			t.Fatalf("clean recorded: %v apply: %v", found, apply)
		}
	}
}

func TestReportFixtureOutput(t *testing.T) {
	isolate(t)
	dir := os.Getenv("STEWARD_STATE_DIR")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const fixture = `{"version":1,"at":"2026-01-01T00:00:00Z","type":"worker_added","slug":"demo","status":"running"}
{"version":1,"at":"2026-01-01T00:00:01Z","type":"worker_run_started","slug":"demo"}
{"version":1,"at":"2026-01-01T00:00:04Z","type":"worker_run_completed","slug":"demo","durationSec":3}
{"version":1,"at":"2026-01-01T00:00:10Z","type":"worker_updated","slug":"demo","status":"done"}
`
	if err := os.WriteFile(dir+"/events.jsonl", []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, err := runApp("", "report", "--from", "2026-01-01T00:00:00Z", "--to", "2026-01-02T00:00:00Z")
	if code != 0 || !strings.Contains(out, "Completed: 1") || !strings.Contains(out, "<1m/<1m") {
		t.Fatalf("%s %s", out, err)
	}
	t.Log("\n" + out)
}

func TestReportFormattingAndFromOnly(t *testing.T) {
	isolate(t)
	if got := counts(map[string]int{"test": 2, "commit": 1}); got != "commit 1, test 2" {
		t.Fatal(got)
	}
	if counts(nil) != "-" || duration(6120) != "1h42m" {
		t.Fatal("format")
	}
	code, out, err := runApp("", "report", "--from", "2026-01-01T09:00:00+09:00", "--json")
	if code != 0 || !strings.Contains(out, `"from":"2026-01-01T00:00:00Z"`) {
		t.Fatalf("%d %s %s", code, out, err)
	}
	code, _, err = runApp("", "worker", "intervene", "job")
	if code == 0 || !strings.Contains(err, "--kind가 필요합니다") {
		t.Fatal(code, err)
	}
}
