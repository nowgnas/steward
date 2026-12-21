package state

import (
	"errors"
	"sort"
	"syscall"
	"time"
)

const limitsFile = "limits.json"

// Limit은 CLI 하나의 쿨다운 기록이다. Until이 지나면 기록은 효력이 없다.
type Limit struct {
	CLI        string    `json:"cli"`
	Until      time.Time `json:"until"`
	RecordedAt time.Time `json:"recordedAt"`
}

type limitsDoc struct {
	Version int     `json:"version"`
	Limits  []Limit `json:"limits"`
}

// ListLimits는 limits.json의 모든 기록을 CLI 순으로 돌려준다(만료 여부와 상관없이).
func (s *Store) ListLimits() ([]Limit, error) {
	var doc limitsDoc
	err := s.withLock(limitsFile, syscall.LOCK_SH, func() error {
		return s.read(limitsFile, &doc, false)
	})
	if err != nil {
		return nil, err
	}
	sortLimits(doc.Limits)
	return doc.Limits, nil
}

// UpdateLimits는 잠금 안에서 기록을 읽어 fn으로 바꾼 뒤 원자적으로 쓴다.
// 읽기와 쓰기 사이에 다른 세션이 끼어들지 않는다.
func (s *Store) UpdateLimits(fn func([]Limit) ([]Limit, error)) error {
	if fn == nil {
		return errors.New("UpdateLimits: fn이 nil입니다")
	}
	return s.withLock(limitsFile, syscall.LOCK_EX, func() error {
		var doc limitsDoc
		if err := s.read(limitsFile, &doc, true); err != nil {
			return err
		}
		next, err := fn(doc.Limits)
		if err != nil {
			return err
		}
		sortLimits(next)
		if next == nil {
			next = []Limit{}
		}
		return s.writeAtomic(limitsFile, limitsDoc{Version: schemaVersion, Limits: next})
	})
}

func sortLimits(l []Limit) {
	sort.Slice(l, func(i, j int) bool { return l[i].CLI < l[j].CLI })
}
