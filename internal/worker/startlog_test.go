package worker

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestReadLogRun(t *testing.T) {
	at := time.Date(2026, 12, 21, 5, 3, 0, 0, time.UTC)
	start := LogStartLine(at, "fix", "claude", "sonnet")
	for _, tc := range []struct {
		name, body string
		want       LogRun
	}{
		{"실행 중", start + "출력\n", LogRun{Running: true, StartedAt: at}},
		{"끝난 실행", start + "출력\n" + LogExitLine(1), LogRun{StartedAt: at}},
		{"끝난 뒤 다시 시작", start + LogExitLine(0) + start, LogRun{Running: true, StartedAt: at}},
		{"다른 slug의 시작 줄", LogStartLine(at, "fix-login", "claude", "sonnet"), LogRun{}},
		{"시작 줄 없음", "출력만\n", LogRun{}},
		{"워커 출력의 비슷한 줄", "=== 출력 worker start 흉내 ===\n", LogRun{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "fix.log")
			if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ReadLogRun(p, "fix")
			if err != nil {
				t.Fatal(err)
			}
			if got.Running != tc.want.Running || !got.StartedAt.Equal(tc.want.StartedAt) {
				t.Fatalf("ReadLogRun = %+v, want %+v", got, tc.want)
			}
		})
	}
}
