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

// TaskCheckTools는 워커 기록이 있고 허용 도구 출처가 있을 때만 tools와 true를 돌려준다.
func TaskCheckTools(cfg config.Config, slug string, workers []state.Worker, mode string) (tools []string, checked bool, err error) {
	var w *state.Worker
	for i := range workers {
		if workers[i].Slug == slug {
			w = &workers[i]
			break
		}
	}
	if w == nil || w.Worktree == "" {
		return nil, false, nil
	}
	rec, err := worktree.LookupWorker(context.Background(), w.Worktree, cfg.StateDir)
	if err != nil {
		return nil, false, err
	}
	tools, source := ResolveWorkerAllowedTools(w.CLI, mode, cfg, rec.RepoRoot)
	if source == "" {
		return nil, false, nil
	}
	return tools, true, nil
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

// TaskCheckForSlug는 지시문 파일과 워커 허용 도구를 모아 점검한다.
func TaskCheckForSlug(cfg config.Config, slug string, workers []state.Worker, mode string) (prompt, resolved, rel string, warnings []TaskCheckWarning, checkedTools bool, err error) {
	prompt, resolved, rel, err = LoadTaskPrompt(cfg.StateDir, slug)
	if err != nil {
		return "", "", rel, nil, false, fmt.Errorf("지시문: %w", err)
	}
	tools, checkedTools, err := TaskCheckTools(cfg, slug, workers, mode)
	if err != nil {
		return prompt, resolved, rel, nil, false, err
	}
	return prompt, resolved, rel, TaskCheck(prompt, tools, checkedTools), checkedTools, nil
}
