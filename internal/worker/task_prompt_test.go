package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

func TestTaskCheckToolsLookupWorkerFailsSkipsToolCheck(t *testing.T) {
	stateDir := t.TempDir()
	notes := config.NotesDir(stateDir)
	if err := os.MkdirAll(filepath.Join(notes, "job"), 0o700); err != nil {
		t.Fatal(err)
	}
	body := strings.TrimSpace("## 목표\na\n\n## 범위\nb\n\n## 멈출 조건\nc")
	if err := os.WriteFile(filepath.Join(notes, "job", "task.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{StateDir: stateDir}
	workers := []state.Worker{{
		Slug:     "job",
		Worktree: filepath.Join(stateDir, "missing-worktree"),
		CLI:      "claude",
	}}
	_, _, _, warnings, checked, err := TaskCheckForSlug(cfg, "job", workers, ModeHeadless)
	if err != nil {
		t.Fatal(err)
	}
	if checked {
		t.Fatal("checkedTools should be false when LookupWorker fails")
	}
	if len(warnings) != 2 {
		t.Fatalf("warnings=%v want missing acceptance and verification", warnings)
	}
}
