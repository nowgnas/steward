package session

import "strings"

// 컨텍스트 창 크기(토큰).
const (
	StandardWindow = 200_000
	LongWindow     = 1_000_000
)

// claudeWindows는 공식 문서에서 컨텍스트 창 크기를 확인한 Claude 모델이다.
// Claude 5 세대(opus-5·sonnet-5·opus-5-5·sonnet-5-5·haiku-5-5·fable-5-2)는 LongWindow(1,000,000), 그 이전 모델은 StandardWindow(200,000)다.
// 날짜 접미사(예: claude-sonnet-4-5-20250929)가 붙은 이름도 맞춘다. 여기 없는 모델은 추정하지 않는다(설정 contextWindows로 더한다).
var claudeWindows = map[string]int{
	"claude-opus-5-5":   LongWindow,
	"claude-sonnet-5-5": LongWindow,
	"claude-haiku-5-5":  LongWindow,
	"claude-fable-5-2":  LongWindow,
	"claude-opus-5":     LongWindow,
	"claude-sonnet-5":   LongWindow,
	"claude-opus-4-6":   StandardWindow,
	"claude-opus-4-5":   StandardWindow,
	"claude-opus-4-1":   StandardWindow,
	"claude-opus-4":     StandardWindow,
	"claude-sonnet-4-6": StandardWindow,
	"claude-sonnet-4-5": StandardWindow,
	"claude-sonnet-4":   StandardWindow,
	"claude-haiku-4-5":  StandardWindow,
	"claude-3-7-sonnet": StandardWindow,
	"claude-3-5-sonnet": StandardWindow,
	"claude-3-5-haiku":  StandardWindow,
	"claude-3-opus":     StandardWindow,
	"claude-3-haiku":    StandardWindow,
}

// WindowInput은 컨텍스트 창 크기를 정하는 데 쓰는 값이다.
type WindowInput struct {
	CLI string
	// Model은 기록에서 읽은 모델 이름이다.
	Model string
	// Hint는 워커 기록 등 steward가 아는 모델 이름이다(예: claude-opus-4-6[1m]). 없으면 빈 값.
	Hint string
	// Recorded는 기록에 적힌 창 크기다(codex model_context_window).
	Recorded int
	// Overrides는 설정 contextWindows다(모델 이름 정확 일치).
	Overrides map[string]int
}

// Window는 컨텍스트 창 크기를 정한다. 모르면 0이다(그때는 비율을 계산하지 않는다).
// 순서: 이름의 [1m] 접미사 → 설정 contextWindows(정확 일치) → codex 기록 값 → claude 기본 표.
// 토큰 수로 창 크기를 추정하지 않는다.
func Window(in WindowInput) int {
	names := []string{in.Model, in.Hint}
	for _, n := range names {
		if hasLongSuffix(n) {
			return LongWindow
		}
	}
	for _, n := range names {
		if w, ok := in.Overrides[n]; ok && n != "" && w > 0 {
			return w
		}
	}
	if in.CLI == "codex" && in.Recorded > 0 {
		return in.Recorded
	}
	if in.CLI != "claude" {
		return 0
	}
	for _, n := range names {
		if w := claudeTableWindow(n); w > 0 {
			return w
		}
	}
	return 0
}

func hasLongSuffix(name string) bool {
	return strings.HasSuffix(strings.ToLower(strings.TrimSpace(name)), "[1m]")
}

// claudeTableWindow는 이름이 기본 표의 모델이거나 그 모델에 날짜 접미사(-YYYYMMDD)를 붙인 것이면 창 크기를 돌려준다.
func claudeTableWindow(name string) int {
	if w, ok := claudeWindows[name]; ok {
		return w
	}
	if len(name) < 9 || name[len(name)-9] != '-' {
		return 0
	}
	for _, c := range name[len(name)-8:] {
		if c < '0' || c > '9' {
			return 0
		}
	}
	return claudeWindows[name[:len(name)-9]]
}

// Percent는 tokens/window 비율(%, 내림)이다. window가 0 이하면 false다.
func Percent(tokens, window int) (int, bool) {
	if window <= 0 {
		return 0, false
	}
	return tokens * 100 / window, true
}
