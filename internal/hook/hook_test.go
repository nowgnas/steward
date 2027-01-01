package hook

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/state"
)

type fixtureEnv struct {
	stateDir string
	notes    string // 상태 폴더의 메모 폴더(관리 세션이 쓸 수 있는 곳)
	repo     string
	cfg      config.Config
}

func newEnv(t testing.TB) fixtureEnv {
	t.Helper()
	base := t.TempDir()
	stateDir := filepath.Join(base, "state", "steward")
	repo := filepath.Join(base, "repo")
	notes := config.NotesDir(stateDir)
	for _, d := range []string{stateDir, notes, repo, stateDir + "-evil"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return fixtureEnv{stateDir: stateDir, notes: notes, repo: repo, cfg: config.Config{StateDir: stateDir, MaxWorkers: 3}}
}

func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func (e fixtureEnv) render(raw []byte) []byte {
	s := strings.NewReplacer("{{STATE_DIR}}", jsonEscape(e.stateDir), "{{REPO}}", jsonEscape(e.repo)).Replace(string(raw))
	return []byte(s)
}

func runHook(input []byte, cfg config.Config, cfgErr error) string {
	var out bytes.Buffer
	Run(bytes.NewReader(input), &out, func() (config.Config, error) { return cfg, cfgErr })
	return out.String()
}

func TestTestdataFixtures(t *testing.T) {
	env := newEnv(t)
	files, err := filepath.Glob(filepath.Join("testdata", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("testdata 없음: %v", err)
	}
	sort.Strings(files)
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			out := runHook(env.render(raw), env.cfg, nil)
			switch {
			case strings.HasPrefix(name, "allow_"):
				if out != "" {
					t.Fatalf("허용이어야 하는데 출력이 있음: %s", out)
				}
			case strings.HasPrefix(name, "deny_"):
				if out != DenyOutput {
					t.Fatalf("차단 JSON이 아님: %q", out)
				}
			default:
				t.Fatalf("파일 이름은 allow_ 또는 deny_로 시작해야 함")
			}
		})
	}
}

func TestDenyOutputIsValidJSON(t *testing.T) {
	var v struct {
		HookSpecificOutput struct {
			HookEventName            string `json:"hookEventName"`
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(DenyOutput), &v); err != nil {
		t.Fatal(err)
	}
	if v.HookSpecificOutput.HookEventName != "PreToolUse" || v.HookSpecificOutput.PermissionDecision != "deny" {
		t.Fatalf("형식 오류: %+v", v)
	}
}

func TestFailClosed(t *testing.T) {
	env := newEnv(t)
	readInput := []byte(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`)

	cases := map[string]struct {
		input  []byte
		cfgErr error
	}{
		"빈 입력":               {input: nil},
		"배열 JSON":            {input: []byte(`[]`)},
		"tool_name 누락":       {input: []byte(`{"tool_input":{}}`)},
		"tool_name 타입":       {input: []byte(`{"tool_name":1}`)},
		"설정 로드 실패":           {input: readInput, cfgErr: errors.New("broken")},
		"Bash command 누락":    {input: []byte(`{"tool_name":"Bash","tool_input":{}}`)},
		"Bash command 타입":    {input: []byte(`{"tool_name":"Bash","tool_input":{"command":["ls"]}}`)},
		"Bash tool_input 누락": {input: []byte(`{"tool_name":"Bash"}`)},
		"Write 경로 누락":        {input: []byte(`{"tool_name":"Write","tool_input":{"content":"x"}}`)},
		"Write 빈 경로":         {input: []byte(`{"tool_name":"Write","tool_input":{"file_path":""}}`)},
		"상대 경로+cwd 없음":       {input: []byte(`{"tool_name":"Write","tool_input":{"file_path":"a.md"}}`)},
		"상대 경로+상대 cwd":       {input: []byte(`{"tool_name":"Write","cwd":"rel","tool_input":{"file_path":"a.md"}}`)},
		"NotebookEdit 키 다름":  {input: []byte(`{"tool_name":"NotebookEdit","tool_input":{"file_path":"` + jsonEscape(env.stateDir) + `/a.ipynb"}}`)},
		"모르는 도구":             {input: []byte(`{"tool_name":"Monitor","tool_input":{}}`)},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if out := runHook(tc.input, env.cfg, tc.cfgErr); out != DenyOutput {
				t.Fatalf("차단해야 함, 출력=%q", out)
			}
		})
	}

	t.Run("크기 초과", func(t *testing.T) {
		big := append([]byte(`{"tool_name":"Read","tool_input":{"x":"`), bytes.Repeat([]byte("a"), maxInput)...)
		big = append(big, []byte(`"}}`)...)
		if out := runHook(big, env.cfg, nil); out != DenyOutput {
			t.Fatal("크기 초과는 차단해야 함")
		}
	})
}

func TestToolAllowList(t *testing.T) {
	env := newEnv(t)
	for _, tool := range []string{"Read", "Grep", "Glob", "LS", "WebFetch", "WebSearch", "TodoWrite", "TodoRead", "AskUserQuestion", "Skill",
		"NotebookRead", "ExitPlanMode", "EnterPlanMode", "BashOutput", "TaskOutput", "KillShell", "KillBash",
		"ListMcpResourcesTool", "ReadMcpResourceTool"} {
		in := Input{ToolName: tool, ToolInput: json.RawMessage(`{}`)}
		if !Evaluate(in, env.cfg) {
			t.Errorf("%s는 허용이어야 함", tool)
		}
	}
	mcp := Input{ToolName: "mcp__notes__search", ToolInput: json.RawMessage(`{}`)}
	if Evaluate(mcp, env.cfg) {
		t.Error("설정 없이 MCP 도구는 차단해야 함")
	}
	cfg := env.cfg
	cfg.AllowedTools = []string{"mcp__notes__search"}
	if !Evaluate(mcp, cfg) {
		t.Error("AllowedTools에 있는 도구는 허용해야 함")
	}
}

// 관리 세션의 서브에이전트는 기본 차단이고, 사유는 워커 위임을 안내한다. allowedTools에 넣으면 허용된다.
func TestSubagentDenied(t *testing.T) {
	env := newEnv(t)
	for _, tool := range []string{"Task", "Agent"} {
		input := []byte(`{"tool_name":"` + tool + `","tool_input":{"subagent_type":"general-purpose","prompt":"docs/x.md 초안 작성"}}`)
		if out := runHook(input, env.cfg, nil); out != SubagentDenyOutput {
			t.Errorf("%s: 서브에이전트 차단 JSON이어야 함: %q", tool, out)
		}
		events, err := state.Open(env.stateDir).ListEvents(1)
		if err != nil || len(events) == 0 {
			t.Fatalf("차단 기록 없음: %v", err)
		}
		if got := events[len(events)-1]; got.Type != state.EventHookDenied || got.Tool != tool || got.Detail != "unknown_tool" {
			t.Errorf("%s: 차단 기록 = %+v", tool, got)
		}
		if out := runHook(input, env.cfg, errors.New("broken")); out != DenyOutput {
			t.Errorf("%s: 설정 오류는 일반 차단 JSON이어야 함: %q", tool, out)
		}
		cfg := env.cfg
		cfg.AllowedTools = []string{tool}
		if out := runHook(input, cfg, nil); out != "" {
			t.Errorf("%s: allowedTools에 있으면 허용해야 함: %q", tool, out)
		}
	}
	if out := runHook([]byte(`{"tool_name":"TaskOutput","tool_input":{}}`), env.cfg, nil); out != "" {
		t.Errorf("TaskOutput은 계속 허용해야 함: %q", out)
	}
	for _, s := range []string{"steward wt create", "steward worker start <slug> --prompt-file <경로>", "notes/"} {
		if !strings.Contains(SubagentDenyOutput, s) {
			t.Errorf("서브에이전트 차단 사유에 %q가 없음", s)
		}
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(SubagentDenyOutput), &v); err != nil {
		t.Fatal(err)
	}
}

func writeInput(tool, key, path, cwd string) Input {
	ti, _ := json.Marshal(map[string]string{key: path})
	return Input{ToolName: tool, ToolInput: ti, Cwd: cwd}
}

func TestWritePaths(t *testing.T) {
	env := newEnv(t)
	extra := filepath.Join(filepath.Dir(env.repo), "notes")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := env.cfg
	cfg.AllowedWritePaths = []string{extra}

	cases := []struct {
		name  string
		in    Input
		allow bool
	}{
		{"메모 폴더 아래 새 파일", writeInput("Write", "file_path", filepath.Join(env.notes, "a", "b.md"), ""), true},
		{"MultiEdit 메모 폴더", writeInput("MultiEdit", "file_path", filepath.Join(env.notes, "x.md"), ""), true},
		{"NotebookEdit 메모 폴더", writeInput("NotebookEdit", "notebook_path", filepath.Join(env.notes, "n.ipynb"), ""), true},
		{"설정 추가 경로", writeInput("Edit", "file_path", filepath.Join(extra, "todo.md"), ""), true},
		{"cwd 기준 상대 경로", writeInput("Write", "file_path", "plan.md", env.notes), true},
		{"메모 폴더 자체", writeInput("Write", "file_path", env.notes, ""), false},
		{"상태 기록 파일", writeInput("Write", "file_path", filepath.Join(env.stateDir, "worktrees.json"), ""), false},
		{"상태 폴더 아래 메모 밖", writeInput("Write", "file_path", filepath.Join(env.stateDir, "a", "b.md"), ""), false},
		{"메모 폴더 안 .git/config", writeInput("Write", "file_path", filepath.Join(env.notes, "x", ".git", "config"), ""), false},
		{"메모 폴더 안 .git 파일", writeInput("Write", "file_path", filepath.Join(env.notes, "x", ".git"), ""), false},
		{"추가 경로 안 .git", writeInput("Write", "file_path", filepath.Join(extra, ".git", "config"), ""), false},
		{"허용 루트 안에서 .. 사용", writeInput("Write", "file_path", env.notes+"/a/../b.md", ""), false},
		{"저장소 파일", writeInput("Edit", "file_path", filepath.Join(env.repo, "main.go"), ""), false},
		{"상태 폴더 자체", writeInput("Write", "file_path", env.stateDir, ""), false},
		{"접두사 함정", writeInput("Write", "file_path", env.stateDir+"-evil/x", ""), false},
		{".. 탈출", writeInput("Write", "file_path", env.stateDir+"/../../repo/main.go", ""), false},
		{"상대 경로 .. 탈출", writeInput("Write", "file_path", "../repo/x.go", env.stateDir+"/.."), false},
		{"상대 경로 저장소", writeInput("Write", "file_path", "main.go", env.repo), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Evaluate(tc.in, cfg); got != tc.allow {
				t.Fatalf("Evaluate = %v, want %v", got, tc.allow)
			}
		})
	}
}

func TestWriteSymlinkBypass(t *testing.T) {
	env := newEnv(t)

	// 상태 폴더 안에 저장소를 가리키는 디렉토리 링크
	if err := os.Symlink(env.repo, filepath.Join(env.notes, "repo-link")); err != nil {
		t.Fatal(err)
	}
	if Evaluate(writeInput("Write", "file_path", filepath.Join(env.notes, "repo-link", "main.go"), ""), env.cfg) {
		t.Error("디렉토리 링크로 저장소 쓰기를 허용하면 안 됨")
	}
	if Evaluate(writeInput("Write", "file_path", filepath.Join(env.notes, "repo-link", "new", "deep.go"), ""), env.cfg) {
		t.Error("링크 아래 없는 경로도 차단해야 함")
	}

	// 상태 폴더 안에 저장소 파일을 가리키는 파일 링크
	target := filepath.Join(env.repo, "main.go")
	if err := os.WriteFile(target, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(env.notes, "main.go")); err != nil {
		t.Fatal(err)
	}
	if Evaluate(writeInput("Edit", "file_path", filepath.Join(env.notes, "main.go"), ""), env.cfg) {
		t.Error("파일 링크로 저장소 쓰기를 허용하면 안 됨")
	}

	// 대상이 없는 깨진 링크는 판단 불가로 차단
	if err := os.Symlink(filepath.Join(env.repo, "missing.go"), filepath.Join(env.notes, "dangling")); err != nil {
		t.Fatal(err)
	}
	if Evaluate(writeInput("Write", "file_path", filepath.Join(env.notes, "dangling"), ""), env.cfg) {
		t.Error("깨진 링크는 차단해야 함")
	}

	// 상태 폴더 자체가 링크인 경우(macOS의 /var → /private/var 같은 경우)는 허용
	linkedState := filepath.Join(filepath.Dir(env.repo), "state-link")
	if err := os.Symlink(env.stateDir, linkedState); err != nil {
		t.Fatal(err)
	}
	cfg := env.cfg
	cfg.StateDir = linkedState
	if !Evaluate(writeInput("Write", "file_path", filepath.Join(env.notes, "ok.md"), ""), cfg) {
		t.Error("링크된 상태 폴더의 실제 경로 쓰기는 허용해야 함")
	}
	if !Evaluate(writeInput("Write", "file_path", filepath.Join(linkedState, config.NotesDirName, "ok.md"), ""), cfg) {
		t.Error("링크된 상태 폴더 경로로 쓰기도 허용해야 함")
	}
}

func TestBashCommands(t *testing.T) {
	allow := []string{
		"ls", "ls -la", "pwd", "cat README.md", "head -n 5 a.txt", "tail -n 20 log.txt", "wc -l *.go",
		"which go", "echo hello", "printf '%s\\n' x", "grep -rn TODO .", "rg -n 'foo|bar' internal",
		"fd -e go", "stat go.mod", "file go.mod", "tree -L 2", "date", "date +%Y-%m-%d", "uname -a", "ps aux",
		"true", "false",
		"find . -name '*.go' -type f", `find . \( -name a -o -name b \)`,
		"git remote",
		// 평범한 git 조회(위험한 작업만 승인 대상)
		"git status", "git status --short", "git diff", "git diff --stat",
		"git log --oneline -10", "git log -1", "git show HEAD", "git show --stat HEAD",
		"git ls-files", "git -c core.fsmonitor= status", "git -c core.fsmonitor= status --short", "git -c log.showSignature=false log --oneline -10",
		"git -c core.fsmonitor= diff --no-ext-diff --no-textconv HEAD~1", "git -c core.fsmonitor= diff --stat", "git -c log.showSignature=false show --stat --oneline HEAD", "git -c log.showSignature=false show --oneline --no-ext-diff --no-textconv HEAD",
		"git rev-parse --show-toplevel", "git -c core.fsmonitor= ls-files", "git -C ../other -c core.fsmonitor= status", "git --no-pager -c log.showSignature=false log --oneline",
		"git -c log.showSignature=false log --oneline | head -5", "git -c core.fsmonitor= status && git -c core.fsmonitor= diff --stat", "git -c log.showSignature=false log --oneline --grep 'fix #12'", "git -c core.fsmonitor= diff --no-ext-diff --no-textconv",
		"git -c log.showSignature=false log --oneline --no-ext-diff --no-textconv -p", "git -c core.fsmonitor= diff --stat=120", "git -c core.fsmonitor= diff --cached --stat", "git -c core.fsmonitor= diff --name-only",
		"git -c core.fsmonitor= diff --raw", "git -c core.fsmonitor= diff -s", "git -c core.fsmonitor= ls-files -m", "git -c log.showSignature=false show --stat --oneline --diff-merges=off HEAD",
		"git -c log.showSignature=false show --name-status --oneline HEAD", "git -c log.showSignature=false log --stat --oneline -3", "git -c log.showSignature=false log --first-parent --oneline", "git -c log.showSignature=false log --diff-merges=off --oneline",
		"git -c core.fsmonitor= diff --stat -p --no-ext-diff --no-textconv", "git -c log.showSignature=false log -Sfoo --no-ext-diff --no-textconv --oneline", "git -c log.showSignature=false log --oneline -U1 --no-ext-diff --no-textconv", "git -c log.showSignature=false log --oneline -1",
		"git -c log.showSignature=false show --stat --oneline HEAD", "git -c log.showSignature=false log --format=oneline -1", "git -c log.showSignature=false log --format=tformat:%h -1", "git -c log.showSignature=false log --format=%h%+s -1",
		"git -c log.showSignature=false log --format=%%G -1", "git -c core.hooksPath=/dev/null -c core.fsmonitor= status", "git -c core.fsmonitor= -c log.showSignature=false diff --stat",
		"git log --oneline --diff-merges=first-parent", "git show --stat --diff-merges=cc HEAD", "git log --remove-empty --oneline",
		"git log -p --diff-merges=separate", "git log -p --cc", "git log -p -c", "git log -p --dd", "git diff -m HEAD~1", "git ls-files -m",
		// `--` 뒤는 경로라 --help·-m·--remerge-diff로 읽히지 않는다(steward git과 같은 기준)
		"git log -- --help", "git log -p -- -m", "git show HEAD -- --remerge-diff", "git status -- --help", "git log --oneline -- --diff-merges=r",
		// 외부 프로그램을 끈 채로 git 조회를 실행하는 steward git(인자 검사는 steward git 자신이 한다)
		"steward git status", "steward git status --short", "steward git diff --stat", "steward git log --oneline -10",
		"steward git show --stat HEAD", "steward git ls-files", "steward git rev-parse --show-toplevel",
		"steward git -C ../other diff HEAD~1", "steward git log --oneline | head -5",
		"git tag", "git tag -l 'v*'", "git tag --list",
		"git branch", "git branch -a", "git branch -vv", "git branch --show-current",
		"git branch --merged main", "git branch --list 'steward/*'", "git branch --format='%(refname:short)'",
		"git worktree list", "git worktree list --porcelain",
		"gh issue view 2", "gh issue list --state open", "gh pr view 3 --comments", "gh pr list",
		"gh pr diff 3", "gh pr checks 3", "gh pr status", "gh repo view", "gh run view 1", "gh run list",
		"steward route --task impl", "steward route --task impl --live --json", "steward route report --cli claude --status limited", "steward worker run --cli claude -- claude -p task", "steward worker add job --cli claude", "steward worker update job --status done", "steward worker stale", "steward review check --slug job --cli codex --model gpt-6-sol", "steward review record --slug job --cli claude --model opus", "steward wt list --json", "steward wt clean --apply", "steward version",
		"steward worker start job --prompt-file /s/notes/job/task.md --dry-run", "steward worker start job --prompt-file ~/.local/state/steward/notes/job.md --mode terminal",
		"steward status", "steward status --watch --interval 5s", "steward status --compact --no-color", "steward status --json --events 20",
		"ls || pwd", "ls; pwd",
		"ls 2>/dev/null", "ls >/dev/null", "ls 1>/dev/null", "ls &>/dev/null", "ls 2>&1", "ls 1>&2",
		"ls >&1", "ls >&2", "ls 2> /dev/null", "ls 2>&1 | grep x",
		"echo 'a && rm x'", `echo "a; rm x"`, "grep 'foo$' a.txt", `echo "price \$5"`, "echo $", "echo a$",
		"echo a#b",
		"echo '{a,b}'", `echo "{x}"`,
		"tree -a -L 2", "file -b go.mod", "date -u", "date --utc", "fd --type f", "rg --pcre2 x", "rg -p x",
		"fd --extension go", "fd --exclude vendor x", "fd --ext go",
	}
	deny := []string{
		"", "   ",
		"rm -rf x", "mv a b", "cp a b", "tee x", "sed -i s/a/b/ x", "touch x", "mkdir x", "ln -s a b",
		"python3 -c 'print(1)'", "perl -pi -e s/a/b/ x", "dd if=a of=b", "truncate -s0 x", "make", "go generate ./...",
		"claude", "codex exec x", "herdr", "herdr status",
		"git", "git commit -m x", "git push", "git reset --hard", "git checkout main", "git merge x", "git rebase main",
		"git worktree remove x", "git worktree add x", "git worktree prune", "git apply p.diff", "git stash",
		"git clean -fd", "git restore x", "git switch main", "git fetch", "git pull", "git init",
		"git branch -d x", "git branch -D x", "git branch -m x", "git branch -M x", "git branch -c a b",
		"git branch -C a b", "git branch -f x", "git branch newbranch", "git branch --set-upstream-to=origin/x",
		"git tag v1", "git tag -d v1", "git tag -l -d v1", "git tag -a v1 -m x",
		"git remote add x y", "git remote remove origin", "git remote set-url origin x",
		"git -c core.pager=rm log", "git -c core.fsmonitor=x status", "git --git-dir=x status", "git -C",
		"git diff --output=x", "git log --output x",
		"gh pr create", "gh pr merge 3", "gh issue create", "gh issue comment 2", "gh repo delete", "gh api x", "gh",
		"gh pr", "tasktool", "tasktool publish", "tasktool vault publish",
		// 추가 도구는 설정 managerCommands로만 허용한다.
		"tasktool status", "tasktool list", "tasktool card x", "tasktool verify", "tasktool task add x", "tasktool confirm-plan",
		"find . -delete", "find . -exec rm {} ;", "find . -execdir rm {} +", "find . -ok rm {} ;",
		"find . -okdir rm {} ;", "find . -fprint x", "find . -fprint0 x", "find . -fprintf x %p", "find . -fls x",
		"rg --pre sh x", "rg --pre=./x foo", "fd -x rm", "fd --exec rm", "fd -X rm", "fd -Hx rm", "fd --exec-batch rm",
		"tree -o out.txt", "file -C -m x", "file --compile", "date -s 2020-01-01", "date --set=x",
		"env", "env -0", "env rm -rf x", "env -S 'rm x'", "env FOO=1 ls",
		// branch 서명 형식·정렬은 gpg.program을 실행
		"git branch --format=%(signature)", "git branch --format '%(signature:grade)'", "git branch --sort=signature", "git branch --sort -Signature",
		// 토큰이 들어 있는 URL 출력
		"git remote -v", "git remote --verbose", "git remote show origin", "git remote show -n origin",
		"git remote get-url origin", "git remote get-url --push origin",
		"git status && rm -rf x", "git status || rm x", "ls; mv a b", "cat x | tee y", "ls | xargs rm",
		"cat $(echo x)", "cat `echo x`", "diff <(ls) <(ls a)", "ls >(cat)", "echo \"$(rm x)\"",
		"bash -c 'rm x'", "sh -c ls", "zsh -c ls", "eval ls", "exec ls", "source x.sh", ". x.sh",
		"xargs ls", "command rm x", "sudo ls", "nohup ls", "time ls", "timeout 1 ls",
		"ls\nrm x", "ls\rrm x", "ls & rm x", "ls &", "ls |& cat", "ls ;; ls",
		"ls > x", "ls >> x", "ls >| x", "ls &> x", "ls &>> x", "ls 2> x", "ls 1> x", "ls 2>>/dev/null",
		"ls >>/dev/null", "ls >&x", "ls >&-", "ls 3>/dev/null", "ls 2>&3", "ls >/dev/nullx", "cat < x", "cat <<< x",
		"ls >", "ls >/dev/null >", "2>/dev/null", ">/dev/null ls; rm x",
		"echo $HOME", "echo ${HOME}", "$CMD", "echo \"$HOME\"", "echo $'x'", "ls $1", "ls $@",
		"(rm x)", "{ rm x; }", "ls # x", "ls &&", "&& ls", "ls || ", "| ls", "ls 'unterminated",
		`ls "unterminated`, `ls \`, "if true; then rm x; fi", "FOO=1 ls", "/bin/rm x", "/usr/bin/git status",
		"echo a > /dev/null; rm x",
		// 중괄호 확장으로 차단 옵션 숨기기
		"find . -name x -{delete,true}", "rg {--pre=rm,.} x", "git diff {--output=/tmp/x,HEAD}",
		"ls {a,b}", "echo }", "ls 2>/dev/{null,x}",
		// git remote 조합
		"git remote -v add x y", "git remote --verbose add x y", "git remote -v remove origin",
		"git remote -v set-url origin x", "git remote show --foo origin", "git remote get-url --bad origin",
		"git remote -v -v",
		// tree 쓰기 옵션
		"tree --output=/tmp/x", "tree --output /tmp/x", "tree -R", "tree -aR", "tree -ao x",
		// git 외부 프로그램 실행
		"git diff --ext-diff", "git diff --ext-diff=x", "git show --textconv", "git log -p --textconv=x",
		// 외부 프로그램을 켜는 옵션·-c는 여전히 차단(평범한 조회 형태는 허용)
		"git -c log.showSignature=true log --oneline", "git -c core.hooksPath=/tmp/h status",
		"git -c diff.external= -c core.fsmonitor= diff", "git -c core.pager=cat log", "git -c gpg.program=x log",
		"git log --show-signature -1", "git show --show-signature HEAD", "git log --format=%G? -1",
		"git log --pretty=format:%GG -1", "git log --format=%+G? -1",
		// 도움말(man viewer)·remerge diff(merge 드라이버)
		"git ls-files --help", "git rev-parse --help", "git log --help-all", "git status --he",
		"git show --remerge-diff HEAD", "git log -p --remer", "git log -p --diff-merges=r", "git log -p --diff-merges=remerge",
		"git log -p --diff-merges r", "git show --diff-merges=R HEAD",
		// log.diffMerges 설정을 따르는 형식(설정이 remerge면 merge 드라이버)
		"git log -p -m", "git log -m --stat", "git show -m HEAD", "git log -p --diff-merges=on",
		"git log --diff-merges=m --oneline", "git show --diff-merges=on HEAD", "git log -p --diff-merges=off -m",
		// `--` 앞의 옵션은 그대로 막고, `--` 뒤라도 외부 diff·서명 옵션 검사는 그대로다
		"git log --help -- x", "git log -m -- path", "git log -p -- x --ext-diff",
		// glob·~user 확장은 검사 경로와 실제 경로가 달라질 수 있음
		"git -C ~/.local/state/steward/note?/evil status", "git -C ~someone/repo log",
		"tasktool verify --repo ~/.local/state/steward/note?/evil", "tasktool verify --repo=~someone/repo",
		// GNU 긴 옵션 약어
		"file --compi x", "file --c x", "file --compile=x", "date --se=2020-01-01", "date --s 2020", "date --set x",
		"fd --exec-b rm", "fd --ex rm", "fd --e rm", "rg --pr=sh x", "rg --p sh x", "rg --pre-glob '*' x",
	}

	for _, c := range allow {
		if !evaluateBash(c, nil) {
			t.Errorf("허용이어야 함: %q", c)
		}
	}
	for _, c := range deny {
		if evaluateBash(c, nil) {
			t.Errorf("차단이어야 함: %q", c)
		}
	}
}

func TestConfigFileRejectsJudgedTools(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("STEWARD_STATE_DIR", "")
	t.Setenv("XDG_STATE_HOME", "")
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(`{"allowedTools":["Bash"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", p)
	in := []byte(`{"tool_name":"Bash","tool_input":{"command":"rm -rf x"}}`)
	var out bytes.Buffer
	Run(bytes.NewReader(in), &out, config.Load)
	if out.String() != DenyOutput {
		t.Fatalf("allowedTools에 Bash가 있는 설정은 오류로 보고 차단해야 함: %q", out.String())
	}
}

func TestRelativeStateDirEnvDenies(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("STEWARD_CONFIG", filepath.Join(t.TempDir(), "none.json"))
	t.Setenv("STEWARD_STATE_DIR", "rel/state")
	in := []byte(`{"tool_name":"Write","cwd":"` + jsonEscape(t.TempDir()) + `","tool_input":{"file_path":"rel/state/x.md"}}`)
	var out bytes.Buffer
	Run(bytes.NewReader(in), &out, config.Load)
	if out.String() != DenyOutput {
		t.Fatalf("상대 경로 STEWARD_STATE_DIR이면 차단해야 함: %q", out.String())
	}
}

func TestBashAllowedPrefixes(t *testing.T) {
	prefixes := splitPrefixes([]string{"make test", "go  test", "claude", "bash -c"})
	allow := []string{"make test", "make test -v", "go test ./...", "claude -p hi", "make test 2>&1 | tail -5"}
	deny := []string{
		"make", "make testx", "make install", "go build", "make test > out.txt", "make test && rm x",
		"make test $(rm x)", "bash -c ls", "claude; rm x",
	}
	for _, c := range allow {
		if !evaluateBash(c, prefixes) {
			t.Errorf("설정 접두어로 허용이어야 함: %q", c)
		}
	}
	for _, c := range deny {
		if evaluateBash(c, prefixes) {
			t.Errorf("차단이어야 함: %q", c)
		}
	}
}

func BenchmarkEvaluate(b *testing.B) {
	env := newEnv(b)
	inputs := [][]byte{
		[]byte(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`),
		[]byte(`{"tool_name":"Bash","cwd":"/tmp","tool_input":{"command":"steward git status --short && steward git log --oneline -5 2>/dev/null | head -3"}}`),
		[]byte(`{"tool_name":"Write","tool_input":{"file_path":"` + jsonEscape(env.stateDir) + `/notes/plan.md","content":"x"}}`),
		[]byte(`{"tool_name":"Edit","tool_input":{"file_path":"` + jsonEscape(env.repo) + `/main.go"}}`),
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Decide(inputs[i%len(inputs)], env.cfg, nil)
	}
}

// BenchmarkHookProcess는 프로세스 시작 비용까지 포함한 hook 1회 실행 시간을 잰다(목표 5ms 미만).
// 바이너리를 빌드하므로 -bench로 지정했을 때만 돈다.
func BenchmarkHookProcess(b *testing.B) {
	if runtime.GOOS == "windows" {
		b.Skip("지원 대상 아님")
	}
	bin := filepath.Join(b.TempDir(), "steward")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/steward")
	if out, err := build.CombinedOutput(); err != nil {
		b.Fatalf("빌드 실패: %v\n%s", err, out)
	}
	env := newEnv(b)
	input := []byte(`{"tool_name":"Bash","cwd":"` + jsonEscape(env.repo) + `","tool_input":{"command":"steward git status --short && steward git -C ../other log --oneline -5 2>/dev/null"}}`)
	// 실제 운영처럼 설정 파일을 매번 읽고 해석하는 비용까지 잰다.
	cfgPath := filepath.Join(b.TempDir(), "config.json")
	cfgBody := `{"maxWorkers":3,"allowedTools":["mcp__notes__search"],"allowedWritePaths":["` +
		jsonEscape(filepath.Join(filepath.Dir(env.repo), "memo")) + `"],"allowedBashPrefixes":["make test","go test"]}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		b.Fatal(err)
	}
	environ := append(os.Environ(), "STEWARD_STATE_DIR="+env.stateDir, "STEWARD_CONFIG="+cfgPath)

	durations := make([]time.Duration, 0, b.N)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cmd := exec.Command(bin, "hook", "pre-tool-use")
		cmd.Stdin = bytes.NewReader(input)
		cmd.Env = environ
		start := time.Now()
		out, err := cmd.Output()
		durations = append(durations, time.Since(start))
		if err != nil || len(out) != 0 {
			b.Fatalf("예상 밖 결과: err=%v out=%q", err, out)
		}
	}
	b.StopTimer()
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	b.ReportMetric(float64(durations[len(durations)/2].Microseconds())/1000, "median-ms")
}

// TestBashWriteRootLocations는 관리 세션이 쓸 수 있는 폴더에 만든 저장소·설정을
// git이나 managerCommands 명령이 읽어 명령을 실행하게 하는 우회(core.fsmonitor 등)를 막는지 본다.
func TestBashWriteRootLocations(t *testing.T) {
	env := newEnv(t)
	// 가상의 관리 도구도 쓰기 가능한 경로의 인자를 거부하는지 확인한다.
	env.cfg.ManagerCommands = tasktoolManagerCommands
	evil := filepath.Join(env.notes, "evil")
	bash := func(cmd, cwd string) Input {
		ti, _ := json.Marshal(map[string]string{"command": cmd})
		return Input{ToolName: "Bash", ToolInput: ti, Cwd: cwd}
	}
	cases := []struct {
		name  string
		in    Input
		allow bool
	}{
		{"저장소 git status 평범한 형태", bash("git -c core.fsmonitor= status", env.repo), true},
		{"저장소 steward git status", bash("steward git status", env.repo), true},
		{"다른 저장소 steward git -C", bash("steward git -C ../other status", env.repo), true},
		{"다른 저장소 git branch -C", bash("git -C ../other branch", env.repo), true},
		{"메모 폴더 steward git -C 절대 경로", bash("steward git -C "+evil+" status", env.repo), false},
		{"메모 폴더 steward git -C 상대 경로", bash("steward git -C ../state/steward/notes/evil log", env.repo), false},
		{"steward git -C 연쇄로 메모 폴더", bash("steward git -C "+env.stateDir+" -C notes/evil status", env.repo), false},
		{"cwd가 메모 폴더인 steward git", bash("steward git status", evil), false},
		{"steward git -C glob", bash("steward git -C '~/x/*' status", env.repo), false},
		{"cwd가 메모 폴더인 steward 다른 명령", bash("steward status", evil), true},
		{"메모 폴더 -C 절대 경로", bash("git -C "+evil+" branch", env.repo), false},
		{"메모 폴더 -C 상대 경로", bash("git -C ../state/steward/notes/evil branch", env.repo), false},
		{"메모 폴더 자체 -C", bash("git -C "+env.notes+" tag", env.repo), false},
		{"-C 연쇄로 메모 폴더", bash("git -C "+env.stateDir+" -C notes/evil worktree list", env.repo), false},
		{"cwd가 메모 폴더", bash("git branch", evil), false},
		{"cwd가 상대 경로인데 -C 상대", bash("git -C x branch", "rel"), false},
		{"cwd가 상대 경로인데 steward git -C 상대", bash("steward git -C x status", "rel"), false},
		{"tasktool 메모 폴더 경로 인자", bash("tasktool verify --repo "+evil, env.repo), false},
		{"tasktool 메모 폴더 = 인자", bash("tasktool verify --repo="+evil, env.repo), false},
		// 2차 재리뷰: 불리언 옵션이 뒤의 경로 옵션을 값으로 먹지 않음, 붙여 쓴 짧은 옵션, 인자 전체 glob
		{"tasktool 불리언 옵션 뒤 --repo=", bash("tasktool status --dirty --repo="+evil, env.repo), false},
		{"tasktool 불리언 옵션 뒤 --vault=", bash("tasktool status --outline --vault="+evil, env.repo), false},
		{"tasktool -C 뒤 --repo=", bash("tasktool status -C --repo="+evil, env.repo), false},
		{"tasktool 붙여 쓴 짧은 옵션", bash("tasktool status -r"+evil, env.repo), false},
		{"tasktool 인자 전체 glob", bash("tasktool task add t '*'", env.repo), false},
		{"tasktool ? 단독 인자", bash("tasktool task add t ?", env.repo), false},
		{"tasktool cwd 메모 폴더", bash("tasktool status", evil), false},
		{"tasktool 일반", bash("tasktool status", env.repo), true},
		// 경로가 아닌 제목 인자는 glob 글자가 있어도 허용, 경로 옵션 값·경로처럼 보이는 인자는 그대로 검사
		{"tasktool 제목에 ?", bash("tasktool task add 'why?'", env.repo), true},
		{"tasktool 제목에 [", bash("tasktool task add '[wip] login fix'", env.repo), true},
		{"tasktool 제목에 *", bash("tasktool task add 'retry *all* jobs'", env.repo), true},
		{"tasktool --repo glob", bash("tasktool verify --repo '~/x/*'", env.repo), false},
		{"tasktool --repo ~user", bash("tasktool verify --repo ~someone/repo", env.repo), false},
		{"tasktool --repo= glob", bash("tasktool verify --repo='~/x/*'", env.repo), false},
		{"tasktool 위치 인자 ~user", bash("tasktool card ~someone/x", env.repo), false},
		{"tasktool 위치 인자 glob 경로", bash("tasktool card ../*/notes/evil", env.repo), false},
		{"tasktool 위치 인자 .. glob", bash("tasktool card '..*'", env.repo), false},
		{"tasktool k=~user", bash("tasktool task add x=~someone/y", env.repo), false},
		{"tasktool 상대 경로로 메모 폴더", bash("tasktool card ../state/steward/notes/evil", env.repo), false},
		{"tasktool /a/../ 로 메모 폴더", bash("tasktool verify --repo "+env.repo+"/../state/steward/notes/evil", env.repo), false},
		{"tasktool cwd 상태 폴더", bash("tasktool verify --dir other", env.stateDir), true},
		{"tasktool --dir 상대 이름", bash("tasktool verify --dir notes", env.stateDir), false},
		{"tasktool 다른 옵션 = 절대 경로", bash("tasktool verify --x="+evil, env.repo), false},
		// #38: 묶은 짧은 옵션, file URL, cwd 기준 맨 이름
		{"tasktool 묶은 짧은 옵션 절대 경로", bash("tasktool status -qr"+evil, env.repo), false},
		{"tasktool 묶은 짧은 옵션 상대 경로", bash("tasktool status -xC../state/steward/notes/evil", env.repo), false},
		{"tasktool 묶은 짧은 옵션 ~ 경로", bash("tasktool status -qr~/x/*", env.repo), false},
		{"tasktool 묶은 짧은 옵션 맨 이름", bash("tasktool status -qrnotes", env.stateDir), false},
		{"tasktool 짧은 옵션 숫자 값", bash("tasktool status -n1.2", env.repo), true},
		{"tasktool file URL 위치 인자", bash("tasktool card file://"+evil, env.repo), false},
		{"tasktool file URL localhost", bash("tasktool card file://localhost"+evil, env.repo), false},
		{"tasktool file URL 옵션 값", bash("tasktool verify --remote=file://"+evil, env.repo), false},
		{"tasktool file URL 대문자", bash("tasktool verify --remote=FILE://"+evil, env.repo), false},
		{"tasktool file URL 퍼센트 인코딩", bash("tasktool card file://"+strings.Replace(evil, "/notes/", "/%6eotes/", 1), env.repo), false},
		{"tasktool file URL 다른 호스트", bash("tasktool card file://host/x", env.repo), false},
		{"tasktool file URL 밖", bash("tasktool card file://"+env.repo+"/x", env.repo), true},
		// file URL은 정규화한 뒤 검사한다: 슬래시 없는 상대 이름(file:notes)과 퍼센트 인코딩한 절대 경로.
		{"tasktool file: 상대 이름", bash("tasktool card file:notes", env.stateDir), false},
		{"tasktool file: 상대 이름 옵션 값", bash("tasktool verify --x=file:notes", env.stateDir), false},
		{"tasktool file: 상대 이름 묶은 짧은 옵션", bash("tasktool status -qcfile:notes", env.stateDir), false},
		{"tasktool file: 인코딩한 상대 경로", bash("tasktool card file:notes%2Fevil", env.stateDir), false},
		{"tasktool file: 인코딩한 절대 경로", bash("tasktool card file:"+strings.ReplaceAll(evil, "/", "%2F"), env.repo), false},
		{"tasktool file: 인코딩한 절대 경로 옵션 값", bash("tasktool verify --cfg=file:"+strings.ReplaceAll(evil, "/", "%2f"), env.repo), false},
		{"tasktool file:/// 인코딩한 절대 경로", bash("tasktool card file:///"+strings.ReplaceAll(strings.TrimPrefix(evil, "/"), "/", "%2F"), env.repo), false},
		{"tasktool file: 잘못된 인코딩", bash("tasktool card file:%zz", env.repo), false},
		// query·fragment는 소비자마다 떼는 방식이 달라 보수적으로 거부한다(상대·절대·localhost, 인코딩한 것 포함).
		{"tasktool file: 상대 fragment ..", bash("tasktool verify --cfg=file:notes/evil.yaml#/../../other", env.stateDir), false},
		{"tasktool file: 상대 query ..", bash("tasktool verify --cfg='file:notes/evil.yaml?/../../other'", env.stateDir), false},
		{"tasktool file: 상대 fragment 위치 인자", bash("tasktool card 'file:notes#x'", env.stateDir), false},
		{"tasktool file:/// 절대 fragment ..", bash("tasktool card file://"+evil+"#/../../../../x", env.repo), false},
		{"tasktool file:/// 절대 query ..", bash("tasktool card 'file://"+evil+"?/../../../../x'", env.repo), false},
		{"tasktool file://localhost fragment ..", bash("tasktool card file://localhost"+evil+"#/../../../../x", env.repo), false},
		{"tasktool file://localhost query", bash("tasktool card 'file://localhost"+env.repo+"/x?y'", env.repo), false},
		{"tasktool file:// host 자리 fragment", bash("tasktool card 'file://#/x'", env.repo), false},
		{"tasktool file: 밖 경로 fragment", bash("tasktool card file://"+env.repo+"/x#y", env.repo), false},
		{"tasktool file: 인코딩한 fragment", bash("tasktool card file:notes%2Fevil.yaml%23%2F..%2F..%2Fother", env.stateDir), false},
		{"tasktool file: 인코딩한 query", bash("tasktool card file:other%3Fx", env.stateDir), false},
		{"tasktool file: 다른 이름", bash("tasktool card file:other", env.stateDir), true},
		{"tasktool file: 인코딩한 밖 경로", bash("tasktool card file:"+strings.ReplaceAll(env.repo+"/x", "/", "%2F"), env.repo), true},
		// 소문자 변환으로 바이트 길이가 바뀌는 글자(Ⱥ→ⱥ)가 앞에 있어도 원문 위치로 찾는다(이전에는 panic).
		{"tasktool file: Unicode 접두 위치 인자", bash("tasktool task add 'ȺȺȺȺȺȺȺȺfile:x'", env.repo), true},
		{"tasktool file: Unicode k=v 상대 이름", bash("tasktool task add 'ȺȺȺȺ=file:notes'", env.stateDir), false},
		{"tasktool FILE: 대문자 상대 이름", bash("tasktool card FILE:notes", env.stateDir), false},
		{"tasktool 맨 이름 위치 인자", bash("tasktool card notes", env.stateDir), false},
		{"tasktool 맨 이름 k=v", bash("tasktool task add path=notes", env.stateDir), false},
		{"tasktool 맨 이름 다른 옵션 값", bash("tasktool verify --x=notes", env.stateDir), false},
		{"tasktool 맨 이름 glob", bash("tasktool card note?", env.stateDir), false},
		{"tasktool 맨 이름 glob 밖", bash("tasktool card 'why?'", env.stateDir), true},
		{"tasktool 맨 이름 다른 이름", bash("tasktool card other", env.stateDir), true},
		{"tasktool 맨 이름 cwd 저장소", bash("tasktool card notes", env.repo), true},
		{"파이프 뒤 git -C", bash("ls | git -C "+evil+" branch", env.repo), false},
		{"파이프 뒤 steward git -C", bash("ls | steward git -C "+evil+" status", env.repo), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Evaluate(tc.in, env.cfg); got != tc.allow {
				t.Fatalf("Evaluate = %v, want %v", got, tc.allow)
			}
		})
	}
}

func TestFileURLIndexKeepsOriginalByteOffsets(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"ȺȺȺȺȺȺȺȺfile:x", -1},
		{"ȺȺȺȺ=file:x", len("ȺȺȺȺ=")},
		{"ȺȺ=FiLe:x", len("ȺȺ=")},
		{"-qȺfile:x", len("-qȺ")},
		{"file:x", 0},
		{"FILE:x", 0},
		{"--x=file:x", len("--x=")},
		{"-qcfile:x", len("-qc")},
		{"notes", -1},
		{"İfile:x", -1},
	}
	for _, tc := range cases {
		if got := fileURLIndex(tc.in); got != tc.want {
			t.Errorf("fileURLIndex(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestDenyReasonSuggestsDelegation(t *testing.T) {
	if !strings.Contains(DenyOutput, "steward wt create") || !strings.Contains(DenyOutput, "notes/") {
		t.Fatalf("차단 사유에 위임 방법과 메모 위치가 있어야 함: %s", DenyOutput)
	}
}

func TestDeniedEventPrivacyAndFailure(t *testing.T) {
	e := newEnv(t)
	input := []byte(`{"tool_name":"Write","tool_input":{"file_path":"/private/secret","content":"secret payload"}}`)
	if got := runHook(input, e.cfg, nil); got != DenyOutput {
		t.Fatal(got)
	}
	data, err := os.ReadFile(filepath.Join(e.stateDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"type":"hook_denied"`)) || !bytes.Contains(data, []byte(`"tool":"Write"`)) || bytes.Contains(data, []byte("secret")) || bytes.Contains(data, []byte("private")) {
		t.Fatal(string(data))
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	e.cfg.StateDir = file
	if got := runHook(input, e.cfg, nil); got != DenyOutput {
		t.Fatal(got)
	}
}

func TestRecordingPanicAfterOutput(t *testing.T) {
	for _, input := range []string{`{"tool_name":"Write","tool_input":{"file_path":"/repo/secret"}}`, `{"tool_name":"Read"}`} {
		var out bytes.Buffer
		called := false
		run(strings.NewReader(input), &out, func() (config.Config, error) { return config.Config{StateDir: t.TempDir()}, nil }, func(_ config.Config, _ state.Event) {
			called = true
			if out.String() != DenyOutput {
				t.Fatal("recorded before decision output")
			}
			panic("recording failure")
		}, func(config.Config, []byte) { panic("session recording failure") })
		if strings.Contains(input, "Write") {
			if !called || out.String() != DenyOutput {
				t.Fatal(out.String())
			}
		} else if called || out.Len() != 0 {
			t.Fatal("allow changed")
		}
	}
}

// TestDenialReasonsKnownToRetro는 hook이 기록하는 사유 코드가 모두 retro의 허용목록에 있는지 본다
// (목록 밖 코드는 retro 외부 산출물에서 other로 묶이므로, 새 코드를 더하면 양쪽을 함께 고쳐야 한다).
func TestDenialReasonsKnownToRetro(t *testing.T) {
	known := retro.HookReasonCodes()
	cfg := config.Config{StateDir: t.TempDir()}
	for _, raw := range []string{"", "not json", `{"tool_name":"Write"}`, `{"tool_name":"Edit"}`, `{"tool_name":"Bash"}`, `{"tool_name":"Mystery"}`, `{"tool_name":"bad name/x"}`} {
		var got state.Event
		recordDenial(cfg, []byte(raw), "invalid_input", func(_ config.Config, e state.Event) { got = e })
		if !slices.Contains(known, got.Detail) {
			t.Errorf("%q: 사유 코드 %q가 retro 허용목록 %v에 없음", raw, got.Detail, known)
		}
	}
}

func TestConfigErrorDoesNotRecord(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	var out bytes.Buffer
	run(strings.NewReader(`{"tool_name":"Write"}`), &out, func() (config.Config, error) { return config.Config{StateDir: dir}, errors.New("bad config") }, func(config.Config, state.Event) { t.Fatal("config error recorded") },
		func(config.Config, []byte) { t.Fatal("config error registered session") })
	if out.String() != DenyOutput {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

// tasktoolManagerCommands는 가상의 관리 도구 설정이다.
var tasktoolManagerCommands = []config.ManagerCommand{
	{Command: "tasktool", Subcommands: []string{"status", "list", "card", "verify", "task", "confirm-plan"}},
}

// TestManagerCommands는 설정 managerCommands로만 추가 명령을 허용하고, 허용한 명령도 하위 명령 목록·
// 경로 인자·glob 검사를 받으며, 간접 실행 명령이나 hook이 따로 판정하는 명령은 설정으로 넓힐 수 없는지 본다.
func TestManagerCommands(t *testing.T) {
	env := newEnv(t)
	evil := filepath.Join(env.notes, "evil")
	bash := func(cmd, cwd string) Input {
		ti, _ := json.Marshal(map[string]string{"command": cmd})
		return Input{ToolName: "Bash", ToolInput: ti, Cwd: cwd}
	}
	none := env.cfg
	withTool := env.cfg
	withTool.ManagerCommands = []config.ManagerCommand{
		{Command: "mytool", Subcommands: []string{"status", "card"}},
		// 검증을 거치지 않은 값이 와도 hook은 이런 항목을 무시한다.
		{Command: "bash", Subcommands: []string{"-c"}},
		{Command: "git", Subcommands: []string{"push"}},
		{Command: "steward", Subcommands: []string{"x"}},
		{Command: "sudo", Subcommands: []string{"rm"}},
		{Command: "/usr/bin/mytool", Subcommands: []string{"status"}},
		{Command: "empty"},
	}
	prefixed := withTool
	prefixed.AllowedBashPrefixes = []string{"mytool publish"}
	restricted := env.cfg
	restricted.ManagerCommands = []config.ManagerCommand{
		{Command: "find", Subcommands: []string{"."}},
		{Command: "fd", Subcommands: []string{"."}},
		{Command: "rg", Subcommands: []string{"x"}},
		{Command: "tree", Subcommands: []string{"."}},
		{Command: "date", Subcommands: []string{"x"}},
		{Command: "file", Subcommands: []string{"x"}},
	}
	cases := []struct {
		name  string
		cfg   config.Config
		cmd   string
		cwd   string
		allow bool
	}{
		{"설정 없으면 tasktool 차단", none, "tasktool status", env.repo, false},
		{"설정 없으면 mytool 차단", none, "mytool status", env.repo, false},
		{"허용 하위 명령", withTool, "mytool status", env.repo, true},
		{"허용 하위 명령 인자", withTool, "mytool card x --dirty", env.repo, true},
		{"제목 인자 glob 글자", withTool, "mytool card 'why?'", env.repo, true},
		{"하위 명령 없음", withTool, "mytool", env.repo, false},
		{"모르는 하위 명령", withTool, "mytool publish", env.repo, false},
		{"하위 명령 앞 옵션", withTool, "mytool --repo x status", env.repo, false},
		{"경로 옵션이 메모 폴더", withTool, "mytool status --repo " + evil, env.repo, false},
		{"경로 인자가 메모 폴더", withTool, "mytool card " + evil, env.repo, false},
		{"cwd가 메모 폴더", withTool, "mytool status", evil, false},
		{"cwd가 상대 경로", withTool, "mytool status", "rel", false},
		{"인자 전체 glob", withTool, "mytool card '*'", env.repo, false},
		{"경로 인자 ~user", withTool, "mytool card ~someone/x", env.repo, false},
		{"파이프 뒤도 검사", withTool, "ls | mytool card " + evil, env.repo, false},
		{"bash 설정 무시", withTool, "bash -c ls", env.repo, false},
		{"git 설정 무시", withTool, "git push", env.repo, false},
		{"sudo 설정 무시", withTool, "sudo rm x", env.repo, false},
		{"하위 명령 없는 항목 무시", withTool, "empty x", env.repo, false},
		{"경로 이름 항목 무시", withTool, "/usr/bin/mytool status", env.repo, false},
		// allowedBashPrefixes로 허용해도 managerCommands 명령이면 경로 검사는 그대로 받는다.
		{"접두어 허용 + 일반", prefixed, "mytool publish now", env.repo, true},
		{"접두어 허용 + 메모 폴더 경로", prefixed, "mytool publish --out " + evil, env.repo, false},
		{"접두어 허용 + cwd 메모 폴더", prefixed, "mytool publish now", evil, false},
		// #38: hook이 위험한 옵션을 막는 명령은 managerCommands로 그 거부를 넘지 못한다.
		{"managerCommands find 일반", restricted, "find . -name x", env.repo, true},
		{"managerCommands find -delete", restricted, "find . -delete", env.repo, false},
		{"managerCommands find -exec", restricted, "find . -ok rm x", env.repo, false},
		{"managerCommands fd -x", restricted, "fd . -x rm", env.repo, false},
		{"managerCommands fd --exec", restricted, "fd . --exec rm", env.repo, false},
		{"managerCommands rg --pre", restricted, "rg x --pre ./p", env.repo, false},
		{"managerCommands tree -o", restricted, "tree . -o out", env.repo, false},
		{"managerCommands date -s", restricted, "date x -s 1", env.repo, false},
		{"managerCommands file -C", restricted, "file x -C", env.repo, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Evaluate(bash(tc.cmd, tc.cwd), tc.cfg); got != tc.allow {
				t.Fatalf("Evaluate(%q) = %v, want %v", tc.cmd, got, tc.allow)
			}
		})
	}
}

// TestManagerCommandDeniedCoversIndirect는 설정 검증의 거부 목록이 hook의 간접 실행 명령을 모두 포함하는지 본다.
func TestManagerCommandDeniedCoversIndirect(t *testing.T) {
	for c := range indirectCommands {
		if !config.ManagerCommandDenied[c] {
			t.Errorf("config.ManagerCommandDenied에 %q가 없습니다", c)
		}
	}
}

// TestManagerOutsideCwd는 #88의 차단 계층 확인이다. 관리 세션을 어느 저장소도 아닌 폴더에서 열어도 steward hook은
// 다른 저장소 A·B의 읽기 도구와 메모 폴더 쓰기를 막지 않는다(그런 실패는 CLI 작업 폴더 쪽에서 온다).
// 저장소 안 직접 수정은 cwd와 관계없이 막고, projects 등록이 hook의 쓰기 허용을 넓히지 않는다.
func TestManagerOutsideCwd(t *testing.T) {
	e := newEnv(t)
	base := filepath.Dir(e.repo)
	a, b, cwd := filepath.Join(base, "a"), filepath.Join(base, "b"), filepath.Join(base, "elsewhere")
	for _, d := range []string{a, b, cwd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cfg := e.cfg
	cfg.Projects = []config.Project{{ID: "a", Path: a}, {ID: "b", Path: b}}
	input := func(tool, key, p string) Input {
		raw, _ := json.Marshal(map[string]string{key: p})
		return Input{ToolName: tool, ToolInput: raw, Cwd: cwd}
	}
	for _, in := range []Input{
		input("Read", "file_path", filepath.Join(a, "README.md")),
		input("Grep", "path", b),
		input("Glob", "path", b),
		input("Write", "file_path", filepath.Join(config.ProjectNotesDir(e.stateDir, "a"), "plan.md")),
		input("Edit", "file_path", filepath.Join(e.notes, "x.md")),
	} {
		if !Evaluate(in, cfg) {
			t.Errorf("허용이어야 함: %s %s", in.ToolName, in.ToolInput)
		}
	}
	for _, in := range []Input{
		input("Write", "file_path", filepath.Join(a, "docs", "plan.md")),
		input("Edit", "file_path", filepath.Join(b, "main.go")),
		input("Write", "file_path", "notes.md"), // 상대 경로는 cwd 기준(쓰기 허용 밖)
	} {
		if Evaluate(in, cfg) {
			t.Errorf("차단이어야 함: %s %s", in.ToolName, in.ToolInput)
		}
	}
	if !WriteAllowed(cfg, cwd, filepath.Join(e.notes, "y.md")) || WriteAllowed(cfg, cwd, filepath.Join(a, "y.md")) || WriteAllowed(cfg, cwd, "") {
		t.Fatal("WriteAllowed가 pre-tool-use 판정과 다름")
	}
}

// TestStewardRetroWrites는 관리 세션에서 steward retro의 읽기 전용 실행은 허용하고, PR 생성(--create-pr)과
// 쓰기 루트 밖 --output은 막는지 본다(allowedBashPrefixes로도 넓힐 수 없음).
func TestStewardRetroWrites(t *testing.T) {
	env := newEnv(t)
	env.cfg.AllowedBashPrefixes = []string{"steward retro"}
	extra := filepath.Join(filepath.Dir(env.repo), "reports")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	env.cfg.AllowedWritePaths = []string{extra}
	link := filepath.Join(env.notes, "out")
	if err := os.Symlink(env.repo, link); err != nil {
		t.Fatal(err)
	}
	bash := func(cmd, cwd string) Input {
		ti, _ := json.Marshal(map[string]string{"command": cmd})
		return Input{ToolName: "Bash", ToolInput: ti, Cwd: cwd}
	}
	inNotes := filepath.Join(env.notes, "retro.md")
	cases := []struct {
		name  string
		in    Input
		allow bool
	}{
		{"읽기 전용", bash("steward retro", env.repo), true},
		{"--json", bash("steward retro --json --since 7d", env.repo), true},
		{"--dry-run", bash("steward retro --dry-run --repo "+env.repo, env.repo), true},
		{"--dry-run --json", bash("steward retro --dry-run --json --repo .", env.repo), true},
		{"--create-pr", bash("steward retro --create-pr --repo .", env.repo), false},
		{"-create-pr", bash("steward retro -create-pr --repo .", env.repo), false},
		{"--create-pr=true", bash("steward retro --create-pr=true --repo .", env.repo), false},
		{"--create-pr=1", bash("steward retro --create-pr=1 --repo .", env.repo), false},
		{"--create-pr=모름", bash("steward retro --create-pr=yes --repo .", env.repo), false},
		{"--create-pr=false", bash("steward retro --create-pr=false", env.repo), true},
		{"--dry-run 뒤 --create-pr", bash("steward retro --dry-run --create-pr --repo .", env.repo), false},
		{"-- 뒤 --create-pr", bash("steward retro -- --create-pr", env.repo), false},
		{"파이프 뒤 --create-pr", bash("ls | steward retro --create-pr --repo .", env.repo), false},
		{"--output 메모 폴더", bash("steward retro --output "+inNotes, env.repo), true},
		{"--output= 메모 폴더", bash("steward retro --output="+inNotes, env.repo), true},
		{"-output 메모 폴더", bash("steward retro -output "+inNotes+" --json", env.repo), true},
		{"--output allowedWritePaths", bash("steward retro --output "+filepath.Join(extra, "r.md"), env.repo), true},
		{"--output 상대 경로 메모 폴더", bash("steward retro --output notes/r.md", env.stateDir), true},
		{"--output 저장소", bash("steward retro --output "+filepath.Join(env.repo, "r.md"), env.repo), false},
		{"--output 상대 경로 밖", bash("steward retro --output r.md", env.repo), false},
		{"--output= 밖", bash("steward retro --output=/tmp/r.md", env.repo), false},
		{"--output .. 우회", bash("steward retro --output "+env.notes+"/../r.md", env.repo), false},
		{"--output 심볼릭 링크 우회", bash("steward retro --output "+filepath.Join(link, "r.md"), env.repo), false},
		{"--output glob", bash("steward retro --output '"+env.notes+"/*'", env.repo), false},
		{"--output 메모 폴더 자체", bash("steward retro --output "+env.notes, env.repo), false},
		{"--output 값 없음", bash("steward retro --output", env.repo), false},
		{"--output 상대 cwd", bash("steward retro --output notes/r.md", "rel"), false},
		{"--output 두 번 중 하나 밖", bash("steward retro --output "+inNotes+" --output /tmp/r.md", env.repo), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Evaluate(tc.in, env.cfg); got != tc.allow {
				t.Fatalf("Evaluate = %v, want %v", got, tc.allow)
			}
		})
	}
}
