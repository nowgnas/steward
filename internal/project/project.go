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
// 등록된 프로젝트가 없으면 아무것도 돌려주지 않는다(기존 동작 유지). 있으면 메모 폴더와 있는 프로젝트 루트를
// 돌려주되, cwd와 같거나 그 아래인 폴더는 이미 작업 폴더라 뺀다. 없는 루트는 경고로 남기고 뺀다.
// create가 true면 메모 폴더와 프로젝트별 관리 산출물 폴더를 만든다(--add-dir은 있는 폴더만 받음).
func LaunchDirs(cfg config.Config, cwd string, create bool) (dirs, warnings []string, err error) {
	if len(cfg.Projects) == 0 {
		return nil, nil, nil
	}
	if !filepath.IsAbs(cwd) {
		return nil, nil, fmt.Errorf("작업 위치는 절대 경로여야 합니다: %q", cwd)
	}
	if create {
		for _, p := range cfg.Projects {
			if err := os.MkdirAll(config.ProjectNotesDir(cfg.StateDir, p.ID), 0o700); err != nil {
				return nil, nil, fmt.Errorf("관리 산출물 폴더를 만들지 못했습니다: %w", err)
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
	add(resolve(config.NotesDir(cfg.StateDir)))
	for _, info := range List(cfg) {
		if info.Blocking() {
			warnings = append(warnings, fmt.Sprintf("프로젝트 %s(%s)를 작업 폴더에 넣지 않았습니다: %s", info.ID, info.Path, problemText(info.Problem)))
			continue
		}
		add(resolve(info.Path))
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
	// Scope는 경로가 속한 곳이다: project:<id>, notes, cwd, 빈 값(미등록).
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
	abs := p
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
	if access == AccessRead {
		if _, err := os.Stat(resolved); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fail("파일·폴더가 없습니다")
			}
			return fail("파일을 확인하지 못했습니다: " + err.Error())
		}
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
	if access == AccessWrite && !hook.WriteAllowed(cfg, cwd, p) {
		c.Steward = "deny"
	}
	switch {
	case c.Steward == "deny":
		c.Outcome = OutcomeSteward
		c.Reason = writeDenyReason(cfg, c.Scope)
	case !inside:
		c.Outcome = OutcomeCLI
		c.Reason = cliReason(c.Scope)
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

func cliReason(scope string) string {
	if scope == "" {
		return "CLI 작업 폴더 밖이고 등록된 프로젝트도 아닙니다: claude가 승인을 묻거나 막습니다. 계속 쓸 곳이면 사용자가 설정 projects에 등록한 뒤 steward-open으로 관리 세션을 다시 여세요"
	}
	return "steward hook은 허용하지만 이 관리 세션의 CLI 작업 폴더 밖입니다: 등록 뒤 steward-open으로 관리 세션을 다시 여세요(claude 동작은 미검증)"
}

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
