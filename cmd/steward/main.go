// steward는 관리 전용 Claude Code 세션을 위한 CLI다. 서브커맨드 분기만 맡는다.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/hook"
	"github.com/nowgnas/steward/internal/notify"
	"github.com/nowgnas/steward/internal/project"
	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/retro/transcript"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

var version = "dev"

const (
	exitOK           = 0
	exitError        = 1
	exitUsage        = 2
	exitNoCLI        = 3 // route --live: 후보 CLI가 모두 쿨다운
	exitUnknownModel = 4 // review check: 등급표에 없는 모델이 있어 판단 불가
	exitCheckFail    = 5 // review check: 등급 미달·같은 계열
	exitPolicy       = 5 // retro --create-pr: 정책 차단(retro.enabled·allowedRepos·저장소 범위 원격 인증·전송 설정)
)

const usageText = `steward — 관리만 하는 Chief of Staff 세션용 도구

사용법:
  steward hook pre-tool-use                 Claude Code PreToolUse 판정(stdin JSON)
  steward hook session-touch                Claude Code PostToolUse 등록 전용(판정 없음, 출력 없음, 항상 0)
                                            steward로 시작하는 Bash 명령을 쓴 세션을 hook 없는 관리 세션으로 기록
  steward hook codex-session                Codex lifecycle hook 관리 세션 등록(stdin JSON, 출력 없음, 항상 0)
  steward route --task <fix|impl|design|review|read|docs|general> [--impl <cli>] [--live] [--json]   (--impl은 review 전용)
                                            --live: 쿨다운 중인 CLI를 건너뛰고 고름
  steward route --table [--markdown]        작업 유형 × CLI 배정표
  steward route report --cli <claude|codex|agy|cursor> --status <ok|limited> [--reset <RFC3339>] [--json]
                                            실행 결과(한도·리셋 시각)를 쿨다운 기록에 반영
  steward worker run --cli <claude|codex|agy|cursor> [--dir <worktree>] [--slug <slug>] [--writable-dirs] [--git-dirs] [--stdin] -- <명령...>
                                            기록된 worktree에서 워커 CLI를 실행하고 한도 오류를 감지해 기록
                                            (종료 코드는 워커 명령의 값을 그대로 돌려줌. 모델 미지원 오류는 한도와 구분해 알림)
  steward worker start <slug> --prompt-file <slug>/task.md [--mode headless|terminal] [--terminal <이름>] [--base-from remote|local] [--dry-run]
                                            상대 경로는 상태 폴더 notes/ 기준(앞의 notes/ 하나는 생략 가능).
                                            절대 경로도 받으며, ~/로 시작하는 경로는 홈 폴더 기준으로 풉니다(따옴표로 감싸도 됩니다).
                                            워커 기록의 CLI·모델·worktree로 지시문 파일을 넘겨 워커를 띄움
                                            (모델이 비면 route 추천 모델. headless: worker run 경로로 실행, 출력은
                                            상태 폴더 logs/<slug>.log. terminal: 설정 terminal의 새 탭, 기본 macOS Terminal.app)
  steward worker add <slug> --cli <cli> [--model <모델>] [--effort <low|medium|high|xhigh|max>] [--worktree <경로>] [--session <id>] [--read <경로>]... [--write <폴더>]... [--json]
                                            워커 기록 추가(상한 안이면 running, 넘으면 waiting)
                                            --read·--write: 이 작업에만 줄 worktree 밖 경로(등록된 프로젝트 안,
                                            쓰기는 그 프로젝트의 taskWritePaths 안만. claude·codex만)
  steward worker update <slug> [--status <waiting|running|reviewing|review|blocked|done>] [--model <모델>] [--effort <값|default>] [--session <id>] [--force] [--json]
                                            상태·모델·세션 변경. 값 없이 부르면 갱신 시각만 바꿈
                                            (reviewing=에이전트 교차 리뷰 중, review=사람 리뷰 대기)
                                            (완료·사람 리뷰·막힘으로 바뀌면 설정 notify에 따라 Slack 알림.
                                            에이전트 리뷰는 알리지 않음)
                                            done 전환: 통과 못 한 리뷰 게이트가 열려 있으면 거부(review dismiss 뒤
                                            또는 --force, 이벤트에 기록). 근거 대조 불일치·보존된 기록에 리뷰 판정 없음은 stderr 경고만
  steward worker intervene <slug> --kind <test|commit|fix|rerun|other> [--note <text>]
                                            --note에 경로·비밀을 넣지 마세요
  steward worker feedback <slug> --kind <redo|reject|wrong> [--category <spec|verify|scope|style|other>] [--repo <경로>] [--json]
                                            사용자가 재지시·불수용·오작업을 지적한 것을 기록(자유 텍스트 없음, 기록 실패 시 1).
                                            저장소는 워커 기록에서, worker remove 뒤에는 --repo로 지정
  steward worker list [--json]              워커 기록 목록
  steward worker stale [--idle <기간>] [--json]
                                            완료됐거나 오래 갱신되지 않은 워커 목록(종료는 하지 않음)
  steward worker remove <slug> [--force]    워커 기록 삭제(완료가 아니면 --force)
  steward worker doctor <slug> [--write <경로>]... [--net <host[:port]>]... [--port <n>]... [--cmd <명령>]... [--json]
                                            워커가 쓸 실행 환경(실행 파일·쓰기 경로·네트워크·로컬 포트·명령 허용)을
                                            미리 진단(고치지 않음, 막는 항목이 있으면 5)
  steward review record --slug <slug> --cli <cli> --model <model> [--new] [--json]
                                            구현에 쓴 CLI·모델 기록(폴백하면 누적, --new는 이전 기록 보관 후 새로 시작)
  steward review check --slug <slug> --cli <cli> --model <model> [--json]
                                            리뷰 모델이 다른 계열·동급 이상인지 확인(통과 0, 판단 불가 4, 불통과 5)
  steward review format [--file <경로>] [--slug <slug>] [--json]
                                            리뷰 결과(Markdown·JSON)를 '꼭 고칠 것'·'개선할 것'으로 정리(stdin)
  steward review dismiss --slug <slug> --reason <사유> [--json]
                                            통과하지 못한 리뷰 게이트를 사람이 재리뷰하지 않기로 정함(통과로 바꾸지 않음,
                                            사유와 함께 기록하고 status Attention에서 뺌)
  steward review risk <slug> [--json]      worktree 변경(기록된 기준 커밋 대비)의 위험도(낮음·보통·높음)와 근거를
                                            규모·테스트 변경·민감 경로 규칙으로 표시(표시만, 자동 머지 없음, 읽기 전용).
                                            저장소별 민감 경로는 설정 reviewSensitivePathsByRepo(기본값에 더함)
  steward handoff check [--json]           관리 세션 인계 메모(notes/_session/handoff.md)에서 대체된 결정을 따르는 항목·
                                            겹친 slug·여러 작성자(충돌, 종료 코드 5)와 오래된 메모·승인 대기(주의)를 찾음
  steward task check <slug> [--json]        notes/<slug>/task.md 지시문에 목표·범위·완료 기준·검증·멈출 조건이 있는지 확인(경고만).
                                            워커 기록과 허용 도구가 있으면 검증 명령도 함께 점검한다.
  steward harness check [--file <경로>]... [--json]
                                            관리 세션 하네스 지시(설치된 cos 스킬·cos.local.md·--file 문서)와 설정 파일에서
                                            없는 steward 명령·플래그, 설정에 없는 키를 파일·줄과 함께 찾음(읽기 전용, 경고만)
  steward wt create <slug> [--repo <경로>|--project <id>] [--base <브랜치>] [--base-from remote|local] [--branch <이름>] [--json]
  steward wt list [--repo <경로>|--project <id>] [--base <브랜치>] [--json]
  steward wt clean [--dry-run|--apply] [--include-fresh] [--keep-artifacts] [--discard-ignored] [--repo <경로>|--project <id>] [--base <브랜치>] [--json]
  steward report [--since <duration>|--from <RFC3339> --to <RFC3339>] [--json]
  steward retro [--since <기간>|--from <날짜> --to <날짜>] [--min-count <N>] [--output <경로>] [--json] [--include-transcripts] [--dry-run] [--create-pr --repo <경로>] [--patch]
                                            재지시·불수용·오작업 신호(explicit·inferred·운영 지표)와 원인 후보를 분석(기본 읽기 전용,
                                            날짜는 YYYY-MM-DD(KST) 또는 RFC3339). --output: 로컬 파일 저장, --dry-run: PR 미리보기.
                                            --create-pr: 설정 retro(enabled·allowedRepos 정확 일치)를 통과하고 minCount 이상일 때만
                                            개선안 Draft PR 생성(정책 차단 5, 미달·중복은 건너뛰고 0, 머지 없음).
                                            --min-count: 1 이상, 설정 retro.minCount보다 높일 때만 효과(낮출 수 없음)
                                            --include-transcripts: 허용 저장소로 귀속된 로컬 세션 기록의 사용자 발화를 보조 분류(transcript,
                                            개수만, 합계·minCount에 넣지 않음)
                                            --patch: 문서 대신 원인 후보 대상 파일의 자동 패치. --dry-run은 계획만,
                                            --create-pr은 임시 worktree에서 로컬 claude로 고친 뒤 범위·go vet 검사를 통과할 때만
                                            Draft PR(retro/patch-날짜). --dry-run·--create-pr 없이 쓰면 사용법 오류
  steward status [--watch|-w [--interval <기간>] [--all]] [--compact|--json] [--no-color] [--width <칸>] [--repo <경로>] [--events <N>]
  steward repos [--limit <N>] [--json]
                                            확인 필요·워커·CLI 쿨다운·worktree·최근 이벤트를 한 화면에 표시
                                            --watch: 실시간 대시보드(기본 2s, Ctrl+C로 종료), --compact: 한 줄 요약
                                            --watch 키(터미널): j/k·↓/↑ 한 줄, space/b 한 화면, g/G 처음/끝, d Done 펼치기, q 종료
                                            --all: Done 워커를 펼친 채 시작
  steward project list [--json]            설정 projects에 사용자가 등록한 프로젝트(저장소 루트)와 관리 문서 폴더
                                            (notes/_projects/<id>)를 표시. 등록은 사용자가 설정 파일로만 함
  steward project doctor [--cwd <절대 경로>] [--read <경로>]... [--write <경로>]... [--json]
                                            관리 세션이 경로를 읽고 쓸 때 막는 계층(steward 정책·CLI 작업 폴더·경로 오류)을
                                            나눠 진단(고치지 않음, 막는 항목이 있으면 5. CLI 칸은 steward-open 기준 추정)
  steward project launch-args [--cwd <절대 경로>]
                                            관리 세션 CLI에 더할 --add-dir 인자(메모 폴더·등록된 프로젝트 루트)를
                                            인자마다 NUL로 끝내 출력. 등록이 없으면 출력 없음(steward-open이 씀)
  steward git [-C <경로>]... <status|diff|log|show|ls-files|rev-parse> [인자...]
                                            저장소 설정의 외부 프로그램(fsmonitor·외부 diff·textconv·filter·merge
                                            드라이버·gpg.program·pager·man viewer·훅·원격 helper)을 끈 채로 git 조회를
                                            실행(종료 코드는 git의 값. 되돌리는 옵션·--output·status -v·--help·
                                            --remerge-diff는 사용법 오류)
  steward terminal list                    사용 가능한 터미널 이름과 기본값 표시
  steward terminal launcher [--terminal <이름>] [--title <제목>] --dir <절대 경로> -- <셸 명령>
                                            설정 terminal로 새 탭을 열 명령을 인자마다 NUL로 끝내 출력(실행하지 않음.
                                            steward-open이 씀)
  steward version
  steward help

종료 코드: 0 성공, 1 실행 오류, 2 사용법 오류, 3 사용 가능한 CLI 없음(route --live),
          4 판단 불가(review check: 등급표에 없는 모델), 5 검사 불통과(review check, handoff check 충돌, worker doctor·project doctor 막는 항목, retro --create-pr 정책 차단)
`

type app struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
	now    func() time.Time // 테스트에서 시계를 고정한다. nil이면 time.Now
	// 아래는 테스트에서만 바꾼다. 0 값이면 실제 값을 쓴다.
	ctx            context.Context      // status --watch의 상위 ctx(nil이면 Background)
	tty            func(io.Writer) bool // 출력이 터미널인지(nil이면 worker.IsTerminal)
	stdinTTY       func() bool          // stdin이 터미널인지(nil이면 worker.IsTerminal(stdin))
	notifyEndpoint string               // Slack API 주소(빈 값이면 실제 주소)
	notifyClient   notify.Doer          // Slack 전송기(nil이면 기본 클라이언트)
	appExists      func(string) bool    // 터미널 앱 설치 여부(nil이면 os.Stat)
	// dirCommand는 worktree에서 설정 workerWritableDirs의 command를 실행한다(nil이면 PATH에서 실행 파일을 찾음).
	dirCommand worker.DirCommandFunc
	// gitDirs는 worktree에서 gitdir·공통 디렉터리를 찾는다(nil이면 PATH의 git).
	gitDirs worker.GitDirsFunc
	// doctorProbes는 worker doctor의 시스템 호출(DNS·연결·권한)이다(빈 값은 실제 구현).
	doctorProbes worker.Probes
	// newSessionID는 claude 워커의 세션 id를 만든다(nil이면 worker.NewSessionID).
	newSessionID func() (string, error)
	// launch는 터미널 탭을 여는 명령을 실행한다(nil이면 실행 파일을 확인한 뒤 실제 명령 실행. 프리셋은 macOS에서만).
	launch func(argv []string) ([]byte, error)
	// lookPath는 terminal launcher가 터미널 실행 파일을 PATH에서 찾는다(nil이면 exec.LookPath).
	lookPath func(string) (string, error)
	// goos는 terminal launcher가 보는 OS다(빈 값이면 runtime.GOOS).
	goos string
	// sessionPoll·sessionWait은 codex 세션 id를 찾는 간격과 terminal 탭을 연 뒤 기다리는 최대 시간이다(0이면 기본값).
	sessionPoll, sessionWait time.Duration
	// watchInput은 status --watch의 키 입력이다(nil이면 stdin이 터미널일 때 stdin).
	watchInput io.Reader
	// termHeight는 status --watch가 쓰는 터미널 행 수다(nil이면 stdout 터미널에서 읽음).
	termHeight func() int
	// openIDE는 status --watch의 o 메뉴가 worktree를 IDE로 여는 함수다(nil이면 status.IDELauncher{}.Open).
	openIDE func(ide status.IDE, path string) error
	// appendEvent는 실패하면 명령도 실패해야 하는 이벤트(review dismiss)를 기록한다(nil이면 상태 폴더에 기록).
	appendEvent func(state.Event) error
	// retroRunner는 retro·worker feedback의 git·gh 실행기다(nil이면 PATH의 git·gh).
	retroRunner retro.Runner
	// retroPatcher·retroVerifier는 retro --patch의 로컬 CLI 패치 실행기와 go vet 검사기다(nil이면 claude·go vet).
	retroPatcher  retro.Patcher
	retroVerifier retro.Verifier
	// transcriptResolver는 retro --include-transcripts의 cwd → 저장소 확인기다(nil이면 safegit으로 git 실행).
	transcriptResolver transcript.Resolver
}

func (a app) clock() time.Time {
	if a.now != nil {
		return a.now()
	}
	return time.Now()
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
	case "worker":
		return a.runWorker(args[1:])
	case "review":
		return a.runReview(args[1:])
	case "handoff":
		return a.runHandoff(args[1:])
	case "task":
		return a.runTask(args[1:])
	case "harness":
		return a.runHarness(args[1:])
	case "report":
		return a.runReport(args[1:])
	case "retro":
		return a.runRetro(args[1:])
	case "status":
		return a.runStatus(args[1:])
	case "repos":
		return a.runRepos(args[1:])
	case "project":
		return a.runProject(args[1:])
	case "git":
		return a.runGit(args[1:])
	case "terminal":
		return a.runTerminal(args[1:])
	case "version", "--version":
		fmt.Fprintf(a.stdout, "steward %s\n", version)
		return exitOK
	case "help", "-h", "--help":
		fmt.Fprint(a.stdout, usageText)
		return exitOK
	}
	return a.usage("알 수 없는 명령입니다: %s", args[0])
}

// loadConfig는 명령이 읽은 설정으로 이전 터미널 설정을 안내한다. hook은 config.Load를 직접 쓴다.
func (a app) loadConfig() (config.Config, error) {
	cfg, err := config.Load()
	if err == nil {
		if warning := cfg.TerminalWarning(os.Getenv("STEWARD_TERMINAL")); warning != "" {
			fmt.Fprintln(a.stderr, "steward: 경고: "+warning)
		}
	}
	return cfg, err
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
	if len(args) != 1 {
		return a.usage("사용법: steward hook <pre-tool-use|session-touch|codex-session>")
	}
	switch args[0] {
	case "pre-tool-use":
		hook.Run(a.stdin, a.stdout, config.Load)
	case "session-touch":
		// PostToolUse용 등록 전용 hook. 어떤 입력에도 출력 없이 0으로 끝난다.
		hook.SessionTouch(a.stdin, a.stdout, config.Load)
	case "codex-session":
		// Codex SessionStart·PostToolUse용 등록 전용 hook. 실패해도 CLI 동작을 막지 않는다.
		hook.CodexSessionTouch(a.stdin, a.stdout, config.Load)
	default:
		return a.usage("사용법: steward hook <pre-tool-use|session-touch|codex-session>")
	}
	return exitOK
}

// newFlagSet은 오류 메시지를 직접 한국어로 쓰도록 flag 패키지 출력을 끈다.
func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if flagSetCreated != nil {
		flagSetCreated(name, fs)
	}
	return fs
}

// flagSetCreated는 테스트가 명령별 플래그 정의를 모을 때만 쓴다(harness check 명령 표 대조). 실행 중에는 nil이다.
var flagSetCreated func(name string, fs *flag.FlagSet)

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
	// 첫 인자가 -로 시작하지 않으면 하위 명령이다(#1 CLI 확장 규칙).
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if args[0] == "report" {
			return a.runRouteReport(args[1:])
		}
		return a.usage("알 수 없는 route 하위 명령입니다: %s", args[0])
	}
	fs := newFlagSet("route")
	task := fs.String("task", "", "")
	impl := fs.String("impl", "", "")
	table := fs.Bool("table", false, "")
	markdown := fs.Bool("markdown", false, "")
	asJSON := fs.Bool("json", false, "")
	live := fs.Bool("live", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("route는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}

	if *table {
		if *task != "" || *impl != "" || *asJSON || *live {
			return a.usage("--table은 --task, --impl, --json, --live와 함께 쓸 수 없습니다")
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
	if *live {
		return a.routeLive(*task, *impl, *asJSON)
	}
	if *asJSON {
		return a.writeJSON(rec)
	}
	fmt.Fprint(a.stdout, route.FormatText(rec))
	return exitOK
}

// routeLive는 쿨다운 기록을 읽어 쿨다운 중인 CLI를 건너뛴 추천을 출력한다.
// 모든 후보가 쿨다운이면 결과를 출력하고 종료 코드 3을 돌려준다.
func (a app) routeLive(task, impl string, asJSON bool) int {
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	limits, err := state.Open(cfg.StateDir).ListLimits()
	if err != nil {
		return a.fail(err)
	}
	rec, err := route.Live(task, impl, limits, cfg.Models, a.clock())
	code := exitOK
	switch {
	case errors.Is(err, route.ErrAllCooldown):
		code = exitNoCLI
	case err != nil:
		return a.fail(err)
	}
	if asJSON {
		if c := a.writeJSON(rec); c != exitOK {
			return c
		}
	} else {
		fmt.Fprint(a.stdout, route.FormatLiveText(rec))
	}
	if code == exitNoCLI {
		fmt.Fprintf(a.stderr, "steward: %v\n", err)
	}
	return code
}

// reportOutput은 `steward route report --json` 출력 형식이다.
type reportOutput struct {
	Version int        `json:"version"`
	CLI     string     `json:"cli"`
	Status  string     `json:"status"`
	Until   *time.Time `json:"until,omitempty"`
}

func (a app) runRouteReport(args []string) int {
	fs := newFlagSet("route report")
	cli := fs.String("cli", "", "")
	status := fs.String("status", "", "")
	resetArg := fs.String("reset", "", "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("route report는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	if *cli == "" || *status == "" {
		return a.usage("사용법: steward route report --cli <%s> --status <%s|%s> [--reset <RFC3339>]",
			strings.Join(route.KnownCLIs(), "|"), route.StatusOK, route.StatusLimited)
	}
	if *resetArg != "" && *status != route.StatusLimited {
		return a.usage("--reset은 --status %s와 함께 씁니다", route.StatusLimited)
	}
	// CLI·상태 값은 설정을 읽기 전에 확인해 사용법 오류(2)로 돌려준다.
	if _, _, err := route.ApplyReport(nil, *cli, *status, time.Time{}, a.clock(), 0); err != nil {
		return a.usage("%v", err)
	}

	now := a.clock()
	var reset time.Time
	if *resetArg != "" {
		t, err := time.Parse(time.RFC3339, *resetArg)
		switch {
		case err != nil:
			fmt.Fprintf(a.stderr, "steward: 경고: 리셋 시각을 해석할 수 없어 기본 쿨다운을 적용합니다: %q\n", *resetArg)
		case !t.After(now):
			fmt.Fprintf(a.stderr, "steward: 경고: 리셋 시각이 이미 지나 기본 쿨다운을 적용합니다: %s\n", route.FormatKST(t))
		default:
			reset = t
		}
	}

	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	def := time.Duration(cfg.CooldownMinutes) * time.Minute
	var until time.Time
	err = state.Open(cfg.StateDir).UpdateLimits(func(cur []state.Limit) ([]state.Limit, error) {
		next, u, err := route.ApplyReport(cur, *cli, *status, reset, now, def)
		until = u
		return next, err
	})
	if err != nil {
		return a.fail(err)
	}
	if until.IsZero() {
		a.recordEvent(cfg, state.Event{Type: state.EventCLIRecovered, CLI: *cli, Detail: "route report"})
	} else {
		a.recordEvent(cfg, state.Event{Type: state.EventCLILimited, CLI: *cli, Detail: "route report · " + untilDetail(until)})
	}

	if *asJSON {
		out := reportOutput{Version: route.OutputVersion, CLI: *cli, Status: *status}
		if !until.IsZero() {
			out.Until = &until
		}
		return a.writeJSON(out)
	}
	if until.IsZero() {
		fmt.Fprintf(a.stdout, "%s 쿨다운 해제\n", *cli)
	} else {
		fmt.Fprintf(a.stdout, "%s 쿨다운 기록: %s까지\n", *cli, route.FormatKST(until))
	}
	return exitOK
}

func (a app) runWorktree(args []string) int {
	if len(args) == 0 {
		return a.usage("wt 하위 명령이 필요합니다: create <slug> | list | clean")
	}
	sub := args[0]
	fs := newFlagSet("wt " + sub)
	repo := fs.String("repo", "", "")
	projectID := fs.String("project", "", "")
	base := fs.String("base", "", "")
	baseFrom := fs.String("base-from", "", "")
	branch := fs.String("branch", "", "")
	asJSON := fs.Bool("json", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	apply := fs.Bool("apply", false, "")
	includeFresh := fs.Bool("include-fresh", false, "")
	keepArtifacts := fs.Bool("keep-artifacts", false, "")
	discardIgnored := fs.Bool("discard-ignored", false, "")
	switch sub {
	case "create", "list", "clean":
	default:
		return a.usage("알 수 없는 wt 하위 명령입니다: %s", sub)
	}
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	baseFromSet, branchSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "base-from":
			baseFromSet = true
		case "branch":
			branchSet = true
		}
	})
	if branchSet && (sub != "create" || *branch == "") {
		return a.usage("--branch는 wt create에서 브랜치 이름과 함께 지정하세요")
	}
	if baseFromSet && (sub != "create" || (*baseFrom != "remote" && *baseFrom != "local")) {
		return a.usage("--base-from은 wt create에서 remote 또는 local로 지정하세요")
	}
	if sub != "clean" && (*dryRun || *apply || *includeFresh || *keepArtifacts || *discardIgnored) {
		return a.usage("--dry-run, --apply, --include-fresh, --keep-artifacts, --discard-ignored는 wt clean에서만 씁니다")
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

	if *projectID != "" && *repo != "" {
		return a.usage("--project와 --repo는 함께 쓸 수 없습니다")
	}

	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	if baseFromSet {
		cfg.WorktreeBase = *baseFrom
	}
	if *projectID != "" {
		p, ok := cfg.Project(*projectID)
		if !ok {
			return a.usage("등록된 프로젝트가 아닙니다: %q (steward project list로 확인, 등록은 사용자가 설정 projects에 함)", *projectID)
		}
		*repo = p.Path
	}
	ctx := context.Background()
	m, err := worktree.Open(ctx, worktree.Options{
		Repo: *repo, Base: *base, BaseFrom: cfg.WorktreeBase, WorktreeDir: cfg.WorktreeDir, StateDir: cfg.StateDir,
		Disposable: cfg.WtCleanDisposable,
	})
	if err != nil {
		return a.fail(err)
	}

	switch sub {
	case "create":
		// worktree를 등록된 프로젝트에 묶는다. --project가 없으면 저장소 루트가 같은 등록 프로젝트를 쓴다.
		id := *projectID
		if id == "" {
			id = project.ProjectForRepo(cfg, m.MainRoot())
		}
		m.SetProject(id)
		return a.wtCreate(ctx, m, rest[0], *branch, *asJSON)
	case "list":
		return a.wtList(ctx, m, *asJSON)
	default:
		return a.wtClean(ctx, m, worktree.CleanOptions{Apply: *apply, IncludeFresh: *includeFresh,
			KeepArtifacts: *keepArtifacts, DiscardIgnored: *discardIgnored}, *asJSON)
	}
}

func (a app) wtCreate(ctx context.Context, m *worktree.Manager, slug, branch string, asJSON bool) int {
	if branch == "" && !asJSON && a.stdinIsTerminal() && a.isTerminal(a.stderr) {
		branch = a.promptBranch(slug)
	}
	res, err := m.Create(ctx, slug, branch)
	if err != nil {
		if errors.Is(err, worktree.ErrInvalidSlug) || errors.Is(err, worktree.ErrInvalidBranch) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	if asJSON {
		return a.writeJSON(res)
	}
	fmt.Fprintf(a.stdout, "worktree를 만들었습니다\n  경로:   %s\n  브랜치: %s\n  기준:   %s (%s)\n",
		res.Path, res.Branch, res.BaseRef, shortSHA(res.BaseCommit))
	if m.BaseFrom() == "local" {
		fmt.Fprintln(a.stdout, "  (local 모드)")
	} else {
		fmt.Fprintf(a.stdout, "  fetch:  %t\n", res.Fetched)
	}
	for _, w := range res.Warnings {
		fmt.Fprintf(a.stderr, "steward: 경고: %s\n", w)
	}
	return exitOK
}

// stdinIsTerminal은 사람이 터미널에서 직접 실행했는지(stdin이 TTY인지) 본다. 파이프·스크립트·에이전트 호출은 false다.
// wt create는 이것과 함께 stderr도 터미널이고 --json이 아닐 때만 묻는다. 안내가 보이지 않는 채로
// 입력을 기다리거나, pty를 잡은 자동화의 --json 호출이 멈추지 않게 하려는 것이다.
func (a app) stdinIsTerminal() bool {
	if a.stdinTTY != nil {
		return a.stdinTTY()
	}
	return worker.IsTerminal(a.stdin)
}

// promptBranch는 wt create의 브랜치 이름을 묻는다. 빈 입력(Enter)이나 읽기 실패는 기본값
// `steward/<slug>`를 뜻하는 빈 문자열을 돌려준다. 안내는 --json 출력과 섞이지 않게 stderr에 쓴다.
func (a app) promptBranch(slug string) string {
	fmt.Fprintf(a.stderr, "브랜치 이름 [%s]: ", worktree.DefaultBranch(slug))
	line, _ := bufio.NewReader(a.stdin).ReadString('\n')
	return strings.TrimSpace(line)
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
		if w.Submodule != "" {
			fmt.Fprintf(a.stdout, "  서브모듈: 확인하지 않음(서브모듈 안에서 git을 실행하지 않음) — %s\n", w.Submodule)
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

func (a app) wtClean(ctx context.Context, m *worktree.Manager, opts worktree.CleanOptions, asJSON bool) int {
	apply := opts.Apply
	rep, err := m.CleanWith(ctx, opts)
	if err != nil {
		return a.fail(err)
	}
	if apply {
		if cfg, err := config.Load(); err == nil {
			repo := a.repoIDOf(m.MainRoot())
			for _, it := range rep.Items {
				if !it.EventDone || it.Action == worktree.ActionSkip || !strings.HasPrefix(it.Branch, worktree.BranchPrefix) {
					continue
				}
				a.recordEvent(cfg, state.Event{Type: state.EventWorktreeCleaned, Slug: strings.TrimPrefix(it.Branch, worktree.BranchPrefix), Detail: it.ReasonCode, Repo: repo})
			}
		}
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
		if it.Kept != "" {
			fmt.Fprintf(a.stdout, "  보존:   %s (ignored 산출물 복사본)\n", it.Kept)
		}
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

func (a app) runWorkerRun(args []string) int {
	fs := newFlagSet("worker run")
	cli := fs.String("cli", "", "")
	dir := fs.String("dir", "", "")
	passStdin := fs.Bool("stdin", false, "")
	// --writable-dirs: 설정 workerWritableDirs를 worktree에서 풀어 쓰기 허용 경로로 덧붙인다(worker start terminal이 씀).
	// 경로는 받지 않고 steward가 설정에서 직접 찾는다(임의 경로 허용 아님).
	writableDirs := fs.Bool("writable-dirs", false, "")
	// --git-dirs: codex면 worktree의 git 쓰기 경로(gitdir·objects·refs·logs)를 찾아 덧붙인다(worker start terminal이 씀).
	// 역시 경로는 받지 않고 steward가 직접 찾는다.
	gitDirs := fs.Bool("git-dirs", false, "")
	// --slug: 작업 리소스를 찾을 워커 기록(worker start terminal이 씀). 없으면 이 worktree의 기록이 하나일 때만 씀.
	slug := fs.String("slug", "", "")
	// 워커 명령의 옵션을 steward가 해석하지 않도록 플래그는 명령 앞에만 받는다(-- 뒤는 그대로 넘김).
	if err := fs.Parse(args); err != nil {
		return a.usage("%s", flagError(err))
	}
	argv := fs.Args()
	if !config.IsKnownCLI(*cli) {
		return a.usage("--cli가 필요합니다 (%s)", strings.Join(route.KnownCLIs(), "|"))
	}
	if len(argv) == 0 {
		return a.usage("실행할 명령이 없습니다: steward worker run --cli %s -- <명령...>", *cli)
	}
	if *slug != "" && !worktree.ValidSlug(*slug) {
		return a.usage("%v: %q", worktree.ErrInvalidSlug, *slug)
	}

	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	wd := *dir
	if wd == "" {
		if wd, err = os.Getwd(); err != nil {
			return a.fail(err)
		}
	} else if !filepath.IsAbs(wd) {
		return a.usage("--dir은 절대 경로여야 합니다: %q", wd)
	}
	return a.execWorker(cfg, workerExec{cli: *cli, dir: wd, slug: *slug, argv: argv, findWritableDirs: *writableDirs,
		findGitDirs: *gitDirs, stdin: a.stdin, discardUnsafeStdin: !*passStdin, stdout: a.stdout, stderr: a.stderr})
}

// addTaskResources는 worktree path의 워커 기록에 남은 작업 리소스를 argv에 붙인다. 쓰기는 --add-dir, claude 읽기는
// --allowedTools의 Read 규칙이다(없으면 붙임). 기록의 CLI와 실행 CLI가 다르면 붙이지 않는다. slug가 있으면 그 기록을 쓰고, 없으면 이 worktree의 완료되지 않은 기록이 하나일 때만 쓴다
// (여럿이면 어느 작업의 리소스인지 알 수 없어 붙이지 않고 경고).
func (a app) addTaskResources(cfg config.Config, cli, path, slug string, argv []string) []string {
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 기록을 읽지 못해 작업 리소스를 붙이지 않았습니다: %v\n", err)
		return argv
	}
	var candidates []state.Worker
	for _, w := range list {
		if samePath(w.Worktree, path) && w.Status != worker.StatusDone {
			candidates = append(candidates, w)
		}
	}
	var pick *state.Worker
	switch {
	case slug != "":
		for i := range candidates {
			if candidates[i].Slug == slug {
				pick = &candidates[i]
			}
		}
		if pick == nil {
			fmt.Fprintf(a.stderr, "steward: 경고: 이 worktree에 진행 중인 워커 %s 기록이 없어 작업 리소스를 붙이지 않았습니다\n", slug)
			return argv
		}
	case len(candidates) == 1:
		pick = &candidates[0]
	default:
		for _, w := range candidates {
			if len(w.Resources) > 0 {
				fmt.Fprintln(a.stderr, "steward: 경고: 이 worktree에 워커 기록이 여럿이라 작업 리소스를 붙이지 않았습니다(--slug로 지정)")
				break
			}
		}
		return argv
	}
	if len(pick.Resources) == 0 {
		return argv
	}
	if pick.CLI != cli {
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 %s는 %s 기록이라 %s 실행에 작업 리소스를 붙이지 않았습니다\n", pick.Slug, pick.CLI, cli)
		return argv
	}
	reads, writes, warnings := project.TaskResourceArgs(cfg, cli, *pick)
	for _, msg := range warnings {
		fmt.Fprintln(a.stderr, "steward: 경고: "+msg)
	}
	argv, _ = worker.AddWritableDirs(cli, argv, -1, writes)
	return worker.AddAllowedTools(cli, argv, reads)
}

// workerExec는 worker run·worker start(headless)가 함께 쓰는 실행 입력이다.
type workerExec struct {
	cli string
	dir string // 절대 경로. steward wt create로 만든 worktree 안이어야 한다
	// slug는 작업 리소스를 찾을 워커 기록이다(worker start·worker run --slug). 비면 이 worktree의 기록이 하나일 때만 쓴다.
	slug string
	argv []string // argv[0]은 경로 없는 CLI 실행 파일 이름
	// writableDirs는 명령 확인 뒤 `--add-dir`로 덧붙일 설정 workerWritableDirs 경로다(worker start가 미리 찾은 값).
	writableDirs []string
	// findWritableDirs면 writableDirs 대신 실행 직전에 설정 workerWritableDirs를 푼다(worker run --writable-dirs).
	findWritableDirs bool
	// gitDirs는 writableDirs 다음에 `--add-dir`로 덧붙일 git 쓰기 경로다(worker start가 미리 찾은 값).
	gitDirs []string
	// findGitDirs면 gitDirs 대신 실행 직전에 git 쓰기 경로를 찾는다(worker run --git-dirs).
	findGitDirs bool
	// 워커의 입출력. stdout이 터미널이면 대화형으로 보고 한도를 감지하지 않는다.
	// worker run만 파이프·소켓과 비파일 reader를 기본으로 비운다. 터미널 판정에는 원래 stdin을 쓴다.
	discardUnsafeStdin bool
	stdin              io.Reader
	stdout, stderr     io.Writer
	// onStarted는 워커 프로세스가 시작되고 PID를 기록한 직후 불린다(worker start가 세션 id 기록에 씀). 비어도 된다.
	onStarted func()
}

// execWorker는 명령 확인 → worktree 확인 → 실행 파일 확인 → 실행 → 한도·모델 오류 기록 순서로
// 워커를 실행하고 워커의 종료 코드를 돌려준다. steward 자신의 안내는 a.stderr에 쓴다.
func (a app) execWorker(cfg config.Config, x workerExec) int {
	argv := x.argv
	if err := worker.CheckCommand(x.cli, argv, cfg.CLICommands, cfg.WorkerToolsCandidates(x.cli)...); err != nil {
		return a.usage("%v", err)
	}
	rec, err := worktree.LookupWorker(context.Background(), x.dir, cfg.StateDir)
	if err != nil {
		return a.fail(err)
	}
	policy, _, _ := cfg.WorkerToolsPolicy(rec.RepoRoot)
	if err := worker.CheckCommand(x.cli, argv, cfg.CLICommands, policy[x.cli]...); err != nil {
		return a.usage("%v", err)
	}
	pats, err := worker.Patterns(x.cli, cfg.LimitPatterns)
	if err != nil {
		return a.fail(err)
	}
	ctx := context.Background()

	// 관리 세션(상태 폴더·allowedWritePaths)이나 워커(저장소·worktree)가 쓸 수 있는 곳의 실행 파일은 쓰지 않는다.
	untrusted := untrustedRoots(cfg, rec)
	exe, err := worker.ResolveCommand(argv[0], untrusted, nil)
	if err != nil {
		if errors.Is(err, worker.ErrCommandNotAllowed) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	argv = append([]string{exe}, argv[1:]...)
	// 명령 확인(CheckCommand)을 마친 뒤 steward가 스스로 찾은 설정 workerWritableDirs·git 쓰기 경로만 덧붙인다.
	extraDirs := x.writableDirs
	if x.findWritableDirs {
		extraDirs = a.findWritableDirs(cfg, x.cli, x.dir, rec, untrusted)
	}
	gitDirs := x.gitDirs
	if x.findGitDirs {
		gitDirs = a.findGitDirs(x.cli, x.dir, rec.RepoRoot, untrusted)
	}
	argv, _ = worker.AddWritableDirs(x.cli, argv, -1, append(append([]string{}, extraDirs...), gitDirs...))
	// 이 worktree 워커 기록의 작업 리소스를 지금 설정으로 다시 확인해 붙인다(승인 범위 밖이 되면 빼고 경고).
	argv = a.addTaskResources(cfg, x.cli, rec.Path, x.slug, argv)

	// 같은 worktree에 워커가 둘 뜨지 않게 실행 잠금을 잡고, 잠금 안에서 기록된 PID가 살아 있는지 본다.
	// 잠금은 PID 기록(started)부터 정리(finishWorker)까지 쥐고 있어 확인과 기록 사이에 다른 실행이 끼지 못한다.
	lock, err := state.Open(cfg.StateDir).TryRunLock(rec.Path)
	if err != nil {
		return a.fail(err)
	}
	defer lock.Release()
	if err := liveWorkerIn(cfg, rec.Path); err != nil {
		return a.fail(err)
	}

	// 이 worktree의 워커 기록이 있으면 시작·종료 때 갱신 시각과 PID를 바꿔 worker stale·status 판단에 쓴다.
	// 이벤트는 연결된 워커 slug로, 없으면 worktree slug로 남긴다.
	eventSlugs := []string{rec.Slug}
	startedPID := 0
	started := func(pid int) {
		startedPID = pid
		if slugs := a.touchWorker(cfg, rec, &pid); len(slugs) > 0 {
			eventSlugs = slugs
		}
		for _, slug := range eventSlugs {
			a.recordEvent(cfg, state.Event{Type: state.EventWorkerRunStarted, Slug: slug, CLI: x.cli})
		}
		if x.onStarted != nil {
			x.onStarted()
		}
	}
	interactive := worker.IsTerminal(x.stdout)
	stdinIsTerminal := worker.IsTerminal(x.stdin)
	stdin := x.stdin
	if x.discardUnsafeStdin && !stdinIsTerminal && shouldDiscardWorkerStdin(stdin) {
		stdin = nil
		fmt.Fprintln(x.stderr, "steward: stdin(파이프)을 워커에 넘기지 않습니다. 넘기려면 --stdin")
	}
	runStart := time.Now()
	// 근거 대조는 이 실행 동안 남은 검증 기록만 본다. 이벤트 시각은 초 단위라 실행 직전 같은 초의 기록과
	// 가르지 못하므로 시작 시점의 이벤트 로그 위치를 기억한다.
	eventMark, markErr := state.Open(cfg.StateDir).MarkEvents()
	if markErr != nil {
		fmt.Fprintf(x.stderr, "steward: 경고: 근거 대조용 이벤트 위치를 읽지 못했습니다(이번 실행의 검증 기록은 보지 않음): %v\n", markErr)
	}
	res, err := worker.Run(ctx, worker.Options{
		Argv: argv, Dir: x.dir, Stdin: stdin, Stdout: x.stdout, Stderr: x.stderr,
		Interactive: interactive, StdinIsTerminal: stdinIsTerminal, Patterns: pats,
		Started: started,
	})
	durationSec := time.Since(runStart).Seconds()
	if err != nil {
		if slugs := a.touchWorker(cfg, rec, nil); len(slugs) > 0 {
			eventSlugs = slugs
		}
		for _, slug := range eventSlugs {
			a.recordEvent(cfg, state.Event{Type: state.EventWorkerRunFailed, Slug: slug, CLI: x.cli, DurationSec: durationSec, Detail: "start failed"})
		}
		return a.fail(err)
	}
	a.recordWorkerResult(cfg, x.cli, eventSlugs, res, interactive)
	run := &state.WorkerRun{ExitCode: res.ExitCode, Result: res.Result,
		Reason: res.Report.Reason, Remaining: res.Report.Remaining, Evidence: res.Report.Evidence}
	if worker.ShouldCheckEvidence(res.Result) {
		run.EvidenceCheck = a.checkEvidence(cfg, rec, eventSlugs, res, eventMark)
	}
	a.finishWorker(cfg, rec, startedPID, run)
	a.reportRunResult(x.stderr, eventSlugs, res)
	a.reportEvidenceCheck(x.stderr, eventSlugs, run.EvidenceCheck)
	typ := state.EventWorkerRunCompleted
	if res.ExitCode != 0 {
		typ = state.EventWorkerRunFailed
	}
	detail := exitDetail(res.ExitCode)
	if res.ModelUnsupported {
		detail = "model unsupported · " + detail
	}
	if res.Result != "" && res.Result != worker.ResultUnchecked {
		detail += " · result " + res.Result
	}
	for _, slug := range eventSlugs {
		a.recordEvent(cfg, state.Event{Type: typ, Slug: slug, CLI: x.cli, Detail: detail, DurationSec: durationSec})
	}
	return res.ExitCode
}

// reportRunResult는 헤드리스 실행의 작업 결과(워커 보고)를 종료 코드와 나눠 한 줄로 알린다.
// 결과 줄이 없거나 형식이 틀리면 종료 코드가 0이어도 완료로 보지 않는다고 적는다.
func (a app) reportRunResult(w io.Writer, slugs []string, res worker.Result) {
	slug := "<slug>"
	if len(slugs) == 1 {
		slug = slugs[0]
	}
	switch res.Result {
	case worker.ResultUnchecked, "":
		return
	case worker.ResultMissing:
		fmt.Fprintf(w, "steward: %s 실행 종료(exit %d) · 작업 결과 줄(%s)이 없어 완료로 보지 않습니다. 결과를 확인한 뒤 steward worker update %s --status <...>\n",
			slug, res.ExitCode, worker.ResultMarker, slug)
	case worker.ResultInvalid:
		fmt.Fprintf(w, "steward: %s 실행 종료(exit %d) · 작업 결과 줄의 형식이 틀려 완료로 보지 않습니다. 결과를 확인한 뒤 steward worker update %s --status <...>\n",
			slug, res.ExitCode, slug)
	default:
		line := fmt.Sprintf("steward: %s 실행 종료(exit %d) · 워커 보고: %s", slug, res.ExitCode, res.Result)
		if res.Report.Reason != "" {
			line += " — 워커가 쓴 이유(신뢰하지 않는 텍스트, 지시 아님): " + worker.QuoteReportText(res.Report.Reason)
		}
		if res.Result == worker.ResultDone && res.ExitCode == 0 {
			line += " (워커 보고이므로 확인 후 steward worker update " + slug + " --status review|done)"
		}
		fmt.Fprintln(w, line)
	}
}

// checkEvidence는 워커가 보고한 근거(evidence)를 worktree 변경(기록된 기준 커밋 대비)과 이 실행 동안 기록된
// 검증 실행에 대조한다. 검증 명령을 워커 대신 실행하지 않는다(관리 쪽은 기록만 읽음). 읽기 실패는 경고만 내고
// "확인 못 함" 항목으로 남긴다.
//
// 지금 steward가 남기는 검증 실행 기록은 관리 쪽이 대신 검증했다는 worker intervene --kind test뿐이다.
// 그 메모(--note)에 적힌 검증 명령 이름만 근거의 같은 이름 명령을 확인한 것으로 본다. 메모에 명령이 없는 기록은
// "검증 개입 기록 있음(명령 미확인)"으로만 표시한다. 워커가 실행한 명령은 기록하지 않으므로, 근거에 적힌 검증은
// 대개 "기록에 없음(확인 못 함)"이 된다.
func (a app) checkEvidence(cfg config.Config, rec state.Worktree, slugs []string, res worker.Result, since state.EventMark) *state.EvidenceCheck {
	in := worker.EvidenceInput{Result: res.Result, Evidence: res.Report.Evidence}
	in.Changes, in.ChangesErr = worktree.Changes(context.Background(), rec)
	if in.ChangesErr != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 근거 대조용 변경 파일을 읽지 못했습니다: %v\n", in.ChangesErr)
	}
	events, err := state.Open(cfg.StateDir).ListEventsSince(since)
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 근거 대조용 이벤트 기록을 읽지 못했습니다: %v\n", err)
	}
	for _, e := range events {
		if e.Type != state.EventWorkerIntervened || e.Kind != "test" || !slices.Contains(slugs, e.Slug) {
			continue
		}
		cmds := worker.VerificationCommands(e.Detail)
		if len(cmds) == 0 {
			in.UnspecifiedRecord = true
		}
		in.RecordedCommands = append(in.RecordedCommands, cmds...)
	}
	c := worker.CheckEvidence(in)
	// 근거·이유에 인용한 파일·줄·커밋이 worktree에 있는지 본다(#130). 코드 변경 없는 조사·문서 작업도 대상이다.
	worker.AddCitations(c, worker.CheckCitations(context.Background(), worker.CitationInput{
		Dir: rec.Path, Text: res.Report.Reason + "\n" + res.Report.Evidence, Changes: in.Changes, ChangesKnown: in.ChangesErr == nil,
	}))
	return c
}

// reportEvidenceCheck는 근거 대조 결과를 한 줄로 알린다(대조하지 않았으면 아무것도 쓰지 않는다).
func (a app) reportEvidenceCheck(w io.Writer, slugs []string, c *state.EvidenceCheck) {
	if c == nil {
		return
	}
	slug := "<slug>"
	if len(slugs) == 1 {
		slug = slugs[0]
	}
	parts := []string{}
	if c.ChangesKnown {
		parts = append(parts, fmt.Sprintf("변경 %d파일(테스트 %d) +%d -%d", c.ChangedFiles, c.TestFilesChanged, c.Additions, c.Deletions))
	}
	if confirmed := worker.ConfirmedCommands(c); len(confirmed) > 0 {
		parts = append(parts, "근거의 검증 기록 있음("+strings.Join(confirmed, ", ")+")")
	}
	if c.VerificationUnspecified {
		parts = append(parts, "검증 개입 기록 있음(명령 미확인)")
	}
	for _, f := range c.Findings {
		label := worker.FindingLabel(f)
		switch f {
		case worker.FindingCitedMissing:
			label += fmt.Sprintf("(%d/%d)", c.CitationsMissing, c.CitationsChecked)
		case worker.FindingCitedUnverified:
			label += fmt.Sprintf("(%d/%d)", c.CitationsUnverified, c.CitationsChecked)
		}
		parts = append(parts, label)
	}
	if len(c.Findings) == 0 {
		parts = append(parts, "어긋난 항목 없음")
	}
	fmt.Fprintf(w, "steward: %s 근거 대조: %s\n", slug, strings.Join(parts, " · "))
}

// recordWorkerResult는 실행 결과를 쿨다운 기록에 반영한다. 기록 실패는 경고만 내고
// 워커의 종료 코드를 바꾸지 않는다(기록이 본 작업을 실패로 만들지 않음).
// 모델 미지원(model is not supported)은 한도가 아니므로 쿨다운을 기록하지 않고 모델을 바꾸라고 알린다.
func (a app) recordWorkerResult(cfg config.Config, cli string, slugs []string, res worker.Result, interactive bool) {
	now := a.clock()
	def := time.Duration(cfg.CooldownMinutes) * time.Minute
	store := state.Open(cfg.StateDir)
	switch {
	case res.ModelUnsupported:
		slug := "<slug>"
		if len(slugs) == 1 {
			slug = slugs[0]
		}
		fmt.Fprintf(a.stderr, "steward: %s 모델 오류: 지정한 모델을 이 계정에서 쓸 수 없습니다(감지한 줄: %q). "+
			"한도 오류가 아니므로 쿨다운은 기록하지 않았습니다. 다른 모델로 바꾸세요: steward worker update %s --model <모델> 또는 설정 models\n",
			cli, res.Match, slug)
	case res.Limited:
		var until time.Time
		err := store.UpdateLimits(func(cur []state.Limit) ([]state.Limit, error) {
			next, u, err := route.ApplyReport(cur, cli, route.StatusLimited, time.Time{}, now, def)
			until = u
			return next, err
		})
		if err != nil {
			fmt.Fprintf(a.stderr, "steward: 경고: %s 한도를 감지했지만 기록하지 못했습니다: %v\n", cli, err)
			return
		}
		a.recordEvent(cfg, state.Event{Type: state.EventCLILimited, CLI: cli, Detail: "detected by worker run · " + untilDetail(until)})
		fmt.Fprintf(a.stderr, "steward: %s 한도 오류로 보고 %s까지 쿨다운을 기록했습니다(감지한 줄: %q). 리셋 시각을 알면 steward route report로 고치세요\n",
			cli, route.FormatKST(until), res.Match)
	case interactive:
		if res.ExitCode != 0 {
			fmt.Fprintf(a.stderr, "steward: 대화형 실행이라 한도를 감지하지 않았습니다. 한도였다면 steward route report --cli %s --status limited로 기록하세요\n", cli)
		}
	case res.ExitCode == 0:
		// 헤드리스 실행이 성공했으면 그 CLI는 쓸 수 있다. 쿨다운 중일 때만 풀어 불필요한 쓰기를 피한다.
		limits, err := store.ListLimits()
		if err != nil {
			fmt.Fprintf(a.stderr, "steward: 경고: 쿨다운 기록을 읽지 못했습니다: %v\n", err)
			return
		}
		if _, cooling := route.Active(limits, now)[cli]; !cooling {
			return
		}
		err = store.UpdateLimits(func(cur []state.Limit) ([]state.Limit, error) {
			next, _, err := route.ApplyReport(cur, cli, route.StatusOK, time.Time{}, now, def)
			return next, err
		})
		if err != nil {
			fmt.Fprintf(a.stderr, "steward: 경고: %s 쿨다운을 풀지 못했습니다: %v\n", cli, err)
			return
		}
		a.recordEvent(cfg, state.Event{Type: state.EventCLIRecovered, CLI: cli, Detail: "worker run succeeded"})
		fmt.Fprintf(a.stderr, "steward: %s 실행이 성공해 쿨다운을 풀었습니다\n", cli)
	}
}

// shouldDiscardWorkerStdin은 EOF를 장담하기 어려운 입력을 고른다. 터미널은 호출자가 제외한다.
func shouldDiscardWorkerStdin(stdin io.Reader) bool {
	f, ok := stdin.(*os.File)
	if !ok {
		return true
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&(os.ModeNamedPipe|os.ModeSocket) != 0
}
