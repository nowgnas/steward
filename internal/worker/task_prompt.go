package worker

import (
	"context"
	"fmt"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

// TaskPromptPath는 slug에 대한 기본 지시문 상대 경로다(notes/ 기준).
func TaskPromptPath(slug string) string {
	return slug + "/task.md"
}

// 허용 도구를 확인하지 않은 사유(TaskCheckTools의 skip).
const (
	TaskToolsSkipNoWorker            = "no_worker"            // 그 slug의 워커 기록이 없음
	TaskToolsSkipWorktreeUnavailable = "worktree_unavailable" // 워커 기록은 있지만 worktree를 확인하지 못함(정리됨·낡은 기록)
	TaskToolsSkipNoAllowedTools      = "no_allowed_tools"     // 그 CLI·모드는 허용 도구를 붙이지 않음
)

// TaskCheckTools는 워커 기록이 있고 허용 도구 출처가 있을 때만 tools와 true를 돌려준다.
// 확인하지 않으면 skip에 사유(TaskToolsSkip*)를 돌려준다.
func TaskCheckTools(cfg config.Config, slug string, workers []state.Worker, mode string) (tools []string, checked bool, skip string) {
	var w *state.Worker
	for i := range workers {
		if workers[i].Slug == slug {
			w = &workers[i]
			break
		}
	}
	if w == nil {
		return nil, false, TaskToolsSkipNoWorker
	}
	if w.Worktree == "" {
		return nil, false, TaskToolsSkipWorktreeUnavailable
	}
	rec, err := worktree.LookupWorker(context.Background(), w.Worktree, cfg.StateDir)
	if err != nil {
		return nil, false, TaskToolsSkipWorktreeUnavailable
	}
	tools, source := ResolveWorkerAllowedTools(w.CLI, mode, cfg, rec.RepoRoot)
	if source == "" {
		return nil, false, TaskToolsSkipNoAllowedTools
	}
	return tools, true, ""
}

// LoadTaskPrompt는 notes/<slug>/task.md를 읽는다.
func LoadTaskPrompt(stateDir, slug string) (prompt, resolved, rel string, err error) {
	rel = TaskPromptPath(slug)
	prompt, resolved, err = ReadPrompt(config.NotesDir(stateDir), rel)
	if err != nil {
		return "", "", rel, err
	}
	return prompt, resolved, rel, nil
}

// TaskCheckResult는 TaskCheckForSlug의 결과다.
type TaskCheckResult struct {
	Prompt, Resolved, Rel string
	Warnings              []TaskCheckWarning
	CheckedTools          bool
	ToolsSkip             string // CheckedTools가 false일 때 사유(TaskToolsSkip*)
}

// TaskCheckForSlug는 지시문 파일과 워커 허용 도구를 모아 점검한다.
func TaskCheckForSlug(cfg config.Config, slug string, workers []state.Worker, mode string) (TaskCheckResult, error) {
	prompt, resolved, rel, err := LoadTaskPrompt(cfg.StateDir, slug)
	if err != nil {
		return TaskCheckResult{Rel: rel}, fmt.Errorf("지시문: %w", err)
	}
	tools, checked, skip := TaskCheckTools(cfg, slug, workers, mode)
	return TaskCheckResult{
		Prompt: prompt, Resolved: resolved, Rel: rel,
		Warnings: TaskCheck(prompt, tools, checked), CheckedTools: checked, ToolsSkip: skip,
	}, nil
}

// TaskToolsSkipMessage는 허용 도구를 확인하지 않은 사유를 사람이 읽는 문장으로 바꾼다.
func TaskToolsSkipMessage(skip string) string {
	switch skip {
	case TaskToolsSkipNoWorker:
		return "이 slug의 워커 기록이 없어 검증 명령을 허용 도구와 비교하지 않았습니다"
	case TaskToolsSkipWorktreeUnavailable:
		return "워커 기록의 worktree를 확인하지 못해(정리됐거나 기록이 낡음) 검증 명령을 허용 도구와 비교하지 않았습니다"
	case TaskToolsSkipNoAllowedTools:
		return "이 워커의 CLI·모드는 허용 도구를 붙이지 않아 검증 명령을 비교하지 않았습니다"
	}
	return "검증 명령을 허용 도구와 비교하지 않았습니다"
}
