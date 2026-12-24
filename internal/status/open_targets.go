package status

import (
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nowgnas/steward/internal/worker"
)

// OpenTarget은 status --watch의 o 메뉴에서 IDE로 열 수 있는 대상 하나다.
// 워커 기록의 worktree(여러 저장소)가 먼저 오고, 워커에 등록되지 않은 현재 저장소의 steward/ worktree가 뒤에 온다.
type OpenTarget struct {
	// Slug는 표시 이름이다. 같은 worktree를 쓰는 워커가 여럿이면(구현·리뷰) "a + b"로 묶는다.
	Slug string
	// Path는 열 폴더다. Unavailable이면 비어 있을 수 있다.
	Path string
	// Status는 워커 상태(여럿이면 "·"로 묶음)이고, 워커에 등록되지 않은 worktree면 "no worker"다.
	Status string
	// Repo는 저장소 이름(저장소 루트 폴더 이름)이다. 모르면 비어 있다.
	Repo string
	// Unavailable은 열 수 없는 이유다. 비면 열 수 있다.
	Unavailable string
}

// 열 수 없는 이유.
const (
	unavailableNoWorktree = "no worktree recorded"
	unavailableMissing    = "worktree folder is gone"
	statusNoWorker        = "no worker"
)

// OpenTargets는 스냅샷에서 o 메뉴 대상 목록을 만든다. 완료된 워커도 worktree가 남아 있으면 넣는다.
// isDir는 경로가 지금 있는 폴더인지 본다(nil이면 os.Stat). 진행 중인 워커가 먼저, 같은 묶음 안에서는 최근 갱신 순이다.
func OpenTargets(s Snapshot, isDir func(string) bool) []OpenTarget {
	if isDir == nil {
		isDir = dirExists
	}
	ws := append([]Worker(nil), s.Workers...)
	sort.SliceStable(ws, func(i, j int) bool {
		ai, aj := ws[i].Status != worker.StatusDone, ws[j].Status != worker.StatusDone
		if ai != aj {
			return ai
		}
		return ws[i].UpdatedAt.After(ws[j].UpdatedAt)
	})
	var out []OpenTarget
	byPath := map[string]int{} // 정규화한 경로 → out의 위치
	for _, w := range ws {
		repo := ""
		if w.RepoRoot != "" {
			repo = filepath.Base(filepath.Clean(w.RepoRoot))
		}
		if w.Worktree == "" {
			out = append(out, OpenTarget{Slug: w.Slug, Status: w.Status, Repo: repo, Unavailable: unavailableNoWorktree})
			continue
		}
		key := pathKey(w.Worktree)
		if i, ok := byPath[key]; ok {
			t := &out[i]
			t.Slug += " + " + w.Slug
			if !containsField(t.Status, w.Status) {
				t.Status += "·" + w.Status
			}
			if t.Repo == "" {
				t.Repo = repo
			}
			continue
		}
		t := OpenTarget{Slug: w.Slug, Path: w.Worktree, Status: w.Status, Repo: repo}
		if !isDir(w.Worktree) {
			t.Unavailable = unavailableMissing
		}
		byPath[key] = len(out)
		out = append(out, t)
	}
	// 워커에 등록되지 않은 현재 저장소의 steward/ worktree(기존 o 메뉴 대상)는 뒤에 붙인다.
	repo := ""
	if s.Repo.Path != "" {
		repo = filepath.Base(filepath.Clean(s.Repo.Path))
	}
	for _, wt := range s.Worktrees {
		if wt.Path == "" {
			continue
		}
		if _, ok := byPath[pathKey(wt.Path)]; ok {
			continue
		}
		byPath[pathKey(wt.Path)] = len(out)
		out = append(out, OpenTarget{Slug: wt.Slug, Path: wt.Path, Status: statusNoWorker, Repo: repo})
	}
	return out
}

func containsField(list, v string) bool {
	for _, f := range strings.Split(list, "·") {
		if f == v {
			return true
		}
	}
	return false
}

// pathKey는 같은 폴더를 가리키는 경로를 하나로 묶는 키다(심볼릭 링크를 풀 수 있으면 푼다).
func pathKey(p string) string {
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
