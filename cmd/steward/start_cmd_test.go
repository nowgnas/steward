package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// noDirCommand는 설정 workerWritableDirs의 command를 실행하지 않는다(이 PC의 실제 명령을 테스트에서 실행하지 않게 한다).
func noDirCommand(string, []string) (string, error) {
	return "", errors.New("PATH에서 명령을 찾을 수 없습니다")
}

// testSessionID는 테스트에서 claude 워커에 넘기는 고정 세션 id다.
const testSessionID = "123e4567-e89b-42d3-a456-426614174000"

func testStartPromptBody() string {
	return strings.TrimSpace("# 작업\n\n## 목표\ne2e\n\n## 범위\nwt\n\n## 완료 기준\nok\n\n## 검증 명령\n`make test`\n\n## 멈출 조건\nask\n\n'인용' \"따옴표\" $(rm -rf /) 줄바꿈")
}

func fixedSessionID() (string, error) { return testSessionID, nil }

func runStart(appExists func(string) bool, args ...string) (int, string, string) {
	return runStartDirs(noDirCommand, appExists, args...)
}

func runStartDirs(run worker.DirCommandFunc, appExists func(string) bool, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr,
		now: func() time.Time { return fixedNow }, appExists: appExists, dirCommand: run, newSessionID: fixedSessionID}
	code := a.run(append([]string{"worker", "start"}, args...))
	return code, stdout.String(), stderr.String()
}

// writeTestConfig는 body를 설정 파일로 쓰고 STEWARD_CONFIG로 가리킨다.
func writeTestConfig(t *testing.T, body string) string {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	return cfg
}

// TestWorkerStartWritableDirs는 설정 workerWritableDirs의 경로(path·command)를 --add-dir로 덧붙여
// dry-run에 보이고 headless 실행 명령에도 들어가며, 명령이 실패하면 경고 한 줄만 남기고 그대로 띄우는지 확인한다.
// 설정이 없으면 아무 명령도 실행하지 않는다(tasktool 같은 특정 도구를 steward가 스스로 부르지 않음).
func TestWorkerStartWritableDirs(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	cmdDir := t.TempDir()
	fixedDir := t.TempDir()
	var ranIn []string
	var ranArgv [][]string
	run := func(dir string, argv []string) (string, error) {
		ranIn = append(ranIn, dir)
		ranArgv = append(ranArgv, argv)
		return "\n" + cmdDir + "\n", nil
	}
	all := func(string) bool { return true }

	// 설정이 없으면 명령을 실행하지 않고 덧붙이지도 않는다.
	code, out, stderr := runStartDirs(run, all, "job", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || stderr != "" || len(ranIn) != 0 || !strings.Contains(out, "쓰기:      없음") {
		t.Fatalf("설정 없음: code=%d stderr=%q ran=%q\n%s", code, stderr, ranIn, out)
	}
	if strings.Contains(out, "tasktool") {
		t.Fatalf("tasktool이 출력에 남음:\n%s", out)
	}

	writeTestConfig(t, `{"workerWritableDirs": [{"command": ["mytool", "state", "path"]}, {"path": "`+fixedDir+`"}]}`)
	both := cmdDir + ", " + fixedDir
	for _, tc := range []struct {
		name string
		args []string
		want []string
	}{
		{"codex headless", []string{"job", "--prompt-file", prompt, "--dry-run"}, []string{
			"쓰기:      " + both + " (--add-dir로 쓰기 허용)",
			// 설정 경로(설정 순서대로) 다음에 git 쓰기 경로가 온다.
			"명령:      codex exec --add-dir " + cmdDir + " --add-dir " + fixedDir + " --add-dir ",
			"/.git/logs -m gpt-6.1-sol --sandbox workspace-write '# 작업",
		}},
		{"claude headless", []string{"job2", "--prompt-file", prompt, "--dry-run"}, []string{
			"명령:      claude -p '# 작업",
			// --allowedTools 값 다음에 --add-dir가 온다.
			"줄바꿈" + worker.ResultInstruction + "' --model claude-sonnet-5-5 --permission-mode acceptEdits --session-id " + testSessionID + " --allowedTools 'Bash(git status),",
			",Bash(gofmt -l .)' --add-dir " + cmdDir + " --add-dir " + fixedDir + "\n",
		}},
		{"codex terminal", []string{"job", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
			"쓰기:      " + both + " (--add-dir로 쓰기 허용)",
			"--writable-dirs --git-dirs -- codex -m gpt-6.1-sol \"$(cat ",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out, stderr := runStartDirs(run, all, tc.args...)
			if code != exitOK || stderr != "" {
				t.Fatalf("code=%d stderr=%q", code, stderr)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("출력에 %q 없음:\n%s", w, out)
				}
			}
			for _, d := range []string{cmdDir, fixedDir} {
				if n := strings.Count(out, "--add-dir "+d); tc.name != "codex terminal" && n != 1 {
					t.Errorf("--add-dir %s가 %d번:\n%s", d, n, out)
				}
			}
		})
	}
	if len(ranIn) == 0 || !samePath(ranIn[0], wt) || strings.Join(ranArgv[0], " ") != "mytool state path" {
		t.Fatalf("설정 명령을 worktree에서 실행해야 함: %q %q", ranIn, ranArgv)
	}

	// 명령이 실패하면 경고 한 줄만 남기고 그 항목만 빼고 조립한다.
	code, out, stderr = runStart(nil, "job", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || strings.Count(stderr, "\n") != 1 || !strings.Contains(stderr, "쓰기 허용하지 않습니다: workerWritableDirs[0] (mytool state path)") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if strings.Contains(out, cmdDir) || !strings.Contains(out, "쓰기:      "+fixedDir+" (") {
		t.Fatalf("실패한 명령의 경로가 들어감:\n%s", out)
	}

	// headless 실행: 명령 확인을 통과하고 워커가 --add-dir <경로>를 받는다.
	writeScript(t, bin, "codex", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runStartDirs(run, nil, "job", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("headless: code=%d stderr=%q", code, stderr)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "logs", "job.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{
		"[exec]\n[--add-dir]\n[" + cmdDir + "]\n[--add-dir]\n[" + fixedDir + "]\n[--add-dir]\n",
		"/.git/logs]\n[-m]\n[gpt-6.1-sol]\n[--sandbox]\n[workspace-write]\n[# 작업",
	} {
		if !strings.Contains(string(data), w) {
			t.Fatalf("로그에 %q 없음:\n%s", w, data)
		}
	}
}

// TestWorkerStartWritableDirsRejectsOverlap은 명령이 돌려준 경로가 상태 폴더·설정 폴더·저장소와 겹치거나
// worktree를 포함하면 덧붙이지 않고 경고하는지 확인한다(워커가 steward 기록·설정·메인 저장소를 고치지 못하게).
func TestWorkerStartWritableDirsRejectsOverlap(t *testing.T) {
	wt, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	cfg := writeTestConfig(t, `{"workerWritableDirs": [{"command": ["mytool", "state", "path"]}]}`)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	for name, out := range map[string]string{
		"상태 폴더":      stateDir,
		"상태 폴더 아래":   filepath.Join(stateDir, "notes"),
		"설정 폴더":      filepath.Dir(cfg),
		"저장소":        repo,
		"저장소 .git":   filepath.Join(repo, ".git"),
		"worktree":   wt,
		"worktree 위": filepath.Dir(wt),
		"상대 경로":      "state/x",
	} {
		t.Run(name, func(t *testing.T) {
			if err := os.MkdirAll(filepath.Join(stateDir, "notes"), 0o755); err != nil {
				t.Fatal(err)
			}
			run := func(string, []string) (string, error) { return out + "\n", nil }
			code, got, stderr := runStartDirs(run, nil, "job", "--prompt-file", prompt, "--dry-run")
			if code != exitOK || !strings.Contains(stderr, "쓰기 허용하지 않습니다") {
				t.Fatalf("code=%d stderr=%q", code, stderr)
			}
			if !strings.Contains(got, "쓰기:      없음") || strings.Contains(got, "--add-dir "+out+" ") {
				t.Fatalf("겹치는 경로가 들어감:\n%s", got)
			}
		})
	}
}

// TestWorkerRunWritableDirs는 worker run --writable-dirs가 실행 직전에 설정 workerWritableDirs를 풀어 덧붙이고,
// 사용자가 직접 넘긴 --add-dir는 여전히 거부하는지 확인한다.
func TestWorkerRunWritableDirs(t *testing.T) {
	wt, bin := workerEnv(t)
	extra := t.TempDir()
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	writeTestConfig(t, `{"workerWritableDirs": [{"command": ["mytool", "state", "path"]}]}`)
	run := func(args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return fixedNow },
			dirCommand: func(string, []string) (string, error) { return extra + "\n", nil }}
		code := a.run(append([]string{"worker", "run", "--cli", "claude", "--dir", wt}, args...))
		return code, stdout.String(), stderr.String()
	}
	want := "[--model]\n[m]\n[지시문]\n[--add-dir]\n[" + extra + "]\n"
	code, out, stderr := run("--writable-dirs", "--", "claude", "--model", "m", "지시문")
	if code != exitOK || out != want {
		t.Fatalf("code=%d stderr=%q out=%q want %q", code, stderr, out, want)
	}
	// 제거한 별칭은 사용법 오류다.
	code, out, stderr = run("--forge-state", "--", "claude", "--model", "m", "지시문")
	if code != exitUsage || out != "" {
		t.Fatalf("제거한 별칭: code=%d stderr=%q out=%q", code, stderr, out)
	}
	// --writable-dirs가 없으면 덧붙이지 않는다.
	if code, out, _ := run("--", "claude", "작업 지시"); code != exitOK || strings.Contains(out, "--add-dir") {
		t.Fatalf("code=%d out=%q", code, out)
	}
	// 사용자가 넘긴 --add-dir는 (설정 경로여도) 거부한다.
	if code, _, _ := run("--writable-dirs", "--", "claude", "--add-dir", extra); code != exitUsage {
		t.Fatalf("--add-dir 직접 지정: code=%d", code)
	}
}

// TestWorkerStartGitDirs는 codex 워커에만 실제 worktree의 git 쓰기 경로(gitdir·objects·refs·logs)를
// --add-dir로 덧붙이고, 공통 디렉터리 자체·hooks·config는 넣지 않으며, git이 실패하면 경고 한 줄만 남기는지 확인한다.
func TestWorkerStartGitDirs(t *testing.T) {
	wt, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	repo, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo"))
	if err != nil {
		t.Fatal(err)
	}
	common := filepath.Join(repo, ".git")
	want := []string{filepath.Join(common, "worktrees", "job"), filepath.Join(common, "objects"),
		filepath.Join(common, "refs"), filepath.Join(common, "logs")}

	// 설정 workerWritableDirs가 없으므로 git 경고만 없으면 된다.
	code, out, stderr := runStart(nil, "job", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || strings.Contains(stderr, "git") {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if line := "git:       " + strings.Join(want, ", ") + " (--add-dir로 쓰기 허용)\n"; !strings.Contains(out, line) {
		t.Fatalf("출력에 %q 없음:\n%s", line, out)
	}
	flags := ""
	for _, d := range want {
		flags += " --add-dir " + d
	}
	// 지시문 위치는 그대로(-m·--sandbox 뒤 마지막 인자)이고 경로는 exec 바로 뒤에 한 번씩 들어간다.
	if w := "명령:      codex exec" + flags + " -m gpt-6.1-sol --sandbox workspace-write '# 작업"; !strings.Contains(out, w) {
		t.Fatalf("출력에 %q 없음:\n%s", w, out)
	}
	for _, bad := range []string{"--add-dir " + common + " ", "hooks", "/config", "/info"} {
		if strings.Contains(out, bad) {
			t.Errorf("넣지 않아야 할 %q가 있음:\n%s", bad, out)
		}
	}

	// claude는 git 경로를 덧붙이지 않는다.
	code, out, stderr = runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || strings.Contains(stderr, "git") || strings.Contains(out, "--add-dir") || strings.Contains(out, common) ||
		!strings.Contains(out, "git:       claude는 git 쓰기 경로를 덧붙이지 않습니다") {
		t.Fatalf("claude: code=%d stderr=%q\n%s", code, stderr, out)
	}

	// git이 실패하면 경고 한 줄만 남기고 경로 없이 조립한다.
	var stdout, errb bytes.Buffer
	a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &errb, now: func() time.Time { return fixedNow },
		dirCommand: noDirCommand,
		gitDirs: func(string) (string, string, error) {
			return "", "", errors.New("git rev-parse 실패: exit status 128")
		}}
	if code := a.run([]string{"worker", "start", "job", "--prompt-file", prompt, "--dry-run"}); code != exitOK {
		t.Fatalf("git 실패: code=%d stderr=%q", code, errb.String())
	}
	gitWarn := 0
	for _, l := range strings.Split(errb.String(), "\n") {
		if strings.Contains(l, "git 쓰기 경로를 허용하지 않습니다") {
			gitWarn++
		}
	}
	if gitWarn != 1 || strings.Contains(stdout.String(), "--add-dir") || !strings.Contains(stdout.String(), "git:       없음") {
		t.Fatalf("git 실패: stderr=%q\n%s", errb.String(), stdout.String())
	}
}

// TestWorkerRunGitDirs는 worker run --git-dirs가 codex에만 실행 직전에 git 쓰기 경로를 찾아 덧붙이는지 확인한다.
func TestWorkerRunGitDirs(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	run := func(cli string, args ...string) (int, string, string) {
		var stdout, stderr bytes.Buffer
		a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return fixedNow }}
		code := a.run(append([]string{"worker", "run", "--cli", cli, "--dir", wt}, args...))
		return code, stdout.String(), stderr.String()
	}
	code, out, stderr := run("codex", "--git-dirs", "--", "codex", "-m", "m", "지시문")
	if code != exitOK || stderr != "steward: stdin(파이프)을 워커에 넘기지 않습니다. 넘기려면 --stdin\n"+missingResultLine("job", 0) {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.HasPrefix(out, "[--add-dir]\n[") || !strings.HasSuffix(out, "/.git/logs]\n[-m]\n[m]\n[지시문]\n") ||
		strings.Count(out, "[--add-dir]") != 4 || !strings.Contains(out, "/.git/worktrees/job]\n") {
		t.Fatalf("out=%q", out)
	}
	// --git-dirs가 없거나 claude면 덧붙이지 않는다.
	if code, out, _ := run("codex", "--", "codex", "작업 지시"); code != exitOK || strings.Contains(out, "--add-dir") {
		t.Fatalf("플래그 없음: code=%d out=%q", code, out)
	}
	if code, out, _ := run("claude", "--git-dirs", "--", "claude", "작업 지시"); code != exitOK || strings.Contains(out, "--add-dir") {
		t.Fatalf("claude: code=%d out=%q", code, out)
	}
}

// startEnv는 worktree "job"(codex, 모델 없음)·"job2"(claude, 모델 기록)의 워커 기록과 notes/ 아래 지시문을 만든다.
func startEnv(t *testing.T) (wt, bin, prompt string) {
	t.Helper()
	wt, bin = workerEnv(t)
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	if code, _, stderr := runApp("", "wt", "create", "job2", "--repo", repo); code != exitOK {
		t.Fatalf("wt create job2: %s", stderr)
	}
	for _, args := range [][]string{
		{"worker", "add", "job", "--cli", "codex"},
		{"worker", "add", "job2", "--cli", "claude", "--model", "claude-sonnet-5-5"},
	} {
		if code, _, stderr := runAt(fixedNow, args...); code != exitOK {
			t.Fatalf("%v: %s", args, stderr)
		}
	}
	notes := filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "notes")
	if err := os.MkdirAll(notes, 0o700); err != nil {
		t.Fatal(err)
	}
	prompt = filepath.Join(notes, "job.md")
	if err := os.WriteFile(prompt, []byte(testStartPromptBody()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return wt, bin, prompt
}

func TestWorkerStartPromptPaths(t *testing.T) {
	_, _, prompt := startEnv(t)
	baselineCode, baseline, stderr := runStart(nil, "job", "--prompt-file", prompt, "--dry-run")
	if baselineCode != exitOK {
		t.Fatalf("절대 경로: code=%d stderr=%q", baselineCode, stderr)
	}
	for _, path := range []string{"job.md", "notes/job.md"} {
		code, out, stderr := runStart(nil, "job", "--prompt-file", path, "--dry-run")
		if code != exitOK || out != baseline {
			t.Errorf("%s: code=%d stderr=%q\ngot:\n%s\nwant:\n%s", path, code, stderr, out, baseline)
		}
	}
}

// TestWorkerStartDryRun은 codex·claude × headless·terminal 조립 결과와 모델 폴백, 실행하지 않음을 확인한다.
func TestWorkerStartDryRun(t *testing.T) {
	_, _, prompt := startEnv(t)
	t.Setenv("STEWARD_TERMINAL", "")
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	onlyGhostty := func(p string) bool { return strings.Contains(p, "Ghostty") }
	all := func(string) bool { return true }
	none := func(string) bool { return false }

	cases := []struct {
		name   string
		env    string // STEWARD_TERMINAL
		config string // 빈 값이면 설정 파일 없음
		exists func(string) bool
		args   []string
		want   []string
	}{
		{"codex headless 모델 폴백", "", "", nil, []string{"job", "--prompt-file", prompt, "--dry-run"}, []string{
			"모델:      gpt-6.1-sol (출처: route 추천(default))",
			"명령:      codex exec --add-dir ",
			"/.git/logs -m gpt-6.1-sol --sandbox workspace-write '# 작업",
			"'\\''인용'\\''",
			worker.ResultInstruction + "'",
			"로그:      " + filepath.Join(stateDir, "logs", "job.log"),
			"tools:     codex headless에는 허용 도구를 덧붙이지 않습니다\n",
		}},
		{"claude headless 기록 모델", "", "", nil, []string{"job2", "--prompt-file", prompt, "--mode", "headless", "--dry-run"}, []string{
			"모델:      claude-sonnet-5-5 (출처: 워커 기록)",
			"tools:     " + strings.Join(worker.DefaultClaudeAllowedTools, ", ") + " (--allowedTools, 출처: 기본값)\n",
			"명령:      claude -p '# 작업",
			"줄바꿈" + worker.ResultInstruction + "' --model claude-sonnet-5-5 --permission-mode acceptEdits --session-id " + testSessionID + " --allowedTools '" +
				strings.Join(worker.DefaultClaudeAllowedTools, ",") + "'\n",
		}},
		{"codex terminal 기본 Terminal.app", "", "", none, []string{"job", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
			"모드:      terminal (terminal)",
			"worker run --cli codex --dir ",
			`-- codex -m gpt-6.1-sol "$(cat '` + filepath.Join(stateDir, "prompts", "job-<실행 시각>.md") + `')"`,
			"실행기:    osascript -e ",
			`tell application "Terminal"`,
		}},
		{"codex terminal 이름 선택", "ghostty", `{"terminal":"terminal","terminals":{"mine":{"command":["my-terminal","{cmd}"]}}}`, all, []string{"job", "--prompt-file", prompt, "--mode", "terminal", "--terminal", "mine", "--dry-run"}, []string{
			"모드:      terminal (mine)", "실행기:    my-terminal ",
		}},
		{"claude terminal STEWARD_TERMINAL=ghostty", "ghostty", `{"terminal": "rex"}`, onlyGhostty, []string{"job2", "--dry-run", "--prompt-file", prompt, "--mode", "terminal"}, []string{
			"모드:      terminal (ghostty)",
			"tools:     claude terminal에는 허용 도구를 덧붙이지 않습니다\n",
			`-- claude --model claude-sonnet-5-5 "$(cat '`,
			"실행기:    open -na /Applications/Ghostty.app --args --title=worker:job2",
		}},
		{"codex terminal 설정 명령 템플릿", "", `{"terminal": {"command": ["kitty", "--directory", "{dir}", "--title", "{title}", "/bin/zsh", "-lic", "{command}"]}}`, none,
			[]string{"job", "--prompt-file", prompt, "--mode", "terminal", "--dry-run"}, []string{
				"모드:      terminal (command)",
				"실행기:    kitty --directory ",
				"--title worker:job /bin/zsh -lic ",
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("STEWARD_TERMINAL", tc.env)
			if tc.config != "" {
				writeTestConfig(t, tc.config)
			}
			code, out, stderr := runStart(tc.exists, tc.args...)
			if code != exitOK {
				t.Fatalf("code=%d stderr=%q", code, stderr)
			}
			t.Logf("dry-run 출력:\n%s", out)
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("출력에 %q 없음:\n%s", w, out)
				}
			}
		})
	}
	// dry-run은 로그·지시문 사본을 만들지 않는다.
	for _, d := range []string{"logs", "prompts"} {
		if _, err := os.Stat(filepath.Join(stateDir, d)); !os.IsNotExist(err) {
			t.Errorf("dry-run이 %s를 만들었습니다: %v", d, err)
		}
	}

	// 설정 workerAllowedTools.claude가 있으면 기본 목록 대신 그 목록을 붙인다.
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"workerAllowedTools": {"claude": ["Bash(make test)", "Bash(git commit:*)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)
	code, out, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	for _, w := range []string{
		"tools:     Bash(make test), Bash(git commit:*) (--allowedTools, 출처: 설정(replace))\n",
		"--permission-mode acceptEdits --session-id " + testSessionID + " --allowedTools 'Bash(make test),Bash(git commit:*)'\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("출력에 %q 없음:\n%s", w, out)
		}
	}
	if strings.Contains(out, "git status") || strings.Contains(out, "경고: workerAllowedTools.claude") {
		t.Errorf("설정 목록이 기본값을 대체하지 않았거나 좁은 항목에 경고:\n%s", out)
	}
	// 넓은 항목(git push·셸 전체·리뷰 우회 사례)은 막지 않고 tools: 아래 항목별 경고 한 줄로 보인다.
	if err := os.WriteFile(cfg, []byte(`{"workerAllowedTools": {"claude": ["Bash(git push:*)", "Bash(*)", "Bash(git * main)", "Bash(* --version)", "Bash(curl:*)", "Bash(make test)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
	if code != exitOK || strings.Contains(stderr, "경고") {
		t.Fatalf("넓은 설정은 경고만: code=%d stderr=%q", code, stderr)
	}
	for _, w := range []string{
		"(--allowedTools, 출처: 설정(replace))\n           경고: workerAllowedTools.claude의 \"Bash(git push:*)\"는 git push",
		"\n           경고: workerAllowedTools.claude의 \"Bash(*)\"는 셸 명령 전체를 허용합니다\n",
		"\n           경고: workerAllowedTools.claude의 \"Bash(git * main)\"는 ",
		"\n           경고: workerAllowedTools.claude의 \"Bash(* --version)\"는 패턴 앞이나 중간의 와일드카드",
		"\n           경고: workerAllowedTools.claude의 \"Bash(curl:*)\"는 네트워크 명령을 허용합니다\n",
		"--allowedTools 'Bash(git push:*),Bash(*),Bash(git * main),Bash(* --version),Bash(curl:*),Bash(make test)'",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("출력에 %q 없음:\n%s", w, out)
		}
	}
	if n := strings.Count(out, "경고: workerAllowedTools"); n != 5 {
		t.Errorf("허용 도구 경고 %d줄(5줄이어야 함):\n%s", n, out)
	}
	// 설정 경고는 dry-run·실행 대상이 아닌 CLI(codex)에는 내지 않는다.
	if _, out, stderr := runStart(nil, "job", "--prompt-file", prompt, "--dry-run"); strings.Contains(out+stderr, "workerAllowedTools") {
		t.Errorf("codex 워커에 claude 설정 경고:\n%s%s", out, stderr)
	}
	// 형식이 깨진 설정은 띄우지 않고 설정 오류로 끝난다.
	if err := os.WriteFile(cfg, []byte(`{"workerAllowedTools": {"claude": ["Bash(make test),Bash"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run"); code != exitError ||
		!strings.Contains(stderr, "쉼표") {
		t.Fatalf("쉼표 설정: code=%d stderr=%q", code, stderr)
	}
}

// TestWorkerStartToolWarningsStderr는 실제 worker start(claude headless)가 넓은 workerAllowedTools 항목을
// 막지 않고 실행 전에 stderr로 항목별 경고 한 줄을 남기는지 확인한다.
func TestWorkerStartToolWarningsStderr(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done; exit 0`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	cfg := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(cfg, []byte(`{"workerAllowedTools": {"claude": ["Bash(curl:*)", "Bash(make test)"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", cfg)

	code, _, stderr := runStart(nil, "job2", "--prompt-file", prompt)
	if code != exitOK {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	want := "steward: 경고: workerAllowedTools.claude의 \"Bash(curl:*)\"는 네트워크 명령을 허용합니다\n"
	if !strings.Contains(stderr, want) || strings.Count(stderr, "workerAllowedTools.claude") != 1 {
		t.Fatalf("stderr에 네트워크 허용 도구 경고 한 줄이 없습니다: %q", stderr)
	}
	data, err := os.ReadFile(filepath.Join(os.Getenv("STEWARD_STATE_DIR"), "logs", "job2.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "[--allowedTools]\n[Bash(curl:*),Bash(make test)]\n") {
		t.Fatalf("경고 항목도 그대로 넘겨야 함:\n%s", data)
	}
}

func TestWorkerStartRejects(t *testing.T) {
	wt, _, prompt := startEnv(t)
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	outside := filepath.Join(t.TempDir(), "p.md")
	os.WriteFile(outside, []byte("x"), 0o600)
	inState := filepath.Join(stateDir, "workers.json")
	inWorktree := filepath.Join(wt, "p.md")
	os.WriteFile(inWorktree, []byte("x"), 0o600)
	oneWord := filepath.Join(stateDir, "notes", "one.md")
	os.MkdirAll(filepath.Dir(oneWord), 0o700)
	os.WriteFile(oneWord, []byte("fix\n"), 0o600)
	if code, _, stderr := runAt(fixedNow, "worker", "add", "agyjob", "--cli", "agy", "--worktree", wt); code != exitOK {
		t.Fatalf("worker add agy: %s", stderr)
	}
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"notes 밖 파일", []string{"job", "--prompt-file", outside, "--dry-run"}, exitUsage},
		{"상태 폴더의 다른 파일", []string{"job", "--prompt-file", inState, "--dry-run"}, exitUsage},
		{"worktree 안 파일", []string{"job", "--prompt-file", inWorktree, "--dry-run"}, exitUsage},
		{"..로 빠져나감", []string{"job", "--prompt-file", filepath.Join(stateDir, "notes", "..", "workers.json"), "--dry-run"}, exitUsage},
		{"--prompt-file 없음", []string{"job", "--dry-run"}, exitUsage},
		{"모르는 모드", []string{"job", "--prompt-file", prompt, "--mode", "bg"}, exitUsage},
		{"agy는 지원 안 함", []string{"agyjob", "--prompt-file", prompt, "--dry-run"}, exitUsage},
		{"기록 없는 워커", []string{"nope", "--prompt-file", prompt, "--dry-run"}, exitError},
		// 실행 때 거부될 한 단어 영문 지시문은 dry-run·terminal에서도 같은 단계에서 거부된다.
		{"한 단어 지시문 headless dry-run", []string{"job2", "--prompt-file", oneWord, "--dry-run"}, exitUsage},
		{"한 단어 지시문 terminal dry-run", []string{"job2", "--prompt-file", oneWord, "--mode", "terminal", "--dry-run"}, exitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if code, _, stderr := runStart(nil, tc.args...); code != tc.want {
				t.Fatalf("code=%d, want %d (stderr=%q)", code, tc.want, stderr)
			}
		})
	}
}

// TestWorkerStartHeadless는 headless 실행이 worker run 경로로 worktree에서 워커를 돌리고, 출력은 로그에 남기며,
// 모델 미지원 오류를 한도와 구분해 알리는지(쿨다운 기록 없음) 확인한다.
func TestWorkerStartHeadless(t *testing.T) {
	_, bin, prompt := startEnv(t)
	writeScript(t, bin, "codex", `pwd; for a in "$@"; do printf '[%s]\n' "$a"; done
echo "The 'gpt-6.1-sol' model is not supported when using Codex with a ChatGPT account." >&2; exit 1`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	stateDir := os.Getenv("STEWARD_STATE_DIR")

	code, out, stderr := runStart(nil, "job", "--prompt-file", prompt)
	if code != 1 {
		t.Fatalf("code=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stderr, "codex 모델 오류") || !strings.Contains(stderr, "steward worker update job --model") || strings.Contains(stderr, "쿨다운을 기록했습니다") {
		t.Fatalf("모델 오류 안내가 없습니다: %q", stderr)
	}
	logPath := filepath.Join(stateDir, "logs", "job.log")
	if !strings.Contains(out, logPath) || !strings.Contains(out, "종료 코드 1") {
		t.Fatalf("stdout=%q", out)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	log := string(data)
	// stdout과 stderr는 따로 복사돼 로그에 쓰이므로 stderr 줄이 stdout 인자 사이 어디에든 끼일 수 있다.
	// stderr 줄이 있는지 따로 본 뒤, 그 줄을 뺀 나머지에서 stdout 인자가 이어져 있는지 본다.
	const errLine = "The 'gpt-6.1-sol' model is not supported when using Codex with a ChatGPT account.\n"
	if strings.Count(log, errLine) != 1 {
		t.Errorf("로그에 stderr 줄이 한 번 있어야 함:\n%s", log)
	}
	stdoutLog := strings.Replace(log, errLine, "", 1)
	for _, w := range []string{"[exec]\n[--add-dir]\n", "/.git/logs]\n[-m]\n[gpt-6.1-sol]\n[--sandbox]\n[workspace-write]\n[# 작업", "'인용' \"따옴표\" $(rm -rf /) 줄바꿈" + worker.ResultInstruction + "]", "/job\n", "=== 종료 코드 1 ==="} {
		if !strings.Contains(stdoutLog, w) {
			t.Errorf("로그에 %q 없음:\n%s", w, log)
		}
	}
	if limits, err := os.ReadFile(filepath.Join(stateDir, "limits.json")); err == nil && strings.Contains(string(limits), "codex") {
		t.Fatalf("모델 미지원은 쿨다운으로 기록하지 않아야 함: %s", limits)
	}
	if ev, _ := readEvents(t); !strings.Contains(ev, "model unsupported") {
		t.Fatalf("이벤트에 모델 미지원이 없습니다: %s", ev)
	}
}

// setWorkerPID는 워커 기록 slug의 PID를 바꾼다.
func setWorkerPID(t *testing.T, slug string, pid int) {
	t.Helper()
	err := state.Open(os.Getenv("STEWARD_STATE_DIR")).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		for i := range cur {
			if cur[i].Slug == slug {
				cur[i].PID = pid
			}
		}
		return cur, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func workerPID(t *testing.T, slug string) int {
	t.Helper()
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Slug == slug {
			return w.PID
		}
	}
	t.Fatalf("워커 기록 %s 없음", slug)
	return 0
}

// deadPID는 이미 끝난 프로세스의 PID를 돌려준다.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

// TestWorkerStartRejectsRunning은 기록된 PID가 살아 있거나 다른 실행이 잠금을 쥐고 있으면 worker start·run이
// 거부되고, 죽은 PID는 막지 않으며, 실행이 끝나면 잠금과 PID가 풀리는지 확인한다.
func TestWorkerStartRejectsRunning(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	writeScript(t, bin, "codex", `echo ran >> "$STEWARD_TEST_RAN"`)
	ran := filepath.Join(t.TempDir(), "ran")
	t.Setenv("STEWARD_TEST_RAN", ran)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	t.Setenv("STEWARD_TERMINAL", "")
	stateDir := os.Getenv("STEWARD_STATE_DIR")
	store := state.Open(stateDir)
	all := func(string) bool { return true }

	// 살아 있는 PID(이 테스트 프로세스)가 기록돼 있으면 headless·terminal 모두 거부한다.
	setWorkerPID(t, "job", os.Getpid())
	for _, mode := range []string{"headless", "terminal"} {
		code, _, stderr := runStart(all, "job", "--prompt-file", prompt, "--mode", mode)
		if code != exitError || !strings.Contains(stderr, "실행 중") {
			t.Fatalf("%s: 살아 있는 PID인데 code=%d stderr=%q", mode, code, stderr)
		}
	}
	if _, err := os.Stat(filepath.Join(stateDir, "prompts")); !os.IsNotExist(err) {
		t.Fatalf("거부된 terminal 시작이 지시문 사본을 만들었습니다: %v", err)
	}
	// worker run을 직접 실행해도 같은 worktree의 살아 있는 PID를 보고 거부한다.
	code, _, stderr := runApp("", "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex")
	if code != exitError || !strings.Contains(stderr, "실행 중") {
		t.Fatalf("worker run: code=%d stderr=%q", code, stderr)
	}

	// 다른 실행이 잠금을 쥐고 있으면(확인과 PID 기록 사이 경쟁) 거부한다.
	setWorkerPID(t, "job", deadPID(t))
	lock, err := store.TryRunLock(wt)
	if err != nil {
		t.Fatal(err)
	}
	code, _, stderr = runStart(nil, "job", "--prompt-file", prompt)
	if code != exitError || !strings.Contains(stderr, "이미 실행 중") {
		t.Fatalf("잠금 중인데 code=%d stderr=%q", code, stderr)
	}
	code, _, stderr = runApp("", "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex")
	if code != exitError || !strings.Contains(stderr, "이미 실행 중") {
		t.Fatalf("잠금 중 worker run: code=%d stderr=%q", code, stderr)
	}
	lock.Release()
	if _, err := os.Stat(ran); !os.IsNotExist(err) {
		t.Fatalf("거부된 실행이 워커를 띄웠습니다: %v", err)
	}

	// 죽은 PID는 막지 않고, 실행이 끝나면 PID가 지워지고 잠금이 풀린다.
	if code, _, stderr := runStart(nil, "job", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("죽은 PID인데 거부: code=%d stderr=%q", code, stderr)
	}
	if _, err := os.Stat(ran); err != nil {
		t.Fatalf("워커가 실행되지 않았습니다: %v", err)
	}
	if pid := workerPID(t, "job"); pid != 0 {
		t.Fatalf("종료 후 PID가 남았습니다: %d", pid)
	}
	lock, err = store.TryRunLock(wt)
	if err != nil {
		t.Fatalf("종료 후 잠금이 풀리지 않았습니다: %v", err)
	}
	lock.Release()
}

// TestWorkerStartForwardsSignals는 headless worker start 중 steward가 받은 SIGTERM·SIGHUP이 워커 프로세스에
// 전달되고, steward는 죽지 않고 워커 종료를 기다려 종료 코드를 돌려주며, 워커 기록의 PID가 0으로 정리되고
// 실행 잠금이 풀리는지 확인한다.
func TestWorkerStartForwardsSignals(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	// 워커는 신호 trap을 건 뒤 자기 PID를 started 파일에 원자적으로 남기고, 받은 신호 이름을 sig 파일에 쓰고 끝난다.
	writeScript(t, bin, "codex", `trap 'echo TERM >> "$STEWARD_TEST_SIG"; exit 143' TERM
trap 'echo HUP >> "$STEWARD_TEST_SIG"; exit 129' HUP
echo $$ > "$STEWARD_TEST_STARTED.tmp" && mv "$STEWARD_TEST_STARTED.tmp" "$STEWARD_TEST_STARTED"
i=0; while [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done
echo TIMEOUT >> "$STEWARD_TEST_SIG"`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	store := state.Open(os.Getenv("STEWARD_STATE_DIR"))

	for _, tc := range []struct {
		sig  syscall.Signal
		name string
		code int
	}{
		{syscall.SIGTERM, "TERM", 128 + int(syscall.SIGTERM)},
		{syscall.SIGHUP, "HUP", 128 + int(syscall.SIGHUP)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			started, sigFile := filepath.Join(dir, "started"), filepath.Join(dir, "sig")
			t.Setenv("STEWARD_TEST_STARTED", started)
			t.Setenv("STEWARD_TEST_SIG", sigFile)

			done := make(chan int, 1)
			go func() {
				code, _, _ := runStart(nil, "job", "--prompt-file", prompt)
				done <- code
			}()
			// 워커가 trap을 건 뒤 남긴 PID와 워커 기록의 PID가 같아질 때까지 기다린다. 기록된 PID는
			// signal.Notify 뒤 워커 시작 직후에만 쓰이므로, 이때 보내는 신호는 반드시 steward가 받아 넘긴다.
			var pid int
			deadline := time.Now().Add(15 * time.Second)
			for {
				if b, err := os.ReadFile(started); err == nil {
					if p, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && p > 0 && workerPID(t, "job") == p {
						pid = p
						break
					}
				}
				select {
				case code := <-done:
					t.Fatalf("신호를 보내기 전에 끝났습니다: code=%d", code)
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("워커가 시작되지 않았거나 PID가 기록되지 않았습니다")
				}
				time.Sleep(10 * time.Millisecond)
			}

			if err := syscall.Kill(os.Getpid(), tc.sig); err != nil {
				t.Fatal(err)
			}
			var code int
			select {
			case code = <-done:
			case <-time.After(20 * time.Second):
				t.Fatal("신호를 보낸 뒤 워커가 끝나지 않았습니다(신호가 전달되지 않음)")
			}
			if code != tc.code {
				t.Fatalf("종료 코드 = %d, want %d", code, tc.code)
			}
			b, err := os.ReadFile(sigFile)
			if err != nil || strings.TrimSpace(string(b)) != tc.name {
				t.Fatalf("워커가 받은 신호 = %q (err %v), want %s", b, err, tc.name)
			}
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				t.Fatalf("워커 프로세스 %d가 남아 있습니다: %v", pid, err)
			}
			if got := workerPID(t, "job"); got != 0 {
				t.Fatalf("종료 후 PID가 남았습니다: %d", got)
			}
			lock, err := store.TryRunLock(wt)
			if err != nil {
				t.Fatalf("종료 후 잠금이 풀리지 않았습니다: %v", err)
			}
			lock.Release()
		})
	}
}

// TestWorkerStartConcurrent는 headless 워커가 실행 중일 때 같은 slug의 두 번째 start가 거부되고,
// 첫 실행이 끝나면 잠금·PID가 풀려 다시 시작할 수 있는지 확인한다.
func TestWorkerStartConcurrent(t *testing.T) {
	_, bin, prompt := startEnv(t)
	dir := t.TempDir()
	started, release := filepath.Join(dir, "started"), filepath.Join(dir, "release")
	t.Setenv("STEWARD_TEST_STARTED", started)
	t.Setenv("STEWARD_TEST_RELEASE", release)
	writeScript(t, bin, "codex", `: > "$STEWARD_TEST_STARTED"
i=0; while [ ! -e "$STEWARD_TEST_RELEASE" ] && [ $i -lt 300 ]; do sleep 0.1; i=$((i+1)); done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))

	done := make(chan int, 1)
	go func() {
		code, _, _ := runStart(nil, "job", "--prompt-file", prompt)
		done <- code
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil && workerPID(t, "job") > 0 {
			break
		}
		if time.Now().After(deadline) {
			os.WriteFile(release, nil, 0o600)
			t.Fatal("첫 워커가 시작되지 않았습니다")
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, _, stderr := runStart(nil, "job", "--prompt-file", prompt)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if code != exitError || !strings.Contains(stderr, "실행 중") {
		t.Fatalf("실행 중인데 두 번째 start: code=%d stderr=%q", code, stderr)
	}
	if first := <-done; first != exitOK {
		t.Fatalf("첫 실행 code=%d", first)
	}
	if pid := workerPID(t, "job"); pid != 0 {
		t.Fatalf("종료 후 PID가 남았습니다: %d", pid)
	}
	if code, _, stderr := runStart(nil, "job", "--prompt-file", prompt); code != exitOK {
		t.Fatalf("종료 후 다시 시작: code=%d stderr=%q", code, stderr)
	}
}

func TestWorkerStartBaseFrom(t *testing.T) {
	_, _, prompt := startEnv(t)
	for _, tc := range []struct{ cfg, flag, want string }{
		{"remote", "local", "local"},
		{"local", "remote", "remote"},
		{"local", "", "local"},
		{"remote", "", "remote"},
	} {
		writeTestConfig(t, `{"worktreeBase":"`+tc.cfg+`"}`)
		args := []string{"job", "--prompt-file", prompt, "--dry-run"}
		if tc.flag != "" {
			args = append(args, "--base-from", tc.flag)
		}
		code, out, stderr := runStart(nil, args...)
		if code != exitOK || (tc.flag != "" && !strings.Contains(out, "base-from: "+tc.want)) || (tc.flag == "" && strings.Contains(out, "base-from:")) {
			t.Fatalf("code=%d stderr=%s\n%s", code, stderr, out)
		}
	}
	for _, invalid := range []string{"bad", ""} {
		code, _, stderr := runStart(nil, "job", "--prompt-file", prompt, "--dry-run", "--base-from", invalid)
		if code != exitUsage {
			t.Fatalf("잘못된 mode: code=%d stderr=%s", code, stderr)
		}
	}
}

// 목록 선택이 CLI 인자·출처·실제 실행의 명령 검사까지 일관되게 적용되어야 한다.
func TestWorkerStartToolPolicies(t *testing.T) {
	wt, bin, prompt := startEnv(t)
	writeScript(t, bin, "claude", `for a in "$@"; do printf '[%s]\n' "$a"; done`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	repo := filepath.Join(filepath.Dir(filepath.Dir(wt)), "repo")
	var err error
	repo, err = filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	// 워커 경로가 symlink여도 메인 저장소의 실제 경로로 규칙을 골라야 한다.
	store := state.Open(os.Getenv("STEWARD_STATE_DIR"))
	if err := store.UpdateWorkers(func(workers []state.Worker) ([]state.Worker, error) {
		for i := range workers {
			if workers[i].Slug != "job2" {
				continue
			}
			alias := filepath.Join(t.TempDir(), "worker-alias")
			if err := os.Symlink(workers[i].Worktree, alias); err != nil {
				return nil, err
			}
			workers[i].Worktree = alias
		}
		return workers, nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(prompt, []byte("검증: `make e2e`\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("STEWARD_CONFIG", cfgPath)
	for _, tc := range []struct {
		name, mode, repoMode, pattern, source string
		defaults, warning                     bool
	}{
		{"default", "", "", "", "기본값", true, true},
		{"replace", "replace", "", "", "설정(replace)", false, true},
		{"extend", "extend", "", "", "설정(extend)", true, true},
		{"repo replace", "extend", "replace", repo, "저장소별(" + repo + ", replace)", false, false},
		{"repo extend", "replace", "extend", repo, "저장소별(" + repo + ", extend)", true, false},
		{"repo default replace", "extend", "", repo, "저장소별(" + repo + ", replace)", false, false},
		{"fallback", "extend", "replace", repo + "-other", "설정(extend)", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := map[string]any{"workerAllowedToolsMode": tc.mode, "workerAllowedTools": map[string][]string{"claude": {"Bash(make custom)", "Bash(git status)"}}}
			if tc.name == "default" {
				body = map[string]any{}
			}
			if tc.pattern != "" {
				body["workerAllowedToolsByRepo"] = []map[string]any{
					{"repo": filepath.Dir(repo) + "/*", "claude": []string{"Bash(make broad)"}},
					{"repo": tc.pattern, "mode": tc.repoMode, "claude": []string{"Bash(make e2e)", "Bash(curl:*)"}},
				}
				if tc.name == "fallback" {
					body["workerAllowedToolsByRepo"] = []map[string]any{{"repo": tc.pattern, "claude": []string{"Read"}}}
				}
			}
			data, _ := json.Marshal(body)
			if err := os.WriteFile(cfgPath, data, 0o600); err != nil {
				t.Fatal(err)
			}
			code, out, stderr := runStart(nil, "job2", "--prompt-file", prompt, "--dry-run")
			if code != exitOK {
				t.Fatalf("code=%d stderr=%s", code, stderr)
			}
			if !strings.Contains(out, "출처: "+tc.source) || strings.Contains(out, "Bash(go test ./...)") != tc.defaults || strings.Contains(out, "Bash(make broad)") {
				t.Fatalf("wrong policy: %s", out)
			}
			if strings.Contains(out, "경고: 지시문의 검증 명령") != tc.warning {
				t.Fatalf("warning=%v: %s", tc.warning, out)
			}
			if tc.name != "default" {
				extra := "Bash(make custom)"
				if tc.pattern != "" && tc.name != "fallback" {
					extra = "Bash(make e2e)"
				}
				if !strings.Contains(out, extra) {
					t.Fatalf("missing configured tool %s: %s", extra, out)
				}
				if tc.pattern != "" && tc.name != "fallback" {
					if strings.Contains(out, "Bash(make custom)") {
						t.Fatalf("global policy leaked: %s", out)
					}
					if !strings.Contains(out, "경고: workerAllowedToolsByRepo[1].claude의") {
						t.Fatalf("wrong warning location: %s", out)
					}
				}
			}
			toolsLine := strings.Split(strings.Split(out, "tools:     ")[1], "\n")[0]
			if strings.Count(toolsLine, "Bash(git status)") > 1 {
				t.Fatalf("duplicate: %s", toolsLine)
			}
			code, _, stderr = runStart(nil, "job2", "--prompt-file", prompt)
			if code != exitOK || strings.Contains(stderr, "경고: 지시문의 검증 명령") != tc.warning {
				t.Fatalf("execution: code=%d stderr=%s", code, stderr)
			}
			if tc.pattern != "" && tc.name != "fallback" && !strings.Contains(stderr, "경고: workerAllowedToolsByRepo[1].claude의") {
				t.Fatalf("wrong execution warning location: %s", stderr)
			}
		})
	}
}
