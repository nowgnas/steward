package review

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/worktree"
)

// TestReviewFocusRules는 위험 규칙마다 정해진 리뷰 관점이 붙고, 같은 관점은 한 번만, 정해진 순서로 나오는지 본다.
func TestReviewFocusRules(t *testing.T) {
	cases := []struct {
		name    string
		changes []worktree.FileChange
		want    []ReviewFocus
		line    string
	}{
		{"인증", []worktree.FileChange{{Path: "internal/auth/login.go", Additions: 3}, {Path: "internal/auth/login_test.go", Additions: 3}},
			[]ReviewFocus{{Key: FocusSecurity, Label: "보안", Rules: []string{RuleSensitiveAuth}}}, "보안(인증)"},
		{"hook과 결제는 보안 하나", []worktree.FileChange{{Path: "internal/hook/bash.go", Additions: 1}, {Path: "billing/pay.go", Additions: 1},
			{Path: "internal/hook/bash_test.go", Additions: 1}},
			[]ReviewFocus{{Key: FocusSecurity, Label: "보안", Rules: []string{RuleSensitivePayment, RuleSensitiveHook}}}, "보안(결제·hook)"},
		{"마이그레이션·의존성·CI", []worktree.FileChange{{Path: "db/migrations/001.sql", Additions: 1}, {Path: "go.mod", Additions: 1},
			{Path: ".github/workflows/ci.yml", Additions: 1}},
			[]ReviewFocus{{Key: FocusDesign, Label: "설계와 호환성", Rules: []string{RuleSensitiveCI, RuleSensitiveDeps, RuleSensitiveMigrate}},
				{Key: FocusTests, Label: "테스트", Rules: []string{RuleNoTestChanges}}},
			"설계와 호환성(CI·인프라·의존성 파일·마이그레이션), 테스트"},
		{"테스트 변경 없음", []worktree.FileChange{{Path: "internal/report/report.go", Additions: 2}},
			[]ReviewFocus{{Key: FocusTests, Label: "테스트", Rules: []string{RuleNoTestChanges}}}, "테스트"},
		{"세 관점", []worktree.FileChange{{Path: "internal/auth/token.go", Additions: 1}, {Path: "go.sum", Additions: 1}},
			[]ReviewFocus{{Key: FocusSecurity, Label: "보안", Rules: []string{RuleSensitiveAuth}},
				{Key: FocusDesign, Label: "설계와 호환성", Rules: []string{RuleSensitiveDeps}},
				{Key: FocusTests, Label: "테스트", Rules: []string{RuleNoTestChanges}}}, "보안(인증), 설계와 호환성(의존성 파일), 테스트"},
		{"작은 변경", []worktree.FileChange{{Path: "internal/report/report.go", Additions: 2}, {Path: "internal/report/report_test.go", Additions: 2}},
			nil, ""},
	}
	for _, c := range cases {
		r := AssessRisk(c.changes, nil)
		if !reflect.DeepEqual(r.Focus, c.want) {
			t.Errorf("%s: focus = %+v, want %+v", c.name, r.Focus, c.want)
		}
		if got := r.FocusLine(); got != c.line {
			t.Errorf("%s: FocusLine = %q, want %q", c.name, got, c.line)
		}
	}
}

// TestReviewFocusKeepsScore는 관점이 점수·등급·근거를 바꾸지 않고, 규모·저장소 패턴 규칙에는 관점이 붙지 않으며,
// 관점이 없으면 JSON에 focus가 빠지는지 본다.
func TestReviewFocusKeepsScore(t *testing.T) {
	changes := []worktree.FileChange{{Path: "docs/a.md", Additions: 900}, {Path: "docs/b.md", Additions: 1}}
	r := AssessRisk(changes, []string{"docs/**"})
	if len(r.Focus) != 0 {
		t.Fatalf("규모·저장소 패턴만 있으면 관점 없음: %+v", r.Focus)
	}
	data, _ := json.Marshal(r)
	if strings.Contains(string(data), `"focus"`) {
		t.Fatalf("관점이 없으면 focus가 빠져야 함: %s", data)
	}
	withFocus := AssessRisk([]worktree.FileChange{{Path: "internal/hook/bash.go", Additions: 1}}, nil)
	without := withFocus
	without.Focus = nil
	again := AssessRisk([]worktree.FileChange{{Path: "internal/hook/bash.go", Additions: 1}}, nil)
	again.Focus = nil
	if !reflect.DeepEqual(without, again) || withFocus.Score != 7 || withFocus.Level != RiskHigh {
		t.Fatalf("점수·등급이 바뀜: %+v", withFocus)
	}
	data, _ = json.Marshal(withFocus)
	if !strings.Contains(string(data), `"focus":[{"key":"security","label":"보안","rules":["sensitive_hook"]}`) {
		t.Fatalf("JSON focus: %s", data)
	}
}
