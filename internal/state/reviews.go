package state

import (
	"errors"
	"sort"
	"syscall"
	"time"
)

const reviewsFile = "reviews.json"

// ReviewImpl은 구현에 쓴 CLI·모델 하나다(폴백하면 여럿이 쌓인다).
type ReviewImpl struct {
	CLI        string    `json:"cli"`
	Model      string    `json:"model"`
	RecordedAt time.Time `json:"recordedAt"`
}

// Review는 slug 하나의 구현 모델 기록이다. 같은 slug로 새로 시작하면 이전 기록은 Archived가 된다.
type Review struct {
	Slug       string       `json:"slug"`
	Impl       []ReviewImpl `json:"impl"`
	CreatedAt  time.Time    `json:"createdAt"`
	UpdatedAt  time.Time    `json:"updatedAt"`
	Archived   bool         `json:"archived,omitempty"`
	ArchivedAt *time.Time   `json:"archivedAt,omitempty"`
}

type reviewsDoc struct {
	Version int      `json:"version"`
	Reviews []Review `json:"reviews"`
}

// ListReviews는 reviews.json의 모든 기록(보관 포함)을 slug·생성 순으로 돌려준다.
func (s *Store) ListReviews() ([]Review, error) {
	var doc reviewsDoc
	err := s.withLock(reviewsFile, syscall.LOCK_SH, func() error {
		return s.read(reviewsFile, &doc, false)
	})
	if err != nil {
		return nil, err
	}
	sortReviews(doc.Reviews)
	return doc.Reviews, nil
}

// UpdateReviews는 배타 잠금 안에서 기록을 읽어 fn으로 바꾼 뒤 원자적으로 쓴다.
func (s *Store) UpdateReviews(fn func([]Review) ([]Review, error)) error {
	if fn == nil {
		return errors.New("UpdateReviews: fn이 nil입니다")
	}
	return s.withLock(reviewsFile, syscall.LOCK_EX, func() error {
		var doc reviewsDoc
		if err := s.read(reviewsFile, &doc, true); err != nil {
			return err
		}
		next, err := fn(doc.Reviews)
		if err != nil {
			return err
		}
		if next == nil {
			next = []Review{}
		}
		sortReviews(next)
		return s.writeAtomic(reviewsFile, reviewsDoc{Version: schemaVersion, Reviews: next})
	})
}

func sortReviews(r []Review) {
	sort.SliceStable(r, func(i, j int) bool {
		if r[i].Slug != r[j].Slug {
			return r[i].Slug < r[j].Slug
		}
		return r[i].CreatedAt.Before(r[j].CreatedAt)
	})
}
