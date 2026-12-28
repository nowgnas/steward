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
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(extra, "x.md")); got.Outcome != OutcomeCLI || got.Steward != "allow" ||
		got.Scope != "allowedWritePaths" || !strings.Contains(got.Reason, "폴더가 없습니다") {
		t.Fatalf("없는 allowedWritePaths = %+v", got)
	}
	// 있는 allowedWritePaths 폴더는 launch-args가 작업 폴더에 더하므로 통과다.
	if err := os.MkdirAll(extra, 0o700); err != nil {
		t.Fatal(err)
	}
	workDirs, _ = WorkDirs(cfg, cwd)
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(extra, "x.md")); !got.OK() || got.Scope != "allowedWritePaths" {
		t.Fatalf("allowedWritePaths = %+v", got)
	}
}

// TestCheckPathFiles는 ~ 경로와 파일 종류·권한 문제를 경로 오류로 나누는지 본다.
func TestCheckPathFiles(t *testing.T) {
	cfg, a, _, cwd := setup(t)
	t.Setenv("HOME", filepath.Dir(a))
	workDirs, _ := WorkDirs(cfg, cwd)
	// 셸이 풀지 않은 ~/ 경로(--read=~/... 형태)도 홈 기준으로 푼다.
	if got := CheckPath(cfg, cwd, workDirs, AccessRead, "~/repo-a/docs/spec.md"); !got.OK() || got.Scope != "project:a" {
		t.Fatalf("~/ 읽기 = %+v", got)
	}
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, "~/repo-a/docs/spec.md"); got.Outcome != OutcomeSteward {
		t.Fatalf("~/ 쓰기 = %+v", got)
	}
	if got := CheckPath(cfg, cwd, workDirs, AccessRead, "~root/x"); got.Outcome != OutcomePathError {
		t.Fatalf("~user = %+v", got)
	}
	notesA := config.ProjectNotesDir(cfg.StateDir, "a")
	if err := os.MkdirAll(notesA, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(notesA, "file"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{notesA, filepath.Join(notesA, "file", "x.md")} {
		if got := CheckPath(cfg, cwd, workDirs, AccessWrite, p); got.Outcome != OutcomePathError {
			t.Errorf("쓰기 %s = %+v", p, got)
		}
	}
	if os.Geteuid() == 0 {
		t.Skip("root는 권한 검사를 건너뜀")
	}
	// 들어가기(x) 권한 없는 상위 폴더: 쓰기 권한만 있어도 새 파일을 만들 수 없다. 읽기 대상 폴더도 같다.
	noExec := filepath.Join(notesA, "noexec")
	if err := os.MkdirAll(noExec, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(noExec, 0o700) })
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(noExec, "x.md")); got.Outcome != OutcomePathError {
		t.Fatalf("x 없는 상위 폴더 쓰기 = %+v", got)
	}
	if got := CheckPath(cfg, cwd, workDirs, AccessRead, noExec); got.Outcome != OutcomePathError {
		t.Fatalf("x 없는 폴더 읽기 = %+v", got)
	}
	locked := filepath.Join(notesA, "locked")
	if err := os.MkdirAll(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(locked, "x.md")); got.Outcome != OutcomePathError || !strings.Contains(got.Reason, "권한") {
		t.Fatalf("쓰기 권한 없음 = %+v", got)
	}
	secret := filepath.Join(a, "docs", "secret")
	if err := os.WriteFile(secret, []byte("x"), 0o200); err != nil {
		t.Fatal(err)
	}
	if got := CheckPath(cfg, cwd, workDirs, AccessRead, secret); got.Outcome != OutcomePathError || !strings.Contains(got.Reason, "읽기 권한") {
		t.Fatalf("읽기 권한 없음 = %+v", got)
	}
}

// TestLaunchDirsTolerant는 allowedWritePaths를 더하고, 폴더를 못 만들면 경고 후 빼는지 본다.
func TestLaunchDirsTolerant(t *testing.T) {
	cfg, a, b, cwd := setup(t)
	extra := filepath.Join(filepath.Dir(cwd), "shared")
	if err := os.MkdirAll(extra, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg.AllowedWritePaths = []string{extra, filepath.Join(filepath.Dir(cwd), "none")}
	// b의 관리 문서 폴더 자리에 파일이 있으면 그 폴더만 경고하고 나머지는 그대로 연다.
	projects := filepath.Join(config.NotesDir(cfg.StateDir), config.ProjectNotesDirName)
	if err := os.MkdirAll(projects, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projects, "b"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirs, warnings, err := LaunchDirs(cfg, cwd, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{config.NotesDir(cfg.StateDir), a, b, extra}; !reflect.DeepEqual(dirs, want) {
		t.Fatalf("dirs = %v, want %v", dirs, want)
	}
	if len(warnings) != 2 || !strings.Contains(warnings[0], "프로젝트 b의 관리 문서 폴더") || !strings.Contains(warnings[1], "폴더가 없습니다") {
		t.Fatalf("warnings = %v", warnings)
	}
	// allowedWritePaths가 파일이면 없다고 하지 않고 파일이라고 알린다.
	asFile := filepath.Join(filepath.Dir(cwd), "as-file")
	if err := os.WriteFile(asFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileCfg := cfg
	fileCfg.AllowedWritePaths = []string{asFile}
	if _, warnings, _ := LaunchDirs(fileCfg, cwd, false); len(warnings) != 1 || !strings.Contains(warnings[0], "파일입니다") {
		t.Fatalf("파일 allowedWritePaths 경고 = %v", warnings)
	}
	// 없는 프로젝트의 관리 문서 폴더는 만들지 않는다.
	cfg.Projects = append(cfg.Projects, config.Project{ID: "gone", Path: filepath.Join(cwd, "gone")})
	if _, _, err := LaunchDirs(cfg, cwd, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config.ProjectNotesDir(cfg.StateDir, "gone")); err == nil {
		t.Fatal("없는 프로젝트의 관리 문서 폴더를 만듦")
	}
	// 루트가 없는 등록 프로젝트의 경로는 실제 원인(루트 문제)을 사유로 낸다.
	workDirs, _ := WorkDirs(cfg, cwd)
	got := CheckPath(cfg, cwd, workDirs, AccessWrite, filepath.Join(config.ProjectNotesDir(cfg.StateDir, "gone"), "x.md"))
	if !got.OK() {
		t.Fatalf("없는 프로젝트의 관리 문서 쓰기 = %+v", got)
	}
	// 등록 경로가 폴더가 아니면 작업 폴더에 넣지 않고, 사유도 다시 열라는 안내가 아니라 루트 문제를 말한다.
	file := filepath.Join(filepath.Dir(cwd), "file-root")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Projects = append(cfg.Projects, config.Project{ID: "file", Path: file})
	workDirs, _ = WorkDirs(cfg, cwd)
	got = CheckPath(cfg, cwd, workDirs, AccessRead, file)
	if got.Outcome != OutcomeCLI || !strings.Contains(got.Reason, "루트에 문제") || !strings.Contains(got.Reason, "폴더가 아닙니다") {
		t.Fatalf("폴더가 아닌 등록 경로 = %+v", got)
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

func TestResolveTaskResource(t *testing.T) {
	cfg, a, b, cwd := setup(t)
	gen := filepath.Join(b, "generated")
	if err := os.MkdirAll(gen, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg.Projects[1].TaskWritePaths = []string{"generated"}
	wt := filepath.Join(filepath.Dir(cwd), "a-wt", "job")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	ok := []struct{ access, path, project string }{
		{AccessRead, filepath.Join(b, "main.go"), "b"},
		{AccessRead, filepath.Join(a, "docs"), "a"},
		{AccessWrite, gen, "b"},
	}
	for _, c := range ok {
		got, err := ResolveTaskResource(cfg, c.access, c.path, wt, a)
		if err != nil || got.Project != c.project || got.Path != c.path {
			t.Errorf("%s %s = %+v %v", c.access, c.path, got, err)
		}
	}
	bad := []struct{ access, path string }{
		{AccessRead, cwd},                          // 미등록
		{AccessRead, wt},                           // worktree 안
		{AccessWrite, filepath.Join(b, ".git")},    // taskWritePaths 밖
		{AccessWrite, filepath.Join(a, "docs")},    // 이 작업 저장소 안
		{AccessWrite, filepath.Join(b, "main.go")}, // 폴더 아님
		{AccessRead, "relative"},
		{"exec", filepath.Join(b, "main.go")},
	}
	for _, c := range bad {
		if got, err := ResolveTaskResource(cfg, c.access, c.path, wt, a); err == nil {
			t.Errorf("%s %s를 받음: %+v", c.access, c.path, got)
		}
	}
	spaced := filepath.Join(b, "my docs")
	if err := os.MkdirAll(spaced, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTaskResource(cfg, AccessRead, spaced, wt, a); err == nil {
		t.Error("공백이 든 경로를 받음")
	}
	// 심볼릭 링크로 등록 범위 밖을 가리키면 받지 않는다.
	if err := os.Symlink(cwd, filepath.Join(gen, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTaskResource(cfg, AccessWrite, filepath.Join(gen, "escape"), wt, a); err == nil {
		t.Error("링크로 밖을 가리키는 쓰기 경로를 받음")
	}
	// 승인 폴더 자체가 같은 프로젝트 안 다른 폴더(.git 등)를 가리키는 링크면 받지 않는다.
	cfg.Projects[1].TaskWritePaths = []string{"generated", "linked"}
	if err := os.Symlink(filepath.Join(b, ".git"), filepath.Join(b, "linked")); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTaskResource(cfg, AccessWrite, filepath.Join(b, "linked"), wt, a); err == nil || !strings.Contains(err.Error(), "심볼릭 링크") {
		t.Errorf("링크 승인 폴더 = %v", err)
	}
	if _, err := ResolveTaskResource(cfg, AccessWrite, filepath.Join(b, ".git"), wt, a); err == nil || !strings.Contains(err.Error(), "심볼릭 링크") {
		t.Errorf("링크 대상 .git = %v", err)
	}
	// 링크 승인 폴더와 무관한 범위 밖 요청은 "taskWritePaths 밖"이라고 알린다.
	other := filepath.Join(b, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ResolveTaskResource(cfg, AccessWrite, other, wt, a); err == nil || !strings.Contains(err.Error(), "taskWritePaths 밖") {
		t.Errorf("무관한 범위 밖 = %v", err)
	}
	// glob·역슬래시 문자는 읽기 규칙을 넓힐 수 있어 받지 않는다.
	for _, name := range []string{"star*", "q?", "br[a]", "c{d}", `back\slash`} {
		d := filepath.Join(b, name)
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := ResolveTaskResource(cfg, AccessRead, d, wt, a); err == nil {
			t.Errorf("%q를 받음", name)
		}
	}
	if got := ReadRule(filepath.Join(b, "main.go")); got != "Read(/"+filepath.Join(b, "main.go")+")" {
		t.Errorf("파일 규칙 = %s", got)
	}
	if got := ReadRule(b); got != "Read(/"+b+"/**)" {
		t.Errorf("폴더 규칙 = %s", got)
	}
	if ProjectForRepo(cfg, b) != "b" || ProjectForRepo(cfg, cwd) != "" {
		t.Error("ProjectForRepo")
	}
	if SupportsTaskResources(config.CLICursor) || !SupportsTaskResources(config.CLICodex) {
		t.Error("SupportsTaskResources")
	}
}
