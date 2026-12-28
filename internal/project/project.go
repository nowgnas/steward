// Package project는 사용자가 설정 projects로 등록한 프로젝트를 관리 세션 실행과 진단에 연결한다.
//
// 관리 세션의 접근은 두 계층이 따로 정한다. steward hook(pre-tool-use)은 읽기 도구를 모두 허용하고 쓰기는
// 메모 폴더와 allowedWritePaths에만 허용한다. 그 밖의 경로를 읽고 쓰려면 CLI(claude) 자신의 작업 폴더 제한도
// 통과해야 한다. 이 패키지는 hook의 허용을 넓히지 않고, 등록된 프로젝트 루트와 메모 폴더를 CLI 작업 폴더로
// 더할 목록(LaunchDirs)과, 경로가 어느 계층에서 막히는지 나누는 진단(Check)만 만든다.
package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/hook"
)

// 등록 항목의 상태.
const (
	ProblemMissing = "missing" // 경로가 없음(막음)
	ProblemNotDir  = "not_dir" // 폴더가 아님(막음)
	ProblemError   = "error"   // 확인할 수 없음(막음)
	WarnNotGit     = "not_git" // 루트에 .git이 없음(경고만)
)

// Info는 등록된 프로젝트 하나의 현재 상태다(`project list --json`의 한 항목).
type Info struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	NotesDir string `json:"notesDir"`
	Exists   bool   `json:"exists"`
	Git      bool   `json:"git"`
	// Problem은 막는 문제(missing·not_dir·error)이고, Warning은 경고(not_git)다.
	Problem string `json:"problem,omitempty"`
	Warning string `json:"warning,omitempty"`
}

// Blocking은 이 항목 때문에 관리 세션 작업 폴더에 넣지 못하는지 돌려준다.
func (i Info) Blocking() bool { return i.Problem != "" }

// List는 등록된 프로젝트를 설정 순서대로 확인한다. 아무것도 만들거나 고치지 않는다.
func List(cfg config.Config) []Info {
	out := make([]Info, 0, len(cfg.Projects))
	for _, p := range cfg.Projects {
		info := Info{ID: p.ID, Path: p.Path, NotesDir: config.ProjectNotesDir(cfg.StateDir, p.ID)}
		st, err := os.Stat(p.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			info.Problem = ProblemMissing
		case err != nil:
			info.Problem = ProblemError
		case !st.IsDir():
			info.Problem = ProblemNotDir
		default:
			info.Exists = true
			if _, err := os.Lstat(filepath.Join(p.Path, ".git")); err == nil {
				info.Git = true
			} else {
				info.Warning = WarnNotGit
			}
		}
		out = append(out, info)
	}
	return out
}

// LaunchDirs는 cwd에서 여는 관리 세션의 CLI 작업 폴더에 더할 폴더(심볼릭 링크를 푼 절대 경로)를 돌려준다.
// 등록된 프로젝트가 없으면 아무것도 돌려주지 않는다(기존 동작 유지). 있으면 메모 폴더, 있는 프로젝트 루트,
// 있는 allowedWritePaths 폴더(hook이 이미 쓰기를 허용한 곳)를 돌려주되, cwd와 같거나 그 아래인 폴더는 이미
// 작업 폴더라 뺀다. 없는 루트·폴더는 경고로 남기고 뺀다.
// create가 true면 메모 폴더와 있는 프로젝트의 관리 산출물 폴더를 만든다(--add-dir은 있는 폴더만 받음).
// 만들지 못하면 경고로 남기고 그 폴더만 뺀다(관리 세션은 그대로 연다).
func LaunchDirs(cfg config.Config, cwd string, create bool) (dirs, warnings []string, err error) {
	if len(cfg.Projects) == 0 {
		return nil, nil, nil
	}
	if !filepath.IsAbs(cwd) {
		return nil, nil, fmt.Errorf("작업 위치는 절대 경로여야 합니다: %q", cwd)
	}
	infos := List(cfg)
	notes := config.NotesDir(cfg.StateDir)
	notesOK := true
	if create {
		if err := os.MkdirAll(notes, 0o700); err != nil {
			notesOK = false
			warnings = append(warnings, fmt.Sprintf("메모 폴더(%s)를 만들지 못해 작업 폴더에 넣지 않았습니다: %v", notes, err))
		}
		for _, info := range infos {
			if info.Blocking() || !notesOK {
				continue
			}
			if err := os.MkdirAll(info.NotesDir, 0o700); err != nil {
				warnings = append(warnings, fmt.Sprintf("프로젝트 %s의 관리 문서 폴더(%s)를 만들지 못했습니다: %v", info.ID, info.NotesDir, err))
			}
		}
	}
	base := resolve(cwd)
	seen := map[string]bool{}
	add := func(d string) {
		if within(base, d) || seen[d] {
			return
		}
		seen[d] = true
		dirs = append(dirs, d)
	}
	if notesOK {
		add(resolve(notes))
	}
	for _, info := range infos {
		if info.Blocking() {
			warnings = append(warnings, fmt.Sprintf("프로젝트 %s(%s)를 작업 폴더에 넣지 않았습니다: %s", info.ID, info.Path, problemText(info.Problem)))
			continue
		}
		add(resolve(info.Path))
	}
	for _, w := range cfg.AllowedWritePaths {
		if problem := dirState(w); problem != "" {
			warnings = append(warnings, fmt.Sprintf("allowedWritePaths(%s)를 작업 폴더에 넣지 않았습니다: %s", w, problem))
			continue
		}
		add(resolve(w))
	}
	return dirs, warnings, nil
}

// 진단 결과.
const (
	OutcomeOK        = "ok"
	OutcomeSteward   = "steward_policy" // steward hook이 막음
	OutcomeCLI       = "cli_access"     // CLI 작업 폴더 밖이라 claude가 승인을 묻거나 막음(미검증)
	OutcomePathError = "path_error"     // 경로·파일 오류
)

// 접근 종류.
const (
	AccessRead  = "read"
	AccessWrite = "write"
)

// Check는 경로 하나에 대한 진단이다.
type Check struct {
	Access   string `json:"access"`
	Path     string `json:"path"`
	Resolved string `json:"resolved,omitempty"`
	// Scope는 경로가 속한 곳이다: project:<id>, notes, allowedWritePaths, cwd, 빈 값(미등록).
	Scope string `json:"scope,omitempty"`
	// Steward는 steward hook 판정(allow·deny), CLI는 작업 폴더 안인지(inside·outside)다. 경로 오류면 비어 있다.
	Steward string `json:"steward,omitempty"`
	CLI     string `json:"cli,omitempty"`
	Outcome string `json:"outcome"`
	Reason  string `json:"reason"`
}

// OK는 막는 것이 없는지 돌려준다.
func (c Check) OK() bool { return c.Outcome == OutcomeOK }

// WorkDirs는 steward-open으로 cwd에서 연 관리 세션의 CLI 작업 폴더(실행 위치 + LaunchDirs)를 돌려준다.
// 폴더를 만들지 않는다.
func WorkDirs(cfg config.Config, cwd string) ([]string, error) {
	extra, _, err := LaunchDirs(cfg, cwd, false)
	if err != nil {
		return nil, err
	}
	if len(extra) == 0 && !filepath.IsAbs(cwd) {
		return nil, fmt.Errorf("작업 위치는 절대 경로여야 합니다: %q", cwd)
	}
	return append([]string{resolve(cwd)}, extra...), nil
}

// CheckPath는 관리 세션이 cwd에서 경로 p를 access(read·write)로 다룰 때 어느 계층에서 막히는지 나눈다.
// workDirs는 WorkDirs의 결과다. 아무것도 만들거나 고치지 않는다.
func CheckPath(cfg config.Config, cwd string, workDirs []string, access, p string) Check {
	c := Check{Access: access, Path: p}
	fail := func(reason string) Check {
		c.Outcome, c.Reason = OutcomePathError, reason
		return c
	}
	if p == "" {
		return fail("경로가 비어 있습니다")
	}
	if hasDotDot(p) {
		return fail("경로에 ..가 있습니다(hook과 같이 받지 않음). 절대 경로로 다시 확인하세요")
	}
	abs, err := config.ExpandHome(p)
	if err != nil {
		return fail(err.Error())
	}
	if strings.HasPrefix(abs, "~") {
		return fail("~사용자 형식은 풀지 않습니다. 절대 경로로 다시 확인하세요")
	}
	if !filepath.IsAbs(abs) {
		if !filepath.IsAbs(cwd) {
			return fail("상대 경로인데 작업 위치가 절대 경로가 아닙니다")
		}
		abs = filepath.Join(cwd, abs)
	}
	resolved, err := canonical(abs)
	if err != nil {
		return fail("경로를 확인하지 못했습니다: " + err.Error())
	}
	c.Resolved = resolved
	if reason := fileProblem(access, resolved); reason != "" {
		return fail(reason)
	}
	c.Scope = scope(cfg, cwd, resolved)
	inside := false
	for _, d := range workDirs {
		if within(d, resolved) {
			inside = true
			break
		}
	}
	c.CLI = "outside"
	if inside {
		c.CLI = "inside"
	}
	// steward hook은 읽기 도구(Read·Grep·Glob 등)를 경로와 관계없이 허용한다.
	c.Steward = "allow"
	if access == AccessWrite && !hook.WriteAllowed(cfg, cwd, abs) {
		c.Steward = "deny"
	}
	switch {
	case c.Steward == "deny":
		c.Outcome = OutcomeSteward
		c.Reason = writeDenyReason(cfg, c.Scope)
	case !inside:
		c.Outcome = OutcomeCLI
		c.Reason = cliReason(cfg, c.Scope, c.Resolved)
	default:
		c.Outcome = OutcomeOK
		c.Reason = "steward hook 허용, CLI 작업 폴더 안"
	}
	return c
}

func writeDenyReason(cfg config.Config, scope string) string {
	if id, ok := strings.CutPrefix(scope, "project:"); ok {
		return fmt.Sprintf("steward hook이 막습니다: 프로젝트 안 직접 수정은 worktree의 워커에 맡기고, 관리 문서는 %s에 쓰세요", config.ProjectNotesDir(cfg.StateDir, id))
	}
	return "steward hook이 막습니다: 관리 세션은 메모 폴더(notes/)와 allowedWritePaths 아래에만 씁니다(.git·.. 경로 포함 안 됨)"
}

func cliReason(cfg config.Config, scope, resolved string) string {
	if id, ok := strings.CutPrefix(scope, "project:"); ok {
		for _, info := range List(cfg) {
			if info.ID == id && info.Blocking() {
				return fmt.Sprintf("등록된 프로젝트 %s의 루트에 문제가 있어(%s) 작업 폴더에 넣지 않습니다. 설정 projects의 경로를 확인하세요", id, problemText(info.Problem))
			}
		}
	}
	if len(cfg.Projects) == 0 && scope != "cwd" {
		return "등록된 프로젝트가 없으면 steward-open이 작업 폴더를 더하지 않습니다(기존 동작): claude가 승인을 묻거나 막습니다. 계속 쓸 저장소면 사용자가 설정 projects에 등록한 뒤 관리 세션을 다시 여세요"
	}
	switch scope {
	case "":
		return "CLI 작업 폴더 밖이고 등록된 프로젝트도 아닙니다: claude가 승인을 묻거나 막습니다. 계속 쓸 저장소면 사용자가 설정 projects에 등록한 뒤 steward-open으로 관리 세션을 다시 여세요"
	case scopeWritePath:
		for _, w := range cfg.AllowedWritePaths {
			if problem := dirState(w); problem != "" && within(resolve(w), resolved) {
				return fmt.Sprintf("allowedWritePaths(%s)를 작업 폴더에 넣지 않았습니다(%s): 폴더를 고친 뒤 steward-open으로 관리 세션을 다시 여세요", w, problem)
			}
		}
	}
	return "steward hook은 허용하지만 이 관리 세션의 CLI 작업 폴더 밖입니다: steward-open으로 관리 세션을 다시 여세요(claude 동작은 미검증)"
}

// dirState는 폴더 p를 작업 폴더에 넣을 수 없는 이유다(없음·폴더 아님·확인 불가). 넣을 수 있으면 빈 값이다.
func dirState(p string) string {
	st, err := os.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "폴더가 없습니다"
	case err != nil:
		return "확인하지 못했습니다: " + err.Error()
	case !st.IsDir():
		return "폴더가 아니라 파일입니다"
	}
	return ""
}

// fileProblem은 읽기·쓰기 대상의 파일 문제(없음, 권한, 종류)를 사람이 읽는 사유로 돌려준다. 문제가 없으면 빈 값이다.
// 읽기는 대상이 있고 읽을 수 있어야 한다. 쓰기는 대상이 폴더가 아니고, 있는 가장 가까운 상위가 폴더이며 쓸 수 있어야 한다
// (대상이 이미 있으면 대상 자체에 쓸 수 있어야 함).
func fileProblem(access, resolved string) string {
	st, err := os.Stat(resolved)
	if access == AccessRead {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "파일·폴더가 없습니다"
		case err != nil:
			return "파일을 확인하지 못했습니다: " + err.Error()
		case !accessible(resolved, readMode(st)):
			return "읽기 권한이 없습니다(폴더면 들어가기 권한 포함)"
		}
		return ""
	}
	if err == nil {
		if st.IsDir() {
			return "쓰기 대상이 폴더입니다. 파일 경로로 다시 확인하세요"
		}
		if !accessible(resolved, accessWrite) {
			return "이 파일에 쓰기 권한이 없습니다"
		}
		return ""
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return "파일을 확인하지 못했습니다: " + err.Error()
	}
	parent := filepath.Dir(resolved)
	for {
		pst, err := os.Stat(parent)
		if err == nil {
			if !pst.IsDir() {
				return fmt.Sprintf("상위 경로(%s)가 폴더가 아닙니다", parent)
			}
			// 새 파일을 만들려면 상위 폴더에 쓰기와 들어가기(x) 권한이 모두 있어야 한다.
			if !accessible(parent, accessWrite|accessExec) {
				return fmt.Sprintf("상위 폴더(%s)에 쓰기·들어가기 권한이 없습니다", parent)
			}
			return ""
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "상위 폴더를 확인하지 못했습니다: " + err.Error()
		}
		next := filepath.Dir(parent)
		if next == parent {
			return "상위 폴더가 없습니다"
		}
		parent = next
	}
}

// scopeWritePath는 allowedWritePaths 폴더 안이라는 scope 값이다.
const scopeWritePath = "allowedWritePaths"

// scope는 경로가 속한 곳을 돌려준다. 등록된 프로젝트가 가장 먼저다.
func scope(cfg config.Config, cwd, resolved string) string {
	for _, p := range cfg.Projects {
		if within(resolve(p.Path), resolved) {
			return "project:" + p.ID
		}
	}
	if within(resolve(config.NotesDir(cfg.StateDir)), resolved) {
		return "notes"
	}
	for _, w := range cfg.AllowedWritePaths {
		if within(resolve(w), resolved) {
			return scopeWritePath
		}
	}
	if filepath.IsAbs(cwd) && within(resolve(cwd), resolved) {
		return "cwd"
	}
	return ""
}

func problemText(p string) string {
	switch p {
	case ProblemMissing:
		return "경로가 없습니다"
	case ProblemNotDir:
		return "폴더가 아닙니다"
	default:
		return "확인하지 못했습니다"
	}
}

// ProblemText는 사람이 읽는 문제 설명이다.
func ProblemText(p string) string { return problemText(p) }

func hasDotDot(p string) bool {
	for _, c := range strings.Split(filepath.ToSlash(p), "/") {
		if c == ".." {
			return true
		}
	}
	return false
}

// resolve는 경로의 심볼릭 링크를 풀 수 있는 만큼 푼다(실패하면 정리한 경로).
func resolve(p string) string {
	if r, err := canonical(p); err == nil {
		return r
	}
	return filepath.Clean(p)
}

// canonical은 존재하는 가장 깊은 상위 폴더의 심볼릭 링크를 풀고 남은 경로를 붙인다(hook과 같은 방식).
func canonical(p string) (string, error) {
	p = filepath.Clean(p)
	existing := p
	var rest []string
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", err
		}
		rest = append(rest, filepath.Base(existing))
		existing = parent
	}
	r, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", err
	}
	for i := len(rest) - 1; i >= 0; i-- {
		r = filepath.Join(r, rest[i])
	}
	return r, nil
}

// within은 p가 root와 같거나 그 아래인지 경로 단위로 본다.
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
