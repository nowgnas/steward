package worktree

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nowgnas/steward/internal/state"
)

// mergedWithIgnored는 커밋 하나를 만들어 main에 머지한 worktree에 ignored 파일(files: 상대 경로 → 내용)을 둔다.
// .gitignore는 files의 최상위 이름을 모두 무시한다.
func mergedWithIgnored(t *testing.T, slug string, files map[string]string) (*Manager, string, string) {
	t.Helper()
	repo := newRepo(t, "main")
	var ignore []string
	seen := map[string]bool{}
	for p := range files {
		top := strings.SplitN(p, "/", 2)[0]
		if !seen[top] {
			seen[top] = true
			ignore = append(ignore, "/"+top)
		}
	}
	writeFile(t, filepath.Join(repo, ".gitignore"), strings.Join(ignore, "\n")+"\n")
	run(t, repo, "add", ".")
	run(t, repo, "commit", "-q", "-m", "ignore")
	stateDir := filepath.Join(t.TempDir(), "state")
	m := newManager(t, repo, stateDir)
	res, err := m.Create(context.Background(), slug, "")
	if err != nil {
		t.Fatal(err)
	}
	commitIn(t, res.Path, "w.txt", "w\n")
	for p, body := range files {
		writeFile(t, filepath.Join(res.Path, p), body)
	}
	run(t, repo, "merge", "-q", "--no-ff", "-m", "merge", "steward/"+slug)
	return m, stateDir, res.Path
}

func cleanOne(t *testing.T, m *Manager, opts CleanOptions) CleanItem {
	t.Helper()
	rep, err := m.CleanWith(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Items) != 1 {
		t.Fatalf("items = %+v", rep.Items)
	}
	return rep.Items[0]
}

// TestCleanKeepsIgnoredArtifacts는 ignored 보고서(머지된 worktree)를 기본으로 지우지 않고, --keep-artifacts는
// 복사한 뒤에만 지우며, 비밀 후보는 복사하지 않는지 본다.
func TestCleanKeepsIgnoredArtifacts(t *testing.T) {
	m, stateDir, wt := mergedWithIgnored(t, "live", map[string]string{
		"e2e/reports/live.md": "# live e2e report\n",
		"e2e/reports/run.log": "log\n",
		"node_modules/x/i.js": "x",
		".env":                "TOKEN=do-not-copy\n",
	})
	// dry-run·apply 기본: 산출물·비밀 후보가 있으면 건너뛰고 아무것도 바꾸지 않는다.
	for _, apply := range []bool{false, true} {
		it := cleanOne(t, m, CleanOptions{Apply: apply})
		if it.Action != ActionSkip || !strings.Contains(it.Reason, "artifacts e2e/") || !strings.Contains(it.Reason, "sensitive .env") ||
			!strings.Contains(it.Reason, "--keep-artifacts") || strings.Contains(it.Reason, "do-not-copy") {
			t.Fatalf("apply=%v: %+v", apply, it)
		}
		kinds := map[string]string{}
		for _, e := range it.Ignored {
			kinds[e.Path] = e.Kind
		}
		if kinds["e2e/"] != IgnoredArtifact || kinds[".env"] != IgnoredSensitive || kinds["node_modules/"] != IgnoredDisposable {
			t.Fatalf("분류 = %v", kinds)
		}
		if _, err := os.Stat(filepath.Join(wt, "e2e/reports/live.md")); err != nil {
			t.Fatal("보고서가 지워짐")
		}
	}
	// --keep-artifacts만: 비밀 후보는 복사하지 않으므로 건너뛴다.
	if it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true}); it.Action != ActionSkip || !strings.Contains(it.Reason, "never copied (.env)") {
		t.Fatalf("keep만: %+v", it)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "artifacts")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("건너뛴 정리에서 복사본이 생김")
	}

	// 같은 이름의 보존 폴더가 이미 있으면 덮어쓰지 않고 새 이름을 쓴다.
	taken := filepath.Join(stateDir, "artifacts", "live", m.now().UTC().Format("20060102-150405"))
	writeFile(t, filepath.Join(taken, "e2e/reports/live.md"), "older copy\n")

	dry := cleanOne(t, m, CleanOptions{KeepArtifacts: true, DiscardIgnored: true})
	if dry.Action != ActionRemove || !strings.Contains(dry.Reason, "1 artifact item(s) (2 files") || !strings.Contains(dry.Reason, "1 sensitive item(s) will be deleted without copying (.env)") {
		t.Fatalf("keep+discard dry-run: %+v", dry)
	}
	it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true, DiscardIgnored: true})
	if !it.Done || it.Error != "" || it.Kept != taken+"-2" {
		t.Fatalf("keep+discard apply: %+v", it)
	}
	got, err := os.ReadFile(filepath.Join(it.Kept, "e2e/reports/live.md"))
	if err != nil || string(got) != "# live e2e report\n" {
		t.Fatalf("보존한 보고서 = %q %v", got, err)
	}
	if info, err := os.Stat(filepath.Join(it.Kept, "e2e/reports/run.log")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("보존 파일 권한: %v %v", info, err)
	}
	for _, p := range []string{".env", "node_modules"} {
		if _, err := os.Stat(filepath.Join(it.Kept, p)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s는 복사하면 안 됨", p)
		}
	}
	if old, _ := os.ReadFile(filepath.Join(taken, "e2e/reports/live.md")); string(old) != "older copy\n" {
		t.Fatal("기존 보존 폴더를 덮어씀")
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("worktree가 남아 있음")
	}
}

// TestCleanDiscardIgnored는 --discard-ignored가 복사 없이 모두 지우는지(이전 동작) 본다.
func TestCleanDiscardIgnored(t *testing.T) {
	m, stateDir, wt := mergedWithIgnored(t, "gone", map[string]string{"out/report.html": "r", ".env": "x"})
	it := cleanOne(t, m, CleanOptions{Apply: true, DiscardIgnored: true})
	if !it.Done || it.Kept != "" || !strings.Contains(it.Reason, "2 ignored item(s) will be deleted (--discard-ignored)") {
		t.Fatalf("%+v", it)
	}
	if _, err := os.Stat(wt); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("worktree가 남아 있음")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "artifacts")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("discard는 복사하지 않음")
	}
}

// TestCleanArtifactEdgeCases는 산출물 폴더 안의 비밀 후보, 심볼릭 링크, 특수 파일을 안전하게 다루는지 본다.
func TestCleanArtifactEdgeCases(t *testing.T) {
	t.Run("산출물 폴더 안의 비밀 후보", func(t *testing.T) {
		m, _, _ := mergedWithIgnored(t, "nested", map[string]string{"reports/a.txt": "a", "reports/deploy.pem": "KEY"})
		it := cleanOne(t, m, CleanOptions{KeepArtifacts: true})
		if it.Action != ActionSkip || !strings.Contains(it.Reason, "reports/deploy.pem") {
			t.Fatalf("%+v", it)
		}
		it = cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true, DiscardIgnored: true})
		if !it.Done {
			t.Fatalf("%+v", it)
		}
		if _, err := os.Stat(filepath.Join(it.Kept, "reports/a.txt")); err != nil {
			t.Fatal("일반 산출물이 복사되지 않음")
		}
		if _, err := os.Stat(filepath.Join(it.Kept, "reports/deploy.pem")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("비밀 후보가 복사됨")
		}
	})
	t.Run("심볼릭 링크는 따라가지 않음", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "outside.txt")
		writeFile(t, outside, "outside secret\n")
		m, _, wt := mergedWithIgnored(t, "links", map[string]string{"reports/a.txt": "a"})
		if err := os.Symlink(outside, filepath.Join(wt, "reports", "link.txt")); err != nil {
			t.Fatal(err)
		}
		it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true})
		if !it.Done {
			t.Fatalf("%+v", it)
		}
		dst := filepath.Join(it.Kept, "reports", "link.txt")
		if fi, err := os.Lstat(dst); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			t.Fatalf("링크로 다시 만들어야 함: %v %v", fi, err)
		}
		if target, _ := os.Readlink(dst); target != outside {
			t.Fatalf("링크 대상 = %q", target)
		}
		if b, _ := os.ReadFile(outside); string(b) != "outside secret\n" {
			t.Fatal("링크 대상이 바뀜")
		}
	})
	t.Run("특수 파일", func(t *testing.T) {
		m, _, wt := mergedWithIgnored(t, "fifo", map[string]string{"reports/a.txt": "a"})
		if err := syscall.Mkfifo(filepath.Join(wt, "reports", "pipe"), 0o600); err != nil {
			t.Skip("mkfifo:", err)
		}
		it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true})
		if it.Action != ActionSkip || !strings.Contains(it.Reason, "special file reports/pipe") {
			t.Fatalf("%+v", it)
		}
		if _, err := os.Stat(wt); err != nil {
			t.Fatal("worktree가 지워짐")
		}
	})
	t.Run("크기 한도", func(t *testing.T) {
		old := maxKeepBytes
		maxKeepBytes = 3
		t.Cleanup(func() { maxKeepBytes = old })
		m, _, _ := mergedWithIgnored(t, "big", map[string]string{"reports/a.txt": "abcd"})
		it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true})
		if it.Action != ActionSkip || !strings.Contains(it.Reason, "too large to copy") {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("읽을 수 없는 폴더", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root는 권한 검사를 받지 않음")
		}
		m, _, wt := mergedWithIgnored(t, "locked", map[string]string{"reports/inner/a.txt": "a"})
		dir := filepath.Join(wt, "reports", "inner")
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		// 권한을 되돌려야 t.TempDir가 지울 수 있다.
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		// git status는 열 수 없는 폴더를 경고만 하고 목록에서 빼므로, 이를 놓치면 ignored 항목이 없는 것으로
		// 보고 지우려다 git worktree remove가 'Directory not empty'로 실패했다(#99). --discard-ignored여도 남긴다.
		for _, opts := range []CleanOptions{
			{Apply: true, KeepArtifacts: true},
			{Apply: true, DiscardIgnored: true},
			{Apply: true, KeepArtifacts: true, DiscardIgnored: true},
		} {
			it := cleanOne(t, m, opts)
			if it.Action != ActionSkip || !strings.Contains(it.Reason, "cannot check artifacts safely") ||
				!strings.Contains(it.Reason, "reports/inner/") || !strings.Contains(it.Reason, "chmod u+rx") ||
				!strings.Contains(it.Reason, "parent folders") {
				t.Fatalf("%+v: %+v", opts, it)
			}
		}
		if _, err := os.Stat(filepath.Join(wt, "reports")); err != nil {
			t.Fatal("worktree가 지워짐:", err)
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0 {
			t.Fatalf("권한을 바꾸면 안 됨: %v %v", fi, err)
		}
	})
	t.Run("읽을 수 없는 다시 만들 수 있는 폴더", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root는 권한 검사를 받지 않음")
		}
		m, _, wt := mergedWithIgnored(t, "lockeddisp", map[string]string{"node_modules/x/i.js": "x"})
		dir := filepath.Join(wt, "node_modules")
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		// 폴더 전체가 ignored라도 git은 안을 열어 보므로 disposable로 분류되기 전에 경고가 나야 한다.
		for _, opts := range []CleanOptions{
			{Apply: true},
			{Apply: true, KeepArtifacts: true},
			{Apply: true, DiscardIgnored: true},
		} {
			it := cleanOne(t, m, opts)
			if it.Action != ActionSkip || !strings.Contains(it.Reason, "cannot check artifacts safely") ||
				!strings.Contains(it.Reason, "node_modules/") {
				t.Fatalf("%+v: %+v", opts, it)
			}
		}
		if fi, err := os.Stat(dir); err != nil || fi.Mode().Perm() != 0 {
			t.Fatalf("폴더가 지워지거나 권한이 바뀜: %v %v", fi, err)
		}
	})
	t.Run("읽을 수 없는 추적 밖 폴더", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root는 권한 검사를 받지 않음")
		}
		m, _, wt := mergedWithIgnored(t, "lockedut", map[string]string{"reports/a.txt": "a"})
		dir := filepath.Join(wt, "notes")
		writeFile(t, filepath.Join(dir, "draft.md"), "draft\n")
		if err := os.Chmod(dir, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		it := cleanOne(t, m, CleanOptions{Apply: true, DiscardIgnored: true})
		if it.Action != ActionSkip || !strings.Contains(it.Reason, "change check failed") || !strings.Contains(it.Reason, "notes/") {
			t.Fatalf("%+v", it)
		}
	})
	t.Run("설정으로 더한 다시 만들 수 있는 항목", func(t *testing.T) {
		m, _, _ := mergedWithIgnored(t, "custom", map[string]string{"build/out.jar": "j"})
		if it := cleanOne(t, m, CleanOptions{}); it.Action != ActionSkip {
			t.Fatalf("build/는 기본으로 산출물: %+v", it)
		}
		m.disposable = []string{"build"}
		if it := cleanOne(t, m, CleanOptions{}); it.Action != ActionRemove || !strings.Contains(it.Reason, "build/cache item(s)") {
			t.Fatalf("설정 후: %+v", it)
		}
	})
}

// TestCleanArtifactsWithDirtyOrActiveWorker는 산출물이 있어도 미커밋 변경·활성 워커가 있는 worktree는
// --keep-artifacts --discard-ignored로도 건드리지 않는지(복사도 하지 않는지) 본다.
func TestCleanArtifactsWithDirtyOrActiveWorker(t *testing.T) {
	opts := CleanOptions{Apply: true, KeepArtifacts: true, DiscardIgnored: true}
	t.Run("미커밋 변경", func(t *testing.T) {
		m, stateDir, wt := mergedWithIgnored(t, "dirty", map[string]string{"reports/a.txt": "a"})
		writeFile(t, filepath.Join(wt, "w.txt"), "changed\n")
		if it := cleanOne(t, m, opts); it.Action != ActionSkip || !strings.Contains(it.Reason, "uncommitted") {
			t.Fatalf("%+v", it)
		}
		if _, err := os.Stat(filepath.Join(stateDir, "artifacts")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("복사본이 생김")
		}
	})
	t.Run("활성 워커", func(t *testing.T) {
		m, stateDir, wt := mergedWithIgnored(t, "busy", map[string]string{"reports/a.txt": "a"})
		err := state.Open(stateDir).UpdateWorkers(func([]state.Worker) ([]state.Worker, error) {
			return []state.Worker{{Slug: "busy", CLI: "codex", Status: "running", Worktree: wt, RepoRoot: m.mainRoot, Branch: "steward/busy"}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if it := cleanOne(t, m, opts); it.Action != ActionSkip || !strings.Contains(it.Reason, "worker busy is running") {
			t.Fatalf("%+v", it)
		}
		if _, err := os.Stat(filepath.Join(stateDir, "artifacts")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("복사본이 생김")
		}
	})
}

// TestRemoveRescansIgnored는 판단 뒤 삭제 직전에 산출물이 새로 생기면 지우지 않는지 본다.
func TestRemoveRescansIgnored(t *testing.T) {
	m, _, wt := mergedWithIgnored(t, "late", map[string]string{"bin/x": "x", "reports/.keep": ""})
	if err := os.Remove(filepath.Join(wt, "reports/.keep")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(wt, "reports")); err != nil {
		t.Fatal(err)
	}
	it := cleanOne(t, m, CleanOptions{})
	if it.Action != ActionRemove {
		t.Fatalf("판단 단계: %+v", it)
	}
	writeFile(t, filepath.Join(wt, "reports/new.md"), "new\n")
	err := m.remove(context.Background(), &it, CleanOptions{Apply: true})
	if err == nil || !strings.Contains(err.Error(), "ignored") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt, "reports/new.md")); err != nil {
		t.Fatal("새 산출물이 지워짐")
	}
}

func TestClassifyIgnored(t *testing.T) {
	m := &Manager{}
	for p, want := range map[string]string{
		"node_modules/":          IgnoredDisposable,
		"sub/node_modules/":      IgnoredDisposable,
		"bin/":                   IgnoredDisposable,
		"pkg/x.pyc":              IgnoredDisposable,
		"e2e/reports/":           IgnoredArtifact,
		"build/":                 IgnoredArtifact,
		"coverage.out":           IgnoredArtifact,
		"bin":                    IgnoredArtifact, // 파일 이름 bin은 폴더 규칙에 맞지 않음
		".env":                   IgnoredSensitive,
		".env.local":             IgnoredSensitive,
		"config/prod.env":        IgnoredSensitive,
		"certs/server.KEY":       IgnoredSensitive,
		"node_modules/.secrets/": IgnoredSensitive,
	} {
		if got := m.classifyIgnored(p); got != want {
			t.Errorf("classifyIgnored(%q) = %q, want %q", p, got, want)
		}
	}
}

// TestCopyRegularLimit은 한도를 넘는 파일을 읽는 도중 멈추는지 본다.
func TestCopyRegularLimit(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "big.log")
	writeFile(t, src, strings.Repeat("x", 100))
	n, err := copyRegular(src, filepath.Join(dir, "copy"), 10)
	if err == nil || n > 11 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if n, err := copyRegular(src, filepath.Join(dir, "copy2"), 100); err != nil || n != 100 {
		t.Fatalf("한도 안: n=%d err=%v", n, err)
	}
}

// TestKeepArtifactsChangedDuringCopy는 복사하는 동안 새 산출물이 생기면 worktree를 지우지 않고 복사본도 지우는지 본다.
func TestKeepArtifactsChangedDuringCopy(t *testing.T) {
	m, stateDir, wt := mergedWithIgnored(t, "growing", map[string]string{"reports/a.md": "a"})
	afterKeepHook = func(root string) { writeFile(t, filepath.Join(root, "reports", "late.md"), "late\n") }
	t.Cleanup(func() { afterKeepHook = nil })
	it := cleanOne(t, m, CleanOptions{Apply: true, KeepArtifacts: true})
	if it.Done || !strings.Contains(it.Error, "복사하는 동안") || it.Kept != "" {
		t.Fatalf("%+v", it)
	}
	if _, err := os.Stat(filepath.Join(wt, "reports", "late.md")); err != nil {
		t.Fatal("새 산출물이 지워짐")
	}
	entries, _ := os.ReadDir(filepath.Join(stateDir, "artifacts", "growing"))
	if len(entries) != 0 {
		t.Fatalf("복사본이 남음: %v", entries)
	}
}

// TestScanContinuesAfterProblem은 한 산출물 폴더에 문제가 있어도 다른 폴더의 비밀 후보 이름을 계속 찾는지 본다.
func TestScanContinuesAfterProblem(t *testing.T) {
	m, _, wt := mergedWithIgnored(t, "mixed", map[string]string{"a-reports/x.txt": "x", "z-reports/prod.env": "S"})
	if err := syscall.Mkfifo(filepath.Join(wt, "a-reports", "pipe"), 0o600); err != nil {
		t.Skip("mkfifo:", err)
	}
	it := cleanOne(t, m, CleanOptions{})
	if it.Action != ActionSkip || !strings.Contains(it.Reason, "sensitive z-reports/prod.env") {
		t.Fatalf("%+v", it)
	}
}
