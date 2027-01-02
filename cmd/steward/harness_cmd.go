package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/harness"
	"github.com/nowgnas/steward/internal/route"
)

const harnessUsage = "사용법: steward harness check [--file <경로>]... [--json]"

// maxHarnessFile은 harness check가 읽는 파일 하나의 최대 크기다.
const maxHarnessFile = 4 << 20

// commandSpec은 harness check가 문서의 steward 명령을 대조하는 명령 표다. 명령·하위 명령·플래그를 바꾸면 여기도
// 바꾼다(TestHarnessSpecMatchesFlagSets가 실제 플래그 정의와 다르면 실패한다).
var commandSpec = harness.Spec{
	"hook": {NeedsSub: true, Subs: map[string]harness.Command{
		"pre-tool-use": {}, "session-touch": {}, "codex-session": {},
	}},
	"route": {
		Flags: []string{"task", "impl", "table", "markdown", "json", "live"},
		Subs:  map[string]harness.Command{"report": {Flags: []string{"cli", "status", "reset", "json"}}},
	},
	"wt": {NeedsSub: true, Subs: map[string]harness.Command{
		"create": {Flags: wtFlags}, "list": {Flags: wtFlags}, "clean": {Flags: wtFlags},
	}},
	"worker": {NeedsSub: true, Subs: map[string]harness.Command{
		"run":       {Flags: []string{"cli", "dir", "stdin", "writable-dirs", "git-dirs", "slug"}},
		"start":     {Flags: []string{"prompt-file", "mode", "terminal", "base-from", "dry-run"}},
		"add":       {Flags: []string{"cli", "worktree", "session", "model", "effort", "json", "read", "write"}},
		"update":    {Flags: []string{"status", "session", "model", "effort", "force", "json"}},
		"intervene": {Flags: []string{"kind", "note"}},
		"feedback":  {Flags: []string{"kind", "category", "repo", "json"}},
		"list":      {Flags: []string{"json"}},
		"stale":     {Flags: []string{"idle", "json"}},
		"remove":    {Flags: []string{"force"}},
		"doctor":    {Flags: []string{"json", "write", "net", "port", "cmd"}},
	}},
	"review": {NeedsSub: true, Subs: map[string]harness.Command{
		"record":  {Flags: []string{"slug", "cli", "model", "json", "new"}},
		"check":   {Flags: []string{"slug", "cli", "model", "json"}},
		"format":  {Flags: []string{"file", "json", "slug"}},
		"dismiss": {Flags: []string{"slug", "reason", "json"}},
		"risk":    {Flags: []string{"slug", "json"}},
	}},
	"handoff": {NeedsSub: true, Subs: map[string]harness.Command{"check": {Flags: []string{"json"}}}},
	"task":    {NeedsSub: true, Subs: map[string]harness.Command{"check": {Flags: []string{"json"}}}},
	"harness": {NeedsSub: true, Subs: map[string]harness.Command{"check": {Flags: []string{"file", "json"}}}},
	"report":  {Flags: []string{"since", "from", "to", "json"}},
	"retro":   {Flags: []string{"since", "from", "to", "min-count", "output", "json", "include-transcripts", "dry-run", "create-pr", "repo", "patch"}},
	"status":  {Flags: []string{"watch", "w", "interval", "compact", "json", "no-color", "repo", "events", "width", "all"}},
	"repos":   {Flags: []string{"json", "limit"}},
	"project": {NeedsSub: true, Subs: map[string]harness.Command{
		"list": {Flags: []string{"json"}}, "doctor": {Flags: []string{"json", "cwd", "read", "write"}}, "launch-args": {Flags: []string{"cwd"}},
	}},
	"git": {PassThrough: true},
	"terminal": {NeedsSub: true, Subs: map[string]harness.Command{
		"list": {}, "launcher": {Flags: []string{"terminal", "title", "dir"}},
	}},
	"version": {},
	"help":    {},
}

var wtFlags = []string{"repo", "project", "base", "base-from", "branch", "json", "dry-run", "apply", "include-fresh", "keep-artifacts", "discard-ignored"}

// harnessFile은 점검 대상 파일 하나다.
type harnessFile struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"` // skill·local_rules·config·file
	Checked bool   `json:"checked"`
	// Skipped는 읽지 않은 이유다(기본 대상이 없음 등).
	Skipped string `json:"skipped,omitempty"`
}

type harnessOutput struct {
	Version  int               `json:"version"`
	Files    []harnessFile     `json:"files"`
	Findings []harness.Finding `json:"findings"`
}

type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, ",") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

// runHarness는 관리 세션이 읽는 하네스 지시(설치된 cos 스킬, cos.local.md, --file로 준 문서)와 설정 파일에서
// 없는 steward 명령·플래그, 설정에 없는 키를 찾는다. 읽기 전용이며 경고만 낸다(종료 코드 0).
func (a app) runHarness(args []string) int {
	if len(args) == 0 || args[0] != "check" {
		return a.usage(harnessUsage)
	}
	fset := newFlagSet("harness check")
	var extra stringList
	fset.Var(&extra, "file", "")
	asJSON := fset.Bool("json", false, "")
	rest, err := parseInterspersed(fset, args[1:])
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("harness check는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	targets, err := harnessTargets(extra)
	if err != nil {
		return a.fail(err)
	}
	keys := harness.ConfigKeys(reflect.TypeOf(config.Config{}))
	findings := []harness.Finding{}
	for i := range targets {
		t := &targets[i]
		content, err := readHarnessFile(t.Path)
		if err != nil {
			if t.Kind != "file" && errors.Is(err, fs.ErrNotExist) {
				t.Skipped = "없음"
				continue
			}
			return a.fail(fmt.Errorf("%s 읽기 실패: %w", t.Path, err))
		}
		t.Checked = true
		if t.Kind == "config" {
			findings = append(findings, harness.CheckConfig(t.Path, content, keys)...)
			continue
		}
		findings = append(findings, harness.CheckDoc(t.Path, content, commandSpec, keys)...)
	}
	harness.Sort(findings)
	if *asJSON {
		return a.writeJSON(harnessOutput{Version: route.OutputVersion, Files: targets, Findings: findings})
	}
	for _, t := range targets {
		if t.Checked {
			fmt.Fprintf(a.stdout, "점검: %s\n", t.Path)
		} else {
			fmt.Fprintf(a.stdout, "건너뜀: %s (%s)\n", t.Path, t.Skipped)
		}
	}
	if len(findings) == 0 {
		fmt.Fprintln(a.stdout, "경고 없음")
		return exitOK
	}
	fmt.Fprintf(a.stdout, "경고 %d건\n", len(findings))
	for _, f := range findings {
		fmt.Fprintf(a.stdout, "  %s:%d: %s\n", f.File, f.Line, f.Message)
	}
	return exitOK
}

// cosSkillFiles는 install.sh가 skills/cos/에서 설치하는 스킬 파일(본문과 상황별 절차 파일)이다.
// 설치 폴더를 훑지 않고 이름을 고정해 백업(<파일>.bak.<시각>)은 점검하지 않는다. 저장소의 skills/cos/*.md와 같은지는 테스트가 본다.
var cosSkillFiles = []string{
	"SKILL.md",
	"concurrent-workers.md",
	"failure-recovery.md",
	"handoff.md",
	"multi-repo.md",
	"token-usage.md",
	"worker-launch.md",
	"worktree-cleanup.md",
}

// harnessTargets는 기본 점검 대상(설치된 cos 스킬 파일, 설정 폴더의 cos.local.md, 설정 파일)과 --file 문서다.
func harnessTargets(extra []string) ([]harnessFile, error) {
	var out []harnessFile
	if dir, err := skillDir(); err == nil {
		for _, name := range cosSkillFiles {
			out = append(out, harnessFile{Path: filepath.Join(dir, name), Kind: "skill"})
		}
	}
	cfgPath, err := config.ResolveConfigPath()
	if err != nil {
		return nil, err
	}
	out = append(out,
		harnessFile{Path: filepath.Join(filepath.Dir(cfgPath), "cos.local.md"), Kind: "local_rules"},
		harnessFile{Path: cfgPath, Kind: "config"})
	for _, p := range extra {
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, err
		}
		out = append(out, harnessFile{Path: abs, Kind: "file"})
	}
	return out, nil
}

// skillDir는 install.sh와 같은 기준(STEWARD_SKILL_DIR, 없으면 ~/.claude/skills/cos)으로 설치된 스킬 폴더를 정한다.
func skillDir() (string, error) {
	if d := os.Getenv("STEWARD_SKILL_DIR"); d != "" {
		return filepath.Abs(d)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".claude", "skills", "cos"), nil
}

func readHarnessFile(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("일반 파일이 아닙니다")
	}
	if info.Size() > maxHarnessFile {
		return nil, fmt.Errorf("파일이 너무 큽니다(%d바이트 초과)", maxHarnessFile)
	}
	return os.ReadFile(path)
}
