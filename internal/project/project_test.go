package project

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
)

// setup은 서로 다른 경로의 테스트 저장소 A·B, 실행 위치(어느 저장소도 아님), 상태 폴더를 만든다.
func setup(t *testing.T) (cfg config.Config, a, b, cwd string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a = filepath.Join(root, "src", "repo-a")
	b = filepath.Join(root, "other", "repo-b")
	cwd = filepath.Join(root, "elsewhere")
	for _, d := range []string{filepath.Join(a, ".git"), filepath.Join(a, "docs"), filepath.Join(b, ".git"), cwd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(a, "docs", "spec.md"), filepath.Join(b, "main.go")} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg = config.Config{
		StateDir: filepath.Join(root, "state"),
		Projects: []config.Project{{ID: "a", Path: a}, {ID: "b", Path: b}},
	}
	return cfg, a, b, cwd
}

func TestListAndLaunchDirs(t *testing.T) {
	cfg, a, b, cwd := setup(t)
	cfg.Projects = append(cfg.Projects, config.Project{ID: "gone", Path: filepath.Join(cwd, "..", "gone")}, config.Project{ID: "plain", Path: cwd})
	infos := List(cfg)
	if len(infos) != 4 || !infos[0].Git || infos[2].Problem != ProblemMissing || infos[3].Warning != WarnNotGit || infos[3].Blocking() {
		t.Fatalf("List = %+v", infos)
	}

	// 폴더를 만들지 않는 계산: 실행 위치(plain)와 같은 루트는 빼고, 없는 루트는 경고로 남긴다.
	dirs, warnings, err := LaunchDirs(cfg, cwd, false)
	if err != nil {
		t.Fatal(err)
	}
	notes := config.NotesDir(cfg.StateDir)
	if want := []string{notes, a, b}; !reflect.DeepEqual(dirs, want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "gone") {
		t.Fatalf("warnings = %v", warnings)
	}
	if _, err := os.Stat(notes); err == nil {
		t.Fatal("create=false인데 메모 폴더를 만듦")
	}
	// create=true면 프로젝트별 관리 산출물 폴더를 만든다.
	if _, _, err := LaunchDirs(cfg, cwd, true); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(config.ProjectNotesDir(cfg.StateDir, "b")); err != nil || !st.IsDir() {
		t.Fatalf("관리 산출물 폴더: %v", err)
	}
	// 실행 위치가 프로젝트 A의 하위 폴더여도 A 루트는 작업 폴더 밖이라 더한다. 실행 위치 아래의 루트만 뺀다.
	dirs, _, _ = LaunchDirs(cfg, filepath.Join(a, "docs"), false)
	if !reflect.DeepEqual(dirs, []string{notes, a, b, cwd}) {
		t.Fatalf("A 안에서 dirs = %v", dirs)
	}
	// 실행 위치가 A 루트면 A는 이미 작업 폴더라 빠진다.
	dirs, _, _ = LaunchDirs(cfg, a, false)
	if !reflect.DeepEqual(dirs, []string{notes, b, cwd}) {
		t.Fatalf("A 루트에서 dirs = %v", dirs)
	}
	if _, _, err := LaunchDirs(cfg, "rel", false); err == nil {
		t.Fatal("상대 cwd를 받음")
	}
}

// 등록이 없으면 기존 동작: 더할 작업 폴더도, 만드는 폴더도 없다.
func TestLaunchDirsNoProjects(t *testing.T) {
	cfg, _, _, cwd := setup(t)
	cfg.Projects = nil
	dirs, warnings, err := LaunchDirs(cfg, cwd, true)
	if err != nil || dirs != nil || warnings != nil {
		t.Fatalf("등록 없음 = %v %v %v", dirs, warnings, err)
	}
	if _, err := os.Stat(cfg.StateDir); err == nil {
		t.Fatal("등록이 없는데 상태 폴더를 만듦")
	}
	wd, err := WorkDirs(cfg, cwd)
	if err != nil || !reflect.DeepEqual(wd, []string{cwd}) {
		t.Fatalf("WorkDirs = %v %v", wd, err)
	}
}

// TestCheckPath는 A·B 밖에서 연 관리 세션의 읽기·쓰기 진단이 계층별로 나뉘는지 본다.
func TestCheckPath(t *testing.T) {
	cfg, a, b, cwd := setup(t)
	outside := filepath.Dir(cwd)
	workDirs, err := WorkDirs(cfg, cwd)
	if err != nil {
		t.Fatal(err)
	}
	notesA := config.ProjectNotesDir(cfg.StateDir, "a")
	cases := []struct {
		access, path, outcome, scope string
	}{
		// 등록된 A·B의 파일은 실행 위치와 관계없이 읽을 수 있다.
		{AccessRead, filepath.Join(a, "docs", "spec.md"), OutcomeOK, "project:a"},
		{AccessRead, filepath.Join(b, "main.go"), OutcomeOK, "project:b"},
		// 관리 문서는 프로젝트별 메모 폴더에 쓴다(아직 없어도 됨).
		{AccessWrite, filepath.Join(notesA, "plan.md"), OutcomeOK, "notes"},
		// 프로젝트 안 직접 수정은 hook이 막는다(워커 worktree에서).
		{AccessWrite, filepath.Join(a, "docs", "spec.md"), OutcomeSteward, "project:a"},
		{AccessWrite, filepath.Join(b, ".git", "config"), OutcomeSteward, "project:b"},
		// 미등록 경로: hook은 읽기를 막지 않지만 CLI 작업 폴더 밖이다.
		{AccessRead, outside, OutcomeCLI, ""},
		// 미등록 경로 쓰기는 hook이 먼저 막는다.
		{AccessWrite, filepath.Join(outside, "x.md"), OutcomeSteward, ""},
		// 실행 위치 기준 상대 경로.
		{AccessRead, ".", OutcomeOK, "cwd"},
		// 경로 오류.
		{AccessRead, filepath.Join(a, "nope.md"), OutcomePathError, ""},
		{AccessRead, a + "/../repo-a", OutcomePathError, ""},
		{AccessWrite, "", OutcomePathError, ""},
	}
	for _, c := range cases {
		got := CheckPath(cfg, cwd, workDirs, c.access, c.path)
		if got.Outcome != c.outcome || got.Scope != c.scope || got.Reason == "" {
			t.Errorf("%s %s = %+v, want %s %q", c.access, c.path, got, c.outcome, c.scope)
		}
	}
	// 같은 경로라도 등록 없이(기존 동작) 연 세션이면 CLI 작업 폴더 밖이다.
	plain := cfg
	plain.Projects = nil
	wd, _ := WorkDirs(plain, cwd)
	if got := CheckPath(plain, cwd, wd, AccessRead, filepath.Join(a, "docs", "spec.md")); got.Outcome != OutcomeCLI || got.Scope != "" {
		t.Fatalf("등록 없음 = %+v", got)
	}
	// 프로젝트 안 쓰기 거부 사유는 관리 문서 폴더를 알려 준다.
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(a, "README.md")); !strings.Contains(got.Reason, notesA) {
		t.Fatalf("사유 = %s", got.Reason)
	}
	// allowedWritePaths는 그대로 존중하되, CLI 작업 폴더 밖이면 그 계층으로 나뉜다.
	extra := filepath.Join(outside, "shared-notes")
	cfg.AllowedWritePaths = []string{extra}
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(extra, "x.md")); got.Outcome != OutcomeCLI || got.Steward != "allow" {
		t.Fatalf("allowedWritePaths = %+v", got)
	}
}

// 심볼릭 링크로 등록된 프로젝트 밖을 가리키면 프로젝트로 보지 않는다.
func TestCheckPathSymlinkEscape(t *testing.T) {
	cfg, a, _, cwd := setup(t)
	secret := filepath.Join(filepath.Dir(cwd), "secret")
	if err := os.MkdirAll(secret, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secret, "key"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(a, "link")); err != nil {
		t.Fatal(err)
	}
	workDirs, _ := WorkDirs(cfg, cwd)
	got := CheckPath(cfg, cwd, workDirs, AccessRead, filepath.Join(a, "link", "key"))
	if got.Outcome != OutcomeCLI || got.Scope != "" {
		t.Fatalf("링크 = %+v", got)
	}
}
