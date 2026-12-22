package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// defaultReposLimit은 repos가 기본으로 보여 주는 저장소 수다.
const defaultReposLimit = 10

// Repo는 steward로 작업한 적 있는 저장소 하나다(`steward repos --json`의 한 항목).
type Repo struct {
	Path          string    `json:"path"`
	Name          string    `json:"name"`
	LastUsed      time.Time `json:"lastUsed"`
	Worktrees     int       `json:"worktrees"`
	ActiveWorkers int       `json:"activeWorkers"`
}

type reposOutput struct {
	Version int    `json:"version"`
	Repos   []Repo `json:"repos"`
}

// runRepos는 worktree·워커 기록에서 작업한 적 있는 저장소를 최근 사용 순으로 보여 준다.
// 관리 세션이 새 작업의 저장소를 사람에게 고르게 할 때 후보로 쓴다. 지금 없는 폴더는 뺀다.
func (a app) runRepos(args []string) int {
	fs := newFlagSet("repos")
	asJSON := fs.Bool("json", false, "")
	limit := fs.Int("limit", defaultReposLimit, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("repos는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	if *limit < 1 {
		return a.usage("--limit은 1 이상이어야 합니다: %d", *limit)
	}
	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	wts, err := store.ListWorktrees()
	if err != nil {
		return a.fail(err)
	}
	workers, err := store.ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	uses, err := store.ListRepoUses()
	if err != nil {
		return a.fail(err)
	}
	repos := collectRepos(uses, wts, workers, isGitRepo)
	if len(repos) > *limit {
		repos = repos[:*limit]
	}
	if *asJSON {
		return a.writeJSON(reposOutput{Version: route.OutputVersion, Repos: repos})
	}
	if len(repos) == 0 {
		fmt.Fprintln(a.stdout, "steward로 작업한 저장소 기록이 없습니다. 저장소 경로를 직접 정해 steward wt create <slug> --repo <경로>로 시작하세요.")
		return exitOK
	}
	fmt.Fprintln(a.stdout, "최근 작업한 저장소(최근 사용 순)")
	home, _ := os.UserHomeDir()
	for i, r := range repos {
		fmt.Fprintf(a.stdout, "  %d. %s  %s  %s · worktree %d · 활성 워커 %d\n",
			i+1, r.Name, tildePath(r.Path, home), route.FormatKST(r.LastUsed), r.Worktrees, r.ActiveWorkers)
	}
	return exitOK
}

// collectRepos는 최근 저장소 기록(repos.json)과 지금 남은 worktree·워커 기록을 저장소별로 모아
// 최근 사용 순으로 정렬한다. exists가 거짓인 경로는 뺀다.
func collectRepos(uses []state.RepoUse, wts []state.Worktree, workers []state.Worker, exists func(string) bool) []Repo {
	by := map[string]*Repo{}
	get := func(path string) *Repo {
		r, ok := by[path]
		if !ok {
			r = &Repo{Path: path, Name: filepath.Base(path)}
			by[path] = r
		}
		return r
	}
	for _, u := range uses {
		r := get(u.Path)
		if u.LastUsed.After(r.LastUsed) {
			r.LastUsed = u.LastUsed
		}
	}
	for _, w := range wts {
		if w.RepoRoot == "" {
			continue
		}
		r := get(w.RepoRoot)
		r.Worktrees++
		if w.CreatedAt.After(r.LastUsed) {
			r.LastUsed = w.CreatedAt
		}
	}
	for _, w := range workers {
		if w.RepoRoot == "" {
			continue
		}
		r := get(w.RepoRoot)
		if worker.Active(w.Status) {
			r.ActiveWorkers++
		}
		if w.UpdatedAt.After(r.LastUsed) {
			r.LastUsed = w.UpdatedAt
		}
	}
	out := make([]Repo, 0, len(by))
	for _, r := range by {
		if exists(r.Path) {
			out = append(out, *r)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastUsed.Equal(out[j].LastUsed) {
			return out[i].LastUsed.After(out[j].LastUsed)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// isGitRepo는 path가 지금도 git 저장소(.git 폴더 또는 파일)인지 본다.
func isGitRepo(path string) bool {
	_, err := os.Stat(filepath.Join(path, ".git"))
	return err == nil
}

func tildePath(p, home string) string {
	if home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}
