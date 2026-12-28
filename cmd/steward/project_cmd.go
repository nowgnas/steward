package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/project"
	"github.com/nowgnas/steward/internal/route"
)

const projectUsage = "사용법: steward project list [--json] | steward project doctor [--cwd <절대 경로>] [--read <경로>]... [--write <경로>]... [--json] | steward project launch-args [--cwd <절대 경로>]"

// 진단에 늘 붙이는 안내. steward는 실행 중인 claude 세션의 작업 폴더를 알 수 없고, claude의 실제 동작은 검증하지 않았다.
const projectCLINote = "CLI 칸은 steward-open으로 지금 설정을 써서 연 관리 세션을 가정합니다(실행 중인 세션의 실제 작업 폴더와 claude의 승인·차단 동작은 확인하지 않음)."

type projectListOutput struct {
	Version  int            `json:"version"`
	Projects []project.Info `json:"projects"`
}

type projectDoctorOutput struct {
	Version  int             `json:"version"`
	Cwd      string          `json:"cwd"`
	WorkDirs []string        `json:"workDirs"`
	Projects []project.Info  `json:"projects"`
	Checks   []project.Check `json:"checks"`
	Blocking int             `json:"blocking"`
	// CLIVerified는 CLI 칸이 실제 claude로 확인한 값인지다. 지금은 늘 false다.
	CLIVerified bool   `json:"cliVerified"`
	Note        string `json:"note"`
}

// pathCheck는 --read·--write로 받은 경로 하나다. 준 순서대로 진단한다.
type pathCheck struct{ access, path string }

type pathCheckList struct {
	access string
	list   *[]pathCheck
}

func (l pathCheckList) String() string { return "" }
func (l pathCheckList) Set(v string) error {
	*l.list = append(*l.list, pathCheck{access: l.access, path: v})
	return nil
}

// runProject는 사용자가 설정 projects로 등록한 프로젝트를 보여 주고(list), 관리 세션이 경로를 읽고 쓸 때 어느 계층에서
// 막히는지 진단하고(doctor), steward-open이 관리 세션 CLI에 더할 작업 폴더를 출력한다(launch-args).
// 등록·권한 변경은 하지 않는다(등록은 사용자가 설정 파일로만 함).
func (a app) runProject(args []string) int {
	if len(args) == 0 {
		return a.usage(projectUsage)
	}
	switch args[0] {
	case "list":
		return a.projectList(args[1:])
	case "doctor":
		return a.projectDoctor(args[1:])
	case "launch-args":
		return a.projectLaunchArgs(args[1:])
	}
	return a.usage("알 수 없는 project 하위 명령입니다: %s\n%s", args[0], projectUsage)
}

func (a app) projectList(args []string) int {
	fs := newFlagSet("project list")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("project list는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	infos := project.List(cfg)
	if *asJSON {
		return a.writeJSON(projectListOutput{Version: route.OutputVersion, Projects: infos})
	}
	if len(infos) == 0 {
		fmt.Fprintln(a.stdout, "등록된 프로젝트가 없습니다. 사용자가 설정 파일의 projects에 {\"id\", \"path\"}로 등록합니다(관리 세션은 등록할 수 없음).")
		return exitOK
	}
	fmt.Fprintln(a.stdout, "등록된 프로젝트")
	for _, i := range infos {
		fmt.Fprintf(a.stdout, "  %s  %s  %s\n", i.ID, i.Path, infoState(i))
		fmt.Fprintf(a.stdout, "      관리 문서: %s\n", i.NotesDir)
	}
	return exitOK
}

func infoState(i project.Info) string {
	switch {
	case i.Blocking():
		return "문제: " + project.ProblemText(i.Problem)
	case i.Warning == project.WarnNotGit:
		return "경고: 루트에 .git이 없습니다"
	default:
		return "git 저장소"
	}
}

// projectDoctor는 등록부와, --read·--write로 준 경로마다 steward hook 판정·CLI 작업 폴더 포함 여부·경로 오류를
// 나눠 보여 준다. 아무것도 만들거나 고치지 않는다. 막는 항목이 있으면 종료 코드 5.
func (a app) projectDoctor(args []string) int {
	fs := newFlagSet("project doctor")
	asJSON := fs.Bool("json", false, "")
	cwdFlag := fs.String("cwd", "", "")
	var paths []pathCheck
	fs.Var(pathCheckList{access: project.AccessRead, list: &paths}, "read", "")
	fs.Var(pathCheckList{access: project.AccessWrite, list: &paths}, "write", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("project doctor는 위치 인자를 받지 않습니다: %s\n%s", strings.Join(rest, " "), projectUsage)
	}
	cwd, code := a.projectCwd(*cwdFlag)
	if code != exitOK {
		return code
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	workDirs, err := project.WorkDirs(cfg, cwd)
	if err != nil {
		return a.fail(err)
	}
	out := projectDoctorOutput{Version: route.OutputVersion, Cwd: cwd, WorkDirs: workDirs, Projects: project.List(cfg), Checks: []project.Check{}, Note: projectCLINote}
	for _, p := range paths {
		out.Checks = append(out.Checks, project.CheckPath(cfg, cwd, workDirs, p.access, p.path))
	}
	for _, i := range out.Projects {
		if i.Blocking() {
			out.Blocking++
		}
	}
	for _, c := range out.Checks {
		if !c.OK() {
			out.Blocking++
		}
	}
	code = exitOK
	if out.Blocking > 0 {
		code = exitCheckFail
	}
	if *asJSON {
		if c := a.writeJSON(out); c != exitOK {
			return c
		}
		return code
	}
	a.printProjectDoctor(out)
	return code
}

func (a app) printProjectDoctor(out projectDoctorOutput) {
	w := a.stdout
	fmt.Fprintf(w, "실행 위치: %s\n", out.Cwd)
	if len(out.Projects) == 0 {
		fmt.Fprintln(w, "등록된 프로젝트: 없음(기존 동작: 관리 세션 CLI 작업 폴더는 실행 위치뿐)")
	} else {
		fmt.Fprintln(w, "등록된 프로젝트:")
		for _, i := range out.Projects {
			fmt.Fprintf(w, "  %s  %s  %s\n", i.ID, i.Path, infoState(i))
		}
	}
	fmt.Fprintln(w, "CLI 작업 폴더(steward-open 기준):")
	for _, d := range out.WorkDirs {
		fmt.Fprintf(w, "  %s\n", d)
	}
	if len(out.Checks) > 0 {
		fmt.Fprintln(w, "경로 진단:")
		for _, c := range out.Checks {
			mark := "통과"
			switch c.Outcome {
			case project.OutcomeSteward:
				mark = "steward 정책"
			case project.OutcomeCLI:
				mark = "CLI 접근 제한"
			case project.OutcomePathError:
				mark = "경로 오류"
			}
			access := "읽기"
			if c.Access == project.AccessWrite {
				access = "쓰기"
			}
			where := c.Scope
			if where == "" {
				where = "미등록"
			}
			fmt.Fprintf(w, "  [%s] %s %s (%s): %s\n", mark, access, c.Path, where, c.Reason)
		}
	}
	fmt.Fprintf(w, "참고: %s\n", out.Note)
	if out.Blocking > 0 {
		fmt.Fprintf(w, "막는 항목 %d개\n", out.Blocking)
	}
}

// projectLaunchArgs는 cwd에서 여는 관리 세션 CLI에 더할 `--add-dir <폴더>`를 인자마다 NUL로 끝내 출력한다.
// 등록된 프로젝트가 없으면 아무것도 출력하지 않는다(기존 동작). 메모 폴더와 프로젝트별 관리 산출물 폴더는 만든다.
// 없는 프로젝트 루트는 stderr 경고 한 줄을 남기고 뺀다.
func (a app) projectLaunchArgs(args []string) int {
	fs := newFlagSet("project launch-args")
	cwdFlag := fs.String("cwd", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("project launch-args는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	cwd, code := a.projectCwd(*cwdFlag)
	if code != exitOK {
		return code
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	dirs, warnings, err := project.LaunchDirs(cfg, cwd, true)
	if err != nil {
		return a.fail(err)
	}
	for _, w := range warnings {
		fmt.Fprintln(a.stderr, "steward: 경고: "+w)
	}
	for _, d := range dirs {
		fmt.Fprintf(a.stdout, "--add-dir\x00%s\x00", d)
	}
	return exitOK
}

// projectCwd는 --cwd(없으면 현재 폴더)를 절대 경로로 돌려준다.
func (a app) projectCwd(flagValue string) (string, int) {
	if flagValue == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", a.fail(fmt.Errorf("현재 폴더를 알 수 없습니다: %w", err))
		}
		return wd, exitOK
	}
	// --cwd=~/x처럼 셸이 ~를 풀지 않은 값도 받는다.
	p, err := config.ExpandHome(flagValue)
	if err != nil {
		return "", a.fail(err)
	}
	if !filepath.IsAbs(p) {
		return "", a.usage("--cwd는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", flagValue)
	}
	return filepath.Clean(p), exitOK
}
