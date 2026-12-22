package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

const workerStartUsage = "사용법: steward worker start <slug> --prompt-file <notes/ 아래 경로> [--mode headless|terminal] [--dry-run]"

// 상태 폴더 아래 worker start가 쓰는 폴더.
const (
	logsDirName    = "logs"    // headless 워커 출력
	promptsDirName = "prompts" // terminal 탭이 읽을 지시문 사본(관리 세션은 쓸 수 없는 곳)
)

// startPlan은 worker start가 조립한 실행 계획이다.
type startPlan struct {
	w           state.Worker
	model       string
	modelSource string
	promptPath  string
	prompt      string
	mode        string
	argv        []string
	promptIdx   int
	logPath     string // headless
	term        string // terminal
	tabCmd      string // terminal
	snapshot    string // terminal: 지시문 사본 경로(dry-run이면 예정 경로)
	launcher    []string
}

func (a app) workerStart(args []string) int {
	fs := newFlagSet("worker start")
	promptFile := fs.String("prompt-file", "", "")
	mode := fs.String("mode", worker.ModeHeadless, "")
	dryRun := fs.Bool("dry-run", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 || !worktree.ValidSlug(rest[0]) || *promptFile == "" {
		return a.usage("%s", workerStartUsage)
	}
	if *mode != worker.ModeHeadless && *mode != worker.ModeTerminal {
		return a.usage("--mode는 %s 또는 %s입니다: %q", worker.ModeHeadless, worker.ModeTerminal, *mode)
	}
	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	p, err := a.planStart(cfg, rest[0], *promptFile, *mode, *dryRun)
	if err != nil {
		if errors.Is(err, worker.ErrPromptOutsideNotes) || errors.Is(err, worker.ErrBadPrompt) || errors.Is(err, worker.ErrStartUnsupported) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	if *dryRun {
		a.printPlan(p)
		return exitOK
	}
	if p.mode == worker.ModeTerminal {
		return a.startTerminal(p)
	}
	return a.startHeadless(cfg, p)
}

// planStart는 워커 기록·지시문·worktree를 확인하고 실행할 명령을 조립한다. 아무것도 실행하지 않는다.
func (a app) planStart(cfg config.Config, slug, promptFile, mode string, dryRun bool) (startPlan, error) {
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return startPlan{}, err
	}
	var p startPlan
	found := false
	for _, w := range list {
		if w.Slug == slug {
			p.w, found = w, true
		}
	}
	if !found {
		return startPlan{}, fmt.Errorf("워커 기록이 없습니다: %s. steward worker add %s --cli <cli>로 먼저 기록하세요", slug, slug)
	}
	switch p.w.Status {
	case worker.StatusWaiting:
		return startPlan{}, fmt.Errorf("워커 %s는 대기 상태입니다. 자리가 나면 steward worker update %s --status running으로 올린 뒤 띄우세요", slug, slug)
	case worker.StatusDone:
		return startPlan{}, fmt.Errorf("워커 %s는 완료 상태입니다", slug)
	}
	if p.w.Worktree == "" {
		return startPlan{}, fmt.Errorf("워커 %s의 기록에 worktree가 없습니다", slug)
	}
	if !dryRun {
		if err := checkNotRunning(cfg, p.w.Worktree); err != nil {
			return startPlan{}, err
		}
	}

	p.model, p.modelSource = p.w.Model, "워커 기록"
	if p.model == "" {
		c, ok := route.DefaultModel(p.w.CLI, cfg.Models)
		if !ok {
			return startPlan{}, fmt.Errorf("%w: CLI %q", worker.ErrStartUnsupported, p.w.CLI)
		}
		p.model, p.modelSource = c.Model, "route 추천("+c.ModelSource+")"
	}
	p.mode = mode
	p.prompt, p.promptPath, err = worker.ReadPrompt(config.NotesDir(cfg.StateDir), promptFile)
	if err != nil {
		return startPlan{}, err
	}
	p.argv, p.promptIdx, err = worker.StartArgv(p.w.CLI, mode, p.model, p.prompt)
	if err != nil {
		return startPlan{}, err
	}
	// 메인 체크아웃·기록 없는 worktree에서는 띄우지 않는다(실행 때 worker run도 다시 확인한다).
	if _, err := worktree.LookupWorker(context.Background(), p.w.Worktree, cfg.StateDir); err != nil {
		return startPlan{}, err
	}

	if mode == worker.ModeHeadless {
		p.logPath = filepath.Join(cfg.StateDir, logsDirName, slug+".log")
		return p, nil
	}
	exists := a.appExists
	if exists == nil {
		exists = func(path string) bool { _, err := os.Stat(path); return err == nil }
	}
	if p.term, err = worker.ChooseTerminal(os.Getenv("STEWARD_TERMINAL"), exists); err != nil {
		return startPlan{}, err
	}
	exe, err := os.Executable()
	if err != nil {
		return startPlan{}, err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	p.snapshot = filepath.Join(cfg.StateDir, promptsDirName, slug+"-<실행 시각>.md")
	if !dryRun {
		if p.snapshot, err = writeSnapshot(cfg.StateDir, slug, p.prompt); err != nil {
			return startPlan{}, err
		}
	}
	if p.tabCmd, err = worker.TabCommand(exe, p.w.CLI, p.w.Worktree, p.argv, p.promptIdx, p.snapshot); err != nil {
		return startPlan{}, err
	}
	p.launcher = worker.TerminalLauncher(p.term, "worker:"+slug, p.w.Worktree, p.tabCmd)
	return p, nil
}

// checkNotRunning은 worker start 전에 같은 worktree에서 워커가 실행 중인지 본다. 실행 잠금을 잠깐 잡아
// 다른 worker run이 쥐고 있는지 확인하고, 잠금 안에서 기록된 PID가 살아 있는지 본다.
// 실제 중복 방지는 실행하는 worker run(execWorker)이 잠금을 쥐고 다시 확인해 원자적으로 한다.
func checkNotRunning(cfg config.Config, worktree string) error {
	lock, err := state.Open(cfg.StateDir).TryRunLock(worktree)
	if err != nil {
		return err
	}
	defer lock.Release()
	return liveWorkerIn(cfg, worktree)
}

// liveWorkerIn은 worktree에 연결된 워커 기록 중 PID가 살아 있는 것이 있으면 오류를 돌려준다.
func liveWorkerIn(cfg config.Config, worktree string) error {
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return err
	}
	for _, w := range list {
		if w.PID > 0 && samePath(w.Worktree, worktree) && status.ProcessAlive(w.PID) {
			return fmt.Errorf("%w: 워커 %s(PID %d)가 %s에서 실행 중입니다. 끝난 뒤 다시 실행하세요",
				state.ErrRunLocked, w.Slug, w.PID, worktree)
		}
	}
	return nil
}

// writeSnapshot은 지시문 사본을 상태 폴더의 prompts/에 쓴다. 탭은 osascript가 끝난 뒤에 지시문을 읽으므로
// 관리 세션이 쓸 수 있는 notes/ 원본이 아니라 확인한 내용의 사본을 읽게 한다.
func writeSnapshot(stateDir, slug, prompt string) (string, error) {
	dir := filepath.Join(stateDir, promptsDirName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(dir, slug+"-*.md")
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(prompt + "\n"); err != nil {
		f.Close()
		os.Remove(f.Name())
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (a app) printPlan(p startPlan) {
	fmt.Fprintf(a.stdout, "워커:     %s (%s)\n", p.w.Slug, p.w.CLI)
	fmt.Fprintf(a.stdout, "모델:     %s (출처: %s)\n", p.model, p.modelSource)
	fmt.Fprintf(a.stdout, "worktree: %s\n", p.w.Worktree)
	fmt.Fprintf(a.stdout, "지시문:   %s (%d바이트)\n", p.promptPath, len(p.prompt))
	if p.mode == worker.ModeHeadless {
		fmt.Fprintf(a.stdout, "모드:     %s\n", p.mode)
		fmt.Fprintf(a.stdout, "로그:     %s\n", p.logPath)
		fmt.Fprintf(a.stdout, "명령:     %s\n", worker.ShellJoin(p.argv))
		fmt.Fprintln(a.stdout, "(dry-run: 실행하지 않았습니다. 실제로는 steward worker run과 같은 경로로 실행합니다)")
		return
	}
	fmt.Fprintf(a.stdout, "모드:     %s (%s)\n", p.mode, p.term)
	fmt.Fprintf(a.stdout, "탭 명령:  %s\n", p.tabCmd)
	fmt.Fprintf(a.stdout, "실행기:   %s\n", worker.ShellJoin(p.launcher))
	fmt.Fprintln(a.stdout, "(dry-run: 탭을 열지 않았고 지시문 사본도 쓰지 않았습니다)")
}

// startHeadless는 worker run과 같은 경로(한도·모델 오류 감지 포함)로 워커를 실행하고 출력을 로그에 남긴다.
func (a app) startHeadless(cfg config.Config, p startPlan) int {
	if err := os.MkdirAll(filepath.Dir(p.logPath), 0o700); err != nil {
		return a.fail(err)
	}
	logf, err := os.OpenFile(p.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return a.fail(err)
	}
	defer logf.Close()
	fmt.Fprintf(logf, "=== %s worker start %s (%s, %s) ===\n", route.FormatKST(a.clock()), p.w.Slug, p.w.CLI, p.model)
	fmt.Fprintf(a.stdout, "워커 %s(%s, %s)를 헤드리스로 실행합니다. 로그: %s\n", p.w.Slug, p.w.CLI, p.model, p.logPath)
	// stdin은 비워 둔다(claude -p 등이 관리 세션의 입력을 기다리지 않게).
	code := a.execWorker(cfg, workerExec{
		cli: p.w.CLI, dir: p.w.Worktree, argv: p.argv,
		stdin: strings.NewReader(""), stdout: logf, stderr: logf,
	})
	fmt.Fprintf(logf, "=== 종료 코드 %d ===\n", code)
	fmt.Fprintf(a.stdout, "워커 %s 종료 코드 %d (로그: %s)\n", p.w.Slug, code, p.logPath)
	return code
}

// startTerminal은 터미널 앱 새 탭에서 대화형 워커를 띄운다. 탭이 열리면 바로 돌아온다.
func (a app) startTerminal(p startPlan) int {
	if runtime.GOOS != "darwin" {
		return a.fail(errors.New("--mode terminal은 macOS에서만 쓸 수 있습니다(--mode headless를 쓰세요)"))
	}
	out, err := exec.Command(p.launcher[0], p.launcher[1:]...).CombinedOutput()
	if err != nil {
		return a.fail(fmt.Errorf("터미널 탭을 열지 못했습니다(%s): %v %s", p.term, err, strings.TrimSpace(string(out))))
	}
	fmt.Fprintf(a.stdout, "워커 %s(%s, %s)를 %s 새 탭에서 열었습니다: %s\n", p.w.Slug, p.w.CLI, p.model, p.term, p.w.Worktree)
	return exitOK
}
