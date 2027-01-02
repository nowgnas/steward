package review

import "strings"

// 리뷰 관점(ReviewFocus.Key). 위험 규칙에 고정 문구를 붙인 안내이며 점수·등급·리뷰 게이트에는 쓰지 않는다(#131).
const (
	FocusSecurity = "security"
	FocusDesign   = "design"
	FocusTests    = "tests"
)

// ReviewFocus는 감지된 위험 규칙에 맞춰 리뷰어가 특히 볼 관점 하나다.
type ReviewFocus struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	// Rules는 이 관점을 부른 위험 규칙(RiskReason.Rule)이다. 중복 없이 근거 순서대로다.
	Rules []string `json:"rules"`
}

// focusOrder는 관점을 보여 줄 순서와 사람용 이름이다.
var focusOrder = []struct{ key, label string }{
	{FocusSecurity, "보안"},
	{FocusDesign, "설계와 호환성"},
	{FocusTests, "테스트"},
}

// ruleFocus는 위험 규칙과 리뷰 관점의 대응이다. 규모·저장소별 민감 경로 규칙은 관점을 정할 근거가 없어 대응하지 않는다.
var ruleFocus = map[string]string{
	RuleSensitiveAuth:     FocusSecurity,
	RuleSensitivePayment:  FocusSecurity,
	RuleSensitiveSecurity: FocusSecurity,
	RuleSensitiveHook:     FocusSecurity,
	RuleSensitiveMigrate:  FocusDesign,
	RuleSensitiveDeps:     FocusDesign,
	RuleSensitiveCI:       FocusDesign,
	RuleNoTestChanges:     FocusTests,
}

// reviewFocus는 근거 목록에서 리뷰 관점을 중복 없이 고른다. 대응하는 규칙이 없으면 nil이다.
func reviewFocus(reasons []RiskReason) []ReviewFocus {
	rules := map[string][]string{}
	for _, r := range reasons {
		key, ok := ruleFocus[r.Rule]
		if !ok {
			continue
		}
		dup := false
		for _, have := range rules[key] {
			dup = dup || have == r.Rule
		}
		if !dup {
			rules[key] = append(rules[key], r.Rule)
		}
	}
	var out []ReviewFocus
	for _, f := range focusOrder {
		if len(rules[f.key]) > 0 {
			out = append(out, ReviewFocus{Key: f.key, Label: f.label, Rules: rules[f.key]})
		}
	}
	return out
}

// FocusLine은 리뷰 관점을 한 줄로 쓴다. 예: "보안(인증·hook), 테스트". 관점이 없으면 빈 문자열이다.
// 테스트 관점은 근거가 하나뿐이라 괄호를 붙이지 않는다.
func (r Risk) FocusLine() string {
	parts := make([]string, 0, len(r.Focus))
	for _, f := range r.Focus {
		if f.Key == FocusTests {
			parts = append(parts, f.Label)
			continue
		}
		labels := make([]string, len(f.Rules))
		for i, rule := range f.Rules {
			labels[i] = RiskRuleLabel(rule, false)
		}
		parts = append(parts, f.Label+"("+strings.Join(labels, "·")+")")
	}
	return strings.Join(parts, ", ")
}
