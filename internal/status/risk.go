package status

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/nowgnas/steward/internal/review"
	"github.com/nowgnas/steward/internal/state"
)

// RiskUnknown은 Attention.Risk에 쓰는 "변경을 읽지 못함" 값이다(review 등급 low·medium·high 외).
const RiskUnknown = "unknown"

// riskStatusTimeout은 status가 워커 하나의 변경을 읽는 데 쓰는 최대 시간이다. 넘으면 risk unknown으로 두고
// status 자체는 기다리지 않는다.
var riskStatusTimeout = 3 * time.Second

// maxRiskWorkers는 status가 위험도를 동시에 계산하는 worktree 수의 상한이다. 리뷰 대기 워커가 많아도 git 프로세스를
// 한꺼번에 띄우지 않는다. 시간 제한은 차례가 온 뒤부터 잰다.
const maxRiskWorkers = 4

// assessWorktree는 위험도 계산 함수다(변수: 테스트에서 동시 실행 수를 재려고 바꾼다).
var assessWorktree = review.AssessWorktree

// riskCacheTTL은 status --watch가 같은 worktree의 위험도를 다시 계산하지 않고 쓰는 시간이다.
const riskCacheTTL = 15 * time.Second

// RiskCache는 status --watch 프레임 사이에 worktree별 위험도 계산 결과를 잠시 보관한다(메모리만, 파일에 쓰지 않음).
type RiskCache struct {
	mu      sync.Mutex
	entries map[string]riskEntry
}

type riskEntry struct {
	at     time.Time
	level  string
	reason string
}

// NewRiskCache는 빈 캐시를 만든다.
func NewRiskCache() *RiskCache { return &RiskCache{entries: map[string]riskEntry{}} }

func (c *RiskCache) get(key string, now time.Time) (riskEntry, bool) {
	if c == nil {
		return riskEntry{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || now.Sub(e.at) > riskCacheTTL || now.Before(e.at) {
		return riskEntry{}, false
	}
	return e, true
}

func (c *RiskCache) put(key string, e riskEntry) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = e
}

// attachRisk는 사람 리뷰 대기(review) Attention에 변경 위험도와 이유 한 줄을 붙인다. worktree 기록을 찾지 못하거나
// 변경을 읽지 못하면(시간 초과 포함) unknown으로 두고 Errors에는 남기지 않는다(표시용이라 status를 실패시키지 않음).
func (s *Snapshot) attachRisk(ctx context.Context, in Input, store *state.Store) {
	var idx []int
	for i, a := range s.Attention {
		if a.Kind == AttentionReview {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return
	}
	records, err := store.ListWorktrees()
	var wg sync.WaitGroup
	sem := make(chan struct{}, maxRiskWorkers)
	for _, i := range idx {
		a := &s.Attention[i]
		if err != nil {
			a.Risk, a.RiskReason = RiskUnknown, "could not read worktree records"
			continue
		}
		wt, ok := s.riskWorktree(a.Slug, records)
		if !ok {
			a.Risk, a.RiskReason = RiskUnknown, "no worktree record"
			continue
		}
		key := wt.Path + "\x00" + wt.BaseCommit
		now := time.Now()
		if e, ok := in.RiskCache.get(key, now); ok {
			a.Risk, a.RiskReason = e.level, e.reason
			continue
		}
		var extra []string
		if in.RiskPatterns != nil {
			extra = in.RiskPatterns(wt.RepoRoot)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, riskStatusTimeout)
			defer cancel()
			e := riskEntry{at: now, level: RiskUnknown, reason: "could not read changes"}
			if r, err := assessWorktree(cctx, wt, extra); err == nil {
				e.level, e.reason = r.Level, r.Summary(true)
			} else if cctx.Err() != nil {
				e.reason = "timed out reading changes"
			}
			// 시간 초과는 일시적일 수 있어 캐시하지 않는다.
			if cctx.Err() == nil {
				in.RiskCache.put(key, e)
			}
			a.Risk, a.RiskReason = e.level, e.reason
		}()
	}
	wg.Wait()
}

// riskWorktree는 워커의 worktree 경로(기록이 있으면)와 같은 기록을, 없으면 slug가 같은 기록이 하나뿐일 때 그것을 고른다.
func (s *Snapshot) riskWorktree(slug string, records []state.Worktree) (state.Worktree, bool) {
	path := ""
	for _, w := range s.Workers {
		if w.Slug == slug {
			path = w.Worktree
			break
		}
	}
	var matches []state.Worktree
	for _, r := range records {
		if path != "" {
			if samePath(r.Path, path) {
				matches = append(matches, r)
			}
			continue
		}
		if r.Slug == slug {
			matches = append(matches, r)
		}
	}
	if len(matches) != 1 {
		return state.Worktree{}, false
	}
	return matches[0], true
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}
