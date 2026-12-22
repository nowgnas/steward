package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitCommand(t *testing.T) {
	isolate(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git이 없어 건너뜀")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(t.TempDir(), "empty"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo := t.TempDir()
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runApp("", "git", "-C", repo, "status", "--porcelain")
	if code != exitOK || !strings.Contains(out, "?? a.txt") {
		t.Fatalf("status: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = runApp("", "git", "-C", repo, "log", "--format=%s")
	if code != exitOK || strings.TrimSpace(out) != "init" {
		t.Fatalf("log: code=%d out=%q", code, out)
	}
	// git의 종료 코드를 그대로 돌려준다.
	if code, _, _ := runApp("", "git", "-C", repo, "rev-parse", "--verify", "--quiet", "nope"); code != 1 {
		t.Fatalf("rev-parse 실패 종료 코드 = %d, want 1", code)
	}
	for _, args := range [][]string{
		{"git"}, {"git", "commit", "-m", "x"}, {"git", "-c", "core.pager=x", "status"},
		{"git", "-C", repo, "status", "-v"}, {"git", "-C", repo, "diff", "--ext-diff"},
		{"git", "-C", repo, "log", "--format=%G?"}, {"git", "-C", repo, "diff", "--output=" + filepath.Join(repo, "o")},
	} {
		if code, _, errOut := runApp("", args...); code != exitUsage || !strings.Contains(errOut, "steward: git") {
			t.Errorf("%q: code=%d err=%q, want 사용법 오류", args, code, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(repo, "o")); err == nil {
		t.Fatal("--output 파일이 만들어짐")
	}
}
