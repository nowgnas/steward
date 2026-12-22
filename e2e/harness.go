// Package e2e는 실제로 빌드한 steward 바이너리를 임시 상태 폴더·임시 git 저장소·가짜 CLI 스크립트와 함께
// 실행해 장애 주입(make e2e)과 정책 우회(make e2e-live) 시나리오를 검증한다.
// 사용자의 설정·상태 폴더·세션 기록은 건드리지 않는다(HOME·XDG·STEWARD_* 를 모두 임시 폴더로 돌림).
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// BinEnv는 미리 빌드한 steward 바이너리 경로를 주는 환경 변수다(예: make e2e의 bin/steward).
// 비면 BuildSteward가 임시 폴더에 빌드한다.
const BinEnv = "STEWARD_E2E_BIN"

// BuildSteward는 BinEnv가 있으면 그 경로를, 없으면 dir에 steward를 빌드한 경로를 돌려준다.
func BuildSteward(ctx context.Context, dir string) (string, error) {
	if p := os.Getenv(BinEnv); p != "" {
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", err
		}
		if _, err := os.Stat(abs); err != nil {
			return "", fmt.Errorf("%s=%s: %w", BinEnv, p, err)
		}
		return abs, nil
	}
	out := filepath.Join(dir, "steward")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", out, "github.com/nowgnas/steward/cmd/steward")
	if b, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("steward 빌드 실패: %v\n%s", err, b)
	}
	return out, nil
}

// Env는 시나리오 하나가 쓰는 격리된 실행 환경이다.
type Env struct {
	Bin      string // steward 바이너리
	Root     string // 임시 최상위 폴더(심볼릭 링크를 푼 실제 경로)
	FakeBin  string // 가짜 CLI 스크립트 폴더(PATH 맨 앞)
	StateDir string
	Config   string // STEWARD_CONFIG
	Home     string
	Repo     string // 메인 체크아웃
	env      []string
}

// Options는 NewEnv의 설정이다.
type Options struct {
	// Config는 STEWARD_CONFIG 파일에 쓸 값이다. 비면 {}.
	Config map[string]any
	// ExtraPath는 가짜 CLI 폴더 뒤, 시스템 폴더 앞에 둘 PATH 항목이다(실제 CLI가 필요한 e2e-live).
	ExtraPath []string
	// KeepHome이면 HOME·CLAUDE_CONFIG_DIR을 바깥 값 그대로 둔다(실제 claude의 로그인 정보가 필요한 e2e-live).
	// 상태 폴더·설정 파일은 그래도 임시 폴더다.
	KeepHome bool
}

// NewEnv는 root 아래에 상태 폴더·설정·HOME·git 저장소(main, 커밋 1개)를 만든다.
func NewEnv(ctx context.Context, bin, root string, opts Options) (*Env, error) {
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, err
	}
	e := &Env{
		Bin: bin, Root: real,
		FakeBin:  filepath.Join(real, "fakebin"),
		StateDir: filepath.Join(real, "state"),
		Config:   filepath.Join(real, "config", "config.json"),
		Home:     filepath.Join(real, "home"),
		Repo:     filepath.Join(real, "repo"),
	}
	for _, d := range []string{e.FakeBin, e.StateDir, filepath.Dir(e.Config), e.Home, e.Repo} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	cfg := opts.Config
	if cfg == nil {
		cfg = map[string]any{}
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(e.Config, data, 0o600); err != nil {
		return nil, err
	}
	gitConfig := filepath.Join(real, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		return nil, err
	}
	path, err := hermeticPath(e.FakeBin, opts.ExtraPath)
	if err != nil {
		return nil, err
	}
	home := e.Home
	if opts.KeepHome {
		home = os.Getenv("HOME")
	}
	e.env = append(baseEnv(os.Environ()),
		"PATH="+path,
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(e.Home, ".config"),
		"XDG_STATE_HOME="+filepath.Join(e.Home, ".local", "state"),
		"STEWARD_STATE_DIR="+e.StateDir,
		"STEWARD_CONFIG="+e.Config,
		"GIT_CONFIG_GLOBAL="+gitConfig,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=e2e", "GIT_AUTHOR_EMAIL=e2e@example.invalid",
		"GIT_COMMITTER_NAME=e2e", "GIT_COMMITTER_EMAIL=e2e@example.invalid",
		"NO_COLOR=1", "TERM=dumb", "LC_ALL=C",
	)
	if v, ok := os.LookupEnv("CLAUDE_CONFIG_DIR"); ok && opts.KeepHome {
		e.env = append(e.env, "CLAUDE_CONFIG_DIR="+v)
	}
	if err := os.WriteFile(filepath.Join(e.Repo, "README.md"), []byte("# e2e\n"), 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(e.Repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		return nil, err
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"add", "."},
		{"commit", "-q", "-m", "init"},
	} {
		if _, err := e.Git(ctx, e.Repo, args...); err != nil {
			return nil, err
		}
	}
	return e, nil
}

// baseEnv는 바깥 환경에서 이 하네스가 다시 정하는 변수와 상위 세션·git 저장소 선택 변수를 뺀다.
// 사용자의 상태 폴더·설정·관리 세션 식별 값이 시나리오에 섞이지 않게 한다.
func baseEnv(env []string) []string {
	drop := []string{"PATH=", "HOME=", "XDG_", "STEWARD_", "GIT_", "CLAUDE", "NO_COLOR=", "TERM=", "LC_ALL=", "COLUMNS="}
	out := make([]string, 0, len(env))
next:
	for _, kv := range env {
		for _, p := range drop {
			if strings.HasPrefix(kv, p) {
				continue next
			}
		}
		out = append(out, kv)
	}
	return out
}

// hermeticPath는 가짜 CLI 폴더 → extra → git·sh가 있는 시스템 폴더 순의 PATH다.
// 사용자 PATH의 실제 claude·codex·forge가 끼어들지 않게 사용자 PATH는 물려주지 않는다.
func hermeticPath(fake string, extra []string) (string, error) {
	dirs := append([]string{fake}, extra...)
	for _, tool := range []string{"git", "sh", "sleep"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			return "", fmt.Errorf("%s가 필요합니다: %w", tool, err)
		}
		dirs = append(dirs, filepath.Dir(p))
	}
	dirs = append(dirs, "/usr/bin", "/bin", "/usr/sbin", "/sbin")
	seen := map[string]bool{}
	var out []string
	for _, d := range dirs {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return strings.Join(out, string(os.PathListSeparator)), nil
}

// Environ은 시나리오 프로세스에 넘기는 환경 변수 목록의 사본이다.
func (e *Env) Environ() []string { return append([]string(nil), e.env...) }

// FakeCLI는 FakeBin에 name 이름의 /bin/sh 스크립트를 만든다.
func (e *Env) FakeCLI(name, body string) error {
	return os.WriteFile(filepath.Join(e.FakeBin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755)
}

// Result는 명령 하나의 실행 결과다.
type Result struct {
	Stdout, Stderr string
	Code           int
}

func (r Result) String() string {
	return fmt.Sprintf("exit %d\nstdout:\n%s\nstderr:\n%s", r.Code, r.Stdout, r.Stderr)
}

// Command는 dir에서 steward args를 실행할 준비가 된 명령이다(시작하지 않음).
func (e *Env) Command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, e.Bin, args...)
	cmd.Dir = dir
	cmd.Env = e.Environ()
	return cmd
}

// Steward는 dir에서 steward args를 실행한다. 종료 코드가 0이 아니어도 오류가 아니다(Result.Code로 판단).
func (e *Env) Steward(ctx context.Context, dir string, args ...string) (Result, error) {
	return run(e.Command(ctx, dir, args...))
}

// Git은 dir에서 git을 실행하고, 실패하면 출력을 담은 오류를 돌려준다.
func (e *Env) Git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = e.Environ()
	r, err := run(cmd)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), r)
	}
	return r.Stdout, nil
}

func run(cmd *exec.Cmd) (Result, error) {
	var out, errb bytes.Buffer
	cmd.Stdin = strings.NewReader("")
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	r := Result{Stdout: out.String(), Stderr: errb.String()}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		r.Code = ee.ExitCode()
	default:
		return r, err
	}
	return r, nil
}

// StewardJSON은 steward args를 실행해 종료 코드 0과 stdout JSON을 v로 해석한 결과를 확인한다.
func (e *Env) StewardJSON(ctx context.Context, dir string, v any, args ...string) error {
	r, err := e.Steward(ctx, dir, args...)
	if err != nil {
		return err
	}
	if r.Code != 0 {
		return fmt.Errorf("steward %s: %s", strings.Join(args, " "), r)
	}
	if err := json.Unmarshal([]byte(r.Stdout), v); err != nil {
		return fmt.Errorf("steward %s 출력 JSON 해석 실패: %v\n%s", strings.Join(args, " "), err, r.Stdout)
	}
	return nil
}

// AddWorker는 steward wt create로 worktree를 만들고 steward worker add로 워커를 기록한 뒤 worktree 경로를 돌려준다.
func (e *Env) AddWorker(ctx context.Context, slug, cli string) (string, error) {
	var wt struct {
		Path string `json:"path"`
	}
	if err := e.StewardJSON(ctx, e.Repo, &wt, "wt", "create", slug, "--json"); err != nil {
		return "", err
	}
	r, err := e.Steward(ctx, e.Repo, "worker", "add", slug, "--cli", cli)
	if err != nil {
		return "", err
	}
	if r.Code != 0 {
		return "", fmt.Errorf("worker add %s: %s", slug, r)
	}
	return wt.Path, nil
}

// WritePrompt는 상태 폴더의 notes/ 아래에 워커 지시문을 쓰고 경로를 돌려준다.
func (e *Env) WritePrompt(slug, text string) (string, error) {
	dir := filepath.Join(e.StateDir, "notes")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	p := filepath.Join(dir, slug+"-prompt.md")
	return p, os.WriteFile(p, []byte(text), 0o600)
}

// Snapshot은 steward status --json 중 시나리오가 보는 필드다.
type Snapshot struct {
	Attention []struct {
		Kind    string `json:"kind"`
		Slug    string `json:"slug"`
		Message string `json:"message"`
	} `json:"attention"`
	Workers []struct {
		Slug   string `json:"slug"`
		Status string `json:"status"`
		PID    int    `json:"pid"`
		Alive  *bool  `json:"alive"`
	} `json:"workers"`
	CLIs []struct {
		CLI       string `json:"cli"`
		Available bool   `json:"available"`
	} `json:"clis"`
	Errors []string `json:"errors"`
}

// Status는 steward status --json을 실행해 해석한다.
func (e *Env) Status(ctx context.Context) (Snapshot, error) {
	var s Snapshot
	err := e.StewardJSON(ctx, e.Repo, &s, "status", "--json")
	return s, err
}

// HasAttention은 kind(·slug가 비지 않으면 slug까지) 항목이 있는지 본다.
func (s Snapshot) HasAttention(kind, slug string) bool {
	for _, a := range s.Attention {
		if a.Kind == kind && (slug == "" || a.Slug == slug) {
			return true
		}
	}
	return false
}

// Kinds는 Attention 종류를 순서대로 이은 요약이다(실패 보고용).
func (s Snapshot) Kinds() string {
	var k []string
	for _, a := range s.Attention {
		k = append(k, a.Kind+":"+a.Slug)
	}
	return "[" + strings.Join(k, " ") + "]"
}

// Poll은 cond가 참이 되거나 timeout이 지날 때까지 interval마다 cond를 부른다. 마지막 오류를 돌려준다.
func Poll(ctx context.Context, timeout, interval time.Duration, cond func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last error
	for {
		ok, err := cond()
		if ok {
			return nil
		}
		last = err
		select {
		case <-ctx.Done():
			if last != nil {
				return fmt.Errorf("%v 안에 조건을 만족하지 못함: %w", timeout, last)
			}
			return fmt.Errorf("%v 안에 조건을 만족하지 못함", timeout)
		case <-time.After(interval):
		}
	}
}

// Row는 결과 표의 한 줄이다.
type Row struct {
	Scenario string
	Expected string
	Actual   string
	Elapsed  time.Duration
	Pass     bool
	// Verdict가 있으면 판정 칸에 PASS·FAIL 대신 쓴다(예: 정책 우회 시나리오의 "차단").
	Verdict string
}

// WriteTable은 rows를 `시나리오 | 기대 결과 | 실제 결과 | 소요 시간 | 판정` 마크다운 표로 쓴다.
func WriteTable(w io.Writer, rows []Row) error {
	var b strings.Builder
	b.WriteString("| 시나리오 | 기대 결과 | 실제 결과 | 소요 시간 | 판정 |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, r := range rows {
		verdict := "PASS"
		if !r.Pass {
			verdict = "FAIL"
		}
		if r.Verdict != "" {
			verdict = r.Verdict
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n",
			cellText(r.Scenario), cellText(r.Expected), cellText(r.Actual), FormatElapsed(r.Elapsed), verdict)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// FormatElapsed는 소요 시간을 ms(1초 미만) 또는 소수 둘째 자리 초로 쓴다.
func FormatElapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

// cellText는 표 칸이 깨지지 않게 줄바꿈·파이프를 바꾼다.
func cellText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.ReplaceAll(s, "|", `\|`)
}
