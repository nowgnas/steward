package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/worktree"
)

// TestWtCleanKeepsArtifacts는 ignored 보고서가 있는 머지된 worktree를 wt clean이 기본으로 지우지 않고,
// --keep-artifacts --apply일 때 상태 폴더에 복사한 뒤 지우는지 본다.
func TestWtCleanKeepsArtifacts(t *testing.T) {
	wt, _ := workerEnv(t)
	repo := strings.TrimSpace(gitOut(t, wt, "rev-parse", "--path-format=absolute", "--git-common-dir"))
	repo = filepath.Dir(repo)
	if err := os.WriteFile(filepath.Join(wt, ".gitignore"), []byte("/e2e/reports/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOut(t, wt, "add", ".")
	gitOut(t, wt, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", "work")
	gitOut(t, repo, "-c", "user.name=t", "-c", "user.email=t@example.com", "merge", "-q", "--no-ff", "-m", "merge", "steward/job")
	report := filepath.Join(wt, "e2e", "reports", "live.md")
	if err := os.MkdirAll(filepath.Dir(report), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(report, []byte("live report\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, stderr := runApp("", "wt", "clean", "--repo", repo)
	if code != exitOK || !strings.Contains(out, "[건너뜀]") || !strings.Contains(out, "artifacts e2e/") {
		t.Fatalf("dry-run: %d %s %s", code, out, stderr)
	}
	code, out, stderr = runApp("", "wt", "clean", "--repo", repo, "--keep-artifacts", "--apply", "--json")
	if code != exitOK {
		t.Fatalf("apply: %d %s %s", code, out, stderr)
	}
	var rep worktree.CleanReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 || !rep.Items[0].Done || rep.Items[0].Kept == "" ||
		len(rep.Items[0].Ignored) != 1 || rep.Items[0].Ignored[0].Kind != worktree.IgnoredArtifact {
		t.Fatalf("report = %+v", rep)
	}
	if !strings.HasPrefix(rep.Items[0].Kept, filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "artifacts", "job")) {
		t.Fatalf("보존 위치 = %s", rep.Items[0].Kept)
	}
	if b, err := os.ReadFile(filepath.Join(rep.Items[0].Kept, "e2e", "reports", "live.md")); err != nil || string(b) != "live report\n" {
		t.Fatalf("보존한 보고서 = %q %v", b, err)
	}
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Fatal("worktree가 남아 있음")
	}
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return string(out)
}
