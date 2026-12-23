package status

import (
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/worker"
)

func renderString(t *testing.T, s Snapshot, o RenderOptions) string {
	t.Helper()
	var b strings.Builder
	if err := Render(&b, s, o); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestRenderHideDoneWorkers(t *testing.T) {
	s := Snapshot{GeneratedAt: now, Workers: []Worker{
		{Slug: "live", Status: worker.StatusRunning, CLI: "claude", Notes: []string{"live.md"}},
		{Slug: "wait", Status: worker.StatusWaiting, CLI: "codex"},
		{Slug: "rev", Status: worker.StatusReview, CLI: "claude"},
		{Slug: "old1", Status: worker.StatusDone, CLI: "claude", Notes: []string{"old1.md"}, Branch: "feature/old"},
		{Slug: "old2", Status: worker.StatusDone, CLI: "agy"},
	}}
	full := renderString(t, s, RenderOptions{})
	for _, want := range []string{"old1", "old2", "notes old1", "branch"} {
		if !strings.Contains(full, want) {
			t.Fatalf("접지 않으면 %q가 보여야 함:\n%s", want, full)
		}
	}
	if strings.Contains(full, "collapsed") {
		t.Fatal("접지 않으면 접기 줄이 없어야 함")
	}

	got := renderString(t, s, RenderOptions{HideDone: true})
	for _, want := range []string{"live", "wait", "rev", "notes live: live.md", "Done 2 collapsed · press d to expand"} {
		if !strings.Contains(got, want) {
			t.Fatalf("접으면 %q가 보여야 함:\n%s", want, got)
		}
	}
	// Done 워커의 행·메모·브랜치 열은 빠진다(활성 워커는 모두 steward/<slug>가 아니어도 브랜치가 없다).
	for _, hidden := range []string{"old1", "old2", "branch"} {
		if strings.Contains(got, hidden) {
			t.Fatalf("접으면 %q가 없어야 함:\n%s", hidden, got)
		}
	}

	// 모두 Done이면 표 없이 접기 줄만 남는다.
	allDone := Snapshot{GeneratedAt: now, Workers: s.Workers[3:]}
	got = renderString(t, allDone, RenderOptions{HideDone: true})
	if strings.Contains(got, "slug") && strings.Contains(got, "CLI (model)") {
		t.Fatalf("모두 Done이면 워커 표가 없어야 함:\n%s", got)
	}
	if !strings.Contains(got, "Done 2 collapsed") {
		t.Fatalf("접기 줄이 있어야 함:\n%s", got)
	}

	// Done이 없으면 접기 줄도 없다.
	if got = renderString(t, Snapshot{GeneratedAt: now, Workers: s.Workers[:3]}, RenderOptions{HideDone: true}); strings.Contains(got, "collapsed") {
		t.Fatalf("Done이 없으면 접기 줄이 없어야 함:\n%s", got)
	}
}

func TestRenderWatchKeysHint(t *testing.T) {
	s := Snapshot{GeneratedAt: now}
	got := renderString(t, s, RenderOptions{Watch: true, Interval: 2 * time.Second, Keys: true, Width: 120})
	if !strings.Contains(got, "refresh every 2s · j/k scroll · d done · q quit") || strings.Contains(got, "Ctrl+C") {
		t.Fatalf("키 입력 안내 = %s", got)
	}
	got = renderString(t, s, RenderOptions{Watch: true, Interval: 2 * time.Second})
	if !strings.Contains(got, "refresh every 2s · Ctrl+C to quit") {
		t.Fatalf("키 없는 watch 안내 = %s", got)
	}
}
