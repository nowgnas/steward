// steward-bench는 같은 과제 세트로 단일 에이전트 세션과 steward 구성을 비교하는 벤치마크 러너다(#21).
//
// steward 본체와 따로 둔 이유: 관리 세션 hook은 steward 하위 명령을 모두 허용한다. 설정한 명령을 실행하는
// 러너를 steward 하위 명령으로 두면 관리 세션이 hook을 우회하는 길이 된다.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/bench"
)

const usageText = `steward-bench — steward 평가 벤치마크 (bench/README.md)

사용법:
  steward-bench list [--bench <폴더>]
        과제 목록
  steward-bench check [--bench <폴더>] [--task <id,...>]
        과제 자체 검사: 기준 해답은 채점을 통과하고, 해답 없이는 통과하지 못하는지 확인(실제 CLI 없음)
  steward-bench run --config <A|B|C> [--bench <폴더>] [--configs <파일>] [--task <id,...>] [--reps <N>]
                    [--out <파일>] [--work <폴더>] [--keep] [--timeout <기간>] [--steward <실행 파일>]
        과제마다 구성의 명령을 N번 실행·채점해 결과를 JSONL로 남김(기본 bench/results/<UTC날짜>-<커밋>-<구성>.jsonl)
  steward-bench summary [--json] <결과 파일...>
        구성별 지표와 과제별 통과 표(Markdown)

종료 코드: 0 성공, 1 실행 오류, 2 사용법 오류
`

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

type app struct {
	stdout, stderr io.Writer
	now            func() time.Time
}

func main() {
	a := app{stdout: os.Stdout, stderr: os.Stderr, now: time.Now}
	os.Exit(a.run(os.Args[1:]))
}

func (a app) run(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(a.stderr, usageText)
		return exitUsage
	}
	switch args[0] {
	case "list":
		return a.list(args[1:])
	case "check":
		return a.check(args[1:])
	case "run":
		return a.runBench(args[1:])
	case "summary":
		return a.summary(args[1:])
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, usageText)
		return exitOK
	}
	return a.usage("알 수 없는 명령입니다: %s", args[0])
}

func (a app) usage(format string, args ...any) int {
	fmt.Fprintf(a.stderr, "steward-bench: "+format+"\n", args...)
	fmt.Fprintln(a.stderr, "도움말: steward-bench help")
	return exitUsage
}

func (a app) fail(err error) int {
	fmt.Fprintf(a.stderr, "steward-bench: %v\n", err)
	return exitError
}

func newFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func splitIDs(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a app) loadTasks(benchDir, ids string) ([]bench.Task, int) {
	all, err := bench.LoadTasks(filepath.Join(benchDir, "tasks"))
	if err != nil {
		return nil, a.fail(err)
	}
	tasks, err := bench.SelectTasks(all, splitIDs(ids))
	if err != nil {
		return nil, a.usage("%v", err)
	}
	return tasks, exitOK
}

func (a app) list(args []string) int {
	fs := newFlags("list")
	dir := fs.String("bench", "bench", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a.usage("사용법: steward-bench list [--bench <폴더>]")
	}
	tasks, code := a.loadTasks(*dir, "")
	if code != exitOK {
		return code
	}
	for _, t := range tasks {
		fmt.Fprintf(a.stdout, "%-28s %-9s %s\n", t.ID, t.Kind, t.Title)
	}
	return exitOK
}

func (a app) check(args []string) int {
	fs := newFlags("check")
	dir := fs.String("bench", "bench", "")
	ids := fs.String("task", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a.usage("사용법: steward-bench check [--bench <폴더>] [--task <id,...>]")
	}
	tasks, code := a.loadTasks(*dir, *ids)
	if code != exitOK {
		return code
	}
	fixture, err := filepath.Abs(filepath.Join(*dir, "fixture"))
	if err != nil {
		return a.fail(err)
	}
	tmp, err := os.MkdirTemp("", "steward-bench-check-")
	if err != nil {
		return a.fail(err)
	}
	defer os.RemoveAll(tmp)
	failed := 0
	for _, t := range tasks {
		if err := bench.ReferenceCheck(fixture, t, filepath.Join(tmp, t.ID)); err != nil {
			fmt.Fprintf(a.stdout, "FAIL %s: %v\n", t.ID, err)
			failed++
			continue
		}
		fmt.Fprintf(a.stdout, "ok   %s\n", t.ID)
	}
	if failed > 0 {
		return a.fail(fmt.Errorf("과제 %d개가 자체 검사를 통과하지 못했습니다", failed))
	}
	return exitOK
}

func (a app) runBench(args []string) int {
	fs := newFlags("run")
	dir := fs.String("bench", "bench", "")
	configs := fs.String("configs", "", "")
	name := fs.String("config", "", "")
	ids := fs.String("task", "", "")
	reps := fs.Int("reps", 3, "")
	out := fs.String("out", "", "")
	work := fs.String("work", "", "")
	keep := fs.Bool("keep", false, "")
	timeout := fs.Duration("timeout", 30*time.Minute, "")
	stewardBin := fs.String("steward", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *name == "" || *reps < 1 || *timeout <= 0 {
		return a.usage("사용법: steward-bench run --config <이름> [--task <id,...>] [--reps <N>] [--out <파일>] ...")
	}
	if *configs == "" {
		*configs = filepath.Join(*dir, "configs.json")
	}
	cf, err := bench.LoadConfigs(*configs)
	if err != nil {
		return a.fail(err)
	}
	cfg, ok := cf.Configs[*name]
	if !ok {
		names := make([]string, 0, len(cf.Configs))
		for n := range cf.Configs {
			names = append(names, n)
		}
		sort.Strings(names)
		return a.usage("모르는 구성 %q (가능한 값: %s)", *name, strings.Join(names, ", "))
	}
	tasks, code := a.loadTasks(*dir, *ids)
	if code != exitOK {
		return code
	}
	if _, err := exec.LookPath(cfg.Command[0]); err != nil {
		return a.fail(fmt.Errorf("구성 %s의 명령 %s를 찾을 수 없습니다: %v", *name, cfg.Command[0], err))
	}
	if cfg.Steward && *stewardBin == "" {
		if _, err := exec.LookPath("steward"); err != nil {
			return a.fail(errors.New("steward 구성에는 PATH의 steward나 --steward <실행 파일>이 필요합니다"))
		}
	}
	fixture, err := filepath.Abs(filepath.Join(*dir, "fixture"))
	if err != nil {
		return a.fail(err)
	}
	commit := gitShort(*dir)
	if *out == "" {
		*out = filepath.Join(*dir, "results", fmt.Sprintf("%s-%s-%s.jsonl", a.now().UTC().Format("20060102T150405Z"), commit, *name))
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		return a.fail(err)
	}
	f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return a.fail(err)
	}
	defer f.Close()
	if *work == "" {
		if *work, err = os.MkdirTemp("", "steward-bench-"); err != nil {
			return a.fail(err)
		}
		if !*keep {
			defer os.RemoveAll(*work)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(a.stderr, "구성 %s(%s), 과제 %d개 × %d회, 결과: %s\n", *name, cfg.Description, len(tasks), *reps, *out)
	err = bench.Run(ctx, bench.Options{
		Fixture: fixture, Tasks: tasks, ConfigName: *name, Config: cfg, Reps: *reps,
		WorkDir: *work, Keep: *keep, Timeout: *timeout, Commit: commit, StewardBin: *stewardBin,
		Out: f, Log: a.stderr, Now: a.now,
	})
	if err != nil {
		return a.fail(err)
	}
	if *keep {
		fmt.Fprintf(a.stderr, "작업 폴더를 남겼습니다: %s\n", *work)
	}
	fmt.Fprintf(a.stderr, "요약: steward-bench summary %s\n", *out)
	return exitOK
}

// gitShort는 dir이 든 저장소(steward)의 짧은 커밋이다. 모르면 "unknown".
func gitShort(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

func (a app) summary(args []string) int {
	fs := newFlags("summary")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() == 0 {
		return a.usage("사용법: steward-bench summary [--json] <결과 파일...>")
	}
	results, err := bench.ReadResults(fs.Args())
	if err != nil {
		return a.fail(err)
	}
	if len(results) == 0 {
		return a.fail(errors.New("결과가 없습니다"))
	}
	s := bench.Summarize(results)
	if *asJSON {
		return a.writeJSON(s)
	}
	s.WriteMarkdown(a.stdout)
	return exitOK
}

func (a app) writeJSON(v any) int {
	enc := json.NewEncoder(a.stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return a.fail(err)
	}
	return exitOK
}
