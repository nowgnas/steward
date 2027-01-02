package worker

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

func TestWithEffort(t *testing.T) {
	withTools, idx, _ := StartArgv("claude", ModeHeadless, "m1", "여러 줄\n지시문", []string{"Bash(make test)"})
	got, ok, err := WithEffort("claude", ModeHeadless, withTools, "high")
	want := []string{"claude", "-p", "여러 줄\n지시문", "--model", "m1", "--permission-mode", "acceptEdits", "--effort", "high", "--allowedTools", "Bash(make test)"}
	if err != nil || !ok || !slices.Equal(got, want) || got[idx] != "여러 줄\n지시문" {
		t.Fatalf("도구 앞에 넣기: %q %v %v", got, ok, err)
	}
	noTools, _, _ := StartArgv("claude", ModeHeadless, "m1", "x", nil)
	if got, ok, _ := WithEffort("claude", ModeHeadless, noTools, "max"); !ok || !slices.Equal(got[len(got)-2:], []string{"--effort", "max"}) {
		t.Fatalf("도구 없으면 끝에: %q", got)
	}
	for _, c := range []struct{ cli, mode string }{{"codex", ModeHeadless}, {"claude", ModeTerminal}, {"cursor", ModeHeadless}} {
		argv, _, _ := StartArgv(c.cli, c.mode, "m1", "x", nil)
		if got, ok, err := WithEffort(c.cli, c.mode, argv, "low"); err != nil || ok || !slices.Equal(got, argv) {
			t.Errorf("%s %s: 넘기지 않아야 함: %q %v %v", c.cli, c.mode, got, ok, err)
		}
	}
	if got, ok, _ := WithEffort("claude", ModeHeadless, withTools, ""); ok || !slices.Equal(got, withTools) {
		t.Fatalf("빈 effort는 그대로: %q", got)
	}
	if _, _, err := WithEffort("claude", ModeHeadless, withTools, "ultra"); !errors.Is(err, ErrStartUnsupported) {
		t.Fatalf("잘못된 값: %v", err)
	}
}

func TestEffortRecord(t *testing.T) {
	now := time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)
	if _, _, err := Add(nil, state.Worker{Slug: "a", CLI: "claude", Effort: "huge"}, 3, now); !errors.Is(err, ErrUnknownEffort) {
		t.Fatalf("Add 잘못된 effort: %v", err)
	}
	cur, w, err := Add(nil, state.Worker{Slug: "a", CLI: "claude", Effort: "medium"}, 3, now)
	if err != nil || w.Effort != "medium" {
		t.Fatalf("Add: %+v %v", w, err)
	}
	bad := "nope"
	if _, _, err := Update(cur, "a", Change{Effort: &bad}, 3, false, now); !errors.Is(err, ErrUnknownEffort) {
		t.Fatalf("Update 잘못된 effort: %v", err)
	}
	clear := ""
	_, w, err = Update(cur, "a", Change{Effort: &clear}, 3, false, now)
	if err != nil || w.Effort != "" {
		t.Fatalf("Update 지우기: %+v %v", w, err)
	}
	if !ValidEffort("") || ValidEffort("default") || !ValidEffort("xhigh") {
		t.Fatal("ValidEffort")
	}
}
