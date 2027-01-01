package route

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
)

func TestRecommend(t *testing.T) {
	cases := []struct {
		task, impl string
		want       string
	}{
		{"fix", "", `{"task":"fix","cli":"codex","model":"gpt-6.1-sol","fallback":[{"cli":"claude","model":"claude-opus-5-5"}]}`},
		{"impl", "", `{"task":"impl","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}`},
		{"review", "", `{"task":"review","cli":"codex","model":"gpt-6.1-sol","fallback":[{"cli":"agy","model":"agy-run"}]}`},
		{"review", "claude", `{"task":"review","cli":"codex","model":"gpt-6.1-sol","fallback":[{"cli":"agy","model":"agy-run"}]}`},
		{"review", "agy", `{"task":"review","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}`},
		{"review", "codex", `{"task":"review","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"agy","model":"agy-run"}]}`},
		{"read", "", `{"task":"read","cli":"agy","model":"agy-run","fallback":[{"cli":"claude","model":"claude-opus-5-5"},{"cli":"codex","model":"gpt-6.1-sol"}]}`},
		{"design", "", `{"task":"design","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}`},
		{"docs", "", `{"task":"docs","cli":"claude","model":"claude-opus-5-5","fallback":[{"cli":"codex","model":"gpt-6.1-sol"}]}`},
		{"general", "", `{"task":"general","cli":"codex","model":"gpt-6.1-sol","fallback":[{"cli":"claude","model":"claude-opus-5-5"}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.task+"/"+tc.impl, func(t *testing.T) {
			r, err := Recommend(tc.task, tc.impl)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(r)
			if string(got) != tc.want {
				t.Fatalf("got  %s\nwant %s", got, tc.want)
			}
		})
	}
}

func TestRecommendErrors(t *testing.T) {
	for _, task := range []string{"", "deploy", "FIX", "review ", "doc", "Docs"} {
		if _, err := Recommend(task, ""); !errors.Is(err, ErrUnknownTask) {
			t.Errorf("task %q: err = %v", task, err)
		}
	}
	const wantList = "(가능한 값: fix, impl, design, review, read, docs, general)"
	if _, err := Recommend("deploy", ""); err == nil || !strings.Contains(err.Error(), wantList) {
		t.Errorf("모르는 작업 오류에 유형 목록 %q 없음: %v", wantList, err)
	}
	if _, err := Recommend("review", "gemini"); !errors.Is(err, ErrUnknownCLI) {
		t.Errorf("모르는 --impl: err = %v", err)
	}
	for _, task := range []string{"fix", "impl", "design", "read", "docs", "general"} {
		if _, err := Recommend(task, CLICodex); !errors.Is(err, ErrImplNotApplicable) {
			t.Errorf("%s에 --impl: err = %v", task, err)
		}
	}
}

func TestReviewUsesDifferentFamily(t *testing.T) {
	for _, impl := range []string{CLIClaude, CLICodex, CLIAgy} {
		r, err := Recommend("review", impl)
		if err != nil {
			t.Fatal(err)
		}
		if r.CLI == impl {
			t.Errorf("구현 %s의 리뷰가 같은 계열 %s로 배정됨", impl, r.CLI)
		}
		for _, fb := range r.Fallback {
			if fb.CLI == impl {
				t.Errorf("구현 %s의 리뷰 폴백에 같은 계열이 있음", impl)
			}
		}
	}
}

// TestModelsStayDefault는 배정표가 기본 모델만 쓰는지 확인한다(상위 티어는 사용자가 요청할 때만 쓴다).
func TestModelsStayDefault(t *testing.T) {
	// 상수가 바뀌어도 잡도록 기대값은 상수 대신 문자열로 적는다.
	allowed := map[string]bool{"claude-opus-5-5": true, "gpt-6.1-sol": true, "agy-run": true}
	for _, r := range rules {
		for _, c := range append([]Choice{r.Primary}, r.Fallback...) {
			if !allowed[c.Model] {
				t.Errorf("%s: 기본 모델이 아닌 %s", r.Task, c.Model)
			}
		}
	}
}

func TestFormatText(t *testing.T) {
	r, _ := Recommend("read", "")
	got := FormatText(r)
	for _, want := range []string{"작업: read (대용량 읽기·조사)", "추천: agy (agy-run)", "1. claude (claude-opus-5-5)", "2. codex (gpt-6.1-sol)"} {
		if !strings.Contains(got, want) {
			t.Errorf("출력에 %q 없음:\n%s", want, got)
		}
	}
}

func TestRoutingMarkdownMatchesTable(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "routing.md"))
	if err != nil {
		t.Fatal(err)
	}
	const begin, end = "<!-- route-table:begin -->\n", "<!-- route-table:end -->"
	s := string(data)
	i := strings.Index(s, begin)
	j := strings.Index(s, end)
	if i < 0 || j < i {
		t.Fatal("routing.md에 route-table 표시가 없습니다")
	}
	got := s[i+len(begin) : j]
	if want := MarkdownTable(); got != want {
		t.Fatalf("routing.md 배정표가 코드와 다릅니다. `steward route --table --markdown` 출력으로 바꿔 주세요.\n--- routing.md\n%s\n--- 코드\n%s", got, want)
	}
}

// TestDefaultModelsInGrades는 배정표의 claude·codex 기본 모델이 review 등급표 기본값에 있는지 확인한다
// (없으면 기본 추천대로 맡긴 작업의 review check가 판단 불가가 된다).
func TestDefaultModelsInGrades(t *testing.T) {
	names := map[string]bool{}
	for _, g := range config.DefaultModelGrades() {
		names[g.Name] = true
	}
	for _, m := range []string{ModelClaude, ModelCodex} {
		if !names[m] {
			t.Errorf("등급표 기본값에 %s가 없습니다", m)
		}
	}
}

func TestDefaultModel(t *testing.T) {
	if c, ok := DefaultModel(CLICodex, nil); !ok || c.Model != "gpt-6.1-sol" || c.ModelSource != ModelSourceDefault {
		t.Fatalf("codex 기본: %+v %v", c, ok)
	}
	if c, _ := DefaultModel(CLIClaude, map[string]string{CLIClaude: "claude-sonnet-5-5"}); c.Model != "claude-sonnet-5-5" || c.ModelSource != ModelSourceConfig {
		t.Fatalf("설정 덮어쓰기: %+v", c)
	}
	if _, ok := DefaultModel("gemini", nil); ok {
		t.Fatal("모르는 CLI는 false여야 함")
	}
}

func TestTextTableCoversAllTasks(t *testing.T) {
	out := TextTable()
	for _, task := range Tasks() {
		if !strings.Contains(out, task) {
			t.Errorf("표에 %s 없음", task)
		}
	}
}
