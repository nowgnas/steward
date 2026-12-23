package status

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/handoff"
)

func TestRenderHandoff(t *testing.T) {
	at := time.Date(2026, 12, 23, 3, 0, 0, 0, time.UTC)
	s := Snapshot{GeneratedAt: at, Attention: []Attention{}, Workers: []Worker{}, Handoff: &handoff.Report{Exists: true, Findings: []handoff.Finding{
		{Kind: handoff.KindSupersededRef, Severity: handoff.SeverityConflict, Item: "R1", Message: "R1 still follows D1, which D2 replaced"},
		{Kind: handoff.KindStale, Severity: handoff.SeverityWarn, Message: "old"},
		{Kind: handoff.KindOldQuestion, Severity: handoff.SeverityWarn, Item: "Q1", Message: "q"},
		{Kind: handoff.KindOldQuestion, Severity: handoff.SeverityWarn, Item: "Q2", Message: "q"},
	}}}
	s.buildAttention(nil, at, hintInput{})
	if len(s.Attention) != 1 || s.Attention[0].Kind != AttentionHandoff {
		t.Fatalf("attention = %+v", s.Attention)
	}
	var out bytes.Buffer
	if err := Render(&out, s, RenderOptions{Width: 200}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"✖ handoff conflict", "handoff: R1 still follows D1, which D2 replaced", "steward handoff check",
		"Handoff note: stale, old_question — details: steward handoff check"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("출력에 %q 없음:\n%s", want, out.String())
		}
	}
}
