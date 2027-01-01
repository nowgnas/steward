// Package route는 작업 유형별 CLI·모델 정적 배정표다. routing.md 표의 단일 출처다.
package route

import (
	"errors"
	"fmt"
	"strings"

	"github.com/nowgnas/steward/internal/config"
)

// CLI 이름과 기본 모델.
const (
	CLIClaude = config.CLIClaude
	CLICodex  = config.CLICodex
	CLIAgy    = config.CLIAgy
	CLICursor = config.CLICursor

	// ModelCodex는 ChatGPT 계정 codex에서도 쓸 수 있는 모델이다(gpt-6-sol은 ChatGPT 계정에서 미지원).
	ModelClaude = "claude-opus-5-5"
	ModelCodex  = "gpt-6.1-sol"
	ModelAgy    = "agy-run"
	// ModelCursor는 Cursor 워커의 기본 모델이다. Cursor는 여러 계열 모델을 고를 수 있어 배정표(rules)에는
	// 넣지 않고 명시적으로 고를 때만 쓴다. 계열 판단은 review check가 모델 이름으로 한다.
	ModelCursor = "claude-opus-5-5-high"
)

// ErrUnknownTask는 모르는 작업 유형이다(사용법 오류).
var ErrUnknownTask = errors.New("알 수 없는 작업 유형")

// ErrImplNotApplicable은 review가 아닌 작업에 --impl을 준 경우다(사용법 오류).
var ErrImplNotApplicable = errors.New("--impl은 review 작업에서만 씁니다")

// ErrUnknownCLI는 --impl에 모르는 CLI를 준 경우다(사용법 오류).
var ErrUnknownCLI = errors.New("알 수 없는 CLI")

// Choice는 CLI 하나와 그 모델이다.
type Choice struct {
	CLI   string `json:"cli"`
	Model string `json:"model"`
}

func (c Choice) String() string { return fmt.Sprintf("%s (%s)", c.CLI, c.Model) }

// Recommendation은 `steward route --json` 출력 형식이다.
type Recommendation struct {
	Task     string   `json:"task"`
	CLI      string   `json:"cli"`
	Model    string   `json:"model"`
	Fallback []Choice `json:"fallback"`
}

var (
	claude = Choice{CLIClaude, ModelClaude}
	codex  = Choice{CLICodex, ModelCodex}
	agy    = Choice{CLIAgy, ModelAgy}
)

// Rule은 배정표의 한 줄이다.
type Rule struct {
	Task        string
	Label       string
	Condition   string
	Primary     Choice
	Fallback    []Choice
	impl        string // review에서 이 규칙이 적용되는 구현 CLI. 빈 값은 기본 규칙
	description string
}

var rules = []Rule{
	{Task: "fix", Label: "단순 수정", Primary: codex, Fallback: []Choice{claude}, description: "작은 버그 수정·설정 변경"},
	{Task: "impl", Label: "구현", Primary: claude, Fallback: []Choice{codex}, description: "기능 구현·리팩토링"},
	{Task: "design", Label: "설계", Primary: claude, Fallback: []Choice{codex}, description: "설계안·스펙·설계 문서 작성"},
	{Task: "review", Label: "리뷰", Condition: "구현 claude 또는 미지정", Primary: codex, Fallback: []Choice{agy}, description: "구현과 다른 계열의 동급 이상 모델"},
	{Task: "review", Label: "리뷰", Condition: "구현 codex (`--impl codex`)", Primary: claude, Fallback: []Choice{agy}, impl: CLICodex, description: "구현과 다른 계열의 동급 이상 모델"},
	{Task: "review", Label: "리뷰", Condition: "구현 agy (`--impl agy`)", Primary: claude, Fallback: []Choice{codex}, impl: CLIAgy, description: "구현과 다른 계열의 동급 이상 모델"},
	{Task: "read", Label: "대용량 읽기·조사", Primary: agy, Fallback: []Choice{claude, codex}, description: "큰 코드베이스·문서 읽기와 조사"},
	// docs는 긴 한국어 산문의 문체·구성을 다듬는 일이라 글쓰기에 강한 claude를 기본으로 둔다.
	{Task: "docs", Label: "문서 작성", Primary: claude, Fallback: []Choice{codex}, description: "저장소 문서·README·가이드 작성·수정"},
	// general은 정리·설정 점검 같은 짧은 잡무라 fix와 같이 codex를 기본으로 둔다.
	{Task: "general", Label: "일반 작업", Primary: codex, Fallback: []Choice{claude}, description: "설계·구현·문서·조사가 아닌 정리·설정 점검·잡무"},
}

// Tasks는 지원하는 작업 유형 목록이다.
func Tasks() []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rules {
		if !seen[r.Task] {
			seen[r.Task] = true
			out = append(out, r.Task)
		}
	}
	return out
}

// KnownCLIs는 --impl에 쓸 수 있는 CLI 목록이다.
func KnownCLIs() []string { return config.KnownCLIs() }

// Recommend는 작업 유형(task)과 구현 CLI(impl, review에서만 쓰며 비어도 됨)로 추천을 정한다.
func Recommend(task, impl string) (Recommendation, error) {
	if impl != "" && !config.IsKnownCLI(impl) {
		return Recommendation{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownCLI, impl, strings.Join(KnownCLIs(), ", "))
	}
	var match *Rule
	for i := range rules {
		r := &rules[i]
		if r.Task != task {
			continue
		}
		if r.impl != "" && r.impl == impl {
			match = r
			break
		}
		if r.impl == "" && match == nil {
			match = r
		}
	}
	if match == nil {
		return Recommendation{}, fmt.Errorf("%w: %q (가능한 값: %s)", ErrUnknownTask, task, strings.Join(Tasks(), ", "))
	}
	if impl != "" && task != "review" {
		return Recommendation{}, fmt.Errorf("%w: --task %s --impl %s", ErrImplNotApplicable, task, impl)
	}
	return Recommendation{
		Task:     match.Task,
		CLI:      match.Primary.CLI,
		Model:    match.Primary.Model,
		Fallback: append([]Choice(nil), match.Fallback...),
	}, nil
}

// Label은 작업 유형의 한국어 이름이다.
func Label(task string) string {
	for _, r := range rules {
		if r.Task == task {
			return r.Label
		}
	}
	return task
}

// FormatText는 사람이 읽는 추천 출력이다.
func FormatText(r Recommendation) string {
	var b strings.Builder
	fmt.Fprintf(&b, "작업: %s (%s)\n", r.Task, Label(r.Task))
	fmt.Fprintf(&b, "추천: %s\n", Choice{r.CLI, r.Model})
	if len(r.Fallback) == 0 {
		b.WriteString("폴백: 없음\n")
		return b.String()
	}
	b.WriteString("폴백:")
	for i, c := range r.Fallback {
		fmt.Fprintf(&b, " %d. %s", i+1, c)
	}
	b.WriteString("\n")
	return b.String()
}

func fallbackText(fb []Choice) string {
	parts := make([]string, len(fb))
	for i, c := range fb {
		parts[i] = fmt.Sprintf("`%s` (`%s`)", c.CLI, c.Model)
	}
	return strings.Join(parts, " → ")
}

// MarkdownTable은 routing.md에 들어가는 배정표다. routing.md는 이 출력과 같아야 한다(테스트로 확인).
func MarkdownTable() string {
	var b strings.Builder
	b.WriteString("| 작업 (`--task`) | 설명 | 조건 | 기본 CLI | 기본 모델 | 폴백 순서 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, r := range rules {
		cond := r.Condition
		if cond == "" {
			cond = "-"
		}
		fmt.Fprintf(&b, "| `%s` %s | %s | %s | `%s` | `%s` | %s |\n",
			r.Task, r.Label, r.description, cond, r.Primary.CLI, r.Primary.Model, fallbackText(r.Fallback))
	}
	return b.String()
}

// TextTable은 터미널용 배정표다.
func TextTable() string {
	var b strings.Builder
	for _, r := range rules {
		cond := ""
		if r.Condition != "" {
			cond = " [" + strings.ReplaceAll(r.Condition, "`", "") + "]"
		}
		fb := make([]string, len(r.Fallback))
		for i, c := range r.Fallback {
			fb[i] = c.String()
		}
		fmt.Fprintf(&b, "%-7s %s%s\n  추천: %s\n  폴백: %s\n", r.Task, r.Label, cond, r.Primary, strings.Join(fb, " → "))
	}
	return b.String()
}
