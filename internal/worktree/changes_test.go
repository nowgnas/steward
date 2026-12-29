package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

func changesByPath(t *testing.T, wt state.Worktree) map[string]FileChange {
	t.Helper()
	list, err := Changes(context.Background(), wt)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]FileChange{}
	for _, c := range list {
		out[c.Path] = c
	}
	return out
}

// TestChangesCommittedAndUncommitted는 기록된 기준 커밋 대비 커밋된 변경, 커밋하지 않은 추적 파일 변경,
// 미추적 파일을 모두 세고, rebase하지 않은 동안 기준 브랜치에 나중에 들어온 커밋은 세지 않는지 본다.
func TestChangesCommittedAndUncommitted(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	wt := state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit}

	if got := changesByPath(t, wt); len(got) != 0 {
		t.Fatalf("새 worktree의 변경 = %+v", got)
	}

	commitIn(t, res.Path, "app.go", "package app\n\nfunc A() {}\n")
	writeFile(t, filepath.Join(res.Path, "README.md"), "hello\nworld\n")  // 추적 파일 수정(커밋 안 함)
	writeFile(t, filepath.Join(res.Path, "app_test.go"), "package app\n") // 미추적
	writeFile(t, filepath.Join(res.Path, " sp ace.txt"), "a\nb")          // 앞 공백 이름·끝 줄바꿈 없음
	writeFile(t, filepath.Join(res.Path, "bin.dat"), "a\x00b")
	writeFile(t, filepath.Join(res.Path, ".gitignore"), "ignored.log\n")
	writeFile(t, filepath.Join(res.Path, "ignored.log"), "x\n")
	commitIn(t, repo, "other.go", "package other\n") // 기준 브랜치에 나중에 들어온 커밋

	got := changesByPath(t, wt)
	var names []string
	for p := range got {
		names = append(names, p)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != " sp ace.txt,.gitignore,README.md,app.go,app_test.go,bin.dat" {
		t.Fatalf("변경 파일 = %q", names)
	}
	if c := got["app.go"]; c.Additions != 3 || c.Deletions != 0 {
		t.Fatalf("app.go = %+v", c)
	}
	if c := got["README.md"]; c.Additions != 1 || c.Deletions != 0 {
		t.Fatalf("README.md = %+v", c)
	}
	if c := got[" sp ace.txt"]; c.Additions != 2 {
		t.Fatalf("공백 이름 = %+v", c)
	}
	if c := got["bin.dat"]; !c.Binary || c.Additions != 0 {
		t.Fatalf("이진 = %+v", c)
	}

	// 워커가 기준 브랜치를 새로 받아 rebase하면 기준이 기록된 커밋으로 고정이라 다른 사람의 변경(other.go)도
	// 센다(더 세는 방향, 숨기지 못함).
	if err := os.Remove(filepath.Join(res.Path, "ignored.log")); err != nil {
		t.Fatal(err)
	}
	run(t, res.Path, "stash", "-u", "-q")
	run(t, res.Path, "rebase", "-q", "main")
	got = changesByPath(t, wt)
	if _, ok := got["other.go"]; !ok || len(got) != 2 {
		t.Fatalf("rebase 뒤 변경 = %+v", got)
	}
}

// TestChangesBaseCannotBeMovedByWorker는 워커가 기준 이름을 가리거나 기준 브랜치를 옮겨(HEAD나 코드만 바꾼
// 중간 커밋으로) 변경을 숨길 수 없는지, 기준 이름이 사라져도 기록된 기준 커밋으로 세는지, rebase 뒤에도
// 워커의 변경을 모두 세는지 본다.
func TestChangesBaseCannotBeMovedByWorker(t *testing.T) {
	cases := []struct {
		name    string
		baseRef string
		tamper  func(t *testing.T, repo, wt string)
		want    string
	}{
		{"태그로_이름_가리기", "main", func(t *testing.T, repo, wt string) {
			run(t, wt, "tag", "main", "HEAD")
		}, "app.go"},
		{"refs/heads/origin/main_생성", "origin/main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/heads/origin/main", "HEAD")
		}, "app.go"},
		{"원격_추적_ref를_HEAD로", "origin/main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/remotes/origin/main", "HEAD")
		}, "app.go"},
		{"기준_브랜치를_HEAD로_옮기기", "main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/heads/main", "HEAD")
		}, "app.go"},
		{"기준_브랜치를_중간_커밋으로", "main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/heads/main", "HEAD") // C1(코드 변경)
			commitIn(t, wt, "app_test.go", "package app\n")     // C2(테스트만)
		}, "app.go,app_test.go"},
		{"원격_추적_ref를_중간_커밋으로", "origin/main", func(t *testing.T, repo, wt string) {
			run(t, wt, "update-ref", "refs/remotes/origin/main", "HEAD")
			commitIn(t, wt, "app_test.go", "package app\n")
		}, "app.go,app_test.go"},
		{"기준_브랜치를_무관한_커밋으로", "main", func(t *testing.T, repo, wt string) {
			tree := strings.TrimSpace(run(t, wt, "mktree"))
			orphan := strings.TrimSpace(run(t, wt, "commit-tree", "-m", "orphan", tree))
			run(t, wt, "update-ref", "refs/heads/main", orphan)
		}, "app.go"},
		{"BaseRef_소실", "gone", func(t *testing.T, repo, wt string) {
			run(t, repo, "branch", "-q", "-m", "main", "renamed")
		}, "app.go"},
		{"rebase_뒤", "main", func(t *testing.T, repo, wt string) {
			commitIn(t, repo, "other.go", "package other\n")
			run(t, wt, "rebase", "-q", "main")
		}, "app.go,other.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newRepo(t, "main")
			m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
			res, err := m.Create(context.Background(), "job", "")
			if err != nil {
				t.Fatal(err)
			}
			if tc.baseRef == "origin/main" {
				run(t, repo, "update-ref", "refs/remotes/origin/main", "main")
			}
			commitIn(t, res.Path, "app.go", "package app\n")
			tc.tamper(t, repo, res.Path)
			wt := state.Worktree{Path: res.Path, Base: "main", BaseRef: tc.baseRef, BaseCommit: res.BaseCommit}
			if tc.name == "BaseRef_소실" {
				wt.Base = "gone"
			}
			got := changesByPath(t, wt)
			var names []string
			for p := range got {
				names = append(names, p)
			}
			sort.Strings(names)
			if strings.Join(names, ",") != tc.want {
				t.Fatalf("변경 파일 = %q, want %q", names, tc.want)
			}
		})
	}
}

// TestChangesWithoutBaseCommit은 기준 커밋이 기록에 없거나 저장소에 없으면 기준 ref로 대신하지 않고
// 변경 확인 못 함(오류)인지 본다.
func TestChangesWithoutBaseCommit(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	commitIn(t, res.Path, "app.go", "package app\n")
	for name, commit := range map[string]string{
		"기록_없음":   "",
		"저장소에_없음": strings.Repeat("1", len(res.BaseCommit)),
		"옵션_모양":   "-x",
	} {
		t.Run(name, func(t *testing.T) {
			wt := state.Worktree{Path: res.Path, Base: "main", BaseRef: res.BaseRef, BaseCommit: commit}
			if got, err := Changes(context.Background(), wt); err == nil {
				t.Fatalf("기준 커밋 없이 변경을 읽음: %+v", got)
			}
		})
	}
}

// TestChangesIgnoresReplaceRefs는 워커가 기준 커밋을 지금 HEAD로 바꿔치기하는 replace ref를 심어도
// 변경을 세는지 본다.
func TestChangesIgnoresReplaceRefs(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	commitIn(t, res.Path, "app.go", "package app\n")
	run(t, res.Path, "replace", res.BaseCommit, "HEAD")
	if out := run(t, res.Path, "diff", "--name-only", res.BaseCommit); strings.TrimSpace(out) != "" {
		t.Skipf("이 git은 replace ref를 따르지 않아 대조할 수 없음: %q", out)
	}
	got := changesByPath(t, state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit})
	if _, ok := got["app.go"]; !ok || len(got) != 1 {
		t.Fatalf("replace ref 뒤 변경 = %+v", got)
	}
}

// TestChangesHiddenTrackedFiles는 워커가 assume-unchanged·skip-worktree 표시로 추적 파일 변경을 diff에서
// 숨기면 변경 확인 못 함(오류)이 되는지 본다.
func TestChangesHiddenTrackedFiles(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			repo := newRepo(t, "main")
			m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
			res, err := m.Create(context.Background(), "job", "")
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(res.Path, "README.md"), "changed\n")
			run(t, res.Path, "update-index", flag, "README.md")
			wt := state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit}
			if got, err := Changes(context.Background(), wt); err == nil {
				t.Fatalf("표시로 숨긴 변경을 확인한 것으로 봄: %+v", got)
			}
		})
	}
}

func TestHiddenTrackedCount(t *testing.T) {
	out := "H a.go\x00h b.go\x00S c.go\x00S gone.go\x00s d.go\x00H with space.go\x00\x00"
	exists := func(rel string) bool { return rel != "gone.go" }
	if got := hiddenTrackedCount(out, exists); got != 3 {
		t.Fatalf("숨은 파일 수 = %d, want 3(b.go, c.go, d.go)", got)
	}
}

// TestChangesUntrackedExcludes는 워커가 바꿀 수 있는 무시 목록(.git/info/exclude, 저장소 설정의
// core.excludesFile)으로 미추적 파일을 숨길 수 없고, .gitignore와 사용자 전역 무시 파일은 따르는지 본다.
func TestChangesUntrackedExcludes(t *testing.T) {
	repo := newRepo(t, "main")
	global := filepath.Join(t.TempDir(), "global-ignore")
	writeFile(t, global, "*.swp\n")
	writeFile(t, os.Getenv("GIT_CONFIG_GLOBAL"), "[core]\n\texcludesFile = "+global+"\n")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	common := strings.TrimSpace(run(t, res.Path, "rev-parse", "--path-format=absolute", "--git-common-dir"))
	writeFile(t, filepath.Join(common, "info", "exclude"), "app.go\n")
	local := filepath.Join(t.TempDir(), "local-ignore")
	writeFile(t, local, "app_test.go\n")
	run(t, res.Path, "config", "core.excludesFile", local)
	writeFile(t, filepath.Join(res.Path, "app.go"), "package app\n")
	writeFile(t, filepath.Join(res.Path, "app_test.go"), "package app\n")
	writeFile(t, filepath.Join(res.Path, "edit.swp"), "x\n")
	writeFile(t, filepath.Join(res.Path, "sub", ".gitignore"), "build.log\n")
	writeFile(t, filepath.Join(res.Path, "sub", "build.log"), "x\n")
	got := changesByPath(t, state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit})
	var names []string
	for p := range got {
		names = append(names, p)
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "app.go,app_test.go,sub/.gitignore" {
		t.Fatalf("변경 파일 = %q", names)
	}
}

func TestParseNumstat(t *testing.T) {
	got, err := parseNumstat("3\t1\ta.go\x00-\t-\tlogo.png\x000\t0\twith\ttab.txt\x002\t0\tline\nbreak.txt\x00\x00")
	if err != nil {
		t.Fatal(err)
	}
	want := []FileChange{
		{Path: "a.go", Additions: 3, Deletions: 1},
		{Path: "logo.png", Binary: true},
		{Path: "with\ttab.txt"},
		{Path: "line\nbreak.txt", Additions: 2},
	}
	if len(got) != len(want) {
		t.Fatalf("항목 = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%d: %+v, want %+v", i, got[i], want[i])
		}
	}
	if got, err := parseNumstat(""); err != nil || len(got) != 0 {
		t.Fatalf("빈 출력 = %+v, %v", got, err)
	}
	for _, bad := range []string{"3\t1\x00", "a.go\x00", "x\t1\ta.go\x00", "1\ty\ta.go\x00", "-\t2\ta.go\x00", "1\t2\t\x00"} {
		if _, err := parseNumstat(bad); err == nil {
			t.Errorf("%q는 형식 오류여야 함", bad)
		}
	}
}

func TestChangesMissingWorktree(t *testing.T) {
	gitEnv(t)
	if _, err := Changes(context.Background(), state.Worktree{Path: filepath.Join(t.TempDir(), "gone"), BaseCommit: "abc"}); err == nil {
		t.Fatal("없는 worktree는 오류여야 함")
	}
	if _, err := Changes(context.Background(), state.Worktree{}); err == nil {
		t.Fatal("경로 없는 기록은 오류여야 함")
	}
}

// TestChangesIgnoresPlantedPrograms는 워커가 심은 filter·외부 diff·fsmonitor를 변경 확인이 실행하지 않는지 본다.
func TestChangesIgnoresPlantedPrograms(t *testing.T) {
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "wtchanges")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	// 장치마다 다른 표시 파일을 남겨 어느 설정이 실행됐는지 가른다.
	planted := [][2]string{
		{"core.fsmonitor", "fsmonitor"}, {"filter.evil.clean", "filter-clean"},
		{"diff.evil.textconv", "textconv"}, {"diff.evil.command", "diff-command"}, {"diff.external", "diff-external"},
	}
	markers := map[string]string{}
	for _, kv := range planted {
		marker := filepath.Join(dir, kv[1])
		script := filepath.Join(dir, kv[1]+".sh")
		writeFile(t, script, "#!/bin/sh\ntouch '"+marker+"'\ncat\n")
		if err := os.Chmod(script, 0o755); err != nil {
			t.Fatal(err)
		}
		run(t, res.Path, "config", kv[0], script)
		markers[kv[0]] = marker
	}
	writeFile(t, filepath.Join(res.Path, ".gitattributes"), "* filter=evil diff=evil\n")
	writeFile(t, filepath.Join(res.Path, "README.md"), "changed\n")
	fired := func() []string {
		var out []string
		for _, kv := range planted {
			if _, err := os.Stat(markers[kv[0]]); err == nil {
				out = append(out, kv[0])
				os.Remove(markers[kv[0]]) //nolint:errcheck
			}
		}
		return out
	}

	exec.Command("git", "-C", res.Path, "diff", "HEAD").Run() //nolint:errcheck
	baseline := fired()
	if len(baseline) == 0 {
		t.Skip("이 git에서는 평범한 diff도 심은 프로그램을 실행하지 않아 대조할 수 없음")
	}
	t.Logf("평범한 git diff가 실행한 설정: %v", baseline)

	got := changesByPath(t, state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit})
	if _, ok := got["README.md"]; !ok {
		t.Fatalf("변경이 보이지 않음: %+v", got)
	}
	if f := fired(); len(f) > 0 {
		t.Fatalf("변경 확인이 저장소 설정의 프로그램을 실행함: %v", f)
	}
}

// TestUntrackedLinksAndSpecialFiles는 미추적 심볼릭 링크(파일·중간 폴더)와 FIFO를 따라가거나 읽다 멈추지 않고
// 줄 수를 세지 않는지 본다.
func TestUntrackedLinksAndSpecialFiles(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	writeFile(t, outside, "a\nb\nc\n")
	if err := os.Symlink(outside, filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(outside), filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "ok", "plain.txt"), "1\n2\n")

	done := make(chan map[string]FileChange, 1)
	go func() {
		out := map[string]FileChange{}
		budget := untrackedBudget{files: 100, bytes: 1 << 20}
		for _, rel := range []string{"link.txt", "linkdir/secret.txt", "pipe", "ok/plain.txt", "../escape", "ok/../ok/plain.txt"} {
			out[rel] = untrackedChange(root, rel, &budget)
		}
		done <- out
	}()
	var got map[string]FileChange
	select {
	case got = <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("미추적 파일 읽기가 멈춤(FIFO)")
	}
	for _, rel := range []string{"link.txt", "linkdir/secret.txt", "pipe", "../escape", "ok/../ok/plain.txt"} {
		if c := got[rel]; !c.Binary || c.Additions != 0 {
			t.Errorf("%s는 세지 않아야 함: %+v", rel, c)
		}
	}
	if c := got["ok/plain.txt"]; c.Binary || c.Additions != 2 {
		t.Errorf("일반 파일 = %+v", c)
	}
}

// TestUntrackedCountLimits는 미추적 파일 수·총 읽기 바이트 상한을 넘은 파일의 줄 수를 세지 않는지 본다.
func TestUntrackedCountLimits(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFile(t, filepath.Join(root, n), "1\n2\n3\n4\n") // 8바이트
	}
	budget := untrackedBudget{files: 2, bytes: 1 << 20}
	var counted []string
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		if c := untrackedChange(root, n, &budget); !c.Binary {
			counted = append(counted, n)
		}
	}
	if strings.Join(counted, ",") != "a.txt,b.txt" {
		t.Fatalf("파일 수 상한: 센 파일 = %q", counted)
	}

	budget = untrackedBudget{files: 100, bytes: 12}
	counted = nil
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		if c := untrackedChange(root, n, &budget); !c.Binary {
			counted = append(counted, n)
		}
	}
	if strings.Join(counted, ",") != "a.txt" {
		t.Fatalf("바이트 상한: 센 파일 = %q", counted)
	}

	// Changes도 같은 상한을 쓴다.
	repo := newRepo(t, "main")
	m := newManager(t, repo, filepath.Join(t.TempDir(), "state"))
	res, err := m.Create(context.Background(), "job", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a.txt", "b.txt", "c.txt"} {
		writeFile(t, filepath.Join(res.Path, n), "x\n")
	}
	old := maxUntrackedCountFiles
	maxUntrackedCountFiles = 1
	t.Cleanup(func() { maxUntrackedCountFiles = old })
	got := changesByPath(t, state.Worktree{Path: res.Path, Base: res.Base, BaseRef: res.BaseRef, BaseCommit: res.BaseCommit})
	binary := 0
	for _, c := range got {
		if c.Binary {
			binary++
		}
	}
	if len(got) != 3 || binary != 2 {
		t.Fatalf("상한 초과 = %+v", got)
	}
}

// TestSubmoduleChanges는 기준 커밋 대비 서브모듈 포인터만 바꾼 worktree에서 Changes는 비어 있고
// SubmoduleChanges만 그 경로를 돌려주는지, 서브모듈 설정의 filter를 실행하지 않는지 본다.
func TestSubmoduleChanges(t *testing.T) {
	repo, subSrc, _ := subRepoWithGitlink(t)
	wt := createdWorktree(t, repo)
	ctx := context.Background()
	if got, err := SubmoduleChanges(ctx, wt); err != nil || len(got) != 0 {
		t.Fatalf("새 worktree: %v %v", got, err)
	}
	commitIn(t, subSrc, "tracked", "next\n")
	next := run(t, subSrc, "rev-parse", "HEAD")
	run(t, wt.Path, "update-index", "--cacheinfo", "160000,"+next+",sub")
	run(t, wt.Path, "commit", "-qm", "bump sub")

	if got := changesByPath(t, wt); len(got) != 0 {
		t.Fatalf("Changes는 서브모듈을 보지 않음(공용 동작 유지): %+v", got)
	}
	if got, err := SubmoduleChanges(ctx, wt); err != nil || !slices.Equal(got, []string{"sub"}) {
		t.Fatalf("커밋된 포인터 변경: %v %v", got, err)
	}

	// 서브모듈 폴더가 없고(작업 트리 비교에서 숨음) index를 기준으로 되돌려도 커밋된 포인터 변경은 나온다.
	if err := os.Remove(filepath.Join(wt.Path, "sub")); err != nil {
		t.Fatal(err)
	}
	run(t, wt.Path, "reset", "-q", wt.BaseCommit, "--", "sub")
	if got, err := SubmoduleChanges(ctx, wt); err != nil || !slices.Equal(got, []string{"sub"}) {
		t.Fatalf("폴더 없음·index 되돌림: %v %v", got, err)
	}
	// 커밋하지 않고 index에만 넣은 포인터 변경(폴더 없음)도 나온다.
	run(t, wt.Path, "reset", "-q", "--hard", wt.BaseCommit)
	if err := os.RemoveAll(filepath.Join(wt.Path, "sub")); err != nil {
		t.Fatal(err)
	}
	run(t, wt.Path, "update-index", "--cacheinfo", "160000,"+next+",sub")
	if got, err := SubmoduleChanges(ctx, wt); err != nil || !slices.Equal(got, []string{"sub"}) {
		t.Fatalf("index에만 있는 포인터 변경: %v %v", got, err)
	}

	// 체크아웃된 서브모듈의 HEAD만 옮겨도(포인터 커밋 없음) 나오고, 서브모듈 설정의 filter는 실행하지 않는다.
	run(t, wt.Path, "reset", "-q", "--hard", wt.BaseCommit)
	if err := os.RemoveAll(filepath.Join(wt.Path, "sub")); err != nil {
		t.Fatal(err)
	}
	run(t, wt.Path, "clone", "-q", subSrc, "sub")
	marker := plantSubmoduleFilter(t, filepath.Join(wt.Path, "sub"))
	got, err := SubmoduleChanges(ctx, wt)
	assertNotFired(t, marker, "SubmoduleChanges")
	if err != nil || !slices.Equal(got, []string{"sub"}) {
		t.Fatalf("체크아웃된 서브모듈 HEAD 이동: %v %v", got, err)
	}

	if _, err := SubmoduleChanges(ctx, state.Worktree{Path: wt.Path}); err == nil {
		t.Fatal("기준 커밋이 없으면 오류여야 함")
	}
	if _, err := SubmoduleChanges(ctx, state.Worktree{Path: filepath.Join(t.TempDir(), "gone"), BaseCommit: wt.BaseCommit}); err == nil {
		t.Fatal("worktree가 없으면 오류여야 함")
	}
}

func TestParseRawGitlinks(t *testing.T) {
	z := "\x00"
	out := ":160000 160000 aaa bbb M" + z + "sub" + z +
		":100644 100644 aaa bbb M" + z + "a.go" + z +
		":000000 160000 000 bbb A" + z + "new sub" + z +
		":160000 000000 aaa 000 D" + z + "gone" + z +
		":100644 160000 aaa bbb T" + z + "typed" + z
	got, err := parseRawGitlinks(out)
	if err != nil || !slices.Equal(got, []string{"sub", "new sub", "gone", "typed"}) {
		t.Fatalf("got %q err=%v", got, err)
	}
	if got, err := parseRawGitlinks(""); err != nil || len(got) != 0 {
		t.Fatalf("빈 출력: %v %v", got, err)
	}
	for _, bad := range []string{"garbage" + z + "x" + z, ":160000 160000 a b M" + z, ":160000 a b M" + z + "x" + z} {
		if _, err := parseRawGitlinks(bad); err == nil {
			t.Errorf("%q: 오류여야 함", bad)
		}
	}
}
