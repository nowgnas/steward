package main

import (
	"errors"
	"fmt"

	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

const taskCheckUsage = "사용법: steward task check <slug> [--json]"

type taskCheckOutput struct {
	Version      int                       `json:"version"`
	Slug         string                    `json:"slug"`
	Path         string                    `json:"path"`
	CheckedTools bool                      `json:"checkedTools"`
	Warnings     []worker.TaskCheckWarning `json:"warnings"`
}

func (a app) runTask(args []string) int {
	if len(args) == 0 || args[0] != "check" {
		return a.usage(taskCheckUsage)
	}
	fs := newFlagSet("task check")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 {
		return a.usage(taskCheckUsage)
	}
	slug := rest[0]
	if !worktree.ValidSlug(slug) {
		return a.usage(taskCheckUsage)
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	workers, err := store.ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	if workers == nil {
		workers = []state.Worker{}
	}
	_, resolved, rel, warnings, checkedTools, err := worker.TaskCheckForSlug(cfg, slug, workers, worker.ModeHeadless)
	if err != nil {
		if errors.Is(err, worker.ErrPromptOutsideNotes) || errors.Is(err, worker.ErrBadPrompt) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	if warnings == nil {
		warnings = []worker.TaskCheckWarning{}
	}
	if *asJSON {
		if c := a.writeJSON(taskCheckOutput{
			Version:      route.OutputVersion,
			Slug:         slug,
			Path:         resolved,
			CheckedTools: checkedTools,
			Warnings:     warnings,
		}); c != exitOK {
			return c
		}
		return exitOK
	}
	fmt.Fprintf(a.stdout, "지시문: %s (%s)\n", resolved, rel)
	if !checkedTools {
		fmt.Fprintln(a.stdout, "허용 도구: 워커 기록이 없거나 허용 도구를 붙이지 않는 CLI·모드라 검증 명령을 확인하지 않았습니다")
	} else {
		fmt.Fprintln(a.stdout, "허용 도구: 확인함")
	}
	if len(warnings) == 0 {
		fmt.Fprintln(a.stdout, "경고 없음")
		return exitOK
	}
	fmt.Fprintf(a.stdout, "경고 %d건\n", len(warnings))
	for _, w := range warnings {
		fmt.Fprintf(a.stdout, "  %s\n", w.Message)
	}
	return exitOK
}
