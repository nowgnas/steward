package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

// feedbackRepo는 workerEnv의 worktree가 속한 저장소에 origin을 붙이고 저장소 경로를 돌려준다.
func feedbackRepo(t *testing.T, wt, origin string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", wt, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		t.Fatal(err)
	}
	repo := strings.TrimSuffix(strings.TrimSpace(string(out)), "/.git")
	if origin != "" {
		if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", origin).CombinedOutput(); err != nil {
			t.Fatalf("remote add: %v %s", err, out)
		}
	}
	return repo
}

func TestWorkerFeedback(t *testing.T) {
	wt, _ := workerEnv(t)
	repo := feedbackRepo(t, wt, "git@github.com:me/proj.git")
	if code, _, stderr := runApp("", "worker", "add", "job", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	code, out, stderr := runApp("", "worker", "feedback", "job", "--kind", "redo", "--category", "spec", "--json")
	if code != exitOK {
		t.Fatalf("feedback: %d %s", code, stderr)
	}
	var res feedbackOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil || res.Version != 1 || res.Kind != "redo" || res.Category != "spec" || res.Repo != "github.com/me/proj" {
		t.Fatalf("출력 = %s %v", out, err)
	}
	if code, out, _ := runApp("", "worker", "feedback", "job", "--kind", "wrong"); code != exitOK || !strings.Contains(out, "오작업") {
		t.Fatalf("카테고리 없음 = %d %s", code, out)
	}
	raw, events := readEvents(t)
	fb := events[len(events)-2]
	if fb.Type != state.EventUserFeedback || fb.Slug != "job" || fb.Kind != "redo" || fb.Detail != "category spec" || fb.Repo != "github.com/me/proj" {
		t.Fatalf("이벤트 = %+v", fb)
	}
	if last := events[len(events)-1]; last.Kind != "wrong" || last.Detail != "" {
		t.Fatalf("이벤트 = %+v", last)
	}
	if strings.Contains(raw, repo) {
		t.Fatal("이벤트에 로컬 경로가 들어감")
	}

	// 워커 기록이 있을 때 --repo가 같은 저장소면 받고, 다른 저장소면 거부한다(다른 저장소로 잘못 귀속하지 않음).
	if code, out, stderr := runApp("", "worker", "feedback", "job", "--kind", "redo", "--repo", repo, "--json"); code != exitOK || !strings.Contains(out, `"repo":"github.com/me/proj"`) {
		t.Fatalf("같은 저장소 --repo = %d %s %s", code, out, stderr)
	}
	other := filepath.Join(t.TempDir(), "other")
	for _, args := range [][]string{{"init", "-q", other}, {"-C", other, "remote", "add", "origin", "https://github.com/me/other"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	before := len(events) + 1
	code, _, stderr = runApp("", "worker", "feedback", "job", "--kind", "redo", "--repo", other)
	if code != exitUsage || !strings.Contains(stderr, "다릅니다") {
		t.Fatalf("다른 저장소 --repo = %d %s", code, stderr)
	}
	noOrigin := filepath.Join(t.TempDir(), "plain")
	if out, err := exec.Command("git", "init", "-q", noOrigin).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	if code, _, stderr := runApp("", "worker", "feedback", "job", "--kind", "redo", "--repo", noOrigin); code != exitUsage {
		t.Fatalf("origin 없는 --repo = %d %s", code, stderr)
	}
	if _, after := readEvents(t); len(after) != before {
		t.Fatalf("거부했는데 기록됨: %d → %d", before, len(after))
	}

	// worker remove 뒤에는 --repo 없이 기록할 수 없고(1), --repo로 저장소를 지정하면 기록된다.
	if code, _, stderr := runApp("", "worker", "remove", "job", "--force"); code != exitOK {
		t.Fatalf("remove: %d %s", code, stderr)
	}
	if code, _, stderr := runApp("", "worker", "feedback", "job", "--kind", "reject"); code != exitError || !strings.Contains(stderr, "--repo") {
		t.Fatalf("워커 없음 = %d %s", code, stderr)
	}
	if code, out, stderr := runApp("", "worker", "feedback", "job", "--kind", "reject", "--repo", wt, "--json"); code != exitOK || !strings.Contains(out, `"repo":"github.com/me/proj"`) {
		t.Fatalf("--repo = %d %s %s", code, out, stderr)
	}
	if code, _, _ := runApp("", "worker", "feedback", "job", "--kind", "reject", "--repo", t.TempDir()); code != exitError {
		t.Fatalf("git 저장소 아님 = %d", code)
	}
}

func TestWorkerFeedbackUsage(t *testing.T) {
	isolate(t)
	for _, args := range [][]string{
		{"worker", "feedback"},
		{"worker", "feedback", "job"},
		{"worker", "feedback", "job", "--kind", "meh"},
		{"worker", "feedback", "job", "--kind", "redo", "--category", "mood"},
		{"worker", "feedback", "job", "--kind", "redo", "--note", "다시 해 줘"},
		{"worker", "feedback", "job", "--kind", "redo", "extra text"},
		{"worker", "feedback", "../x", "--kind", "redo"},
	} {
		if code, _, _ := runApp("", args...); code != exitUsage {
			t.Errorf("%v = %d, want 2", args, code)
		}
	}
}

// TestWorkerFeedbackAppendFailure는 이벤트 기록 실패를 경고로 넘기지 않고 종료 코드 1로 실패하는지 본다.
func TestWorkerFeedbackAppendFailure(t *testing.T) {
	wt, _ := workerEnv(t)
	feedbackRepo(t, wt, "https://github.com/me/proj")
	if code, _, stderr := runApp("", "worker", "add", "job", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr,
		appendEvent: func(state.Event) error { return errors.New("disk full") }}
	if code := a.run([]string{"worker", "feedback", "job", "--kind", "wrong", "--category", "verify"}); code != exitError || !strings.Contains(stderr.String(), "기록하지 못했습니다") {
		t.Fatalf("기록 실패 = %d %s", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("실패했는데 성공 출력: %s", stdout.String())
	}
}
