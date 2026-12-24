package status

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOpenTargets는 이슈 #81의 대상 목록을 본다: 여러 저장소의 워커, 같은 worktree를 쓰는 워커 묶기,
// 없어진 폴더·worktree 기록 없음, 완료 워커 포함과 정렬, 워커가 없는 현재 저장소 worktree를 뒤에 붙이기.
func TestOpenTargets(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	exists := map[string]bool{"/r/app/.wt/impl": true, "/r/api/.wt/fix": true, "/r/app/.wt/old": true, "/r/app/.wt/manual": true}
	s := Snapshot{
		Repo: Repo{Path: "/r/app", InRepo: true},
		Workers: []Worker{
			{Slug: "old", Status: "done", Worktree: "/r/app/.wt/old", RepoRoot: "/r/app", UpdatedAt: now.Add(-time.Hour)},
			{Slug: "impl", Status: "running", Worktree: "/r/app/.wt/impl", RepoRoot: "/r/app", UpdatedAt: now.Add(-2 * time.Minute)},
			{Slug: "impl-review", Status: "reviewing", Worktree: "/r/app/.wt/impl/", RepoRoot: "/r/app", UpdatedAt: now.Add(-3 * time.Minute)},
			{Slug: "fix", Status: "review", Worktree: "/r/api/.wt/fix", RepoRoot: "/r/api", UpdatedAt: now.Add(-time.Minute)},
			{Slug: "gone", Status: "blocked", Worktree: "/r/api/.wt/gone", RepoRoot: "/r/api", UpdatedAt: now.Add(-5 * time.Minute)},
			{Slug: "nowt", Status: "running", UpdatedAt: now.Add(-6 * time.Minute)},
		},
		Worktrees: []Worktree{{Slug: "impl", Path: "/r/app/.wt/impl"}, {Slug: "manual", Path: "/r/app/.wt/manual"}},
	}
	got := OpenTargets(s, func(p string) bool { return exists[p] })
	want := []OpenTarget{
		{Slug: "fix", Path: "/r/api/.wt/fix", Status: "review", Repo: "api"},
		{Slug: "impl + impl-review", Path: "/r/app/.wt/impl", Status: "running·reviewing", Repo: "app"},
		{Slug: "gone", Path: "/r/api/.wt/gone", Status: "blocked", Repo: "api", Unavailable: unavailableMissing},
		{Slug: "nowt", Status: "running", Unavailable: unavailableNoWorktree},
		{Slug: "old", Path: "/r/app/.wt/old", Status: "done", Repo: "app"},
		{Slug: "manual", Path: "/r/app/.wt/manual", Status: statusNoWorker, Repo: "app"},
	}
	if len(got) != len(want) {
		t.Fatalf("대상 %d개 = %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, 기대 %+v", i, got[i], want[i])
		}
	}
	if len(OpenTargets(Snapshot{}, nil)) != 0 {
		t.Fatal("빈 스냅샷은 대상이 없어야 함")
	}
}

// TestOpenTargetsSymlink는 심볼릭 링크로 적은 같은 worktree를 한 항목으로 묶고, 기본 isDir로 폴더를 확인하는지 본다.
func TestOpenTargetsSymlink(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "wt")
	if err := os.Mkdir(real, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := OpenTargets(Snapshot{Workers: []Worker{
		{Slug: "a", Status: "running", Worktree: real},
		{Slug: "b", Status: "running", Worktree: link},
		{Slug: "c", Status: "running", Worktree: file},
	}}, nil)
	if len(got) != 2 || got[0].Slug != "a + b" || got[0].Status != "running" || got[0].Unavailable != "" || got[1].Unavailable != unavailableMissing {
		t.Fatalf("대상 = %+v", got)
	}
}

// TestIDEMenuTargets는 상태·저장소 칸을 맞춰 그리고, 열 수 없는 대상을 고르면 이유만 보이고 메뉴에 머무는지 본다.
func TestIDEMenuTargets(t *testing.T) {
	m := &ideMenu{targets: []OpenTarget{
		{Slug: "impl", Path: "/wt/impl", Status: "running", Repo: "app"},
		{Slug: "gone", Path: "/wt/gone", Status: "done", Repo: "api", Unavailable: unavailableMissing},
		{Slug: "manual", Path: "/wt/manual", Status: statusNoWorker},
	}, ides: IDEs}
	lines := m.lines(0, 0)
	if lines[2] != "> impl    running    app  /wt/impl" ||
		lines[3] != "  gone    done       api  /wt/gone (worktree folder is gone)" ||
		lines[4] != "  manual  no worker       /wt/manual" {
		t.Fatalf("대상 단계 = %q", lines)
	}
	m.handle(keyDown)
	if c, closed := m.handle(keyEnter); c != nil || closed || m.wt != nil {
		t.Fatalf("열 수 없는 대상은 고르지 않아야 함: %v %v", c, closed)
	}
	lines = m.lines(0, 0)
	if lines[len(lines)-2] != "Cannot open gone: worktree folder is gone" || lines[len(lines)-1] != menuHint {
		t.Fatalf("이유 안내 = %q", lines)
	}
	// 다음 키에서 이유를 지우고, 열 수 있는 대상은 앱 단계로 간다.
	m.handle(keyDown)
	if strings.Contains(strings.Join(m.lines(0, 0), "\n"), "Cannot open") {
		t.Fatal("이유가 남음")
	}
	m.handle(keyEnter)
	m.handle(keyEnter)
	m = &ideMenu{targets: []OpenTarget{{Slug: "impl", Path: "/wt/impl", Status: "running"}}, ides: IDEs}
	m.handle(keyEnter)
	if c, closed := m.handle(keyEnter); !closed || c == nil || c.path != "/wt/impl" || c.slug != "impl" {
		t.Fatalf("확정 = %+v %v", c, closed)
	}
	// 기록된 경로가 없으면 이유만 보인다. 낮은 화면에서도 높이를 넘지 않는다.
	m = &ideMenu{targets: []OpenTarget{{Slug: "nowt", Status: "running", Unavailable: unavailableNoWorktree}}, ides: IDEs}
	if l := m.lines(0, 0); l[2] != "> nowt  running  (no worktree recorded)" {
		t.Fatalf("경로 없음 = %q", l)
	}
	m.handle(keyEnter)
	for h := 1; h <= 5; h++ {
		if got := m.lines(h, 0); len(got) > h {
			t.Errorf("높이 %d: %q", h, got)
		}
	}
}
