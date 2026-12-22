package review

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

var t0 = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)

func table() *Table {
	return NewTable(append(config.DefaultModelGrades(), config.ModelGrade{Name: "agy-pro", Vendor: "google", Tier: 2}))
}

func record(t *testing.T, cur []state.Review, slug, cli, model string) []state.Review {
	t.Helper()
	next, _, err := Record(cur, slug, cli, model, false, table(), t0)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestRecordNormalizesAndAccumulates(t *testing.T) {
	cur := record(t, nil, "job", "claude", "Opus")
	cur = record(t, cur, "job", "claude", "claude-opus-5-5") // alias와 같은 모델 → 중복 아님
	cur = record(t, cur, "job", "codex", "gpt-6-sol")        // 폴백 → 누적
	if len(cur) != 1 || len(cur[0].Impl) != 2 || cur[0].Impl[0].Model != "claude-opus-5-5" {
		t.Fatalf("기록 = %+v", cur)
	}
	next, r, err := Record(cur, "job", "claude", "sonnet", true, table(), t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(next) != 2 || !next[0].Archived || next[0].ArchivedAt == nil || r.Archived || len(r.Impl) != 1 {
		t.Fatalf("--new는 이전 기록 보관: %+v", next)
	}
	if _, _, err := Record(nil, "x", "gemini", "m", false, table(), t0); err == nil {
		t.Fatal("모르는 CLI는 거부")
	}
	if _, _, err := Record(nil, "x", "claude", " ", false, table(), t0); !errors.Is(err, ErrEmptyModel) {
		t.Fatalf("빈 모델: %v", err)
	}
	if _, r, _ := Record(nil, "x", "agy", "agy-run", false, table(), t0); r.Impl[0].Model != "agy-run" {
		t.Fatalf("표에 없는 모델도 기록은 함: %+v", r)
	}
}

func TestCheck(t *testing.T) {
	cases := []struct {
		name     string
		impl     [][2]string // cli, model
		cli      string
		model    string
		verdict  string
		reasonIn string
	}{
		{"다른 계열 동급", [][2]string{{"claude", "claude-opus-5-5"}}, "codex", "gpt-6-sol", VerdictPass, "등급(3)"},
		{"다른 계열 상위", [][2]string{{"agy", "agy-pro"}}, "claude", "opus", VerdictPass, ""},
		{"같은 계열", [][2]string{{"claude", "claude-sonnet-5-5"}}, "claude", "claude-opus-5-5", VerdictFail, "같은 계열"},
		{"등급 미달", [][2]string{{"codex", "gpt-6-sol"}}, "claude", "sonnet", VerdictFail, "보다 낮습니다"},
		{"폴백 포함 최고 등급 기준", [][2]string{{"agy", "agy-pro"}, {"codex", "gpt-6-sol"}}, "claude", "sonnet", VerdictFail, "gpt-6-sol(등급 3)"},
		{"폴백 중 같은 계열", [][2]string{{"claude", "claude-haiku-5-5"}, {"codex", "gpt-6-sol"}}, "claude", "opus", VerdictFail, "같은 계열"},
		{"리뷰 모델 모름", [][2]string{{"claude", "opus"}}, "agy", "agy-run", VerdictUnknown, "agy-run"},
		{"cursor 구현·codex 리뷰", [][2]string{{"cursor", "claude-opus-5-5-high-fast"}}, "codex", "gpt-6.1-sol", VerdictPass, ""},
		{"cursor 안에서 같은 계열", [][2]string{{"cursor", "claude-opus-5-5-high"}}, "cursor", "claude-sonnet-5-5-max", VerdictFail, "같은 계열"},
		{"cursor 안에서 다른 계열", [][2]string{{"claude", "opus"}}, "cursor", "gpt-6.2-sol-xhigh-fast", VerdictPass, ""},
		{"cursor auto는 판단 불가", [][2]string{{"claude", "opus"}}, "cursor", "auto", VerdictUnknown, "auto"},
		{"구현 모델 모름", [][2]string{{"agy", "agy-run"}}, "claude", "opus", VerdictUnknown, "modelGrades"},
		{"모름보다 확실한 위반 우선", [][2]string{{"agy", "agy-run"}, {"claude", "haiku"}}, "claude", "opus", VerdictFail, "같은 계열"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var cur []state.Review
			for _, im := range tc.impl {
				cur = record(t, cur, "job", im[0], im[1])
			}
			res, err := Check(cur, "job", tc.cli, tc.model, table())
			if err != nil {
				t.Fatal(err)
			}
			if res.Verdict != tc.verdict || !strings.Contains(strings.Join(res.Reasons, "\n"), tc.reasonIn) {
				t.Fatalf("판정 = %s %v", res.Verdict, res.Reasons)
			}
		})
	}
}

func TestCheckNoRecordAndArchived(t *testing.T) {
	if _, err := Check(nil, "job", "codex", "gpt-6-sol", table()); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("기록 없음: %v", err)
	}
	cur := record(t, nil, "job", "claude", "opus")
	cur[0].Archived = true
	if _, err := Check(cur, "job", "codex", "gpt-6-sol", table()); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("보관된 기록만 있으면 기록 없음: %v", err)
	}
}

func TestConcurrentRecord(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs <- state.Open(dir).UpdateReviews(func(cur []state.Review) ([]state.Review, error) {
				next, _, err := Record(cur, "job", "claude", fmt.Sprintf("m%02d", i), false, table(), t0)
				return next, err
			})
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got, err := state.Open(dir).ListReviews()
	if err != nil || len(got) != 1 || len(got[0].Impl) != 20 {
		t.Fatalf("동시 기록 유실: %+v %v", got, err)
	}
}

func TestLookupVariants(t *testing.T) {
	tb := table()
	for model, want := range map[string]string{
		"claude-opus-5-5-high":                    "claude-opus-5-5",
		"claude-opus-5-5-max-fast":                "claude-opus-5-5",
		"claude-haiku-5-5-thinking-low":           "claude-haiku-5-5",
		"CLAUDE-SONNET-5-5-XHIGH":                 "claude-sonnet-5-5",
		"gpt-6.2-sol-xhigh-fast":                  "gpt-6.2-sol",
		"gpt-6.1-sol-none":                        "gpt-6.1-sol",
		"claude-opus-5-5[context=1m,effort=high]": "claude-opus-5-5",
	} {
		if g, ok := tb.Lookup(model); !ok || g.Name != want {
			t.Errorf("Lookup(%q) = %q %v, want %q", model, g.Name, ok, want)
		}
	}
	for _, model := range []string{"auto", "gemini-4-neon-high", "high", "-high", "composer-2.5-fast", "gpt-6.1-terra-high"} {
		if g, ok := tb.Lookup(model); ok {
			t.Errorf("Lookup(%q)는 모르는 모델이어야 함: %+v", model, g)
		}
	}
}
