package main

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

// TestEventRepoAttribution은 워커 관련 이벤트에 워커 저장소의 정규화 원격 식별자가 들어가고(로컬 경로는 들어가지 않음),
// worker remove 뒤의 이벤트도 지우기 전 저장소로 귀속되며, 원격이 없는 저장소는 빈 값인지 본다.
func TestEventRepoAttribution(t *testing.T) {
	wt, _ := workerEnv(t)
	repo := filepath.Dir(filepath.Dir(wt))
	if out, err := exec.Command("git", "-C", wt, "rev-parse", "--path-format=absolute", "--git-common-dir").Output(); err == nil {
		repo = filepath.Dir(strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("git", "-C", repo, "remote", "add", "origin", "https://user:tok@github.com/me/proj.git").CombinedOutput(); err != nil {
		t.Fatalf("remote add: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"worker", "add", "job", "--cli", "claude", "--worktree", wt},
		{"worker", "update", "job", "--status", "review"},
		{"worker", "intervene", "job", "--kind", "fix"},
		{"worker", "update", "job", "--status", "done"},
		{"worker", "remove", "job"},
	} {
		if code, _, stderr := runApp("", args...); code != exitOK {
			t.Fatalf("%v: %d %s", args, code, stderr)
		}
	}
	raw, events := readEvents(t)
	if len(events) != 5 {
		t.Fatalf("이벤트 = %s", eventTypes(events))
	}
	for _, e := range events {
		if e.Repo != "github.com/me/proj" {
			t.Errorf("%s repo = %q", e.Type, e.Repo)
		}
	}
	if strings.Contains(raw, repo) || strings.Contains(raw, "tok") {
		t.Fatalf("이벤트 로그에 로컬 경로·자격 증명이 들어감: %s", raw)
	}

	// 원격이 없으면 repo는 비운다(로컬 경로로 대신하지 않음).
	if out, err := exec.Command("git", "-C", repo, "remote", "remove", "origin").CombinedOutput(); err != nil {
		t.Fatalf("remote remove: %v %s", err, out)
	}
	if code, _, stderr := runApp("", "worker", "add", "job", "--cli", "claude", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	_, events = readEvents(t)
	if last := events[len(events)-1]; last.Type != state.EventWorkerAdded || last.Repo != "" {
		t.Fatalf("원격 없는 저장소 = %+v", last)
	}
}
