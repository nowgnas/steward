package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/project"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

const workerStartUsage = "사용법: steward worker start <slug> --prompt-file <slug>/task.md [--mode headless|terminal] [--terminal <이름>] [--base-from remote|local] [--dry-run] (상대 경로는 notes 폴더 기준)"

// promptsDirName은 terminal 탭이 읽을 지시문 사본 폴더다(상태 폴더 아래, 관리 세션은 쓸 수 없는 곳).
// headless 워커 출력 로그 경로는 status도 읽으므로 config.WorkerLogPath에 둔다.
const promptsDirName = "prompts"

// startPlan은 worker start가 조립한 실행 계획이다.
type startPlan struct {
	baseFrom    string
	w           state.Worker
	model       string
	modelSource string
	// effortApplied는 워커 기록의 effort를 --effort로 넘겼는지, effortWarning은 넘기지 못한 이유다.
	effortApplied bool
	effortWarning string
	promptPath    string
	prompt        string
	// promptBytes는 결과 줄 안내를 덧붙이기 전 지시문 파일의 크기다(바이트).
	promptBytes int
	// resultLine이면 지시문 끝에 결과 줄 안내(worker.ResultInstruction)를 덧붙였다(headless).
	resultLine bool
	mode       string
	argv       []string // 명령 확인(CheckCommand)에 넘기는 명령
	promptIdx  int
	// tools는 argv에 --allowedTools로 붙인 워커 허용 도구다(claude headless만, 그 밖에는 nil).
	tools       []string
	toolsSource string
	// toolWarnings는 tools 중 넓은 권한을 여는 항목의 경고다(동작은 막지 않음).
	toolWarnings []string
	// taskCheckWarnings는 dry-run에서만 채운다. 빠진 지시문 섹션(허용 도구 경고는 toolWarnings에만).
	taskCheckWarnings []string
	logPath           string                // headless
	term              worker.TerminalChoice // terminal
	// untrusted는 관리 세션·워커가 쓸 수 있는 곳이다(terminal: 그 안의 터미널 실행 파일은 쓰지 않음).
	untrusted []string
	tabCmd    string // terminal
	snapshot  string // terminal: 지시문 사본 경로(dry-run이면 예정 경로)
	launcher  []string
	// writableDirs는 쓰기 허용으로 덧붙일 설정 workerWritableDirs 경로다(없으면 nil).
	writableDirs []string
	// gitDirs는 codex에 쓰기 허용으로 덧붙일 worktree의 git 경로다(없으면 nil).
	gitDirs []string
	// shownArgv는 headless에서 workerWritableDirs·git 경로까지 덧붙인 실제 실행 명령이다(dry-run 출력용).
	shownArgv []string
	// sessionID는 claude 워커에 --session-id로 넘기는 새 세션 id다(claude만, 그 밖에는 빈 값).
	sessionID string
	// taskReads·taskWrites는 워커 기록의 작업 리소스를 지금 설정으로 다시 확인한 claude 읽기 규칙과 쓰기 폴더다.
	// 실행 때 execWorker가 같은 방법으로 다시 찾아 붙인다(여기 값은 보여 주기용). taskWarnings는 뺀 항목이다.
	taskReads, taskWrites, taskWarnings []string
}

func (a app) workerStart(args []string) int {
	fs := newFlagSet("worker start")
	promptFile := fs.String("prompt-file", "", "")
	mode := fs.String("mode", worker.ModeHeadless, "")
	terminal := fs.String("terminal", "", "")
	baseFrom := fs.String("base-from", "", "")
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
	if *terminal != "" && *mode != worker.ModeTerminal {
		return a.usage("--terminal은 --mode terminal에서만 쓸 수 있습니다")
	}
	baseFromSet, terminalSet := false, false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "terminal" {
			terminalSet = true
		}
		if f.Name == "base-from" {
			baseFromSet = true
		}
	})
	if terminalSet && *terminal == "" {
		return a.usage("--terminal에 이름이 필요합니다")
	}
	if baseFromSet && *baseFrom != "remote" && *baseFrom != "local" {
		return a.usage("--base-from은 remote 또는 local이어야 합니다: %q", *baseFrom)
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	if baseFromSet {
		cfg.WorktreeBase = *baseFrom
	}
	p, err := a.planStart(cfg, rest[0], *promptFile, *mode, *dryRun, *terminal)
	if err != nil {
		if errors.Is(err, worker.ErrPromptOutsideNotes) || errors.Is(err, worker.ErrBadPrompt) || errors.Is(err, worker.ErrStartUnsupported) || errors.Is(err, worker.ErrCommandNotAllowed) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	if *dryRun {
		if baseFromSet {
			p.baseFrom = *baseFrom
		}
		a.printPlan(p)
		return exitOK
	}
	if p.effortWarning != "" {
		fmt.Fprintf(a.stderr, "steward: 경고: %s\n", p.effortWarning)
	}
	// 넓은 허용 도구는 막지 않고 실행 전에 stderr로 경고만 남긴다.
	for _, w := range p.toolWarnings {
		fmt.Fprintf(a.stderr, "steward: 경고: %s\n", w)
	}
	if p.mode == worker.ModeTerminal {
		return a.startTerminal(cfg, p)
	}
	return a.startHeadless(cfg, p)
}

// planStart는 워커 기록·지시문·worktree를 확인하고 실행할 명령을 조립한다. 아무것도 실행하지 않는다.
func (a app) planStart(cfg config.Config, slug, promptFile, mode string, dryRun bool, terminal string) (startPlan, error) {
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return startPlan{}, err
	}
	p := startPlan{}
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
	promptForCheck := p.prompt
	// 저장소 조회 전에도 명령 형식·금지 옵션을 먼저 검사한다.
	preArgv, _, err := worker.StartArgv(p.w.CLI, mode, p.model, p.prompt, nil)
	if err != nil {
		return startPlan{}, err
	}
	if err := worker.CheckCommand(p.w.CLI, preArgv, cfg.CLICommands, cfg.WorkerToolsCandidates(p.w.CLI)...); err != nil {
		return startPlan{}, err
	}
	// 헤드리스 실행은 출력 마지막 결과 줄로 작업 결과를 읽는다(종료 코드와 별개).
	// 안내는 원래 지시문의 형식 검사(한 단어 지시문 거부 등)를 마친 뒤 덧붙인다. 대화형(탭)은 출력을 읽지 않는다.
	p.promptBytes = len(p.prompt)
	if mode == worker.ModeHeadless {
		p.prompt = worker.WithResultInstruction(p.prompt)
		p.resultLine = true
	}
	// 메인 체크아웃·기록 없는 worktree는 거부하고 실제 메인 저장소(심볼릭 링크 해제)를 확인한다.
	rec, err := worktree.LookupWorker(context.Background(), p.w.Worktree, cfg.StateDir)
	if err != nil {
		return startPlan{}, err
	}
	p.tools, p.toolsSource = worker.ResolveWorkerAllowedTools(p.w.CLI, mode, cfg, rec.RepoRoot)
	if p.toolsSource != "" {
		p.toolWarnings = config.WorkerAllowedToolsWarningsAt(cfg.WorkerToolsKey(p.w.CLI, rec.RepoRoot), p.tools)
		p.toolWarnings = append(p.toolWarnings, worker.VerificationWarnings(p.prompt, p.tools)...)
	}
	p.argv, p.promptIdx, err = worker.StartArgv(p.w.CLI, mode, p.model, p.prompt, p.tools)
	if err != nil {
		return startPlan{}, err
	}
	// 워커 기록의 effort는 claude 헤드리스에만 --effort로 넘긴다. 다른 CLI·모드는 조용히 버리지 않고 경고한다.
	if p.argv, p.effortApplied, err = worker.WithEffort(p.w.CLI, mode, p.argv, p.w.Effort); err != nil {
		return startPlan{}, err
	}
	if p.w.Effort != "" && !p.effortApplied {
		p.effortWarning = fmt.Sprintf("effort %s는 %s %s에서 넘기지 않습니다(claude 헤드리스만 지원). CLI 기본 effort로 실행합니다", p.w.Effort, p.w.CLI, mode)
	}
	// claude는 세션 id를 미리 정해 넘기고, 실행하면 그 id를 워커 기록에 남긴다(status가 추정 없이 그 기록을 읽음).
	if worker.SupportsSessionID(p.w.CLI) {
		if p.sessionID, err = a.makeSessionID(); err != nil {
			return startPlan{}, err
		}
		p.argv = worker.WithSessionID(p.w.CLI, p.argv, p.promptIdx, p.sessionID)
	}
	// 조립한 명령이 실행 때 검사를 통과하는지 계획 단계에서 확인한다. dry-run과 terminal도 같은
	// 검사를 거쳐, 실행 직전에야 거부되는 지시문(한 단어 영문 등)을 미리 알 수 있게 한다.
	policy, _, _ := cfg.WorkerToolsPolicy(rec.RepoRoot)
	if err := worker.CheckCommand(p.w.CLI, p.argv, cfg.CLICommands, policy[p.w.CLI]...); err != nil {
		return startPlan{}, err
	}
	// 설정 workerWritableDirs의 경로를 쓰기 허용 경로로 덧붙인다(dry-run에도 보임. command는 dry-run에서도 실행).
	p.writableDirs = a.findWritableDirs(cfg, p.w.CLI, p.w.Worktree, rec, untrustedRoots(cfg, rec))
	// codex는 worktree 밖 git 메타데이터(gitdir·objects·refs·logs)도 쓰기 허용해야 커밋할 수 있다.
	p.gitDirs = a.findGitDirs(p.w.CLI, p.w.Worktree, rec.RepoRoot, untrustedRoots(cfg, rec))

	p.taskReads, p.taskWrites, p.taskWarnings = project.TaskResourceArgs(cfg, p.w.CLI, p.w)

	if dryRun {
		p.taskCheckWarnings = worker.TaskCheckMissingMessages(promptForCheck)
	}
	if mode == worker.ModeHeadless {
		p.logPath = config.WorkerLogPath(cfg.StateDir, slug)
		// 실행할 때는 execWorker가 명령 확인 뒤 같은 경로를 덧붙인다. 여기 argv는 보여 주기용이다.
		p.shownArgv, _ = worker.AddWritableDirs(p.w.CLI, p.argv, p.promptIdx,
			append(append(append([]string{}, p.writableDirs...), p.gitDirs...), p.taskWrites...))
		p.shownArgv = worker.AddAllowedTools(p.w.CLI, p.shownArgv, p.taskReads)
		return p, nil
	}
	exists := a.appExists
	if exists == nil {
		exists = func(path string) bool { _, err := os.Stat(path); return err == nil }
	}
	if p.term, err = worker.ChooseTerminal(terminal, os.Getenv("STEWARD_TERMINAL"), cfg.Terminal, cfg.Terminals, exists); err != nil {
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
	// 탭의 worker run은 실행할 때 설정 workerWritableDirs(--writable-dirs)·git 쓰기 경로(--git-dirs)를 다시 찾아 덧붙인다.
	if p.tabCmd, err = worker.TabCommand(exe, p.w.CLI, p.w.Worktree, p.argv, p.promptIdx, p.snapshot,
		worker.SupportsWritableDirs(p.w.CLI) && len(cfg.WorkerWritableDirs) > 0, worker.SupportsGitDirs(p.w.CLI), p.w.Slug); err != nil {
		return startPlan{}, err
	}
	p.launcher = worker.TerminalLauncher(p.term, "worker:"+slug, p.w.Worktree, p.tabCmd)
	p.untrusted = untrustedRoots(cfg, rec)
	return p, nil
}

// untrustedRoots는 관리 세션(상태 폴더·allowedWritePaths)이나 워커(저장소·worktree)가 쓸 수 있는 곳이다.
// 그 아래의 실행 파일(워커 CLI·workerWritableDirs의 command)은 쓰지 않는다.
func untrustedRoots(cfg config.Config, rec state.Worktree) []string {
	return append([]string{cfg.StateDir, rec.RepoRoot, filepath.Dir(rec.Path), cfg.WorktreeDir}, cfg.AllowedWritePaths...)
}

// findWritableDirs는 설정 workerWritableDirs를 dir(worktree)에서 풀어 덧붙일 경로를 돌려준다.
// cli가 지원하지 않거나 설정이 없으면 찾지 않는다. 상태 폴더·설정 폴더·저장소와 겹치는 경로는 받지 않는다
// (워커가 steward 기록·설정이나 메인 저장소의 훅·설정을 고칠 수 있게 됨). 쓸 수 없는 항목은 stderr에
// 경고 한 줄씩 남기고 건너뛴다(워커는 그대로 띄움).
func (a app) findWritableDirs(cfg config.Config, cli, dir string, rec state.Worktree, untrusted []string) []string {
	if !worker.SupportsWritableDirs(cli) || len(cfg.WorkerWritableDirs) == 0 {
		return nil
	}
	run := a.dirCommand
	if run == nil {
		run = func(dir string, argv []string) (string, error) {
			exe, err := worker.ResolveCommand(argv[0], untrusted, nil)
			if err != nil {
				return "", err
			}
			return worker.RunDirCommand(exe, argv[1:], dir)
		}
	}
	check := func(p string) error {
		if err := cfg.CheckWorkerWritableDir(p); err != nil {
			return err
		}
		if worker.Overlaps(p, rec.RepoRoot) {
			return fmt.Errorf("저장소(%s)와 겹칩니다: %s", rec.RepoRoot, p)
		}
		return nil
	}
	dirs, warns := worker.WritableDirs(dir, cfg.WorkerWritableDirs, run, check)
	for _, w := range warns {
		fmt.Fprintf(a.stderr, "steward: 쓰기 허용하지 않습니다: %s\n", w)
	}
	return dirs
}

// findGitDirs는 dir(worktree)에서 codex가 git 커밋에 쓰는 worktree 밖 경로를 찾는다. codex가 아니면 찾지 않는다.
// git이 없거나 실패하면 stderr에 경고 한 줄만 남기고 nil을 돌려준다(워커는 그대로 띄움).
// repoRoot는 기록된 메인 저장소로, gitdir·공통 디렉터리가 그 저장소의 것인지 확인하는 데 쓴다.
func (a app) findGitDirs(cli, dir, repoRoot string, untrusted []string) []string {
	if !worker.SupportsGitDirs(cli) {
		return nil
	}
	run := a.gitDirs
	if run == nil {
		run = func(dir string) (string, string, error) {
			exe, err := worker.ResolveCommand("git", untrusted, nil)
			if err != nil {
				return "", "", err
			}
			return worker.RunGitDirs(exe, dir)
		}
	}
	dirs, err := worker.GitWritableDirs(dir, repoRoot, run)
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: git 쓰기 경로를 허용하지 않습니다: %v\n", err)
		return nil
	}
	return dirs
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
	fmt.Fprintf(a.stdout, "워커:      %s (%s)\n", p.w.Slug, p.w.CLI)
	fmt.Fprintf(a.stdout, "모델:      %s (출처: %s)\n", p.model, p.modelSource)
	switch {
	case p.effortApplied:
		fmt.Fprintf(a.stdout, "effort:    %s (워커 기록, --effort)\n", p.w.Effort)
	case p.effortWarning != "":
		fmt.Fprintf(a.stdout, "effort:    경고: %s\n", p.effortWarning)
	}
	fmt.Fprintf(a.stdout, "worktree:  %s\n", p.w.Worktree)
	if p.baseFrom != "" {
		fmt.Fprintf(a.stdout, "base-from: %s (기존 worktree의 생성 기준은 변경하지 않음)\n", p.baseFrom)
	}
	fmt.Fprintf(a.stdout, "지시문:    %s (%d바이트)\n", p.promptPath, p.promptBytes)
	for _, w := range p.taskCheckWarnings {
		fmt.Fprintf(a.stdout, "           경고: %s\n", w)
	}
	if p.resultLine {
		fmt.Fprintf(a.stdout, "결과:      지시문 끝에 결과 줄(%s) 안내를 덧붙임. 종료 코드와 별개로 이 줄로 작업 결과를 기록\n", worker.ResultMarker)
	}
	switch {
	case p.sessionID != "":
		fmt.Fprintf(a.stdout, "세션:      %s (--session-id로 지정, 실행하면 workers.json에 기록)\n", p.sessionID)
	case p.w.CLI == config.CLICodex:
		fmt.Fprintln(a.stdout, "세션:      실행 후 새 rollout의 session_meta.id를 찾아 workers.json에 자동 기록")
	default:
		fmt.Fprintf(a.stdout, "세션:      %s는 세션 id를 기록하지 않습니다\n", p.w.CLI)
	}
	switch {
	case !worker.SupportsWritableDirs(p.w.CLI):
		fmt.Fprintf(a.stdout, "쓰기:      %s는 쓰기 허용 경로를 덧붙이지 않습니다\n", p.w.CLI)
	case len(p.writableDirs) > 0:
		fmt.Fprintf(a.stdout, "쓰기:      %s (--add-dir로 쓰기 허용)\n", strings.Join(p.writableDirs, ", "))
	default:
		fmt.Fprintln(a.stdout, "쓰기:      없음(설정 workerWritableDirs에서 덧붙일 경로 없음)")
	}
	switch {
	case !worker.SupportsGitDirs(p.w.CLI):
		fmt.Fprintf(a.stdout, "git:       %s는 git 쓰기 경로를 덧붙이지 않습니다\n", p.w.CLI)
	case len(p.gitDirs) > 0:
		fmt.Fprintf(a.stdout, "git:       %s (--add-dir로 쓰기 허용)\n", strings.Join(p.gitDirs, ", "))
	default:
		fmt.Fprintln(a.stdout, "git:       없음(덧붙이지 않음)")
	}
	if p.w.Project != "" {
		fmt.Fprintf(a.stdout, "프로젝트:  %s\n", p.w.Project)
	}
	for _, r := range p.w.Resources {
		fmt.Fprintf(a.stdout, "작업 리소스: %s %s (프로젝트 %s)\n", accessLabel(r.Access), r.Path, r.Project)
	}
	if len(p.taskWrites) > 0 {
		fmt.Fprintf(a.stdout, "           쓰기: %s (--add-dir, 이 작업에만)\n", strings.Join(p.taskWrites, ", "))
	}
	if len(p.taskReads) > 0 {
		fmt.Fprintf(a.stdout, "           읽기: %s (--allowedTools에 더함, 없으면 붙임. 이 작업에만)\n", strings.Join(p.taskReads, ", "))
	}
	if p.w.CLI == config.CLICodex && hasRead(p.w.Resources) {
		fmt.Fprintln(a.stdout, "           읽기: codex는 따로 열지 않습니다(샌드박스가 읽기를 막지 않는 것으로 봄, 미검증)")
	}
	for _, w := range p.taskWarnings {
		fmt.Fprintf(a.stdout, "           경고: %s\n", w)
	}
	if len(p.tools) > 0 {
		fmt.Fprintf(a.stdout, "tools:     %s (--allowedTools, 출처: %s)\n", strings.Join(p.tools, ", "), p.toolsSource)
		for _, w := range p.toolWarnings {
			fmt.Fprintf(a.stdout, "           경고: %s\n", w)
		}
	} else {
		fmt.Fprintf(a.stdout, "tools:     %s %s에는 허용 도구를 덧붙이지 않습니다\n", p.w.CLI, p.mode)
	}
	if p.mode == worker.ModeHeadless {
		fmt.Fprintf(a.stdout, "모드:      %s\n", p.mode)
		fmt.Fprintf(a.stdout, "로그:      %s\n", p.logPath)
		fmt.Fprintf(a.stdout, "명령:      %s\n", worker.ShellJoin(p.shownArgv))
		fmt.Fprintln(a.stdout, "(dry-run: 실행하지 않았습니다. 실제로는 steward worker run과 같은 경로로 실행합니다)")
		return
	}
	fmt.Fprintf(a.stdout, "모드:      %s (%s)\n", p.mode, p.term.Name)
	fmt.Fprintf(a.stdout, "탭 명령:   %s\n", p.tabCmd)
	fmt.Fprintf(a.stdout, "실행기:    %s\n", worker.ShellJoin(p.launcher))
	fmt.Fprintln(a.stdout, "(dry-run: 탭을 열지 않았고 지시문 사본도 쓰지 않았습니다)")
}

func hasRead(rs []state.TaskResource) bool {
	for _, r := range rs {
		if r.Access == project.AccessRead {
			return true
		}
	}
	return false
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
	fmt.Fprint(logf, worker.LogStartLine(a.clock(), p.w.Slug, p.w.CLI, p.model))
	fmt.Fprintf(a.stdout, "워커 %s(%s, %s)를 헤드리스로 실행합니다. 로그: %s\n", p.w.Slug, p.w.CLI, p.model, p.logPath)
	// 세션 id: claude는 워커가 시작되면 미리 정한 id를, codex는 워커가 도는 동안 새 rollout에서 찾은 id를 기록한다.
	// codex 스냅샷은 실행 직전에 찍어 실행 전에 있던 rollout을 고르지 않고, 찾기·기록은 워커 프로세스가 시작된
	// 뒤에만 한다(명령 확인·잠금 등에서 막혀 시작하지 못하면 다른 프로세스의 rollout을 기록하지 않음).
	var onStarted func()
	var stopCodex func() sessionResult
	switch {
	case p.sessionID != "":
		onStarted = func() { a.reportWorkerSession(cfg, p.w, p.sessionID) }
	case p.w.CLI == config.CLICodex:
		cw := newCodexWatch(cfg, p.w)
		onStarted = func() { stopCodex = a.watchCodexSession(cfg, p.w, cw) }
	}
	// stdin은 비워 둔다(claude -p 등이 관리 세션의 입력을 기다리지 않게).
	code := a.execWorker(cfg, workerExec{
		cli: p.w.CLI, dir: p.w.Worktree, slug: p.w.Slug, argv: p.argv, writableDirs: p.writableDirs, gitDirs: p.gitDirs,
		stdin: strings.NewReader(""), stdout: logf, stderr: logf, onStarted: onStarted,
	})
	// onStarted는 execWorker 안에서(같은 고루틴) 불리므로 여기서 stopCodex를 읽어도 된다. 시작하지 못했으면 nil이다.
	if stopCodex != nil {
		a.reportCodexSession(p.w, stopCodex())
	}
	fmt.Fprint(logf, worker.LogExitLine(code))
	fmt.Fprintf(a.stdout, "워커 %s 종료 코드 %d (로그: %s)\n", p.w.Slug, code, p.logPath)
	return code
}

// startTerminal은 터미널 앱 새 탭에서 대화형 워커를 띄운다. 탭이 열리면 세션 id를 기록하고 돌아온다.
// claude는 미리 정한 id를 바로 기록하고, codex는 짧은 시간(sessionWait)만 새 rollout을 찾는다.
// 못 찾아도 실패가 아니다(status는 worktree 기준으로 추정한다).
func (a app) startTerminal(cfg config.Config, p startPlan) int {
	launch := a.launch
	launcher := p.launcher
	if launch == nil {
		if p.term.MacOnly() && runtime.GOOS != "darwin" {
			return a.fail(fmt.Errorf("터미널 프리셋 %s는 macOS에서만 쓸 수 있습니다(설정 terminal.command로 명령 템플릿을 적거나 --mode headless를 쓰세요)", p.term.Name))
		}
		var err error
		if launcher, err = worker.ResolveLauncher(launcher, p.untrusted, nil); err != nil {
			return a.fail(fmt.Errorf("터미널 명령을 쓸 수 없습니다: %w", err))
		}
		launch = func(argv []string) ([]byte, error) { return exec.Command(argv[0], argv[1:]...).CombinedOutput() }
	}
	var cw codexWatch
	if p.w.CLI == config.CLICodex {
		cw = newCodexWatch(cfg, p.w)
	}
	out, err := launch(launcher)
	if err != nil {
		return a.fail(fmt.Errorf("터미널 탭을 열지 못했습니다(%s): %v %s", p.term.Name, err, strings.TrimSpace(string(out))))
	}
	fmt.Fprintf(a.stdout, "워커 %s(%s, %s)를 %s 새 탭에서 열었습니다: %s\n", p.w.Slug, p.w.CLI, p.model, p.term.Name, p.w.Worktree)
	switch {
	case p.sessionID != "":
		a.reportWorkerSession(cfg, p.w, p.sessionID)
	case p.w.CLI == config.CLICodex:
		ctx, cancel := context.WithTimeout(context.Background(), a.sessionWaitTimeout())
		var res sessionResult
		if res.id = pollSession(ctx, a.sessionPollInterval(), cw.find); res.id != "" {
			res.ok, res.err = a.recordWorkerSession(cfg, p.w, res.id)
		}
		cancel()
		a.reportCodexSession(p.w, res)
	}
	return exitOK
}
