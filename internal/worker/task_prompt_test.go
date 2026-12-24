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
	res, err := TaskCheckForSlug(cfg, "job", workers, ModeHeadless)
	if err != nil {
		t.Fatal(err)
	}
	if res.CheckedTools || res.ToolsSkip != TaskToolsSkipWorktreeUnavailable {
		t.Fatalf("LookupWorker 실패: checked=%v skip=%q", res.CheckedTools, res.ToolsSkip)
	}
	if len(res.Warnings) != 2 {
		t.Fatalf("warnings=%v want missing acceptance and verification", res.Warnings)
	}
	// 워커 기록이 없으면 사유가 다르다.
	res, err = TaskCheckForSlug(cfg, "job", nil, ModeHeadless)
	if err != nil || res.CheckedTools || res.ToolsSkip != TaskToolsSkipNoWorker {
		t.Fatalf("워커 없음: res=%+v err=%v", res, err)
	}
	if TaskToolsSkipMessage(TaskToolsSkipWorktreeUnavailable) == TaskToolsSkipMessage(TaskToolsSkipNoWorker) {
		t.Fatal("사유별 문구가 달라야 함")
	}
}
