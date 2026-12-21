// steward는 관리 전용 Claude Code 세션을 위한 CLI다. 서브커맨드 분기만 맡는다.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/hook"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/worktree"
)

var version = "dev"

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const usageText = `steward — 관리만 하는 Chief of Staff 세션용 도구

사용법:
  steward hook pre-tool-use                 Claude Code PreToolUse 판정(stdin JSON)
  steward route --task <fix|impl|review|read> [--impl <cli>] [--json]   (--impl은 review 전용)
  steward route --table [--markdown]        작업 유형 × CLI 배정표
  steward wt create <slug> [--repo <경로>] [--base <브랜치>] [--json]
  steward wt list [--repo <경로>] [--base <브랜치>] [--json]
  steward wt clean [--dry-run|--apply] [--repo <경로>] [--base <브랜치>] [--json]
  steward version
  steward help

종료 코드: 0 성공, 1 실행 오류, 2 사용법 오류
`

type app struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func main() {
	a := app{stdin: os.Stdin, stdout: os.Stdout, stderr: os.Stderr}
	os.Exit(a.run(os.Args[1:]))
}

func (a app) run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usageText)
		return exitUsage
	}
	switch args[0] {
	case "hook":
		return a.runHook(args[1:])
	case "route":
		return a.runRoute(args[1:])
	case "wt":
		return a.runWorktree(args[1:])
	case "version", "--version":
		fmt.Fprintf(a.stdout, "steward %s\n", version)
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, usageText)
		return exitOK
	}
	return a.usage("알 수 없는 명령입니다: %s", args[0])
}

func (a app) usage(format string, args ...any) int {
	fmt.Fprintf(a.stderr, "steward: "+format+"\n", args...)
	fmt.Fprintln(a.stderr, "도움말: steward help")
	return exitUsage
}

func (a app) fail(err error) int {
	fmt.Fprintf(a.stderr, "steward: %v\n", err)
	return exitError
}

func (a app) runHook(args []string) int {
	if len(args) != 1 || args[0] != "pre-tool-use" {
		return a.usage("사용법: steward hook pre-tool-use")
	}
	hook.Run(a.stdin, a.stdout, config.Load)
	return exitOK
}

// newFlagSet은 오류 메시지를 직접 한국어로 쓰도록 flag 패키지 출력을 끈다.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

// parseInterspersed는 위치 인자 뒤에 오는 플래그도 해석한다(예: wt create x --json).
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return positional, nil
		}
		positional = append(positional, args[0])
		args = args[1:]
	}
}

func flagError(err error) string {
	if errors.Is(err, flag.ErrHelp) {
		return "도움말은 steward help로 확인하세요"
	}
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, "flag provided but not defined: "):
		return "알 수 없는 옵션입니다: " + strings.TrimPrefix(msg, "flag provided but not defined: ")
	case strings.HasPrefix(msg, "flag needs an argument: "):
		return "옵션에 값이 필요합니다: " + strings.TrimPrefix(msg, "flag needs an argument: ")
	}
	return "옵션을 해석할 수 없습니다: " + msg
}

func (a app) writeJSON(v any) int {
	enc := json.NewEncoder(a.stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return a.fail(err)
	}
	return exitOK
}

func (a app) runRoute(args []string) int {
	fs := newFlagSet("route")
	task := fs.String("task", "", "")
	impl := fs.String("impl", "", "")
	table := fs.Bool("table", false, "")
	markdown := fs.Bool("markdown", false, "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("route는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}

	if *table {
		if *task != "" || *impl != "" || *asJSON {
			return a.usage("--table은 --task, --impl, --json과 함께 쓸 수 없습니다")
		}
		if *markdown {
			fmt.Fprint(a.stdout, route.MarkdownTable())
		} else {
			fmt.Fprint(a.stdout, route.TextTable())
		}
		return exitOK
	}
	if *markdown {
		return a.usage("--markdown은 --table과 함께 씁니다")
	}
	if *task == "" {
		return a.usage("--task가 필요합니다 (%s)", strings.Join(route.Tasks(), "|"))
	}
	rec, err := route.Recommend(*task, *impl)
	if err != nil {
		return a.usage("%v", err)
	}
	if *asJSON {
		return a.writeJSON(rec)
	}
	fmt.Fprint(a.stdout, route.FormatText(rec))
	return exitOK
}

func (a app) runWorktree(args []string) int {
	if len(args) == 0 {
		return a.usage("wt 하위 명령이 필요합니다: create <slug> | list | clean")
	}
	sub := args[0]
	fs := newFlagSet("wt " + sub)
	repo := fs.String("repo", "", "")
	base := fs.String("base", "", "")
	asJSON := fs.Bool("json", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	apply := fs.Bool("apply", false, "")
	switch sub {
	case "create", "list", "clean":
	default:
		return a.usage("알 수 없는 wt 하위 명령입니다: %s", sub)
	}
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if sub != "clean" && (*dryRun || *apply) {
		return a.usage("--dry-run, --apply는 wt clean에서만 씁니다")
	}
	if *dryRun && *apply {
		return a.usage("--dry-run과 --apply는 함께 쓸 수 없습니다")
	}
	switch {
	case sub == "create" && len(rest) != 1:
		return a.usage("사용법: steward wt create <slug>")
	case sub != "create" && len(rest) != 0:
		return a.usage("wt %s는 위치 인자를 받지 않습니다: %s", sub, strings.Join(rest, " "))
	}
	if sub == "create" && !worktree.ValidSlug(rest[0]) {
		return a.usage("%v: %q", worktree.ErrInvalidSlug, rest[0])
	}

	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	ctx := context.Background()
	m, err := worktree.Open(ctx, worktree.Options{
		Repo: *repo, Base: *base, WorktreeDir: cfg.WorktreeDir, StateDir: cfg.StateDir,
	})
	if err != nil {
		return a.fail(err)
	}

	switch sub {
	case "create":
		return a.wtCreate(ctx, m, rest[0], *asJSON)
	case "list":
		return a.wtList(ctx, m, *asJSON)
	default:
		return a.wtClean(ctx, m, *apply, *asJSON)
	}
}

func (a app) wtCreate(ctx context.Context, m *worktree.Manager, slug string, asJSON bool) int {
	res, err := m.Create(ctx, slug)
	if err != nil {
		if errors.Is(err, worktree.ErrInvalidSlug) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	if asJSON {
		return a.writeJSON(res)
	}
	fmt.Fprintf(a.stdout, "worktree를 만들었습니다\n  경로:   %s\n  브랜치: %s\n  기준:   %s (%s)\n",
		res.Path, res.Branch, res.Base, shortSHA(res.BaseCommit))
	for _, w := range res.Warnings {
		fmt.Fprintf(a.stderr, "steward: 경고: %s\n", w)
	}
	return exitOK
}

func (a app) wtList(ctx context.Context, m *worktree.Manager, asJSON bool) int {
	res, err := m.List(ctx)
	if err != nil {
		return a.fail(err)
	}
	if asJSON {
		return a.writeJSON(res)
	}
	fmt.Fprintf(a.stdout, "저장소: %s (기본 브랜치: %s)\n", res.Repo, res.Base)
	for _, w := range res.Worktrees {
		branch := w.Branch
		if branch == "" {
			branch = "(detached)"
		}
		fmt.Fprintf(a.stdout, "\n%s\n  브랜치: %s\n  상태:   %s\n", w.Path, branch, strings.Join(listTags(w), ", "))
		if w.Error != "" {
			fmt.Fprintf(a.stdout, "  오류:   %s\n", w.Error)
		}
		if w.Ignored > 0 {
			fmt.Fprintf(a.stdout, "  ignored: %d개(정리 시 함께 지워짐)\n", w.Ignored)
		}
	}
	return exitOK
}

func listTags(w worktree.Info) []string {
	var tags []string
	if w.Main {
		tags = append(tags, "메인")
	} else if w.Fresh {
		tags = append(tags, "새 worktree(커밋 없음)")
	} else if w.Merged {
		tags = append(tags, "머지됨("+strings.Join(w.MergedInto, ", ")+")")
	} else {
		tags = append(tags, "미머지")
	}
	if w.Orphan {
		tags = append(tags, "고아")
	} else if w.Dirty {
		tags = append(tags, "변경 있음")
	} else {
		tags = append(tags, "깨끗함")
	}
	if w.Locked {
		tags = append(tags, "잠김")
	}
	return tags
}

func (a app) wtClean(ctx context.Context, m *worktree.Manager, apply, asJSON bool) int {
	rep, err := m.Clean(ctx, apply)
	if err != nil {
		return a.fail(err)
	}
	code := exitOK
	if rep.Failed > 0 {
		code = exitError
	}
	if asJSON {
		if c := a.writeJSON(rep); c != exitOK {
			return c
		}
		return code
	}

	mode := "dry-run: 아무것도 지우지 않습니다. 실제로 정리하려면 --apply"
	if apply {
		mode = "apply: git worktree remove / git branch -d / git worktree prune 실행"
	}
	fmt.Fprintf(a.stdout, "저장소: %s (기본 브랜치: %s)\n%s\n", rep.Repo, rep.Base, mode)
	if len(rep.Items) == 0 {
		fmt.Fprintln(a.stdout, "\n정리할 worktree가 없습니다.")
		return code
	}
	for _, it := range rep.Items {
		fmt.Fprintf(a.stdout, "\n[%s] %s\n  브랜치: %s\n  사유:   %s\n", actionLabel(it, apply), it.Path, orDash(it.Branch), it.Reason)
		if it.Error != "" {
			fmt.Fprintf(a.stdout, "  오류:   %s\n", it.Error)
		}
	}
	return code
}

func actionLabel(it worktree.CleanItem, apply bool) string {
	switch {
	case it.Action == worktree.ActionSkip:
		return "건너뜀"
	case it.Error != "":
		return "실패"
	case apply && it.Action == worktree.ActionRemove:
		return "삭제함"
	case apply:
		return "prune함"
	case it.Action == worktree.ActionRemove:
		return "삭제 대상"
	default:
		return "prune 대상"
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func shortSHA(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}
