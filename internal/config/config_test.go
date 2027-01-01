package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setEnv(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("STEWARD_CONFIG", "")
	t.Setenv("STEWARD_STATE_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
}

func TestResolveConfigPath(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)

	got, err := ResolveConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".config", "steward", "config.json"); got != want {
		t.Errorf("기본 경로 = %q, want %q", got, want)
	}

	t.Setenv("XDG_CONFIG_HOME", "relative/ignored")
	if got, _ := ResolveConfigPath(); got != filepath.Join(home, ".config", "steward", "config.json") {
		t.Errorf("상대 XDG_CONFIG_HOME은 무시해야 함: %q", got)
	}

	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	if got, _ := ResolveConfigPath(); got != filepath.Join(xdg, "steward", "config.json") {
		t.Errorf("XDG 경로 = %q", got)
	}

	t.Setenv("STEWARD_CONFIG", "~/custom.json")
	if got, _ := ResolveConfigPath(); got != filepath.Join(home, "custom.json") {
		t.Errorf("STEWARD_CONFIG 경로 = %q", got)
	}
}

func TestResolveStateDir(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)

	if got, _ := ResolveStateDir(); got != filepath.Join(home, ".local", "state", "steward") {
		t.Errorf("기본 상태 폴더 = %q", got)
	}
	xdg := filepath.Join(home, "xdgstate")
	t.Setenv("XDG_STATE_HOME", xdg)
	if got, _ := ResolveStateDir(); got != filepath.Join(xdg, "steward") {
		t.Errorf("XDG 상태 폴더 = %q", got)
	}
	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "st"))
	if got, _ := ResolveStateDir(); got != filepath.Join(home, "st") {
		t.Errorf("STEWARD_STATE_DIR = %q", got)
	}
}

func TestLoadMissingFileReturnsDefaults(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("파일이 없으면 오류가 아니어야 함: %v", err)
	}
	if cfg.MaxWorkers != DefaultMaxWorkers {
		t.Errorf("MaxWorkers = %d", cfg.MaxWorkers)
	}
	if cfg.CooldownMinutes != DefaultCooldownMinutes {
		t.Errorf("CooldownMinutes = %d", cfg.CooldownMinutes)
	}
	if cfg.StaleIdleMinutes != DefaultStaleIdleMinutes {
		t.Errorf("StaleIdleMinutes = %d", cfg.StaleIdleMinutes)
	}
	if cfg.StateDir != filepath.Join(home, ".local", "state", "steward") {
		t.Errorf("StateDir = %q", cfg.StateDir)
	}
	if cfg.WorktreeDir != "" {
		t.Errorf("WorktreeDir 기본값은 비어 있어야 함: %q", cfg.WorktreeDir)
	}
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STEWARD_CONFIG", p)
	return p
}

func TestLoadValidFile(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{
		"stateDir": "~/state",
		"worktreeDir": "~/wt",
		"maxWorkers": 4,
		"cooldownMinutes": 45,
		"models": {"codex": "gpt-x"},
		"allowedTools": ["mcp__notes__read"],
		"allowedWritePaths": ["~/notes/"],
		"allowedBashPrefixes": ["make test"]
	}`)

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != filepath.Join(home, "state") {
		t.Errorf("StateDir = %q", cfg.StateDir)
	}
	if cfg.WorktreeDir != filepath.Join(home, "wt") {
		t.Errorf("WorktreeDir = %q", cfg.WorktreeDir)
	}
	if cfg.MaxWorkers != 4 {
		t.Errorf("MaxWorkers = %d", cfg.MaxWorkers)
	}
	if cfg.CooldownMinutes != 45 || cfg.Models["codex"] != "gpt-x" {
		t.Errorf("CooldownMinutes·Models = %d, %v", cfg.CooldownMinutes, cfg.Models)
	}
	if len(cfg.AllowedWritePaths) != 1 || cfg.AllowedWritePaths[0] != filepath.Join(home, "notes") {
		t.Errorf("AllowedWritePaths = %v", cfg.AllowedWritePaths)
	}
	if len(cfg.AllowedTools) != 1 || len(cfg.AllowedBashPrefixes) != 1 {
		t.Errorf("허용 목록 로드 실패: %+v", cfg)
	}

	t.Setenv("STEWARD_STATE_DIR", filepath.Join(home, "env-state"))
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StateDir != filepath.Join(home, "env-state") {
		t.Errorf("환경 변수가 설정 파일보다 우선해야 함: %q", cfg.StateDir)
	}
}

func TestLoadInvalidFileFails(t *testing.T) {
	cases := map[string]string{
		"깨진 JSON":         `{"maxWorkers": `,
		"빈 파일":            ``,
		"모르는 키":           `{"allowedTool": ["X"]}`,
		"음수 워커":           `{"maxWorkers": -1}`,
		"상대 경로":           `{"allowedWritePaths": ["notes"]}`,
		"타입 오류":           `{"maxWorkers": "3"}`,
		"JSON 값 여러개":      `{} {}`,
		"루트 stateDir":     `{"stateDir": "/"}`,
		"홈 stateDir":      `{"stateDir": "~"}`,
		"홈 stateDir 슬래시":  `{"stateDir": "~/"}`,
		"루트 쓰기 경로":        `{"allowedWritePaths": ["/"]}`,
		"홈 쓰기 경로":         `{"allowedWritePaths": ["~"]}`,
		"Bash 허용 도구":      `{"allowedTools": ["Bash"]}`,
		"Edit 허용 도구":      `{"allowedTools": ["mcp__x", "Edit"]}`,
		"Write 허용 도구":     `{"allowedTools": ["Write"]}`,
		"MultiEdit 허용 도구": `{"allowedTools": ["MultiEdit"]}`,
		"NotebookEdit 허용": `{"allowedTools": ["NotebookEdit"]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			setEnv(t, t.TempDir())
			writeConfig(t, body)
			if _, err := Load(); err == nil {
				t.Fatalf("오류가 나야 함: %s", body)
			}
		})
	}
}

// TestWorkerAllowedTools는 workerAllowedTools 정상값을 받고, 형식 오류·모르는 CLI 키만 설정 오류로 거부하는지
// 확인한다. 넓은 권한 항목은 TestWorkerAllowedToolsWarnings에서 경고로 확인한다.
func TestWorkerAllowedTools(t *testing.T) {
	setEnv(t, t.TempDir())
	writeConfig(t, `{"workerAllowedTools": {"claude": ["Bash(make test)", "Bash(git commit:*)", "Read", "Bash(gofmt:*)"]}}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.WorkerAllowedTools["claude"]; len(got) != 4 || got[1] != "Bash(git commit:*)" {
		t.Fatalf("workerAllowedTools = %q", got)
	}
	if len(cfg.AllowedTools) != 0 {
		t.Fatalf("관리 세션용 allowedTools와 섞임: %q", cfg.AllowedTools)
	}

	bad := map[string]string{
		"빈 목록":    `{"claude": []}`,
		"빈 항목":    `{"claude": ["Bash(make test)", ""]}`,
		"공백 항목":   `{"claude": ["  "]}`,
		"앞 공백":    `{"claude": [" Bash(make test)"]}`,
		"뒤 공백":    `{"claude": ["Bash(make test) "]}`,
		"탭":       `{"claude": ["Bash(make\ttest)"]}`,
		"쉼표":      `{"claude": ["Bash(make test),Bash"]}`,
		"줄바꿈":     `{"claude": ["Bash(make test)\nBash"]}`,
		"옵션 모양":   `{"claude": ["--dangerously-skip-permissions"]}`,
		"codex 키": `{"codex": ["Bash(make test)"]}`,
		"모르는 키":   `{"gemini": ["Bash(make test)"]}`,
		// 괄호 형식 오류(재리뷰): 닫히지 않음·닫는 괄호 뒤 글자·짝 없는 ')'·이름 없음.
		"닫는 괄호 없음":   `{"claude": ["Bash(make test"]}`,
		"여는 괄호만":     `{"claude": ["Bash("]}`,
		"괄호 뒤 글자":    `{"claude": ["Bash(make test)x"]}`,
		"괄호 두 덩어리":   `{"claude": ["Bash(ls)(rm -rf .)"]}`,
		"괄호 뒤 공백 글자": `{"claude": ["Bash(ls) && rm"]}`,
		"짝 없는 닫는 괄호": `{"claude": ["Bash)"]}`,
		"안쪽 괄호 미닫힘":  `{"claude": ["Bash(echo (x)"]}`,
		"도구 이름 없음":   `{"claude": ["(make test)"]}`,
	}
	for name, body := range bad {
		t.Run(name, func(t *testing.T) {
			setEnv(t, t.TempDir())
			writeConfig(t, `{"workerAllowedTools": `+body+`}`)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "workerAllowedTools") {
				t.Fatalf("workerAllowedTools 오류가 나야 함: %s → %v", body, err)
			}
		})
	}
	// 괄호가 한 덩어리로 맞으면(안쪽 괄호 포함) 형식 오류가 아니다.
	good := []string{"Read", "mcp__tasktool__gate_run", "Bash(make test)", "Bash(echo (x))", "Bash(git commit -m:*)"}
	if err := ValidateWorkerAllowedTools(map[string][]string{"claude": good}); err != nil {
		t.Fatalf("맞는 괄호 형식이 오류: %v", err)
	}
}

// TestWorkerAllowedToolsWarnings는 예전에 설정 오류였던 넓은 항목(셸 전체·git push)과 리뷰가 든 우회 사례
// (`Bash(git * main)`, `Bash(* --version)`)가 이제 로드는 되고 경고만 나는지, 좁은 항목은 경고가 없는지 확인한다.
func TestWorkerAllowedToolsWarnings(t *testing.T) {
	warn := map[string]string{ // 항목 → 경고에 들어갈 이유
		"Bash":                            "셸 명령 전체",
		"bash":                            "셸 명령 전체",
		"Bash(*)":                         "셸 명령 전체",
		"Bash(:*)":                        "셸 명령 전체",
		"Bash()":                          "셸 명령 전체",
		"Bash(git push:*)":                "git push",
		"Bash(git push)":                  "git push",
		"Bash(git -C . push origin main)": "git push",
		"Bash(git:*)":                     "git push",
		"Bash(git pu*)":                   "git push",
		"Bash(git -c:*)":                  "git push",
		"Bash(/usr/bin/git:*)":            "git push",
		"Bash(git * main)":                "와일드카드",
		"Bash(* --version)":               "와일드카드",
		"Bash(bash:*)":                    "셸·인터프리터",
		"Bash(sh -c:*)":                   "셸·인터프리터",
		"Bash(zsh)":                       "셸·인터프리터",
		"Bash(env:*)":                     "셸·인터프리터",
		"Bash(eval:*)":                    "셸·인터프리터",
		"Bash(python3:*)":                 "셸·인터프리터",
		"Bash(curl:*)":                    "네트워크",
		"Bash(wget https://x)":            "네트워크",
		// `:` 없이 `*`로 끝나는 접두사(재리뷰 누락 사례)와 명령 이름 일부에 붙은 `*`.
		"Bash(curl*)":        "네트워크",
		"Bash(cur*)":         "네트워크",
		"Bash(/usr/bin/cu*)": "네트워크",
		"Bash(bash*)":        "셸·인터프리터",
		"Bash(ba*)":          "셸·인터프리터",
		"Bash(py*)":          "셸·인터프리터",
		"Bash(gi*)":          "git push",
		"Bash(git p*)":       "git push",
	}
	for item, reason := range warn {
		t.Run(item, func(t *testing.T) {
			setEnv(t, t.TempDir())
			body, _ := json.Marshal(map[string]any{"workerAllowedTools": map[string][]string{"claude": {item}}})
			writeConfig(t, string(body))
			cfg, err := Load()
			if err != nil {
				t.Fatalf("경고 항목은 설정 오류가 아니어야 함: %v", err)
			}
			got := WorkerAllowedToolsWarnings("claude", cfg.WorkerAllowedTools["claude"])
			if len(got) != 1 || !strings.Contains(got[0], reason) ||
				!strings.HasPrefix(got[0], fmt.Sprintf("workerAllowedTools.claude의 %q는 ", item)) {
				t.Fatalf("경고 = %q, %q가 든 한 줄이어야 함", got, reason)
			}
		})
	}
	// 리뷰 우회 사례: git 중간 와일드카드는 git push 경고도 함께 낸다(항목별 한 줄).
	if got := WorkerAllowedToolsWarnings("claude", []string{"Bash(git * main)"}); len(got) != 1 ||
		!strings.Contains(got[0], "git push") {
		t.Fatalf("Bash(git * main) 경고 = %q", got)
	}
	// 좁은 항목은 경고가 없다(make push-docs처럼 git이 아닌 명령의 push는 git push가 아님).
	ok := []string{
		"Read", "WebFetch", "Bash(make test)", "Bash(git commit -m:*)", "Bash(git diff:*)", "Bash(go test ./...)",
		"Bash(gofmt -l .)", "Bash(npm run test:*)", "Bash(make push-docs)", "Bash(git status)",
		// `:*`는 단어 경계라 cur 다음 단어만 매칭하고, 둘째 단어 이후의 `*`는 명령 이름이 아니다.
		"Bash(cur:*)", "Bash(cur *)", "Bash(make t*)", "Bash(go test ./internal/*)",
	}
	if got := WorkerAllowedToolsWarnings("claude", ok); len(got) != 0 {
		t.Fatalf("좁은 항목에 경고: %q", got)
	}
}

func TestLoadUnreadableFileFails(t *testing.T) {
	setEnv(t, t.TempDir())
	dir := t.TempDir()
	t.Setenv("STEWARD_CONFIG", dir) // 디렉토리는 읽기 오류가 난다
	if _, err := Load(); err == nil {
		t.Fatal("읽기 오류는 error를 돌려줘야 함")
	}
}

func TestRelativeEnvPathsFail(t *testing.T) {
	setEnv(t, t.TempDir())
	t.Setenv("STEWARD_CONFIG", "relative/config.json")
	if _, err := ResolveConfigPath(); err == nil {
		t.Error("상대 경로 STEWARD_CONFIG는 오류여야 함")
	}
	if _, err := Load(); err == nil {
		t.Error("상대 경로 STEWARD_CONFIG면 Load도 오류여야 함")
	}

	setEnv(t, t.TempDir())
	t.Setenv("STEWARD_STATE_DIR", "relative/state")
	if _, err := ResolveStateDir(); err == nil {
		t.Error("상대 경로 STEWARD_STATE_DIR은 오류여야 함")
	}
	if _, err := Load(); err == nil {
		t.Error("상대 경로 STEWARD_STATE_DIR이면 Load도 오류여야 함")
	}
}

func TestBroadStateDirEnvFails(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	for _, v := range []string{"/", "~", home} {
		t.Setenv("STEWARD_STATE_DIR", v)
		if _, err := Load(); err == nil {
			t.Errorf("STEWARD_STATE_DIR=%q는 오류여야 함", v)
		}
	}
}

func TestLoadTrailingJSONTokenError(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, "{}}")
	if _, err := Load(); err == nil {
		t.Fatal("최상위 JSON 뒤의 여분 토큰(})은 오류여야 함")
	}
}

// TestWriteRootsMustNotCoverConfigOrState는 관리 세션이 쓸 수 있는 루트가 설정 폴더나
// steward 상태 기록을 덮으면 설정 오류(hook은 차단)로 보는지 확인한다.
func TestWriteRootsMustNotCoverConfigOrState(t *testing.T) {
	cases := []struct {
		name    string
		paths   string
		cfgPath string // 홈 기준 설정 파일 위치. 비면 .config/steward/config.json
		ok      bool
	}{
		{name: "별도 메모 폴더", paths: `["~/notes"]`, ok: true},
		{name: "메모 폴더 하위", paths: `["~/.local/state/steward/notes/team"]`, ok: true},
		{name: "설정 폴더 하위의 별도 폴더", paths: `["~/.config/steward/memo"]`, ok: true},
		{name: "설정 폴더 자체", paths: `["~/.config/steward"]`},
		{name: "설정 폴더의 상위", paths: `["~/.config"]`},
		{name: "상태 폴더 자체", paths: `["~/.local/state/steward"]`},
		{name: "상태 폴더의 상위", paths: `["~/.local"]`},
		{name: "상태 폴더 안 메모 밖", paths: `["~/.local/state/steward/other"]`},
		{name: "설정 파일이 메모 폴더 안", paths: `[]`, cfgPath: ".local/state/steward/notes/config.json"},
		{name: "설정 파일이 상태 폴더 안(메모 밖)", paths: `[]`, cfgPath: ".local/state/steward/config.json", ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			setEnv(t, home)
			body := `{"allowedWritePaths": ` + tc.paths + `}`
			if tc.cfgPath == "" {
				tc.cfgPath = filepath.Join(".config", "steward", "config.json")
			}
			p := filepath.Join(home, tc.cfgPath)
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("STEWARD_CONFIG", p)
			_, err := Load()
			if tc.ok && err != nil {
				t.Fatalf("허용해야 함: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("설정 오류여야 함")
			}
		})
	}
}

func TestNotesDir(t *testing.T) {
	if got := NotesDir("/s"); got != filepath.Join("/s", "notes") {
		t.Fatalf("NotesDir = %q", got)
	}
	if NotesDir("") != "" {
		t.Fatal("빈 상태 폴더는 빈 경로")
	}
}

// TestNotesSymlinkMustStayInsideState는 상태 폴더의 notes가 심볼릭 링크로 상태 폴더 밖
// (예: 저장소)이나 상태 폴더 자체를 가리키면 설정 오류로 보는지 확인한다.
// 그대로 두면 링크 대상 전체가 관리 세션의 쓰기 허용 루트가 된다.
func TestNotesSymlinkMustStayInsideState(t *testing.T) {
	cases := []struct {
		name   string
		target func(home, state string) string
		ok     bool
	}{
		{name: "상태 폴더 밖(저장소)", target: func(home, _ string) string { return filepath.Join(home, "repo") }},
		{name: "상태 폴더 자체", target: func(_, state string) string { return state }},
		{name: "상태 폴더의 상위", target: func(home, _ string) string { return filepath.Join(home, ".local") }},
		{name: "상태 폴더 안의 다른 폴더", target: func(_, state string) string { return filepath.Join(state, "memo") }, ok: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			setEnv(t, home)
			state := filepath.Join(home, ".local", "state", "steward")
			target := tc.target(home, state)
			for _, d := range []string{state, target} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, filepath.Join(state, NotesDirName)); err != nil {
				t.Fatal(err)
			}
			writeConfig(t, `{}`)
			_, err := Load()
			if tc.ok && err != nil {
				t.Fatalf("허용해야 함: %v", err)
			}
			if !tc.ok && err == nil {
				t.Fatal("설정 오류여야 함")
			}
		})
	}
}

func TestLoadRejectsNegativeCooldown(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	for _, body := range []string{`{"cooldownMinutes": -5}`, `{"staleIdleMinutes": -1}`} {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 오류여야 함", body)
		}
	}
}

// TestLoadRejectsInvalidModels는 models 오타를 route --live 때가 아니라 설정을 읽을 때 잡는지 확인한다.
func TestLoadRejectsInvalidModels(t *testing.T) {
	for _, body := range []string{`{"models": {"gemini": "x"}}`, `{"models": {"codex": " "}}`} {
		home := t.TempDir()
		setEnv(t, home)
		writeConfig(t, body)
		if _, err := Load(); !errors.Is(err, ErrInvalidModels) {
			t.Errorf("%s: err = %v", body, err)
		}
	}
}

func TestKnownCLIs(t *testing.T) {
	for _, c := range KnownCLIs() {
		if !IsKnownCLI(c) {
			t.Errorf("%s가 IsKnownCLI에서 빠짐", c)
		}
	}
	if IsKnownCLI("gemini") || len(KnownCLIs()) != 4 {
		t.Fatal("CLI 식별자는 claude·codex·agy·cursor 네 개")
	}
}

func TestLoadWorkerRunSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{"limitPatterns": {"claude": ["(?i)usage cap"]}, "cliCommands": {"agy": "agy-run"}}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LimitPatterns["claude"][0] != "(?i)usage cap" || cfg.CLICommands["agy"] != "agy-run" {
		t.Fatalf("설정 = %+v", cfg)
	}

	bad := []string{
		`{"limitPatterns": {"gemini": ["x"]}}`,
		`{"limitPatterns": {"claude": []}}`,
		`{"limitPatterns": {"claude": [""]}}`,
		`{"limitPatterns": {"claude": ["(unclosed"]}}`,
		`{"cliCommands": {"gemini": "g"}}`,
		`{"cliCommands": {"agy": "/usr/bin/agy"}}`,
		`{"cliCommands": {"agy": ""}}`,
		`{"cliCommands": {"agy": ".."}}`,
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
}

func TestModelGrades(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ModelGrades) != len(DefaultModelGrades()) {
		t.Fatalf("설정이 없으면 기본 등급표: %+v", cfg.ModelGrades)
	}

	writeConfig(t, `{"modelGrades": [{"name": "gpt-6-sol", "vendor": "openai", "tier": 4}, {"name": "agy-pro", "vendor": "google", "tier": 3, "aliases": ["agy"]}]}`)
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]ModelGrade{}
	for _, g := range cfg.ModelGrades {
		byName[g.Name] = g
	}
	if byName["gpt-6-sol"].Tier != 4 || byName["agy-pro"].Vendor != "google" || byName["claude-opus-5-5"].Tier != 3 {
		t.Fatalf("합친 표 = %+v", cfg.ModelGrades)
	}

	for _, body := range []string{
		`{"modelGrades": [{"name": "", "vendor": "x", "tier": 1}]}`,
		`{"modelGrades": [{"name": "m", "vendor": "", "tier": 1}]}`,
		`{"modelGrades": [{"name": "m", "vendor": "x", "tier": 0}]}`,
		`{"modelGrades": [{"name": "m", "vendor": "x", "tier": 1}, {"name": "M", "vendor": "x", "tier": 2}]}`,
		`{"modelGrades": [{"name": "m", "vendor": "x", "tier": 1, "aliases": ["opus"]}]}`,
		`{"modelGrades": [{"name": "m", "vendor": "x", "tier": 1, "aliases": [" "]}]}`,
	} {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
}

func TestLoadNotifySettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.Enabled {
		t.Fatal("알림은 기본 꺼짐이어야 함")
	}

	writeConfig(t, `{"notify": {"enabled": true, "slackTokenEnv": "STEWARD_SLACK_TOKEN", "slackChannel": "#steward", "allowedRepos": ["github.com/me/*"]}}`)
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Notify.SlackTokenEnv != "STEWARD_SLACK_TOKEN" || cfg.Notify.AllowedRepos[0] != "github.com/me/*" {
		t.Fatalf("설정 = %+v", cfg.Notify)
	}

	// 올바른 glob과 `/**` 접미사는 받아들인다.
	writeConfig(t, `{"notify": {"allowedRepos": ["github.com/me/*", "~/src/**", "/src/side-[a-z]", "github.com/me/?x"]}}`)
	if _, err := Load(); err != nil {
		t.Fatalf("올바른 패턴은 받아야 함: %v", err)
	}

	bad := []string{
		`{"notify": {"enabled": true, "slackChannel": "#x"}}`,
		`{"notify": {"enabled": true, "slackTokenEnv": "T"}}`,
		`{"notify": {"allowedRepos": [" "]}}`,
		`{"notify": {"allowedRepos": ["github.com/me/["]}}`,
		`{"notify": {"allowedRepos": ["~/src/[a-/**"]}}`,
		`{"notify": {"allowedRepos": ["github.com/me/x\\"]}}`,
		`{"notify": {"bogus": 1}}`,
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}

	// 환경 변수 이름 자리에 토큰을 적은 실수는 막고, 오류 메시지에 그 값을 넣지 않는다.
	token := "xoxb-1234-secret-value"
	writeConfig(t, `{"notify": {"enabled": true, "slackTokenEnv": "`+token+`", "slackChannel": "#x"}}`)
	_, err = Load()
	if err == nil {
		t.Fatal("토큰 모양의 slackTokenEnv는 오류여야 함")
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatalf("오류 메시지에 값이 들어감: %v", err)
	}
}

func TestContextSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)

	writeConfig(t, `{}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ContextWarnPercent != 60 || cfg.ContextAttentionPercent != 80 {
		t.Fatalf("기본 기준 = %d/%d", cfg.ContextWarnPercent, cfg.ContextAttentionPercent)
	}
	if got := cfg.SessionLogRoot("claude"); got != filepath.Join(home, ".claude", "projects") {
		t.Errorf("claude 기본 루트 = %q", got)
	}
	if got := cfg.SessionLogRoot("codex"); got != filepath.Join(home, ".codex", "sessions") {
		t.Errorf("codex 기본 루트 = %q", got)
	}
	if got := cfg.SessionLogRoot("cursor"); got != "" {
		t.Errorf("지원하지 않는 CLI 루트 = %q", got)
	}

	writeConfig(t, `{"sessionLogRoots": {"claude": "~/logs/claude"}, "contextWindows": {"claude-opus-5-5": 500000},
		"contextWarnPercent": 70, "contextAttentionPercent": 70}`)
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.SessionLogRoot("claude"); got != filepath.Join(home, "logs", "claude") {
		t.Errorf("설정 루트(~ 확장) = %q", got)
	}
	if cfg.ContextWindows["claude-opus-5-5"] != 500000 || cfg.ContextWarnPercent != 70 || cfg.ContextAttentionPercent != 70 {
		t.Fatalf("설정 값 = %+v", cfg)
	}

	bad := []string{
		`{"contextWindows": {"m": 0}}`,
		`{"contextWindows": {"m": -1}}`,
		`{"contextWindows": {" ": 1000}}`,
		`{"contextWarnPercent": -1}`,
		`{"contextWarnPercent": 101}`,
		`{"contextAttentionPercent": 101}`,
		`{"contextAttentionPercent": -5}`,
		`{"contextWarnPercent": 90, "contextAttentionPercent": 80}`,
		`{"contextWarnPercent": 90}`,
		`{"sessionLogRoots": {"cursor": "~/x"}}`,
		`{"sessionLogRoots": {"claude": "relative/path"}}`,
		`{"sessionLogRoots": {"claude": "~"}}`,
		`{"sessionLogRoots": {"codex": "/"}}`,
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
}

// TestManagerCommandsSettings는 managerCommands 형식 검증을 확인한다.
func TestManagerCommandsSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{"managerCommands": [{"command": "tasktool", "subcommands": ["status", "confirm-plan"]}, {"command": "my.tool_2", "subcommands": ["v1.list"]}]}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ManagerCommands) != 2 || cfg.ManagerCommands[0].Command != "tasktool" || cfg.ManagerCommands[0].Subcommands[1] != "confirm-plan" {
		t.Fatalf("설정 = %+v", cfg.ManagerCommands)
	}
	bad := []string{
		`{"managerCommands": [{"command": "", "subcommands": ["x"]}]}`,
		`{"managerCommands": [{"command": "/usr/bin/tasktool", "subcommands": ["x"]}]}`,
		`{"managerCommands": [{"command": "-x", "subcommands": ["x"]}]}`,
		`{"managerCommands": [{"command": "a b", "subcommands": ["x"]}]}`,
		`{"managerCommands": [{"command": "for*", "subcommands": ["x"]}]}`,
		`{"managerCommands": [{"command": "tasktool"}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": []}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": ["-x"]}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": [""]}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": ["a b"]}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": ["x", "x"]}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": ["x"]}, {"command": "tasktool", "subcommands": ["y"]}]}`,
		`{"managerCommands": [{"command": "tasktool", "subcommands": ["x"], "args": ["y"]}]}`,
	}
	for name := range ManagerCommandDenied {
		bad = append(bad, `{"managerCommands": [{"command": "`+name+`", "subcommands": ["x"]}]}`)
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
	if w := cfg.ManagerCommandWarnings(); len(w) != 0 {
		t.Errorf("일반 도구는 경고 없음: %q", w)
	}
}

// TestManagerCommandRunnerWarnings는 인터프리터·실행기를 managerCommands·allowedBashPrefixes에 넣으면
// 설정 오류 없이 경고만 하는지 확인한다(#38, 기존 설정 호환).
func TestManagerCommandRunnerWarnings(t *testing.T) {
	setEnv(t, t.TempDir())
	writeConfig(t, `{"managerCommands": [{"command": "python3", "subcommands": ["manage.py"]}, {"command": "npm", "subcommands": ["run"]},
		{"command": "tasktool", "subcommands": ["status"]}], "allowedBashPrefixes": ["make test", "go test", "ls -la"]}`)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("경고만 하고 설정은 받아야 함: %v", err)
	}
	w := cfg.ManagerCommandWarnings()
	joined := strings.Join(w, "\n")
	if len(w) != 4 || !strings.Contains(joined, "managerCommands의 python3") || !strings.Contains(joined, "managerCommands의 npm") ||
		!strings.Contains(joined, `"make test"`) || !strings.Contains(joined, `"go test"`) || strings.Contains(joined, "tasktool") ||
		strings.Contains(joined, "ls -la") {
		t.Fatalf("경고 = %q", w)
	}
}

// TestAllowedWritePathWarnings는 allowedWritePaths가 git 작업 트리(.git 폴더, worktree·submodule의 .git 파일) 안이면
// 설정 오류 없이 경고만 하고, 메모 폴더 아래와 저장소 밖 경로는 경고하지 않는지 확인한다(#124).
func TestAllowedWritePathWarnings(t *testing.T) {
	base := t.TempDir()
	setEnv(t, base)
	mk := func(parts ...string) string {
		p := filepath.Join(append([]string{base}, parts...)...)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mk("repo", ".git")
	repoDocs := mk("repo", "docs", "notes")
	wt := mk("wt")
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: /elsewhere\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wtDocs := filepath.Join(wt, "docs") // 아직 없는 경로도 상위의 .git으로 판정한다
	plain := mk("plain")
	mk("dotrepo", ".git")
	stateDir := mk("dotrepo", "state")
	stateNotes := mk("dotrepo", "state", "notes", "extra")

	body, _ := json.Marshal(map[string]any{
		"stateDir":          stateDir,
		"allowedWritePaths": []string{repoDocs, wtDocs, plain, stateNotes},
	})
	writeConfig(t, string(body))
	var cfg Config
	stderr := captureStderr(t, func() {
		var err error
		if cfg, err = Load(); err != nil {
			t.Fatalf("경고만 하고 설정은 받아야 함: %v", err)
		}
	})
	for _, p := range []string{repoDocs, wtDocs} {
		if !strings.Contains(stderr, "steward: 경고: allowedWritePaths("+p+")") {
			t.Errorf("설정 로드 때 %s 경고가 stderr에 없음: %q", p, stderr)
		}
	}
	if strings.Contains(stderr, plain) || strings.Contains(stderr, stateNotes) {
		t.Errorf("저장소 밖·메모 폴더 경로는 경고하지 않아야 함: %q", stderr)
	}
	w := cfg.AllowedWritePathWarnings()
	joined := strings.Join(w, "\n")
	if len(w) != 2 || !strings.Contains(joined, repoDocs) || !strings.Contains(joined, wtDocs) ||
		strings.Contains(joined, plain) || strings.Contains(joined, stateNotes) {
		t.Fatalf("경고 = %q", w)
	}
	if got := (Config{StateDir: stateDir}).AllowedWritePathWarnings(); len(got) != 0 {
		t.Fatalf("allowedWritePaths가 없으면 경고 없음: %q", got)
	}
}

// captureStderr는 fn을 실행하는 동안 os.Stderr에 쓴 내용을 돌려준다. LoadFile은 경고를 os.Stderr에 직접 쓴다.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	done := make(chan string, 1)
	go func() {
		var b strings.Builder
		_, _ = io.Copy(&b, r)
		done <- b.String()
	}()
	defer func() {
		os.Stderr = orig
		w.Close()
		r.Close()
	}()
	fn()
	os.Stderr = orig
	w.Close()
	return <-done
}

// TestWorkerWritableDirsSettings는 workerWritableDirs 형식 검증과, 고정 경로가 상태·설정 폴더와 겹치면
// 오류인지 확인한다.
func TestWorkerWritableDirsSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	cfgPath := writeConfig(t, `{"workerWritableDirs": [{"path": "~/shared/notes"}, {"command": ["tasktool", "state", "path"]}]}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.WorkerWritableDirs) != 2 || cfg.WorkerWritableDirs[0].Path != filepath.Join(home, "shared", "notes") ||
		strings.Join(cfg.WorkerWritableDirs[1].Command, " ") != "tasktool state path" {
		t.Fatalf("설정 = %+v", cfg.WorkerWritableDirs)
	}
	configDir := filepath.Dir(cfgPath)
	stateDir := filepath.Join(home, ".local", "state", "steward")
	if err := cfg.CheckWorkerWritableDir(filepath.Join(stateDir, "notes")); err == nil {
		t.Error("상태 폴더 아래는 오류여야 함")
	}
	if err := cfg.CheckWorkerWritableDir(filepath.Dir(configDir)); err == nil {
		t.Error("설정 폴더 위는 오류여야 함")
	}
	if err := cfg.CheckWorkerWritableDir(filepath.Join(home, "other")); err != nil {
		t.Errorf("겹치지 않는 경로: %v", err)
	}

	// #38: 넓거나 hook 설정을 포함하는 민감한 경로는 실행 중에 찾은 경로라도 받지 않는다.
	repoRoot := filepath.Join(home, "work", "repo")
	projRoot := filepath.Join(home, "work", "proj")
	for _, d := range []string{filepath.Join(repoRoot, ".git", "hooks"), filepath.Join(projRoot, ".claude")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// 홈의 상위, 루트 바로 아래, 홈의 CLI·git·셸 설정과 실행 파일 폴더, 저장소·프로젝트 루트와 그 hook 설정 폴더.
	for _, p := range []string{
		filepath.Dir(home),
		"/tmp",
		"/usr",
		filepath.Join(home, ".claude"),
		filepath.Join(home, ".claude", "projects"),
		filepath.Join(home, ".codex"),
		filepath.Join(home, ".config", "git"),
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".local", "bin"),
		repoRoot,
		filepath.Join(repoRoot, ".git"),
		filepath.Join(repoRoot, ".git", "hooks"),
		projRoot,
		filepath.Join(projRoot, ".claude"),
		filepath.Join(home, "work", "x", ".husky"),
	} {
		if err := cfg.CheckWorkerWritableDir(p); err == nil {
			t.Errorf("%s: 민감한 경로는 오류여야 함", p)
		}
	}
	// 루트 바로 아래 공유 폴더의 실제 경로(macOS /tmp → /private/tmp, /var → /private/var)와 임시 폴더도
	// 이름이 루트 바로 아래가 아니어도 같은 폴더이므로 거부한다.
	for _, p := range []string{"/tmp", "/var", "/etc", os.TempDir()} {
		real, err := filepath.EvalSymlinks(p)
		if err != nil {
			continue
		}
		if err := cfg.CheckWorkerWritableDir(real); err == nil {
			t.Errorf("%s(%s의 실제 경로): 공유 폴더는 오류여야 함", real, p)
		}
	}
	if real, _ := filepath.EvalSymlinks("/tmp"); real == "/private/tmp" {
		if err := cfg.CheckWorkerWritableDir("/private/tmp"); err == nil {
			t.Errorf("/private/tmp: 공유 폴더는 오류여야 함")
		}
		if err := cfg.CheckWorkerWritableDir("/private/tmp/tool-out"); err != nil {
			t.Errorf("/private/tmp 아래 폴더는 받아야 함: %v", err)
		}
	}
	for _, p := range []string{filepath.Join(home, "work"), filepath.Join(home, "work", "repo-cache"),
		filepath.Join(home, ".cache", "tool"), filepath.Join(home, ".local", "state", "forge", "x")} {
		if err := cfg.CheckWorkerWritableDir(p); err != nil {
			t.Errorf("%s: 일반 경로는 받아야 함: %v", p, err)
		}
	}

	bad := []string{
		`{"workerWritableDirs": [{}]}`,
		`{"workerWritableDirs": [{"path": "~/x", "command": ["tasktool"]}]}`,
		`{"workerWritableDirs": [{"path": "relative/x"}]}`,
		`{"workerWritableDirs": [{"path": "/"}]}`,
		`{"workerWritableDirs": [{"path": "~"}]}`,
		`{"workerWritableDirs": [{"path": "~/.claude"}]}`,
		`{"workerWritableDirs": [{"path": "/tmp"}]}`,
		`{"workerWritableDirs": [{"path": "` + repoRoot + `"}]}`,
		`{"workerWritableDirs": [{"path": "` + stateDir + `"}]}`,
		`{"workerWritableDirs": [{"path": "` + filepath.Join(stateDir, "notes", "x") + `"}]}`,
		`{"workerWritableDirs": [{"path": "` + filepath.Dir(stateDir) + `"}]}`,
		`{"workerWritableDirs": [{"command": []}]}`,
		`{"workerWritableDirs": [{"command": [""]}]}`,
		`{"workerWritableDirs": [{"command": ["/usr/bin/tasktool", "state", "path"]}]}`,
		`{"workerWritableDirs": [{"command": ["-x"]}]}`,
		`{"workerWritableDirs": [{"command": ["tasktool", "a\nb"]}]}`,
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
	// 설정 파일이 든 폴더와 겹치는 고정 경로도 오류다.
	for _, p := range []string{configDir, filepath.Join(configDir, "x")} {
		if err := os.WriteFile(cfgPath, []byte(`{"workerWritableDirs": [{"path": "`+p+`"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("STEWARD_CONFIG", cfgPath)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "설정 폴더") {
			t.Errorf("%s: 설정 폴더와 겹치면 오류여야 함: %v", p, err)
		}
	}
}

func TestWorktreeBaseConfig(t *testing.T) {
	setEnv(t, t.TempDir())
	for _, tc := range []struct {
		body, want string
		invalid    bool
	}{
		{`{}`, "remote", false},
		{`{"worktreeBase":"local"}`, "local", false},
		{`{"worktreeBase":"remote"}`, "remote", false},
		{`{"worktreeBase":"other"}`, "", true},
	} {
		p := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(p, []byte(tc.body), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := LoadFile(p)
		if tc.invalid {
			if err == nil || !strings.Contains(err.Error(), "worktreeBase") {
				t.Fatalf("설정 오류 필요: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		} else {
			data, _ := json.Marshal(cfg)
			var fields map[string]any
			json.Unmarshal(data, &fields)
			if fields["worktreeBase"] != tc.want {
				t.Fatalf("worktreeBase = %v, want %s", fields["worktreeBase"], tc.want)
			}
		}
	}
}

func TestWorkerToolPolicies(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"extend", `{"workerAllowedToolsMode":"extend","workerAllowedTools":{"claude":["Bash(make e2e)"]}}`, true},
		{"repo", `{"workerAllowedToolsByRepo":[{"repo":"/src/*","mode":"extend","claude":["Bash(make e2e)"]}]}`, true},
		{"bad mode", `{"workerAllowedToolsMode":"append"}`, false},
		{"bad repo mode", `{"workerAllowedToolsByRepo":[{"repo":"/src/*","mode":"append","claude":["Read"]}]}`, false},
		{"relative", `{"workerAllowedToolsByRepo":[{"repo":"src/*","claude":["Read"]}]}`, false},
		{"bad glob", `{"workerAllowedToolsByRepo":[{"repo":"/src/[","claude":["Read"]}]}`, false},
		{"empty", `{"workerAllowedToolsByRepo":[{"repo":"/src/*","claude":[]}]}`, false},
		{"option", `{"workerAllowedToolsByRepo":[{"repo":"/src/*","claude":["--dangerously-skip-permissions"]}]}`, false},
		{"unsupported", `{"workerAllowedToolsByRepo":[{"repo":"/src/*","codex":["Read"]}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, t.TempDir())
			writeConfig(t, tc.body)
			_, err := Load()
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v err=%v", tc.valid, err)
			}
		})
	}
}

func TestWorkerRepoPatternValidation(t *testing.T) {
	for _, pattern := range []string{"/src/repo/", "/src//repo", "/src/./repo", "/src/other/../repo"} {
		t.Run(pattern, func(t *testing.T) {
			setEnv(t, t.TempDir())
			body, _ := json.Marshal(map[string]any{"workerAllowedToolsByRepo": []WorkerToolsRepo{{Repo: pattern, Claude: []string{"Read"}}}})
			writeConfig(t, string(body))
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "workerAllowedToolsByRepo[0].repo") || !strings.Contains(err.Error(), fmt.Sprintf("%q를 쓰세요", filepath.Clean(pattern))) {
				t.Fatalf("pattern=%q err=%v", pattern, err)
			}
		})
	}
	for _, tools := range [][]string{nil, {}, {"Bash(ls)x"}} {
		setEnv(t, t.TempDir())
		body, _ := json.Marshal(map[string]any{"workerAllowedToolsByRepo": []WorkerToolsRepo{{Repo: "/src/repo", Claude: tools}}})
		writeConfig(t, string(body))
		_, err := Load()
		if err == nil || !strings.Contains(err.Error(), "workerAllowedToolsByRepo[0].claude") || strings.Contains(err.Error(), "키를 빼세요") {
			t.Fatalf("tools=%v err=%v", tools, err)
		}
	}
}

func TestWorkerToolsPolicyTie(t *testing.T) {
	for _, patterns := range [][]string{
		{"/src/?", "/src/a"}, {"/src/a", "/src/?"},
		{"/src/?", "/src/*"}, {"/src/*", "/src/?"}, {"/src/a", "/src/a"},
	} {
		cfg := Config{WorkerAllowedToolsByRepo: []WorkerToolsRepo{
			{Repo: patterns[0], Claude: []string{"Read"}},
			{Repo: patterns[1], Claude: []string{"Edit"}},
		}}
		tools, _, pattern := cfg.WorkerToolsPolicy("/src/a")
		want, key := "Read", "workerAllowedToolsByRepo[0].claude"
		if patterns[0] == "/src/?" && patterns[1] == "/src/a" {
			want, key = "Edit", "workerAllowedToolsByRepo[1].claude"
		}
		if tools[CLIClaude][0] != want || cfg.WorkerToolsKey(CLIClaude, "/src/a") != key {
			t.Fatalf("patterns=%v selected=%s tools=%v", patterns, pattern, tools)
		}
	}
}

func TestWorkerRepoSymlinkWarning(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	real, alias := filepath.Join(root, "real"), filepath.Join(root, "alias")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", "/*", "/project-*"} {
		cfg := Config{WorkerAllowedTools: map[string][]string{CLIClaude: {"Read"}}, WorkerAllowedToolsByRepo: []WorkerToolsRepo{{Repo: alias + suffix, Claude: []string{"Edit"}}}}
		warnings := cfg.WorkerRepoPatternWarnings()
		if len(warnings) != 1 || !strings.Contains(warnings[0], "workerAllowedToolsByRepo[0].repo") || !strings.Contains(warnings[0], real) {
			t.Fatalf("suffix=%q warnings=%v", suffix, warnings)
		}
		_, _, pattern := cfg.WorkerToolsPolicy(real + strings.ReplaceAll(suffix, "*", "a"))
		if pattern != "" {
			t.Fatalf("resolved alias must not be matched automatically: %s", pattern)
		}
	}
	cfg := Config{WorkerAllowedToolsByRepo: []WorkerToolsRepo{{Repo: real + "/*"}}}
	if got := cfg.WorkerRepoPatternWarnings(); len(got) != 0 {
		t.Fatalf("canonical pattern: %v", got)
	}
}

func TestValidateWtCleanDisposable(t *testing.T) {
	if err := ValidateWtCleanDisposable([]string{"build", "*.log", "dist", ".cache-*"}); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{""}, {" build"}, {"a/b"}, {"a\\b"}, {"*"}, {"**"}, {"[x"}} {
		if err := ValidateWtCleanDisposable(bad); err == nil {
			t.Errorf("%q는 거부해야 함", bad)
		}
	}
}

// TestLoadRetroSettings는 retro 설정의 기본값(꺼짐·minCount 3)과, allowedRepos가 정확한 host/owner/repo만 받는지 본다.
func TestLoadRetroSettings(t *testing.T) {
	home := t.TempDir()
	setEnv(t, home)
	writeConfig(t, `{}`)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Retro.Enabled || len(cfg.Retro.AllowedRepos) != 0 || cfg.Retro.MinCount != DefaultRetroMinCount {
		t.Fatalf("기본값 = %+v", cfg.Retro)
	}
	writeConfig(t, `{"retro": {"enabled": true, "allowedRepos": ["github.com/nowgnas/steward", "github.com/Me/My_Repo"], "minCount": 5}}`)
	if cfg, err = Load(); err != nil || !cfg.Retro.Enabled || cfg.Retro.MinCount != 5 || !slices.Equal(cfg.Retro.AllowedRepos, []string{"github.com/nowgnas/steward", "github.com/me/my_repo"}) {
		t.Fatalf("설정(github.com owner/repo는 소문자로 저장) = %+v %v", cfg.Retro, err)
	}
	bad := []string{
		`{"retro": {"allowedRepos": ["github.com/nowgnas/*"]}}`,
		`{"retro": {"allowedRepos": ["github.com/nowgnas/ste?ard"]}}`,
		`{"retro": {"allowedRepos": ["github.com/[ab]/x"]}}`,
		`{"retro": {"allowedRepos": ["/home/me/steward"]}}`,
		`{"retro": {"allowedRepos": ["~/src/steward"]}}`,
		`{"retro": {"allowedRepos": ["./steward"]}}`,
		`{"retro": {"allowedRepos": ["https://github.com/nowgnas/steward"]}}`,
		`{"retro": {"allowedRepos": ["git@github.com:nowgnas/steward.git"]}}`,
		`{"retro": {"allowedRepos": ["github.com/nowgnas"]}}`,
		`{"retro": {"allowedRepos": ["GitHub.com/nowgnas/steward"]}}`,
		`{"retro": {"allowedRepos": [" "]}}`,
		`{"retro": {"allowedRepos": ["github.com/a/b", "github.com/a/b"]}}`,
		`{"retro": {"allowedRepos": ["github.com/a/b", "github.com/A/B"]}}`,
		`{"retro": {"allowedRepos": ["git.example.com/me/x"]}}`,
		`{"retro": {"allowedRepos": ["gitlab.com/me/proj"]}}`,
		`{"retro": {"minCount": -1}}`,
		`{"retro": {"bogus": true}}`,
	}
	for _, body := range bad {
		writeConfig(t, body)
		if _, err := Load(); err == nil {
			t.Errorf("%s는 설정 오류여야 함", body)
		}
	}
}
