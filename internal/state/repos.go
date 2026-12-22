package state

import (
	"sort"
	"syscall"
	"time"
)

const reposFile = "repos.json"

// maxRepos개를 넘으면 가장 오래 쓰지 않은 저장소부터 잊는다.
const maxRepos = 50

// RepoUse는 steward로 작업한 저장소 하나와 마지막으로 쓴 시각이다.
// worktree·워커 기록은 정리하면 사라지므로 새 작업의 저장소 후보는 이 기록으로 기억한다.
type RepoUse struct {
	Path     string    `json:"path"`
	LastUsed time.Time `json:"lastUsed"`
}

type reposDoc struct {
	Version int       `json:"version"`
	Repos   []RepoUse `json:"repos"`
}

// ListRepoUses는 repos.json의 기록을 최근 사용 순으로 돌려준다.
func (s *Store) ListRepoUses() ([]RepoUse, error) {
	var doc reposDoc
	err := s.withLock(reposFile, syscall.LOCK_SH, func() error {
		return s.read(reposFile, &doc, false)
	})
	if err != nil {
		return nil, err
	}
	sortRepoUses(doc.Repos)
	return doc.Repos, nil
}

// TouchRepo는 저장소의 마지막 사용 시각을 at으로 남긴다(더 최근 기록이 있으면 그대로 둔다).
func (s *Store) TouchRepo(path string, at time.Time) error {
	if path == "" {
		return nil
	}
	return s.withLock(reposFile, syscall.LOCK_EX, func() error {
		var doc reposDoc
		if err := s.read(reposFile, &doc, true); err != nil {
			return err
		}
		found := false
		for i := range doc.Repos {
			if doc.Repos[i].Path == path {
				found = true
				if at.After(doc.Repos[i].LastUsed) {
					doc.Repos[i].LastUsed = at
				}
			}
		}
		if !found {
			doc.Repos = append(doc.Repos, RepoUse{Path: path, LastUsed: at})
		}
		sortRepoUses(doc.Repos)
		if len(doc.Repos) > maxRepos {
			doc.Repos = doc.Repos[:maxRepos]
		}
		return s.writeAtomic(reposFile, reposDoc{Version: schemaVersion, Repos: doc.Repos})
	})
}

func sortRepoUses(r []RepoUse) {
	sort.Slice(r, func(i, j int) bool {
		if !r[i].LastUsed.Equal(r[j].LastUsed) {
			return r[i].LastUsed.After(r[j].LastUsed)
		}
		return r[i].Path < r[j].Path
	})
}
