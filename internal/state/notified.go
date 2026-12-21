package state

import (
	"errors"
	"syscall"
	"time"
)

const notifiedFile = "notified.json"

// maxNotified는 notified.json에 남기는 알림 키 수다. 오래된 키부터 버린다.
const maxNotified = 500

// Notified는 외부로 보낸 알림 하나의 중복 방지 키다(slug·상태·시각으로 만든 값, 본문은 없음).
type Notified struct {
	Key    string    `json:"key"`
	SentAt time.Time `json:"sentAt"`
}

type notifiedDoc struct {
	Version  int        `json:"version"`
	Notified []Notified `json:"notified"`
}

// ClaimNotifyKey는 key를 처음 보면 기록하고 true를, 이미 있으면 false를 돌려준다.
// 확인과 기록이 같은 배타 잠금 안에서 일어나 동시에 불러도 한 번만 true다.
func (s *Store) ClaimNotifyKey(key string, now time.Time) (bool, error) {
	if key == "" {
		return false, errors.New("알림 키가 비어 있습니다")
	}
	claimed := false
	err := s.withLock(notifiedFile, syscall.LOCK_EX, func() error {
		var doc notifiedDoc
		if err := s.read(notifiedFile, &doc, true); err != nil {
			return err
		}
		for _, n := range doc.Notified {
			if n.Key == key {
				return nil
			}
		}
		claimed = true
		doc.Notified = append(doc.Notified, Notified{Key: key, SentAt: now.UTC().Truncate(time.Second)})
		if over := len(doc.Notified) - maxNotified; over > 0 {
			doc.Notified = doc.Notified[over:]
		}
		return s.writeAtomic(notifiedFile, notifiedDoc{Version: schemaVersion, Notified: doc.Notified})
	})
	if err != nil {
		return false, err
	}
	return claimed, nil
}

// ReleaseNotifyKey는 ClaimNotifyKey로 선점한 key를 지운다. 전송이 실패했을 때 같은 전이를 다시 보낼 수 있게 한다.
// key가 없으면 아무것도 하지 않는다.
func (s *Store) ReleaseNotifyKey(key string) error {
	if key == "" {
		return errors.New("알림 키가 비어 있습니다")
	}
	return s.withLock(notifiedFile, syscall.LOCK_EX, func() error {
		var doc notifiedDoc
		if err := s.read(notifiedFile, &doc, true); err != nil {
			return err
		}
		kept := doc.Notified[:0]
		for _, n := range doc.Notified {
			if n.Key != key {
				kept = append(kept, n)
			}
		}
		if len(kept) == len(doc.Notified) {
			return nil
		}
		return s.writeAtomic(notifiedFile, notifiedDoc{Version: schemaVersion, Notified: kept})
	})
}
