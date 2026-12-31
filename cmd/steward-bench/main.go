// steward-bench는 같은 과제 세트로 단일 에이전트 세션과 steward 구성을 비교하는 벤치마크 러너다(#21).
//
// steward 본체와 따로 둔 이유: 관리 세션 hook은 steward 하위 명령을 모두 허용한다. 설정한 명령을 실행하는
// 러너를 steward 하위 명령으로 두면 관리 세션이 hook을 우회하는 길이 된다.
package main

import (
	"bytes"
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
  steward-bench list [--bench <폴더>] [--tasks-dir <폴더>]
        과제 목록
  steward-bench check [--bench <폴더>] [--tasks-dir <폴더>] [--task <id,...>]
        과제 자체 검사: 기준 해답은 채점을 통과하고, 해답 없이는 통과하지 못하는지 확인(실제 CLI 없음)
  steward-bench run --config <A|B|C> [--bench <폴더>] [--tasks-dir <폴더>] [--configs <파일>] [--task <id,...>]
                    [--reps <N>] [--out <파일>] [--work <폴더>] [--keep] [--timeout <기간>] [--steward <실행 파일>]
        과제마다 구성의 명령을 N번 실행·채점해 결과를 JSONL로 남김(기본 bench/results/<UTC날짜>-<커밋>-<구성>.jsonl)
  steward-bench summary [--json] <결과 파일...>
        구성별 지표와 과제별 통과 표(Markdown)
  steward-bench compare --before <이전.jsonl> --after <이후.jsonl> [--config <이름>] [--json] [--output <경로>]
        저장된 두 결과 파일을 구성별로 전후 비교(실제 CLI 없음). 기본은 PR 본문용 Markdown, --json은 기계용,
        --output은 화면 대신 파일로 저장(소유자만 읽기, 0600)

--tasks-dir를 주면 <bench>/tasks 대신 그 폴더에서 과제를 읽습니다(~/ 허용). 저장소 밖에 둔 비공개 과제용이고,
고른 과제가 모두 replay 과제면 <bench>/fixture 없이도 check·run을 할 수 있습니다.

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
	case "compare":
		return a.compare(args[1:])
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

// tasksPath는 과제 폴더다. --tasks-dir가 없으면 <bench>/tasks, 있으면 그 폴더(~/ 확장)다.
func tasksPath(benchDir, tasksDir string) (string, error) {
	switch {
	case tasksDir == "":
		return filepath.Join(benchDir, "tasks"), nil
	case tasksDir == "~" || strings.HasPrefix(tasksDir, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("--tasks-dir %s: 홈 폴더를 알 수 없습니다: %w", tasksDir, err)
		}
		return filepath.Join(home, strings.TrimPrefix(tasksDir[1:], "/")), nil
	}
	return tasksDir, nil
}

// fixturePath는 예제 저장소 폴더(<bench>/fixture)의 절대 경로다. replay 과제는 예제 저장소를 쓰지 않으므로,
// 고른 과제가 모두 replay 과제면 폴더가 없어도 된다(저장소 밖에서 --tasks-dir로 replay 과제만 돌릴 때).
// 예제 저장소 과제가 하나라도 있으면 실행 전에 폴더를 확인해, 과제마다 같은 복사 오류로 실패하지 않게 한다.
func fixturePath(benchDir string, tasks []bench.Task) (string, error) {
	fixture, err := filepath.Abs(filepath.Join(benchDir, "fixture"))
	if err != nil {
		return "", err
	}
	needer := firstFixtureTask(tasks)
	if needer == "" {
		return fixture, nil
	}
	if fi, err := os.Stat(fixture); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("예제 저장소 폴더 %s가 없습니다(예제 저장소 과제 %s에 필요, --bench로 bench 폴더를 지정하세요)", fixture, needer)
	}
	return fixture, nil
}

// firstFixtureTask는 예제 저장소(fixture)를 쓰는 첫 과제(replay가 아닌 과제)의 ID를 돌려주고, 없으면 ""를 돌려준다.
func firstFixtureTask(tasks []bench.Task) string {
	for _, t := range tasks {
		if t.Source == nil {
			return t.ID
		}
	}
	return ""
}

func (a app) loadTasks(benchDir, tasksDir, ids string) ([]bench.Task, int) {
	dir, err := tasksPath(benchDir, tasksDir)
	if err != nil {
		return nil, a.fail(err)
	}
	all, err := bench.LoadTasks(dir)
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
	tasksDir := fs.String("tasks-dir", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a.usage("사용법: steward-bench list [--bench <폴더>] [--tasks-dir <폴더>]")
	}
	tasks, code := a.loadTasks(*dir, *tasksDir, "")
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
	tasksDir := fs.String("tasks-dir", "", "")
	ids := fs.String("task", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a.usage("사용법: steward-bench check [--bench <폴더>] [--tasks-dir <폴더>] [--task <id,...>]")
	}
	tasks, code := a.loadTasks(*dir, *tasksDir, *ids)
	if code != exitOK {
		return code
	}
	fixture, err := fixturePath(*dir, tasks)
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
	tasksDir := fs.String("tasks-dir", "", "")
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
		return a.usage("사용법: steward-bench run --config <이름> [--tasks-dir <폴더>] [--task <id,...>] [--reps <N>] [--out <파일>] ...")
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
	tasks, code := a.loadTasks(*dir, *tasksDir, *ids)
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
	fixture, err := fixturePath(*dir, tasks)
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

const compareUsage = "사용법: steward-bench compare --before <이전.jsonl> --after <이후.jsonl> [--config <이름>] [--json] [--output <경로>]"

// compare는 이미 저장된 두 결과 파일을 비교한다. 벤치를 다시 돌리지 않으므로 CLI 비용이 들지 않는다.
func (a app) compare(args []string) int {
	fs := newFlags("compare")
	before := fs.String("before", "", "")
	after := fs.String("after", "", "")
	name := fs.String("config", "", "")
	asJSON := fs.Bool("json", false, "")
	output := fs.String("output", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return a.usage("%s", compareUsage)
	}
	if *before == "" || *after == "" {
		return a.usage("--before와 --after가 모두 필요합니다\n%s", compareUsage)
	}
	if *name != "" && !bench.ValidConfigName(*name) {
		return a.usage("구성 이름 %q는 영문·숫자·_-만 씁니다", *name)
	}
	if *output != "" {
		if err := checkCompareOutput(*output, *before, *after); err != nil {
			return a.usage("%v", err)
		}
	}
	bs, err := readSide("--before", *before)
	if err != nil {
		return a.fail(err)
	}
	as, err := readSide("--after", *after)
	if err != nil {
		return a.fail(err)
	}
	c, err := bench.Compare(bs, as, *name)
	if err != nil {
		return a.fail(err)
	}
	var buf bytes.Buffer
	if *asJSON {
		enc := json.NewEncoder(&buf)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		if err := enc.Encode(c); err != nil {
			return a.fail(err)
		}
	} else {
		c.WriteMarkdown(&buf)
	}
	if *output == "" {
		if _, err := a.stdout.Write(buf.Bytes()); err != nil {
			return a.fail(err)
		}
		return exitOK
	}
	if err := writePrivateFile(*output, buf.Bytes()); err != nil {
		return a.fail(fmt.Errorf("비교 결과를 저장하지 못했습니다: %w", err))
	}
	fmt.Fprintf(a.stderr, "steward-bench: 저장했습니다: %s\n", *output)
	return exitOK
}

// readSide는 결과 파일 하나를 읽는다. 결과가 하나도 없으면(빈 파일) 어느 쪽인지 들어 오류다.
func readSide(flagName, path string) ([]bench.Result, error) {
	rs, err := bench.ReadResults([]string{path})
	if err != nil {
		return nil, fmt.Errorf("%s 결과를 읽을 수 없습니다: %w", flagName, err)
	}
	if len(rs) == 0 {
		return nil, fmt.Errorf("%s 결과 파일에 결과가 없습니다: %s", flagName, path)
	}
	return rs, nil
}

// checkCompareOutput은 --output이 폴더이거나 비교할 입력 파일 자체면 거부한다(입력 결과를 덮어쓰지 않게).
func checkCompareOutput(output string, inputs ...string) error {
	fi, err := os.Stat(output)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("--output %s: %w", output, err)
	}
	if fi.IsDir() {
		return fmt.Errorf("--output %s는 폴더입니다", output)
	}
	for _, in := range inputs {
		if ii, err := os.Stat(in); err == nil && os.SameFile(fi, ii) {
			return fmt.Errorf("--output이 입력 결과 파일(%s)과 같습니다", in)
		}
	}
	return nil
}

// writePrivateFile은 data를 path에 소유자만 읽을 수 있게(0600) 쓴다(steward retro --output과 같은 규칙). 같은 폴더의
// 0600 임시 파일에 쓴 뒤 rename하므로 기존 파일이 0644였어도 결과는 0600이고, 쓰는 도중 다른 사용자가 읽을 수 있는
// 순간이 없으며, 경로가 심볼릭 링크여도 링크 대상이 아니라 링크 자리를 바꾼다.
func writePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // rename에 성공하면 이미 없음
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
