package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/project"
)

// projectSetup은 서로 다른 경로의 테스트 저장소 A·B와 어느 저장소도 아닌 실행 위치를 만들고 설정 projects에 등록한다.
func projectSetup(t *testing.T) (a, b, cwd string) {
	t.Helper()
	isolate(t)
	home := os.Getenv("HOME")
	a = filepath.Join(home, "src", "repo-a")
	b = filepath.Join(home, "work", "repo-b")
	cwd = filepath.Join(home, "elsewhere")
	for _, d := range []string{filepath.Join(a, ".git"), filepath.Join(b, ".git"), cwd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(a, "README.md"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, "config.json")
	body := `{"projects": [{"id": "a", "path": "~/src/repo-a"}, {"id": "b", "path": "` + b + `"}]}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfgPath)
	return a, b, cwd
}

func TestProjectList(t *testing.T) {
	a, _, _ := projectSetup(t)
	code, out, stderr := runApp("", "project", "list")
	if code != exitOK || !strings.Contains(out, "a  "+a+"  git 저장소") || !strings.Contains(out, filepath.Join("notes", "_projects", "a")) {
		t.Fatalf("list = %d %s %s", code, out, stderr)
	}
	code, out, _ = runApp("", "project", "list", "--json")
	var got projectListOutput
	if code != exitOK || json.Unmarshal([]byte(out), &got) != nil || got.Version == 0 || len(got.Projects) != 2 || got.Projects[1].ID != "b" {
		t.Fatalf("list --json = %d %s", code, out)
	}
	// 등록이 없으면 등록 방법을 안내한다(관리 세션은 등록하지 못함).
	isolate(t)
	if code, out, _ := runApp("", "project", "list"); code != exitOK || !strings.Contains(out, "등록된 프로젝트가 없습니다") {
		t.Fatalf("등록 없음 = %d %s", code, out)
	}
	if code, _, _ := runApp("", "project", "list", "x"); code != exitUsage {
		t.Fatalf("위치 인자 = %d", code)
	}
	if code, _, _ := runApp("", "project"); code != exitUsage {
		t.Fatalf("하위 명령 없음 = %d", code)
	}
	if code, _, _ := runApp("", "project", "add"); code != exitUsage {
		t.Fatalf("등록 명령은 없어야 함 = %d", code)
	}
}

func TestProjectLaunchArgs(t *testing.T) {
	a, b, cwd := projectSetup(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	code, out, stderr := runApp("", "project", "launch-args", "--cwd", cwd)
	want := "--add-dir\x00" + filepath.Join(stateDir, "notes") + "\x00--add-dir\x00" + a + "\x00--add-dir\x00" + b + "\x00"
	if code != exitOK || out != want || stderr != "" {
		t.Fatalf("launch-args = %d %q %s\nwant %q", code, out, stderr, want)
	}
	if st, err := os.Stat(filepath.Join(stateDir, "notes", "_projects", "b")); err != nil || !st.IsDir() {
		t.Fatalf("관리 산출물 폴더를 만들지 않음: %v", err)
	}
	// 없는 프로젝트는 경고 후 뺀다.
	if err := os.RemoveAll(b); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = runApp("", "project", "launch-args", "--cwd", a)
	if code != exitOK || out != "--add-dir\x00"+filepath.Join(stateDir, "notes")+"\x00" || !strings.Contains(stderr, "프로젝트 b") {
		t.Fatalf("없는 프로젝트 = %d %q %s", code, out, stderr)
	}
	if code, _, _ := runApp("", "project", "launch-args", "--cwd", "rel"); code != exitUsage {
		t.Fatalf("상대 --cwd = %d", code)
	}
	// 등록이 없으면 출력도, 만드는 폴더도 없다(기존 관리 세션 명령 그대로).
	isolate(t)
	if code, out, stderr := runApp("", "project", "launch-args", "--cwd", cwd); code != exitOK || out != "" || stderr != "" {
		t.Fatalf("등록 없음 = %d %q %s", code, out, stderr)
	}
	if _, err := os.Stat(os.Getenv("STEWARD_STATE_DIR")); err == nil {
		t.Fatal("등록이 없는데 상태 폴더를 만듦")
	}
	// 설정 오류는 실행 오류다(steward-open이 탭을 열지 않음).
	cfgPath := filepath.Join(os.Getenv("HOME"), "bad.json")
	if err := os.WriteFile(cfgPath, []byte(`{"projects": [{"id": "A", "path": "/x"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfgPath)
	if code, _, stderr := runApp("", "project", "launch-args", "--cwd", cwd); code != exitError || !strings.Contains(stderr, "projects[0].id") {
		t.Fatalf("설정 오류 = %d %s", code, stderr)
	}
}

func TestProjectDoctor(t *testing.T) {
	a, b, cwd := projectSetup(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	plan := filepath.Join(stateDir, "notes", "_projects", "a", "plan.md")
	// 정상 업무: A·B 밖에서 연 관리 세션이 A·B를 읽고 A의 관리 문서를 쓴다.
	code, out, stderr := runApp("", "project", "doctor", "--cwd", cwd, "--read", filepath.Join(a, "README.md"), "--read", b, "--write", plan)
	if code != exitOK || strings.Count(out, "[통과]") != 3 || !strings.Contains(out, "steward-open") {
		t.Fatalf("정상 = %d %s %s", code, out, stderr)
	}
	// 셸이 ~를 풀지 않는 --opt=~/... 형태도 홈 기준으로 푼다.
	code, out, stderr = runApp("", "project", "doctor", "--cwd=~/elsewhere", "--read=~/src/repo-a/README.md", "--json")
	var tilde projectDoctorOutput
	if code != exitOK || json.Unmarshal([]byte(out), &tilde) != nil || tilde.Cwd != cwd || !tilde.Checks[0].OK() || tilde.Checks[0].Scope != "project:a" {
		t.Fatalf("~ 경로 = %d %s %s", code, out, stderr)
	}
	// 경계: 프로젝트 안 직접 수정(hook), 미등록 경로 읽기(CLI), 없는 파일(경로).
	outside := filepath.Join(os.Getenv("HOME"), "secret")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runApp("", "project", "doctor", "--cwd", cwd, "--write", filepath.Join(a, "README.md"), "--read", outside, "--read", filepath.Join(b, "nope"), "--json")
	var got projectDoctorOutput
	if code != exitCheckFail || json.Unmarshal([]byte(out), &got) != nil {
		t.Fatalf("경계 = %d %s", code, out)
	}
	outcomes := []string{}
	for _, c := range got.Checks {
		outcomes = append(outcomes, c.Outcome)
	}
	if strings.Join(outcomes, ",") != project.OutcomeSteward+","+project.OutcomeCLI+","+project.OutcomePathError ||
		got.Blocking != 3 || got.CLIVerified || len(got.WorkDirs) != 4 || got.WorkDirs[0] != cwd {
		t.Fatalf("경계 json = %+v", got)
	}
	// 사람이 읽는 출력은 계층 이름을 보여 준다.
	_, out, _ = runApp("", "project", "doctor", "--cwd", cwd, "--write", filepath.Join(a, "README.md"), "--read", outside, "--read", filepath.Join(b, "nope"))
	for _, w := range []string{"[steward 정책] 쓰기", "[CLI 접근 제한] 읽기", "(미등록)", "[경로 오류] 읽기", "막는 항목 3개"} {
		if !strings.Contains(out, w) {
			t.Errorf("출력에 %q 없음:\n%s", w, out)
		}
	}
	// 없는 프로젝트 루트는 막는 항목이다.
	if err := os.RemoveAll(b); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := runApp("", "project", "doctor", "--cwd", cwd); code != exitCheckFail || !strings.Contains(out, "경로가 없습니다") {
		t.Fatalf("없는 프로젝트 = %d %s", code, out)
	}
	// 진단은 아무것도 만들지 않는다.
	if _, err := os.Stat(filepath.Join(stateDir, "notes")); err == nil {
		t.Fatal("doctor가 메모 폴더를 만듦")
	}
	if code, _, _ := runApp("", "project", "doctor", "x"); code != exitUsage {
		t.Fatalf("위치 인자 = %d", code)
	}
	// 등록이 없으면 기존 동작(작업 폴더는 실행 위치뿐)을 보여 준다.
	isolate(t)
	if code, out, _ := runApp("", "project", "doctor", "--cwd", cwd, "--read", cwd); code != exitOK || !strings.Contains(out, "등록된 프로젝트: 없음") {
		t.Fatalf("등록 없음 = %d %s", code, out)
	}
}
