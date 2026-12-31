package retro

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/repoid"
	"github.com/nowgnas/steward/internal/safegit"
)

// MaxPatchFiles는 자동 패치 하나가 바꿀 수 있는 최대 파일 수다(넘으면 거부).
const MaxPatchFiles = 10

// 자동 패치 결과 상태(PR 상태와 같은 이름은 같은 뜻).
const (
	PatchSkippedNoTargets = "skipped_no_targets" // 대상 파일이 있는 원인 후보가 없음(CLI를 실행하지 않음)
	// PatchSkippedMissingTargets는 대상 파일이 기본 브랜치에 일반 파일로 하나도 없음(CLI를 실행하지 않음)이다.
	PatchSkippedMissingTargets = "skipped_missing_targets"
	PatchSkippedNoChanges      = "skipped_no_changes" // CLI가 아무 파일도 바꾸지 않음(PR을 만들지 않음)
	PatchSkippedClosedPR       = "skipped_closed_pr"  // 원격 패치 브랜치에 사람이 닫거나 머지한 PR이 있음(다시 열지 않음)
)

// cleanupTimeout은 취소·시간 초과 뒤에도 임시 worktree를 지우는 데 쓰는 시간 상한이다.
const cleanupTimeout = 15 * time.Second

const patchBranchPrefix = "retro/patch-"

// PatchBranch는 자동 패치 PR 브랜치 이름이다(날짜는 KST). 개선안 문서 브랜치(retro/YYYY-MM-DD)와 겹치지 않는다.
func PatchBranch(day time.Time) string { return patchBranchPrefix + day.In(KST).Format("2006-01-02") }

// PatchTitle은 자동 패치 PR 제목이다.
func PatchTitle(day time.Time) string {
	return "retro: 회고 원인 후보 자동 패치 " + day.In(KST).Format("2006-01-02")
}

// PatchCommitMessage는 자동 패치 커밋 메시지다. 계획 해시(Plan-Hash)를 넣어 같은 날 집계가 바뀌었을 때
// 이전 패치 커밋이 다른 집계의 PR로 복구되지 않게 묶는다.
func PatchCommitMessage(day time.Time, plan PatchPlan) string {
	sum := sha256.Sum256([]byte(PatchPrompt(plan)))
	return "retro: 회고 원인 후보 자동 패치 " + day.In(KST).Format("2006-01-02") + "\n\n" +
		"steward retro --patch가 집계된 원인 후보만 보고 만든 패치입니다(작업 이름·경로·원문 없음). 사람이 검토한 뒤 반영합니다.\n" +
		fmt.Sprintf("Plan-Hash: %x", sum[:8])
}

// PatchPlan은 자동 패치의 결정론적 계획이다. Causes는 대상 파일이 있는 원인 후보(unattributed 제외),
// Targets는 그 후보들의 대상 파일, Allowed는 CLI가 바꿔도 되는 경로 전체(Targets와 .go 대상의 _test.go)다.
type PatchPlan struct {
	Causes  []Cause  `json:"causes"`
	Targets []string `json:"targets"`
	Allowed []string `json:"allowed"`
}

// PlanPatch는 원인 후보에서 패치 대상과 허용 경로를 도출한다. 대상 파일이 없는 후보(unattributed 등)와 금지 경로는 뺀다.
func PlanPatch(causes []Cause) PatchPlan {
	p := PatchPlan{Causes: []Cause{}, Targets: []string{}, Allowed: []string{}}
	for _, c := range causes {
		if c.ID == CauseUnattributed {
			continue
		}
		var targets []string
		for _, t := range c.Targets {
			if validRelPath(t) && forbiddenPath(t) == "" && !strings.ContainsAny(t, permissionMeta) {
				targets = append(targets, t)
			}
		}
		if len(targets) == 0 {
			continue
		}
		// 프롬프트·계획 JSON에 바꿀 수 없는 경로가 실리지 않게 필터링한 대상으로 바꾼 복사본을 넣는다(원본 슬라이스 공유 없음).
		cc := c
		cc.Targets = targets
		cc.Evidence = slices.Clone(c.Evidence)
		cc.Suggestions = slices.Clone(c.Suggestions)
		p.Causes = append(p.Causes, cc)
		p.Targets = append(p.Targets, targets...)
	}
	slices.Sort(p.Targets)
	p.Targets = slices.Compact(p.Targets)
	for _, t := range p.Targets {
		p.Allowed = append(p.Allowed, t)
		// 로직을 고치면 같은 패키지의 테스트도 함께 고칠 수 있게 한다(테스트 파일만, 다른 파일은 아님).
		if base, ok := strings.CutSuffix(t, ".go"); ok && !strings.HasSuffix(base, "_test") {
			p.Allowed = append(p.Allowed, base+"_test.go")
		}
	}
	slices.Sort(p.Allowed)
	p.Allowed = slices.Compact(p.Allowed)
	return p
}

// PatchPrompt는 로컬 CLI에 줄 지시문이다. 집계된 원인 후보(제목·근거·제안·대상 파일)와 허용 경로만 담고,
// 대화 원문·작업 이름·로컬 경로·저장소 식별자는 넣지 않는다.
func PatchPrompt(p PatchPlan) string {
	var b strings.Builder
	b.WriteString("이 저장소의 회고(steward retro)가 이벤트 집계로 찾은 원인 후보를 줄이는 최소한의 코드·문서 수정을 하세요.\n\n")
	b.WriteString("## 규칙\n\n")
	b.WriteString("- 아래 '바꿔도 되는 파일'만 수정하세요. 다른 파일은 만들거나 지우거나 고치지 마세요(어기면 패치 전체를 버립니다).\n")
	fmt.Fprintf(&b, "- 파일은 %d개 이하로 바꾸세요. 심볼릭 링크를 만들지 마세요. go.mod·go.sum·.github/·.git/은 건드리지 마세요.\n", MaxPatchFiles)
	b.WriteString("- 셸 명령·네트워크를 쓰지 마세요. 새 외부 의존성을 추가하지 마세요(Go 표준 라이브러리만).\n")
	b.WriteString("- 저장소의 기존 스타일과 한국어 문구 규약을 따르고, 근거가 약한 제안은 건너뛰세요. 변경이 필요 없으면 아무것도 바꾸지 마세요.\n")
	b.WriteString("- Go 코드를 바꾸면 `go vet`을 통과해야 합니다.\n\n")
	b.WriteString("## 바꿔도 되는 파일\n\n")
	for _, f := range p.Allowed {
		fmt.Fprintf(&b, "- %s\n", f)
	}
	b.WriteString("\n## 원인 후보\n\n")
	for i, c := range p.Causes {
		fmt.Fprintf(&b, "### %d. %s (%s)\n\n관측 근거:\n", i+1, c.Title, c.ID)
		for _, e := range c.Evidence {
			fmt.Fprintf(&b, "- %s\n", e)
		}
		b.WriteString("\n대상 파일:\n")
		for _, t := range c.Targets {
			fmt.Fprintf(&b, "- %s\n", t)
		}
		b.WriteString("\n개선 제안:\n")
		for _, s := range c.Suggestions {
			fmt.Fprintf(&b, "- %s\n", s)
		}
		fmt.Fprintf(&b, "\n반증 조건: %s\n\n", c.Falsification)
	}
	return b.String()
}

// permissionMeta는 CLI 권한 규칙(gitignore 형식 경로 패턴)에서 패턴으로 해석되는 문자다. 이런 문자가 든 대상은
// 경로 하나로 좁힐 수 없어 패치 대상에서 뺀다.
const permissionMeta = "*?[]{}()!#"

// Patcher는 dir(격리된 임시 worktree)에서 plan의 프롬프트대로 plan.Allowed 파일만 고친다. 테스트는 가짜를 주입한다.
type Patcher func(ctx context.Context, dir string, plan PatchPlan) error

// Verifier는 dir에서 Go 코드를 검사한다(기본은 go vet ./...). 실패하면 PR을 만들지 않는다.
type Verifier func(ctx context.Context, dir string) error

// claudeArgs는 로컬 claude CLI를 비대화형으로 실행하는 인자다. 사용자·프로젝트·로컬 설정과 MCP 서버는 읽지 않고
// (--setting-sources "", --strict-mcp-config), 셸·네트워크·하위 에이전트 도구는 막는다. 권한 모드 dontAsk는 허용 규칙에
// 없는 도구 호출을 묻지 않고 거부하므로, 편집은 허용 파일 경로(Edit·Write)로, 읽기는 작업 폴더(Read·Glob·Grep)로 좁혀진다.
// acceptEdits는 작업 폴더 안 편집을 규칙과 상관없이 받아들이므로 쓰지 않는다.
func claudeArgs(prompt string, allowed []string) []string {
	return []string{"-p", prompt,
		"--setting-sources", "",
		"--strict-mcp-config",
		"--settings", claudeSettings(allowed),
		"--permission-mode", "dontAsk",
		"--disallowedTools", "Bash,WebFetch,WebSearch,NotebookEdit,Task,Agent",
	}
}

// claudeSettings는 허용 파일 경로만 편집할 수 있게 한 --settings JSON이다. 경로는 작업 폴더(임시 worktree) 기준이다.
func claudeSettings(allowed []string) string {
	allow := []string{"Read(./**)", "Glob(./**)", "Grep(./**)"}
	for _, f := range allowed {
		allow = append(allow, "Edit(./"+f+")", "Write(./"+f+")")
	}
	data, _ := json.Marshal(map[string]any{"permissions": map[string]any{"allow": allow}})
	return string(data)
}

// claudeGitConfig는 CLI 안에서 실행되는 git이 저장소 설정의 프로그램(훅·fsmonitor·ssh·자격 증명 helper·서명·외부
// diff·pager)을 실행하지 않게 하는 설정이다. GIT_CONFIG_COUNT 환경으로 넣으면 명령줄 -c처럼 저장소 설정보다 우선한다.
// filter·diff·merge 드라이버는 이름이 저장소마다 달라 ClaudePatcher가 safegit.DriverOverrides로 찾아 덧붙인다.
var claudeGitConfig = []string{
	"core.hooksPath=/dev/null",
	"core.fsmonitor=false",
	"core.sshCommand=false",
	"core.pager=cat",
	"credential.helper=",
	"diff.external=",
	"gpg.program=",
	"gpg.openpgp.program=",
	"gpg.x509.program=",
	"gpg.ssh.program=",
	"commit.gpgSign=false",
	"tag.gpgSign=false",
	"protocol.allow=never",
	"submodule.recurse=false",
}

// claudeKeptEnvPrefixes는 비밀값처럼 보여도 CLI 인증·동작에 필요해 남기는 변수 접두어다.
var claudeKeptEnvPrefixes = []string{"CLAUDE_", "ANTHROPIC_"}

// claudeDroppedEnvPrefixes·Suffixes는 패치에 필요 없는 외부 서비스 토큰·자격 증명 변수다(대소문자 무시).
var (
	claudeDroppedEnvPrefixes = []string{"GH_", "GITHUB_", "GITLAB_", "SLACK_", "AWS_", "AZURE_", "GOOGLE_", "GCP_", "GCLOUD_",
		"CLOUDSDK_", "NPM_", "DOCKER_", "OPENAI_", "GIT_CONFIG_KEY_", "GIT_CONFIG_VALUE_"}
	claudeDroppedEnvSuffixes = []string{"_TOKEN", "_SECRET", "_PASSWORD", "_API_KEY", "_ACCESS_KEY", "_PRIVATE_KEY", "_CREDENTIALS"}
	claudeDroppedEnv         = []string{"GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT", "SSH_AUTH_SOCK"}
)

// claudeEnv는 base(safegit.Env를 거친 부모 환경)에서 외부 토큰·자격 증명과 기존 git 명령줄 설정 변수를 빼고,
// gitConfig("키=값")를 GIT_CONFIG_COUNT·GIT_CONFIG_KEY_n·GIT_CONFIG_VALUE_n으로 넣은 환경이다.
// HOME·PATH와 CLAUDE_·ANTHROPIC_ 변수(인증)는 남긴다.
func claudeEnv(base, gitConfig []string) []string {
	env := make([]string, 0, len(base)+1+2*len(gitConfig))
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if !droppedClaudeEnv(key) {
			env = append(env, kv)
		}
	}
	env = append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(gitConfig)))
	for i, c := range gitConfig {
		k, v, _ := strings.Cut(c, "=")
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, k), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, v))
	}
	return env
}

func droppedClaudeEnv(key string) bool {
	k := strings.ToUpper(key)
	hasPrefix := func(p string) bool { return strings.HasPrefix(k, p) }
	hasSuffix := func(s string) bool { return strings.HasSuffix(k, s) }
	switch {
	case slices.ContainsFunc(claudeKeptEnvPrefixes, hasPrefix):
		return false
	case slices.Contains(claudeDroppedEnv, k), slices.ContainsFunc(claudeDroppedEnvPrefixes, hasPrefix),
		slices.ContainsFunc(claudeDroppedEnvSuffixes, hasSuffix):
		return true
	}
	return false
}

// ClaudePatcher는 PATH의 claude를 dir에서 실행한다. 출력 원문(저장소 내용이 들어갈 수 있음)은 버리고 종료 상태만 본다.
// OS 샌드박스는 아니다: 막는 것은 CLI 도구·권한 규칙과 환경이고, 결과는 CreatePatchPR이 다시 검사한다.
func ClaudePatcher(ctx context.Context, dir string, plan PatchPlan) error {
	base := safegit.Env(os.Environ())
	drivers, err := safegit.DriverOverrides(ctx, "git", []string{dir}, base)
	if err != nil {
		return err
	}
	cfg := slices.Clone(claudeGitConfig)
	for i := 0; i+1 < len(drivers); i += 2 {
		if drivers[i] == "-c" {
			cfg = append(cfg, drivers[i+1])
		}
	}
	return runQuiet(ctx, dir, claudeEnv(base, cfg), "claude", claudeArgs(PatchPrompt(plan), plan.Allowed)...)
}

// GoVet은 dir에서 `go vet ./...`을 실행한다. 툴체인 내려받기·모듈 내려받기·go.mod 수정·cgo(C 컴파일러 실행)를 막는다.
// 실패하면 종료 사유와 stderr에서 허용목록으로 추출한 진단(vetDiag)만 담은 *VetError를 돌려준다(원문 줄은 담지 않음).
func GoVet(ctx context.Context, dir string) error {
	env := append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=-mod=readonly", "GOPROXY=off", "GOWORK=off", "CGO_ENABLED=0")
	stderr := &headBuffer{max: 64 << 10}
	if err := runCmd(ctx, dir, env, stderr, "go", "vet", "./..."); err != nil {
		return &VetError{msg: joinDiag(err.Error(), vetDiag(stderr.String()))}
	}
	return nil
}

// VetError는 GoVet 실패다. 메시지에는 직접 만든 종료 사유와 vetDiag로 추출한 진단만 있다.
type VetError struct{ msg string }

func (e *VetError) Error() string { return e.msg }

func joinDiag(reason, diag string) string {
	if diag == "" {
		return reason
	}
	return reason + ": " + diag
}

func runQuiet(ctx context.Context, dir string, env []string, name string, args ...string) error {
	return runCmd(ctx, dir, env, nil, name, args...)
}

func runCmd(ctx context.Context, dir string, env []string, stderr io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = nil
	cmd.Stdout, cmd.Stderr = nil, stderr
	err := cmd.Run()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return fmt.Errorf("%s 시간 초과", name)
	case errors.As(err, &exit):
		return fmt.Errorf("%s 실패(종료 코드 %d)", name, exit.ExitCode())
	}
	return fmt.Errorf("%s 실행 실패(실행 파일을 찾을 수 없음 등)", name)
}

// headBuffer는 앞의 max바이트만 남기고 나머지는 버리는 Writer다(실패 진단용).
type headBuffer struct {
	bytes.Buffer
	max int
}

func (h *headBuffer) Write(p []byte) (int, error) {
	if room := h.max - h.Len(); room > 0 {
		h.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// 진단 추출 상한: 담는 위치 줄 수, 줄마다 메시지 글자 수, 전체 글자 수.
const (
	maxDiagLines  = 10
	maxDiagMsgLen = 160
	maxDiagLen    = 1000
	diagMask      = "[가림]"
)

var (
	// vetLocRe는 허용하는 진단 줄 형식이다: 상대 경로 Go 파일 위치(path/file.go:줄[:칸]:)로 시작.
	vetLocRe = regexp.MustCompile(`^(?:\./)?([A-Za-z0-9_./-]+\.go):(\d+(?::\d+)?):(.*)$`)
	// diagQuotedRe는 따옴표(" ' `) 안 문자열이다.
	diagQuotedRe = regexp.MustCompile("\"[^\"]*\"?|'[^']*'?|`[^`]*`?")
	// diagPathRe는 `/`로 시작하는 토큰(절대 경로)과 `~`가 든 토큰이다.
	diagPathRe = regexp.MustCompile(`(?:^|[^A-Za-z0-9_.-])(/\S+|\S*~\S*)`)
	// diagLongRe는 16자 이상 이어진 영숫자 토큰(비밀값일 수 있음)이다.
	diagLongRe = regexp.MustCompile(`[A-Za-z0-9_+=-]{16,}`)
)

// vetDiag는 go vet stderr에서 허용 형식(저장소 상대 경로 Go 파일 위치로 시작하는 줄)만 골라 "위치: 메시지"로 다시 쓴다.
// 경로가 절대 경로이거나 ".."를 포함하면 버린다. 메시지의 따옴표 문자열·절대 경로·`~`·긴 영숫자 토큰·비밀값 형식은
// [가림]으로 바꾼다. 버린 줄은 개수만 적고, 허용 형식 줄이 없으면 빈 문자열이다.
func vetDiag(out string) string {
	var kept []string
	dropped, extra := 0, 0
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		m := vetLocRe.FindStringSubmatch(line)
		if m == nil || strings.HasPrefix(m[1], "/") || strings.Contains(m[1], "..") {
			dropped++
			continue
		}
		if len(kept) == maxDiagLines {
			extra++
			continue
		}
		kept = append(kept, fmt.Sprintf("%s:%s: %s", m[1], m[2], maskDiagMsg(m[3])))
	}
	if len(kept) == 0 {
		return ""
	}
	s := strings.Join(kept, " | ")
	if r := []rune(s); len(r) > maxDiagLen {
		s = string(r[:maxDiagLen]) + "…"
	}
	if extra > 0 {
		s += fmt.Sprintf(" (위치 줄 %d개 더 생략)", extra)
	}
	if dropped > 0 {
		s += fmt.Sprintf(" (허용 형식이 아닌 줄 %d개 버림)", dropped)
	}
	return s
}

func maskDiagMsg(msg string) string {
	msg = diagQuotedRe.ReplaceAllString(msg, diagMask)
	msg = diagPathRe.ReplaceAllStringFunc(msg, func(m string) string {
		sub := diagPathRe.FindStringSubmatchIndex(m)
		return m[:sub[2]] + diagMask
	})
	for _, p := range secretPatterns {
		msg = p.re.ReplaceAllString(msg, diagMask)
	}
	msg = diagLongRe.ReplaceAllString(msg, diagMask)
	msg = strings.Join(strings.Fields(msg), " ")
	if r := []rune(msg); len(r) > maxDiagMsgLen {
		msg = string(r[:maxDiagMsgLen]) + "…"
	}
	return msg
}

// PatchRequest는 자동 패치 PR 하나를 만드는 데 필요한 값이다. Toplevel·Repo는 CheckPolicy가 확인한 값이어야 하고,
// Report는 대상 저장소로 귀속한 외부용 집계(Options{External: true})여야 한다.
type PatchRequest struct {
	Toplevel string
	Repo     string
	Day      time.Time
	Report   Report
	Patcher  Patcher
	Verifier Verifier
	// TempDir는 임시 worktree를 만들 상위 폴더다(빈 값이면 os.TempDir).
	TempDir string
}

// PatchResult는 자동 패치 결과다. 로컬 경로는 담지 않는다.
type PatchResult struct {
	Status  string   `json:"status"`
	Skipped bool     `json:"skipped"`
	Branch  string   `json:"branch"`
	Base    string   `json:"base,omitempty"`
	URL     string   `json:"url,omitempty"`
	Targets []string `json:"targets"`
	// MissingTargets는 기본 브랜치에 일반 파일로 없어 허용 범위에서 뺀 대상이다.
	MissingTargets []string `json:"missingTargets,omitempty"`
	Files          []string `json:"files"`
}

// ErrPatchRejected는 CLI가 만든 변경이 허용 범위·안전 규칙을 벗어나 PR을 만들지 않았다는 뜻이다.
var ErrPatchRejected = errors.New("자동 패치 변경 검사 실패")

func rejected(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrPatchRejected, fmt.Sprintf(format, args...))
}

// CreatePatchPR는 격리된 임시 worktree에서 Patcher(로컬 CLI)로 원인 후보의 대상 파일만 고친 뒤, 변경 범위·안전 규칙을
// 모두 통과할 때만 커밋해 검증된 origin에 올리고 Draft PR을 연다. 머지는 하지 않는다.
// 대상 파일이 있는 후보가 없거나 대상 파일이 기본 브랜치에 일반 파일로 하나도 없으면 CLI를 실행하지 않고, 열린 자동 패치
// PR이 있으면 아무것도 만들지 않는다(멱등). 원격에 같은 브랜치가 이미 있고 그 내용이 허용 범위 안의 커밋 1개면 다시
// push하지 않고 Draft PR만 다시 만든다.
func CreatePatchPR(ctx context.Context, run Runner, req PatchRequest) (res PatchResult, err error) {
	plan := PlanPatch(req.Report.Causes)
	res = PatchResult{Branch: PatchBranch(req.Day), Targets: plan.Targets, Files: []string{}}
	if req.Toplevel == "" || !repoid.ValidID(req.Repo) || !repoid.IsGitHub(req.Repo) {
		return res, errors.New("검증된 대상 저장소가 없습니다")
	}
	if req.Patcher == nil || req.Verifier == nil {
		return res, errors.New("패치 실행기·검사기가 없습니다")
	}
	if len(plan.Targets) == 0 {
		res.Status, res.Skipped = PatchSkippedNoTargets, true
		return res, nil
	}
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	remote := remoteGit(ctx, run, req.Repo)
	ghRepo := repoid.GitHubRepo(req.Repo)

	if err := verifyOrigin(ctx, run, req.Toplevel, req.Repo); err != nil {
		return res, err
	}
	isPatch := func(name string) bool { return strings.HasPrefix(name, patchBranchPrefix) }
	if url, open, err := openRetroPR(ctx, run, req.Toplevel, ghRepo, res.Branch, isPatch); err != nil {
		return res, err
	} else if open {
		res.Status, res.Skipped, res.URL = PRSkippedOpen, true, url
		return res, nil
	}
	out, err := remote(req.Toplevel, "ls-remote", "--heads", "origin", "refs/heads/"+res.Branch)
	if err != nil {
		return res, fmt.Errorf("원격 브랜치를 확인하지 못했습니다: %w", err)
	}
	branchExists := strings.TrimSpace(out) != ""
	base, err := defaultBranch(remote, req.Toplevel)
	if err != nil {
		return res, err
	}
	res.Base = base
	baseRef := "refs/remotes/origin/" + base
	if _, err := remote(req.Toplevel, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+base+":"+baseRef); err != nil {
		return res, fmt.Errorf("기본 브랜치를 받지 못했습니다: %w", err)
	}
	// 기본 브랜치에 일반 파일로 없는 대상은 고칠 수 없으므로 허용 범위에서 뺀다. 복구 경로도 같은 계획(커밋 메시지의
	// Plan-Hash)을 써야 하므로 worktree를 만들기 전에 기본 브랜치 트리로 정한다.
	plan, res.MissingTargets, err = planExistingTargets(git, req.Toplevel, baseRef, plan)
	if err != nil {
		return res, err
	}
	res.Targets = plan.Targets
	if len(plan.Targets) == 0 {
		res.Status, res.Skipped = PatchSkippedMissingTargets, true
		return res, nil
	}
	if branchExists {
		return recoverPatchPR(ctx, run, req, res, plan, baseRef, ghRepo)
	}

	// CLI가 worktree 밖(원래 저장소 작업 트리·공유 git 설정·훅)을 바꾸지 않았는지 보려고 먼저 상태를 적어 둔다.
	topBefore, err := takeRepoSnapshot(ctx, git, req.Toplevel)
	if err != nil {
		return res, err
	}
	topUnchanged := func() error { return recheckOutside(ctx, run, req.Toplevel, topBefore) }
	// withOutside는 실패로 끝나는 경로에서도 원래 저장소가 바뀌었는지 함께 알린다.
	withOutside := func(err error) error { return joinOutside(err, topUnchanged()) }
	wt, cleanup, err := addTempWorktree(ctx, run, req.Toplevel, req.TempDir, baseRef)
	if err != nil {
		return res, err
	}
	defer cleanup()
	if got, err := worktreeChanges(git, wt, true); err != nil {
		return res, err
	} else if len(got) > 0 {
		return res, errors.New("새 임시 worktree에 예상 밖 변경이 있어 중단합니다")
	}
	for _, t := range plan.Targets {
		if !regularFileIn(wt, t) {
			return res, fmt.Errorf("임시 worktree의 대상 파일 %s가 기본 브랜치 트리와 달라 중단합니다", t)
		}
	}
	// 파생 _test.go를 포함한 허용 경로 전체가, 있으면 일반 파일이고 상위 폴더에 심볼릭 링크가 없는지도 CLI 전에 본다.
	if err := checkNoSymlinks(wt, plan.Allowed); err != nil {
		return res, err
	}
	gitLink, err := readGitLink(wt)
	if err != nil {
		return res, err
	}

	if err := req.Patcher(ctx, wt, plan); err != nil {
		return res, withOutside(fmt.Errorf("패치 CLI 실행 실패: %w", err))
	}

	if after, err := readGitLink(wt); err != nil || after != gitLink {
		return res, withOutside(rejected(".git이 바뀌었습니다"))
	}
	if err := topUnchanged(); err != nil {
		return res, err
	}
	changes, err := worktreeChanges(git, wt, true)
	if err != nil {
		return res, err
	}
	if len(changes) == 0 {
		res.Status, res.Skipped = PatchSkippedNoChanges, true
		return res, nil
	}
	files := changePaths(changes)
	res.Files = files
	if err := checkPatchFiles(changes, plan.Allowed); err != nil {
		return res, err
	}
	if err := checkNoSymlinks(wt, files); err != nil {
		return res, err
	}
	// 검사한 내용이 그대로 커밋되는지 보려고 바뀐 파일의 내용 해시를 적어 둔다(go vet 뒤·커밋 뒤에 다시 비교).
	checked, err := contentDigests(wt, files)
	if err != nil {
		return res, err
	}
	sameContent := func(when string) error {
		now, err := contentDigests(wt, files)
		if err != nil {
			return err
		}
		if !slices.Equal(now, checked) {
			return rejected("%s 바뀐 파일의 내용이 검사한 내용과 달라졌습니다", when)
		}
		return nil
	}
	if slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, ".go") }) {
		if err := req.Verifier(ctx, wt); err != nil {
			return res, withOutside(vetRejected(err))
		}
		if after, err := readGitLink(wt); err != nil || after != gitLink {
			return res, withOutside(rejected("go vet 뒤에 .git이 바뀌었습니다"))
		}
		if again, err := worktreeChanges(git, wt, true); err != nil {
			return res, err
		} else if !slices.Equal(again, changes) {
			return res, rejected("검사 중에 worktree 변경이 바뀌었습니다")
		}
		if err := sameContent("go vet 뒤에"); err != nil {
			return res, err
		}
		if err := topUnchanged(); err != nil {
			return res, err
		}
	}

	if _, err := git(wt, append([]string{"add", "--"}, files...)...); err != nil {
		return res, fmt.Errorf("패치를 스테이지하지 못했습니다: %w", err)
	}
	staged, err := git(wt, append([]string{"diff", "--cached"}, patchDiffArgs...)...)
	if err != nil {
		return res, fmt.Errorf("스테이지한 패치를 확인하지 못했습니다: %w", err)
	}
	if err := checkNoSecrets(staged); err != nil {
		return res, err
	}
	if _, err := git(wt, "commit", "-q", "-m", PatchCommitMessage(req.Day, plan)); err != nil {
		return res, withOutside(fmt.Errorf("커밋하지 못했습니다: %w", err))
	}
	// 커밋(훅 등)이 원래 저장소나 worktree의 .git 링크를 바꾸지 않았는지 push 전에 마지막으로 본다.
	if after, err := readGitLink(wt); err != nil || after != gitLink {
		return res, withOutside(rejected("커밋 뒤에 .git이 바뀌었습니다"))
	}
	if err := topUnchanged(); err != nil {
		return res, err
	}
	// 커밋 뒤 worktree가 커밋과 같고(변경 없음) 그 내용이 검사한 내용과 같으면, 커밋한 내용도 검사한 내용이다.
	if left, err := worktreeChanges(git, wt, true); err != nil {
		return res, err
	} else if len(left) > 0 {
		return res, errors.New("커밋 뒤 임시 worktree에 예상 밖 변경이 남아 중단합니다")
	}
	if err := sameContent("커밋 뒤에"); err != nil {
		return res, err
	}
	got, err := expectPatchCommit(git, wt, "HEAD", baseRef, PatchCommitMessage(req.Day, plan), plan.Allowed)
	if err != nil {
		return res, err
	}
	if !slices.Equal(got, files) {
		return res, rejected("커밋한 파일이 검사한 변경과 다릅니다")
	}
	// remote가 push 직전에 임시 worktree에서 origin과 저장소 범위 원격 설정을 다시 확인한다.
	if _, err := remote(wt, "push", "origin", "HEAD:refs/heads/"+res.Branch); err != nil {
		return res, fmt.Errorf("브랜치를 올리지 못했습니다: %w", err)
	}
	url, err := createPatchDraft(ctx, run, wt, ghRepo, base, req, plan, files)
	if err != nil {
		return res, fmt.Errorf("Draft PR을 만들지 못했습니다(브랜치 %s는 올라가 있음, 같은 명령을 다시 실행하면 PR만 다시 만듭니다): %w", res.Branch, err)
	}
	res.Status, res.URL = PRCreated, url
	return res, nil
}

// addTempWorktree는 req.TempDir 아래 임시 폴더에 ref의 detached worktree를 만든다. cleanup은 취소·시간 초과로 ctx가
// 끝났어도 짧은 상한 안에서 worktree 등록과 임시 폴더를 지운다.
func addTempWorktree(ctx context.Context, run Runner, toplevel, tempDir, ref string) (wt string, cleanup func(), err error) {
	tmp, err := os.MkdirTemp(tempDir, "steward-retro-patch-")
	if err != nil {
		return "", nil, fmt.Errorf("임시 폴더를 만들지 못했습니다: %w", err)
	}
	wt = filepath.Join(tmp, "wt")
	if _, err := run.Run(ctx, toplevel, "git", "worktree", "add", "--detach", wt, ref); err != nil {
		os.RemoveAll(tmp)
		return "", nil, fmt.Errorf("임시 worktree를 만들지 못했습니다: %w", err)
	}
	cleanup = func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, rmErr := run.Run(cctx, toplevel, "git", "worktree", "remove", "--force", wt)
		os.RemoveAll(tmp)
		if rmErr != nil {
			_, _ = run.Run(cctx, toplevel, "git", "worktree", "prune")
		}
	}
	return wt, cleanup, nil
}

// recoverPatchPR는 원격에 이미 있는 자동 패치 브랜치로 Draft PR만 다시 만든다. push는 하지 않는다.
// 그 브랜치로 연 PR이 이미 있으면(사람이 닫았거나 머지한 PR 포함, fork PR 제외) 다시 열지 않고 건너뛴다.
// 브랜치가 기본 브랜치 계보 위의 커밋 1개이고, 커밋 메시지가 PatchCommitMessage(day)와 정확히 같고, 바꾼 파일이 모두
// 허용 범위 안의 일반 파일(삭제 없음)이며 추가된 줄에 비밀값이 없을 때만 PR을 만들고, 아니면 손대지 않고 건너뛴다.
// Go 파일을 바꾼 커밋이면 그 커밋을 임시 worktree로 받아 go vet을 다시 통과해야 PR을 만든다.
func recoverPatchPR(ctx context.Context, run Runner, req PatchRequest, res PatchResult, plan PatchPlan, baseRef, ghRepo string) (PatchResult, error) {
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	if url, found, err := anyPatchPR(ctx, run, req.Toplevel, ghRepo, res.Branch); err != nil {
		return res, err
	} else if found {
		res.Status, res.Skipped, res.URL = PatchSkippedClosedPR, true, url
		return res, nil
	}
	headRef := "refs/remotes/origin/" + res.Branch
	if _, err := remoteGit(ctx, run, req.Repo)(req.Toplevel, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+res.Branch+":"+headRef); err != nil {
		return res, fmt.Errorf("원격 브랜치를 받지 못했습니다: %w", err)
	}
	files, err := expectPatchCommit(git, req.Toplevel, headRef, baseRef, PatchCommitMessage(req.Day, plan), plan.Allowed)
	if errors.Is(err, ErrPatchRejected) {
		res.Status, res.Skipped = PRSkippedBranch, true
		return res, nil
	} else if err != nil {
		return res, err
	}
	res.Files = files
	if slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, ".go") }) {
		if err := vetCommit(ctx, run, req, headRef, files); err != nil {
			return res, err
		}
	}
	url, err := createPatchDraft(ctx, run, req.Toplevel, ghRepo, strings.TrimPrefix(baseRef, "refs/remotes/origin/"), req, plan, files)
	if err != nil {
		return res, fmt.Errorf("Draft PR을 다시 만들지 못했습니다(브랜치 %s는 올라가 있음): %w", res.Branch, err)
	}
	res.Status, res.URL = PRRecovered, url
	return res, nil
}

// vetCommit은 rev를 임시 worktree로 받아 Verifier(go vet)를 실행한다. 실패하거나, 검사 전후로 worktree의 HEAD·변경
// 목록·커밋이 바꾼 파일(files)의 내용 해시가 다르면 ErrPatchRejected다.
func vetCommit(ctx context.Context, run Runner, req PatchRequest, rev string, files []string) error {
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	// 생성 경로와 같게, 검사 중 원래 저장소가 바뀌지 않았는지도 본다.
	topBefore, err := takeRepoSnapshot(ctx, git, req.Toplevel)
	if err != nil {
		return err
	}
	wt, cleanup, err := addTempWorktree(ctx, run, req.Toplevel, req.TempDir, rev)
	if err != nil {
		return err
	}
	defer cleanup()
	topUnchanged := func() error { return recheckOutside(ctx, run, req.Toplevel, topBefore) }
	before, err := readWtState(git, wt, files)
	if err != nil {
		return err
	}
	if before.changes != "" {
		return errors.New("새 검사용 worktree에 예상 밖 변경이 있어 중단합니다")
	}
	if err := req.Verifier(ctx, wt); err != nil {
		return joinOutside(vetRejected(err), topUnchanged())
	}
	after, err := readWtState(git, wt, files)
	if err != nil {
		return err
	}
	if after != before {
		return rejected("검사 중에 검사용 worktree가 바뀌었습니다")
	}
	return topUnchanged()
}

// wtState는 검사용 worktree의 HEAD, 변경 목록(무시 파일 포함), 커밋이 바꾼 파일들의 내용 해시다.
type wtState struct{ head, changes, digests string }

func readWtState(git gitFunc, wt string, files []string) (wtState, error) {
	var st wtState
	head, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return st, errors.New("검사용 worktree의 HEAD를 확인하지 못했습니다")
	}
	changes, err := worktreeChanges(git, wt, true)
	if err != nil {
		return st, err
	}
	digests, err := contentDigests(wt, files)
	if err != nil {
		return st, err
	}
	st.head = head
	if len(changes) > 0 {
		st.changes = strings.Join(changePaths(changes), "\x00")
	}
	st.digests = strings.Join(digests, "\x00")
	return st, nil
}

// recheckOutside는 원래 저장소를 다시 스냅샷해 before와 비교한다. 취소·시간 초과로 끝나는 경로에서도 밖 변경을
// 알릴 수 있게 원래 ctx가 끝났어도 짧은 상한 안에서 본다. 스냅샷을 다시 뜨지 못하면 errOutsideUnknown으로 감싼다.
func recheckOutside(ctx context.Context, run Runner, toplevel string, before repoSnapshot) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), snapshotRecheckTimeout)
	defer cancel()
	git := func(dir string, args ...string) (string, error) { return run.Run(cctx, dir, "git", args...) }
	after, err := takeRepoSnapshot(cctx, git, toplevel)
	if err != nil {
		return fmt.Errorf("%w: %w", errOutsideUnknown, err)
	}
	return before.compare(after)
}

// errOutsideUnknown은 원래 저장소를 다시 확인하지 못해 바뀌었는지 알 수 없는 경우다.
var errOutsideUnknown = errors.New("원래 저장소를 다시 확인하지 못해 바뀌었는지 알 수 없습니다")

// joinOutside는 실패 err에 원래 저장소 재확인 결과 terr를 붙인다. 바뀌었으면 "또한"으로, 확인하지 못했으면 그렇다고
// 구분해 묶고, 그대로면 err만 돌려준다.
func joinOutside(err, terr error) error {
	switch {
	case terr == nil:
		return err
	case errors.Is(terr, errOutsideUnknown):
		return errors.Join(err, fmt.Errorf("그리고 %w", terr))
	default:
		return errors.Join(err, fmt.Errorf("또한 %w", terr))
	}
}

// vetRejected는 go vet 실패를 ErrPatchRejected로 감싼다. GoVet의 *VetError는 이미 추출한 진단을 쓰고, 다른 Verifier
// 오류는 원문을 싣지 않고 vetDiag로 허용 형식 위치만 추출해 쓴다.
func vetRejected(err error) error {
	var ve *VetError
	diag := ""
	if errors.As(err, &ve) {
		diag = ve.Error()
	} else {
		diag = joinDiag("검사 실패", vetDiag(err.Error()))
	}
	return fmt.Errorf("%w: go vet을 통과하지 못했습니다(%s)", ErrPatchRejected, diag)
}

// anyPatchPR는 branch로 연 이 저장소의 PR이 상태와 상관없이(열림·닫힘·머지) 있는지 본다. fork PR은 보지 않는다.
func anyPatchPR(ctx context.Context, run Runner, dir, ghRepo, branch string) (string, bool, error) {
	out, err := run.Run(ctx, dir, "gh", "pr", "list", "--repo", ghRepo, "--head", branch, "--state", "all", "--limit", "100",
		"--json", "headRefName,url,state,isCrossRepository")
	if err != nil {
		return "", false, fmt.Errorf("브랜치의 PR을 확인하지 못했습니다: %w", err)
	}
	var prs []struct {
		HeadRefName       string `json:"headRefName"`
		URL               string `json:"url"`
		IsCrossRepository bool   `json:"isCrossRepository"`
	}
	if err := json.Unmarshal([]byte(out), &prs); err != nil {
		return "", false, errors.New("브랜치의 PR 목록을 해석하지 못했습니다")
	}
	for _, p := range prs {
		if !p.IsCrossRepository && p.HeadRefName == branch {
			return p.URL, true, nil
		}
	}
	return "", false, nil
}

func createPatchDraft(ctx context.Context, run Runner, dir, ghRepo, base string, req PatchRequest, plan PatchPlan, files []string) (string, error) {
	out, err := run.Run(ctx, dir, "gh", "pr", "create", "--draft", "--repo", ghRepo, "--base", base, "--head", PatchBranch(req.Day),
		"--title", PatchTitle(req.Day), "--body", PatchPRBody(req.Report, plan, files))
	if err != nil {
		return "", err
	}
	return lastLine(out), nil
}

// PatchPRBody는 자동 패치 PR 본문이다. 집계 표·패치 대상 원인 후보·변경 파일·사람 검토 체크리스트만 담는다.
func PatchPRBody(r Report, plan PatchPlan, files []string) string {
	var b strings.Builder
	b.WriteString("steward retro --patch가 로컬 CLI로 만든 자동 패치 초안입니다. 자동으로 머지하지 않으며, 아래 체크리스트를 검토한 뒤 사람이 반영 여부를 정합니다.\n\n")
	b.WriteString(aggregate(r))
	b.WriteString(causes(plan.Causes))
	b.WriteString("## 변경된 파일\n\n")
	for _, f := range files {
		fmt.Fprintf(&b, "- `%s`\n", f)
	}
	b.WriteString("\n## 사람 검토 체크리스트\n\n")
	b.WriteString("- [ ] 변경이 원인 후보의 개선 제안과 맞고, 근거보다 넓게 고치지 않았다\n")
	b.WriteString("- [ ] 반증 조건으로 효과를 확인할 방법이 있다\n")
	b.WriteString("- [ ] 동작이 바뀌는 코드 변경에는 테스트가 있고 `go test ./...`가 통과한다\n")
	b.WriteString("- [ ] 문서·문구가 저장소의 한국어 규약과 기존 스타일을 따른다\n")
	b.WriteString("- [ ] 작업 이름·로컬 경로·대화 원문·비밀값이 들어가지 않았다\n\n")
	b.WriteString("## 만든 방법\n\n")
	fmt.Fprintf(&b, "- 원인 후보의 대상 파일(과 .go 대상의 `_test.go`)만 바꿀 수 있게 하고, 바뀐 파일이 그 밖이거나 %d개를 넘거나, `.git/`·`.github/`·`go.mod`·`go.sum`이거나, 지워졌거나, 심볼릭 링크면 버렸습니다.\n", MaxPatchFiles)
	b.WriteString("- 추가된 줄에 토큰·키처럼 보이는 문자열이 있으면 버렸습니다.\n")
	b.WriteString("- Go 파일이 바뀌면 `go vet ./...`을 통과하고 검사 뒤 내용이 바뀌지 않아야 커밋해 올렸습니다. PR만 다시 만드는 경우에도 원격 브랜치의 커밋을 임시 worktree로 받아 `go vet ./...`을 다시 통과해야 만들었습니다.\n")
	return b.String()
}

// patchDiffArgs는 비밀값 검사용 diff 옵션이다. 외부 diff·textconv를 쓰지 않고 바이너리도 줄 단위로 본다.
var patchDiffArgs = []string{"--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--text", "-U0"}

// expectPatchCommit은 rev가 baseRef 계보 위의 커밋 1개이고, 커밋 메시지가 msg와 정확히 같고, 바꾼 파일이
// 1~MaxPatchFiles개이며 모두 allowed 안의 금지되지 않은 경로이고, 지운 파일 없이 모두 커밋 트리에 일반 파일(100644)로
// 있고, 추가된 줄에 비밀값이 없는지 본다. 바꾼 파일 목록(정렬됨)을 돌려준다. 조건을 벗어나면 ErrPatchRejected,
// git 실행 실패는 다른 오류다.
func expectPatchCommit(git gitFunc, dir, rev, baseRef, msg string, allowed []string) ([]string, error) {
	if err := expectOneCommitOnBase(git, dir, rev, baseRef, rejected("커밋이 기본 브랜치 위의 커밋 1개가 아닙니다")); err != nil {
		return nil, err
	}
	out, err := git(dir, "log", "-1", "--format=%B", rev)
	if err != nil {
		return nil, fmt.Errorf("커밋 메시지를 확인하지 못했습니다: %w", err)
	}
	if strings.TrimRight(out, "\n") != msg {
		return nil, rejected("커밋 메시지가 자동 패치 커밋 메시지와 다릅니다")
	}
	out, err = git(dir, "diff-tree", "--no-commit-id", "--name-status", "--no-renames", "-r", "-z", rev)
	if err != nil {
		return nil, fmt.Errorf("커밋의 변경 파일을 확인하지 못했습니다: %w", err)
	}
	changes, err := parseNameStatus(out)
	if err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return nil, rejected("커밋에 바뀐 파일이 없습니다")
	}
	if err := checkPatchFiles(changes, allowed); err != nil {
		return nil, err
	}
	files := changePaths(changes)
	out, err = git(dir, append([]string{"ls-tree", "-z", rev, "--"}, files...)...)
	if err != nil {
		return nil, fmt.Errorf("커밋의 파일 형식을 확인하지 못했습니다: %w", err)
	}
	var present []string
	for _, entry := range strings.Split(out, "\x00") {
		if entry == "" {
			continue
		}
		meta, p, ok := strings.Cut(entry, "\t")
		if !ok || !slices.Contains(files, p) || !strings.HasPrefix(meta, "100644 blob ") {
			return nil, rejected("커밋에 일반 파일이 아닌 항목(심볼릭 링크·실행 파일·하위 모듈 등)이 있습니다")
		}
		present = append(present, p)
	}
	slices.Sort(present)
	if !slices.Equal(slices.Compact(present), files) {
		return nil, rejected("커밋 트리에 없는(지워진) 파일이 있습니다")
	}
	out, err = git(dir, append([]string{"diff-tree", "-p", "--no-commit-id", "-r"}, append(slices.Clone(patchDiffArgs), rev)...)...)
	if err != nil {
		return nil, fmt.Errorf("커밋의 변경 내용을 확인하지 못했습니다: %w", err)
	}
	if err := checkNoSecrets(out); err != nil {
		return nil, err
	}
	return files, nil
}

// parseNameStatus는 `git diff-tree --name-status --no-renames -z` 출력(상태\0경로\0…)을 경로순 변경 목록으로 바꾼다.
func parseNameStatus(out string) ([]fileChange, error) {
	if out == "" {
		return nil, nil
	}
	entries := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	if len(entries)%2 != 0 {
		return nil, errors.New("커밋의 변경 파일 목록을 해석하지 못했습니다")
	}
	byPath := map[string]bool{}
	for i := 0; i < len(entries); i += 2 {
		status, p := entries[i], entries[i+1]
		if status == "" || p == "" {
			return nil, errors.New("커밋의 변경 파일 목록을 해석하지 못했습니다")
		}
		byPath[p] = byPath[p] || status[0] == 'D'
	}
	return sortedChanges(byPath), nil
}

// secretPatterns는 추가된 줄에서 찾는 비밀값 형식이다(찾은 값은 오류에 담지 않고 종류만 적는다).
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"GitHub 토큰", regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`)},
	{"GitHub 토큰", regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`)},
	{"API 키(sk-)", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{"Slack 토큰", regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{"Google API 키", regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}`)},
	{"AWS 액세스 키", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"개인 키", regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{"URL 자격 증명", regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s/@:]+:[^\s/@]+@`)},
}

// checkNoSecrets는 unified diff(-U0)의 추가된 줄(hunk 안의 + 줄)에 비밀값 형식이 있으면 거부한다.
func checkNoSecrets(diff string) error {
	inHunk := false
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case inHunk && strings.HasPrefix(line, "+"):
			for _, p := range secretPatterns {
				if p.re.MatchString(line[1:]) {
					return rejected("추가된 줄에 비밀값으로 보이는 문자열(%s)이 있습니다", p.name)
				}
			}
		}
	}
	return nil
}

// fileChange는 바뀐 파일 하나다. Deleted는 그 경로가 지워졌다는 뜻이다(이름 바꾸기의 원래 경로 포함).
type fileChange struct {
	Path    string
	Deleted bool
}

func changePaths(cs []fileChange) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Path)
	}
	return out
}

func sortedChanges(byPath map[string]bool) []fileChange {
	out := make([]fileChange, 0, len(byPath))
	for p, del := range byPath {
		out = append(out, fileChange{Path: p, Deleted: del})
	}
	slices.SortFunc(out, func(a, b fileChange) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// worktreeChanges는 `git status --porcelain -z`로 dir의 수정·추가·삭제·미추적(ignored면 무시 파일까지) 파일을
// 경로순으로 돌려준다. 이름 바꾸기·복사는 두 경로를 모두 넣고, 이름 바꾸기의 원래 경로와 D 상태는 삭제로 표시한다.
func worktreeChanges(git gitFunc, dir string, ignored bool) ([]fileChange, error) {
	args := []string{"status", "--porcelain", "-z", "--untracked-files=all"}
	if ignored {
		args = append(args, "--ignored")
	}
	out, err := git(dir, args...)
	if err != nil {
		return nil, fmt.Errorf("worktree 상태를 확인하지 못했습니다: %w", err)
	}
	return parsePorcelain(out)
}

func parsePorcelain(out string) ([]fileChange, error) {
	entries := strings.Split(out, "\x00")
	byPath := map[string]bool{}
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if e == "" {
			continue
		}
		if len(e) < 4 || e[2] != ' ' {
			return nil, errors.New("worktree 상태를 해석하지 못했습니다")
		}
		x, y := e[0], e[1]
		p := e[3:]
		byPath[p] = byPath[p] || x == 'D' || y == 'D'
		if x == 'R' || x == 'C' {
			if i++; i < len(entries) && entries[i] != "" {
				src := entries[i]
				byPath[src] = byPath[src] || x == 'R'
			}
		}
	}
	return sortedChanges(byPath), nil
}

// checkPatchFiles는 바뀐 파일 목록이 안전 규칙을 지키는지 본다: 금지 경로(.git/·.github/·go.mod·go.sum 등) 없음,
// MaxPatchFiles개 이하, 모두 allowed에 정확히 있음, 지운 파일 없음(허용 대상도 지울 수 없음).
func checkPatchFiles(changes []fileChange, allowed []string) error {
	for _, c := range changes {
		if !validRelPath(c.Path) {
			return rejected("해석할 수 없는 경로가 바뀌었습니다")
		}
		if why := forbiddenPath(c.Path); why != "" {
			return rejected("%s는 바꿀 수 없습니다(%s)", c.Path, why)
		}
	}
	if len(changes) > MaxPatchFiles {
		return rejected("바뀐 파일 %d개가 상한 %d개를 넘습니다", len(changes), MaxPatchFiles)
	}
	for _, c := range changes {
		if !slices.Contains(allowed, c.Path) {
			return rejected("%s는 허용 대상 밖입니다", c.Path)
		}
		if c.Deleted {
			return rejected("%s를 지울 수 없습니다", c.Path)
		}
	}
	return nil
}

// commonGitConfig는 dir 저장소의 공유 git 폴더(--git-common-dir) 안 config 파일 경로다.
func commonGitConfig(git gitFunc, dir string) (string, error) {
	out, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	common := strings.TrimSpace(out)
	if err != nil || !filepath.IsAbs(common) {
		return "", errors.New("원래 저장소의 git 폴더를 확인하지 못했습니다")
	}
	return filepath.Join(common, "config"), nil
}

// forbiddenPath는 어떤 원인 후보로도 바꿀 수 없는 경로면 그 이유를 돌려준다(CI 변조·의존성 추가·git 내부 차단).
func forbiddenPath(p string) string {
	parts := strings.Split(p, "/")
	for _, name := range parts {
		switch strings.ToLower(name) {
		case ".git":
			return "git 내부"
		case ".github":
			return "CI·저장소 설정"
		}
	}
	switch path.Base(p) {
	case "go.mod", "go.sum", "go.work", "go.work.sum":
		return "의존성 파일"
	}
	return ""
}

// validRelPath는 p가 깨끗한 저장소 상대 경로(절대 경로·..·빈 칸·백슬래시·제어 문자 없음)인지 본다.
func validRelPath(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.ContainsAny(p, "\\") {
		return false
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	for _, name := range strings.Split(p, "/") {
		if name == ".." || name == "." || name == "" {
			return false
		}
	}
	return true
}

// checkNoSymlinks는 바뀐 파일과 그 상위 폴더(worktree 안)를 한 단계씩 Lstat으로 보고 심볼릭 링크가 있거나, 상위가
// 폴더가 아니거나, 남아 있는 파일이 일반 파일이 아니면 거부한다. 지워진 파일은 없는 것까지만 본다.
func checkNoSymlinks(wt string, files []string) error {
	for _, f := range files {
		dir := wt
		parts := strings.Split(f, "/")
		for i, name := range parts {
			dir = filepath.Join(dir, name)
			fi, err := os.Lstat(dir)
			if errors.Is(err, fs.ErrNotExist) {
				break
			}
			if err != nil {
				return fmt.Errorf("바뀐 파일을 확인하지 못했습니다: %w", err)
			}
			if fi.Mode()&fs.ModeSymlink != 0 {
				return rejected("%s가 심볼릭 링크입니다", strings.Join(parts[:i+1], "/"))
			}
			last := i == len(parts)-1
			if !last && !fi.IsDir() || last && !fi.Mode().IsRegular() {
				return rejected("%s가 일반 파일·폴더가 아닙니다", strings.Join(parts[:i+1], "/"))
			}
		}
	}
	return nil
}

// readGitLink는 worktree의 .git(gitdir을 가리키는 일반 파일) 내용을 읽는다. 일반 파일이 아니면 오류다.
func readGitLink(wt string) (string, error) {
	p := filepath.Join(wt, ".git")
	fi, err := os.Lstat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return "", rejected("임시 worktree의 .git이 일반 파일이 아닙니다")
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("임시 worktree의 .git을 읽지 못했습니다: %w", err)
	}
	return string(bytes.TrimSpace(data)), nil
}

// planExistingTargets는 ref 트리에 일반 파일(100644)로 있는 대상만 남긴 계획과, 빠진 대상(정렬됨)을 돌려준다.
// 없거나 심볼릭 링크·실행 파일·하위 모듈·폴더인 대상은 고쳐도 커밋 검사에서 거부되므로 미리 뺀다.
func planExistingTargets(git gitFunc, dir, ref string, plan PatchPlan) (PatchPlan, []string, error) {
	if len(plan.Targets) == 0 {
		return plan, nil, nil
	}
	out, err := git(dir, append([]string{"ls-tree", "-z", ref, "--"}, plan.Targets...)...)
	if err != nil {
		return plan, nil, fmt.Errorf("대상 파일이 기본 브랜치에 있는지 확인하지 못했습니다: %w", err)
	}
	present := map[string]bool{}
	for _, entry := range strings.Split(out, "\x00") {
		meta, p, ok := strings.Cut(entry, "\t")
		if ok && strings.HasPrefix(meta, "100644 blob ") && slices.Contains(plan.Targets, p) {
			present[p] = true
		}
	}
	var missing []string
	causes := make([]Cause, 0, len(plan.Causes))
	for _, c := range plan.Causes {
		cc := c
		cc.Targets = nil
		for _, t := range c.Targets {
			if present[t] {
				cc.Targets = append(cc.Targets, t)
			} else {
				missing = append(missing, t)
			}
		}
		causes = append(causes, cc)
	}
	slices.Sort(missing)
	p := PlanPatch(causes)
	// .go 대상에서 파생된 _test.go 허용 경로도 ref 트리에 있으면 일반 파일이어야 한다. 심볼릭 링크면 CLI 편집이 링크를
	// 따라 worktree 밖을 고칠 수 있고, 실행 파일·폴더면 커밋 검사에서 거부되므로 허용 범위에서 뺀다. 없는 경로는 새
	// 테스트 파일을 만들 수 있게 남긴다.
	var derived []string
	for _, a := range p.Allowed {
		if !slices.Contains(p.Targets, a) {
			derived = append(derived, a)
		}
	}
	if len(derived) > 0 {
		out, err := git(dir, append([]string{"ls-tree", "-z", ref, "--"}, derived...)...)
		if err != nil {
			return plan, nil, fmt.Errorf("파생 테스트 파일이 기본 브랜치에 있는지 확인하지 못했습니다: %w", err)
		}
		bad := map[string]bool{}
		for _, entry := range strings.Split(out, "\x00") {
			meta, rel, ok := strings.Cut(entry, "\t")
			if ok && slices.Contains(derived, rel) && !strings.HasPrefix(meta, "100644 blob ") {
				bad[rel] = true
			}
		}
		p.Allowed = slices.DeleteFunc(p.Allowed, func(a string) bool { return bad[a] })
	}
	return p, slices.Compact(missing), nil
}

// LocalPatchTargets는 미리보기용으로, 원격에 닿지 않고 로컬의 origin/HEAD(없으면 HEAD) 트리에 일반 파일로 있는 대상만
// 남긴 계획과 빠진 대상, 확인한 ref 이름을 돌려준다. --create-pr은 받아 온 기본 브랜치로 다시 확인한다.
func LocalPatchTargets(ctx context.Context, run Runner, toplevel string, plan PatchPlan) (PatchPlan, []string, string, error) {
	git := func(dir string, args ...string) (string, error) { return run.Run(ctx, dir, "git", args...) }
	ref := "HEAD"
	if _, err := git(toplevel, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/HEAD^{commit}"); err == nil {
		ref = "origin/HEAD"
	}
	p, missing, err := planExistingTargets(git, toplevel, ref, plan)
	return p, missing, ref, err
}

// regularFileIn은 dir 안의 rel이 상위 폴더까지 심볼릭 링크 없이 일반 파일로 있는지 본다.
func regularFileIn(dir, rel string) bool {
	if fi, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return checkNoSymlinks(dir, []string{rel}) == nil
}

// 스냅샷에서 폴더를 재귀적으로 해시할 때의 상한이다. 넘으면 확인할 수 없는 것으로 보고 거부한다.
const (
	maxSnapshotDepth   = 64
	maxSnapshotEntries = 200_000
)

// snapshotRecheckTimeout은 실패·취소로 끝나는 경로에서 원래 저장소를 다시 볼 때의 상한이다.
const snapshotRecheckTimeout = 2 * time.Minute

// repoSnapshot은 CLI 실행 전후로 비교하는 원래 저장소 상태다: HEAD(커밋과 브랜치 참조), 인덱스(`git ls-files -s`)
// 해시, 추적 파일 내용 요약(하위 모듈 gitlink는 내용 대신 표시만), 작업 트리의 변경·미추적 경로(무시 파일 제외)와
// 그 내용 요약, 공유 git 설정(--git-common-dir의 config, 링크면 대상 내용까지)과 include까지 펼친 유효 설정
// (`git config --list --show-origin`), 실제 훅 폴더(`git rev-parse --git-path hooks`, core.hooksPath 반영, 링크는
// 대상 내용까지)의 항목·내용 요약.
type repoSnapshot struct {
	head      string
	index     string
	tracked   []string
	status    []fileChange
	files     []string
	config    string
	configSet string
	hooks     string
}

func takeRepoSnapshot(ctx context.Context, git gitFunc, toplevel string) (repoSnapshot, error) {
	var s repoSnapshot
	var err error
	if s.head, err = git(toplevel, "rev-parse", "HEAD", "--symbolic-full-name", "HEAD"); err != nil {
		return s, errors.New("원래 저장소의 HEAD를 확인하지 못했습니다")
	}
	index, err := git(toplevel, "ls-files", "-s", "-z")
	if err != nil {
		return s, errors.New("원래 저장소의 인덱스를 확인하지 못했습니다")
	}
	// -v는 assume-unchanged·skip-worktree 같은 인덱스 플래그를 태그로 보여 준다(-s에는 없음).
	flags, err := git(toplevel, "ls-files", "-v", "-z")
	if err != nil {
		return s, errors.New("원래 저장소의 인덱스 플래그를 확인하지 못했습니다")
	}
	sum := sha256.Sum256([]byte(index + "\x00" + flags))
	s.index = hex.EncodeToString(sum[:])
	// assume-unchanged·skip-worktree로 status에서 숨은 추적 파일의 변경도 잡도록 추적 파일 내용을 모두 요약한다.
	// 하위 모듈(gitlink, 160000)은 폴더 안 .git 오브젝트·빌드 산출물까지 읽지 않게 표시만 남긴다(하위 모듈 작업 트리
	// 변경은 git status의 변경 목록에 드러난다).
	seen := map[string]bool{}
	for _, entry := range strings.Split(index, "\x00") {
		meta, rel, ok := strings.Cut(entry, "\t")
		if !ok || rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		if err := ctx.Err(); err != nil {
			return s, err
		}
		if strings.HasPrefix(meta, "160000 ") {
			s.tracked = append(s.tracked, rel+"=gitlink")
			continue
		}
		d, err := entryDigest(filepath.Join(toplevel, filepath.FromSlash(rel)))
		if err != nil {
			return s, err
		}
		s.tracked = append(s.tracked, rel+"="+d)
	}
	if s.status, err = worktreeChanges(git, toplevel, false); err != nil {
		return s, err
	}
	for _, c := range s.status {
		d, err := entryDigest(filepath.Join(toplevel, filepath.FromSlash(c.Path)))
		if err != nil {
			return s, err
		}
		s.files = append(s.files, d)
	}
	configPath, err := commonGitConfig(git, toplevel)
	if err != nil {
		return s, err
	}
	// dotfiles처럼 config·훅이 심볼릭 링크인 구성에서도 실제 내용이 바뀌면 잡도록 링크를 따라간다.
	if s.config, err = followDigest(configPath); err != nil {
		return s, err
	}
	// include.path·includeIf로 포함된 설정 파일의 변경은 펼친 유효 설정으로 잡는다.
	list, err := git(toplevel, "config", "--list", "--show-origin", "-z")
	if err != nil {
		return s, errors.New("원래 저장소의 git 설정을 확인하지 못했습니다")
	}
	sum = sha256.Sum256([]byte(list))
	s.configSet = hex.EncodeToString(sum[:])
	// 훅은 공유 hooks 폴더와, 설정 파일에 core.hooksPath가 있으면 그 폴더도 본다(명령줄 -c 값은 이 도구가 훅을 끄려고
	// 넣은 것이라 뺀다). 링크면 대상 내용까지 본다.
	hooks := []string{filepath.Join(filepath.Dir(configPath), "hooks")}
	hooks = append(hooks, configuredHooksPaths(list, toplevel)...)
	var hd []string
	for _, h := range hooks {
		d, err := followDigest(h)
		if err != nil {
			return s, err
		}
		hd = append(hd, h+"="+d)
	}
	s.hooks = strings.Join(hd, "\x00")
	return s, nil
}

// configuredHooksPaths는 `git config --list --show-origin -z` 출력에서 설정 파일(명령줄 아님)의 core.hooksPath 값을
// 절대 경로로 돌려준다. 상대 경로는 작업 트리 루트 기준, `~/`는 홈 기준이다.
func configuredHooksPaths(list, toplevel string) []string {
	var out []string
	fields := strings.Split(list, "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		origin, kv := fields[i], fields[i+1]
		key, val, _ := strings.Cut(kv, "\n")
		if !strings.EqualFold(key, "core.hooksPath") || strings.HasPrefix(origin, "command line:") || val == "" {
			continue
		}
		switch {
		case strings.HasPrefix(val, "~/"):
			home, err := os.UserHomeDir()
			if err != nil {
				continue
			}
			val = filepath.Join(home, val[2:])
		case !filepath.IsAbs(val):
			val = filepath.Join(toplevel, val)
		}
		out = append(out, filepath.Clean(val))
	}
	return out
}

// compare는 CLI 실행 뒤 스냅샷 after가 s와 다르면 무엇이 바뀌었는지 담아 거부한다.
func (s repoSnapshot) compare(after repoSnapshot) error {
	switch {
	case s.head != after.head:
		return rejected("원래 저장소의 HEAD(커밋·브랜치)가 바뀌었습니다")
	case s.index != after.index:
		return rejected("원래 저장소의 인덱스(스테이지)가 바뀌었습니다")
	case !slices.Equal(s.tracked, after.tracked):
		return rejected("원래 저장소의 추적 파일 내용이 바뀌었습니다")
	case !slices.Equal(s.status, after.status) || !slices.Equal(s.files, after.files):
		return rejected("임시 worktree 밖(원래 저장소)의 파일이 바뀌었습니다")
	case s.config != after.config:
		return rejected("원래 저장소의 .git/config가 바뀌었습니다")
	case s.configSet != after.configSet:
		return rejected("원래 저장소의 git 설정(포함된 설정 파일 포함)이 바뀌었습니다")
	case s.hooks != after.hooks:
		return rejected("원래 저장소의 git 훅 폴더가 바뀌었습니다")
	}
	return nil
}

// entryDigest는 p 항목의 요약이다. 링크는 따라가지 않고 대상 문자열을, 일반 파일은 크기와 상관없이 내용 SHA-256을
// (스트리밍으로 읽어 메모리에 올리지 않음), 폴더는 안의 항목 이름·요약을 재귀적으로 묶은 해시를 쓴다. 없으면 "missing"이다.
// 폴더 깊이·항목 수가 상한을 넘으면 확인할 수 없으므로 ErrPatchRejected다.
func entryDigest(p string) (string, error) {
	n := 0
	return walkDigest(p, 0, &n, false)
}

// followDigest는 entryDigest와 같되 심볼릭 링크를 만나면 대상 문자열과 함께 링크가 가리키는 실제 항목의 요약까지 묶는다.
// 공유 config·훅처럼 링크로 두는 경우가 흔한 곳에 쓴다. 가리키는 대상이 없으면 "dangling"으로 둔다.
func followDigest(p string) (string, error) {
	n := 0
	return walkDigest(p, 0, &n, true)
}

func walkDigest(p string, depth int, entries *int, follow bool) (string, error) {
	if *entries++; *entries > maxSnapshotEntries {
		return "", rejected("%s 안의 항목이 %d개를 넘어 변경 여부를 확인할 수 없습니다", filepath.Base(p), maxSnapshotEntries)
	}
	fi, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist) && depth == 0:
		return "missing", nil
	case err != nil:
		return "", fmt.Errorf("%s를 확인하지 못했습니다: %w", filepath.Base(p), err)
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := os.Readlink(p)
		if err != nil {
			return "", fmt.Errorf("%s를 확인하지 못했습니다: %w", filepath.Base(p), err)
		}
		sum := sha256.Sum256([]byte(target))
		if !follow {
			return "link:" + hex.EncodeToString(sum[:]), nil
		}
		if depth >= maxSnapshotDepth {
			return "", rejected("%s의 링크 깊이가 %d를 넘어 변경 여부를 확인할 수 없습니다", filepath.Base(p), maxSnapshotDepth)
		}
		resolved, err := filepath.EvalSymlinks(p)
		if err != nil {
			return "link:" + hex.EncodeToString(sum[:]) + ":dangling", nil
		}
		d, err := walkDigest(resolved, depth+1, entries, follow)
		if err != nil {
			return "", err
		}
		return "link:" + hex.EncodeToString(sum[:]) + ":" + d, nil
	case fi.IsDir():
		if depth >= maxSnapshotDepth {
			return "", rejected("%s 안의 폴더 깊이가 %d를 넘어 변경 여부를 확인할 수 없습니다", filepath.Base(p), maxSnapshotDepth)
		}
		des, err := os.ReadDir(p)
		if err != nil {
			return "", fmt.Errorf("%s를 확인하지 못했습니다: %w", filepath.Base(p), err)
		}
		h := sha256.New()
		for _, de := range des {
			d, err := walkDigest(filepath.Join(p, de.Name()), depth+1, entries, follow)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(h, "%s\x00%s\x00", de.Name(), d)
		}
		return fmt.Sprintf("dir:%s:%s", fi.Mode(), hex.EncodeToString(h.Sum(nil))), nil
	case !fi.Mode().IsRegular():
		return "mode:" + fi.Mode().String(), nil
	}
	f, err := os.Open(p)
	if err != nil {
		return "", fmt.Errorf("%s를 읽지 못했습니다: %w", filepath.Base(p), err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", fmt.Errorf("%s를 읽지 못했습니다: %w", filepath.Base(p), err)
	}
	return fmt.Sprintf("file:%s:%s", fi.Mode(), hex.EncodeToString(h.Sum(nil))), nil
}

// contentDigests는 worktree의 바뀐 파일마다 내용 요약(크기 상한 없음)을 files 순서로 돌려준다.
func contentDigests(wt string, files []string) ([]string, error) {
	out := make([]string, 0, len(files))
	for _, f := range files {
		d, err := entryDigest(filepath.Join(wt, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, nil
}
