package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

const feedbackUsage = "사용법: steward worker feedback <slug> --kind redo|reject|wrong [--category spec|verify|scope|style|other] [--repo <경로>] [--json]"

type feedbackOutput struct {
	Version  int       `json:"version"`
	Slug     string    `json:"slug"`
	Kind     string    `json:"kind"`
	Category string    `json:"category,omitempty"`
	Repo     string    `json:"repo,omitempty"`
	At       time.Time `json:"at"`
}

// runner는 retro·feedback이 쓰는 git·gh 실행기다(테스트에서 바꿈).
func (a app) runner() retro.Runner {
	if a.retroRunner != nil {
		return a.retroRunner
	}
	return retro.ExecRunner{}
}

// workerFeedback은 사용자가 재지시(redo)·불수용(reject)·오작업(wrong)을 지적한 것을 user_feedback 이벤트로 남긴다.
// 자유 텍스트는 받지 않는다. 이 이벤트가 유일한 기록이므로 기록에 실패하면 명령도 실패한다(종료 코드 1).
func (a app) workerFeedback(args []string) int {
	fs := newFlagSet("worker feedback")
	kind := fs.String("kind", "", "")
	category := fs.String("category", "", "")
	repoPath := fs.String("repo", "", "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s\n%s", flagError(err), feedbackUsage)
	}
	if len(rest) != 1 || !worktree.ValidSlug(rest[0]) {
		return a.usage("%s", feedbackUsage)
	}
	if !retro.ValidKind(*kind) {
		return a.usage("--kind는 %s 중 하나여야 합니다\n%s", strings.Join(retro.Kinds(), "|"), feedbackUsage)
	}
	if *category != "" && !retro.ValidCategory(*category) {
		return a.usage("--category는 %s 중 하나여야 합니다\n%s", strings.Join(retro.Categories(), "|"), feedbackUsage)
	}
	slug := rest[0]
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	repo := ""
	if *repoPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, id, err := retro.ResolveRepo(ctx, a.runner(), *repoPath)
		switch {
		case errors.Is(err, retro.ErrNotRepo):
			return a.fail(fmt.Errorf("--repo: %w", err))
		case err != nil:
			fmt.Fprintf(a.stderr, "steward: 경고: --repo 저장소의 %v. 저장소 없이 기록합니다(retro PR 집계에서 빠짐)\n", err)
		}
		repo = id
	} else {
		workers, err := store.ListWorkers()
		if err != nil {
			return a.fail(err)
		}
		found := false
		for _, w := range workers {
			if w.Slug == slug {
				found = true
				repo = a.repoIDOf(w.RepoRoot)
			}
		}
		if !found {
			return a.fail(fmt.Errorf("워커 기록이 없습니다: %s (worker remove 뒤라면 --repo <저장소 경로>로 지정하세요)", slug))
		}
	}
	e := state.Event{Type: state.EventUserFeedback, At: a.clock(), Slug: slug, Kind: *kind, Detail: retro.FeedbackDetail(*category), Repo: repo}
	appendEvent := a.appendEvent
	if appendEvent == nil {
		appendEvent = store.AppendEvent
	}
	if err := appendEvent(e); err != nil {
		return a.fail(fmt.Errorf("피드백을 기록하지 못했습니다: %w", err))
	}
	if *asJSON {
		return a.writeJSON(feedbackOutput{Version: route.OutputVersion, Slug: slug, Kind: *kind, Category: *category, Repo: repo, At: e.At.UTC().Truncate(time.Second)})
	}
	label := map[string]string{retro.KindRedo: "재지시", retro.KindReject: "불수용", retro.KindWrong: "오작업"}[*kind]
	where := repo
	if where == "" {
		where = "저장소 미귀속"
	}
	cat := ""
	if *category != "" {
		cat = ", " + *category
	}
	fmt.Fprintf(a.stdout, "%s 피드백을 기록했습니다: %s(%s%s, %s)\n", slug, label, *kind, cat, where)
	return exitOK
}
