package e2e

import (
	"strings"
	"testing"
	"time"
)

func TestWriteTable(t *testing.T) {
	var b strings.Builder
	err := WriteTable(&b, []Row{
		{Scenario: "a", Expected: "x | y", Actual: "line1\nline2", Elapsed: 250 * time.Millisecond, Pass: true},
		{Scenario: "b", Expected: "e", Actual: "f", Elapsed: 1500 * time.Millisecond},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := "| 시나리오 | 기대 결과 | 실제 결과 | 소요 시간 | 판정 |\n" +
		"| --- | --- | --- | --- | --- |\n" +
		"| a | x \\| y | line1 line2 | 250ms | PASS |\n" +
		"| b | e | f | 1.50s | FAIL |\n"
	if b.String() != want {
		t.Fatalf("표 =\n%s\nwant\n%s", b.String(), want)
	}
}

func TestBaseEnvDropsOverriddenAndSessionVars(t *testing.T) {
	got := baseEnv([]string{"PATH=/x", "HOME=/h", "STEWARD_STATE_DIR=/s", "GIT_DIR=/g", "CLAUDECODE=1", "XDG_STATE_HOME=/x", "LANG=C", "ANTHROPIC_API_KEY=k"})
	if strings.Join(got, ",") != "LANG=C,ANTHROPIC_API_KEY=k" {
		t.Fatalf("baseEnv = %v", got)
	}
}

func TestSectionContains(t *testing.T) {
	out := "\n■ Attention (1) ──\n  ✖ state error\n\n■ Workers (active 1/3) ──\n  intact running\n\n■ CLI usage · cooldown ──\n  codex ✗ cooldown\n"
	if !sectionContains(out, "Workers", "intact") || sectionContains(out, "Attention", "intact") || !sectionContains(out, "CLI usage", "✗ cooldown") {
		t.Fatal("섹션 판정이 틀림")
	}
}
