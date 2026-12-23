package status

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

func TestRunNeedsCheck(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	run := func(code int, result string, checked bool) *state.WorkerRun {
		return &state.WorkerRun{At: at, ExitCode: code, Result: result, Checked: checked}
	}
	cases := []struct {
		name    string
		status  string
		run     *state.WorkerRun
		running bool
		want    bool
	}{
		{"기존 기록(결과 없음)", worker.StatusRunning, nil, false, false},
		{"완료 보고·종료 0", worker.StatusRunning, run(0, worker.ResultDone, false), false, false},
		{"결과 줄 없음·종료 0", worker.StatusRunning, run(0, worker.ResultMissing, false), false, true},
		{"형식 오류", worker.StatusRunning, run(0, worker.ResultInvalid, false), false, true},
		{"부분 완료", worker.StatusReviewing, run(0, worker.ResultPartial, false), false, true},
		{"막힘 보고", worker.StatusRunning, run(0, worker.ResultBlocked, false), false, true},
		{"완료 보고·비0 종료", worker.StatusRunning, run(1, worker.ResultDone, false), false, true},
		{"대화형·종료 0", worker.StatusRunning, run(0, worker.ResultUnchecked, false), false, false},
		{"대화형·비0 종료", worker.StatusRunning, run(1, worker.ResultUnchecked, false), false, false},
		{"사람이 확인함", worker.StatusRunning, run(0, worker.ResultMissing, true), false, false},
		{"다시 실행 중", worker.StatusRunning, run(0, worker.ResultMissing, false), true, false},
		{"완료 상태", worker.StatusDone, run(0, worker.ResultMissing, false), false, false},
		{"막힘 상태(막힘 항목이 이미 있음)", worker.StatusBlocked, run(0, worker.ResultBlocked, false), false, false},
	}
	for _, c := range cases {
		w := state.Worker{Slug: "job", Status: c.status, LastRun: c.run, UpdatedAt: at}
		if got := runNeedsCheck(w, c.running); got != c.want {
			t.Errorf("%s: runNeedsCheck = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRenderLastRun(t *testing.T) {
	at := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	alive := true
	s := Snapshot{GeneratedAt: at, Attention: []Attention{}, Workers: []Worker{
		workerView(state.Worker{Slug: "missing", Status: worker.StatusRunning, CLI: "codex", UpdatedAt: at, CreatedAt: at,
			LastRun: &state.WorkerRun{At: at, ExitCode: 0, Result: worker.ResultMissing}}, at, 0, nil),
		workerView(state.Worker{Slug: "ok", Status: worker.StatusRunning, CLI: "claude", UpdatedAt: at, CreatedAt: at,
			LastRun: &state.WorkerRun{At: at, ExitCode: 0, Result: worker.ResultDone, Reason: "tests\x1b[2J pass", Evidence: "go test ./... ok"}}, at, 0, nil),
		{Slug: "busy", Status: worker.StatusRunning, CLI: "claude", PID: 42, Alive: &alive,
			LastRun: &state.WorkerRun{At: at, ExitCode: 1, Result: worker.ResultMissing}},
		{Slug: "legacy", Status: worker.StatusRunning, CLI: "claude"},
	}}
	s.buildAttention(nil, at, hintInput{})
	if len(s.Attention) != 1 || s.Attention[0].Kind != AttentionRunResult || s.Attention[0].Slug != "missing" {
		t.Fatalf("확인 필요 = %+v", s.Attention)
	}
	var out bytes.Buffer
	if err := Render(&out, s, RenderOptions{Width: 200}); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	for _, want := range []string{
		"▲ check run result",
		"last run exited 0 with no result line; not treated as done",
		"last run missing: exit 0 · result no result line (check needed)",
		"last run ok: exit 0 · result done (worker-reported) — tests[2J pass · evidence: go test ./... ok",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("출력에 %q 없음:\n%s", want, got)
		}
	}
	for _, bad := range []string{"last run busy", "last run legacy", "\x1b[2J"} {
		if strings.Contains(got, bad) {
			t.Errorf("출력에 %q가 있으면 안 됨:\n%s", bad, got)
		}
	}
}

func TestEventColorRunResult(t *testing.T) {
	for detail, want := range map[string]string{
		"exit code 0":                  colorGreen,
		"exit code 0 · result done":    colorGreen,
		"exit code 0 · result missing": colorYellow,
		"exit code 0 · result blocked": colorYellow,
	} {
		if got := eventColor(state.Event{Type: state.EventWorkerRunCompleted, Detail: detail}); got != want {
			t.Errorf("%q: color %q, want %q", detail, got, want)
		}
	}
}

func TestRunResultMessageShowsEvidence(t *testing.T) {
	got := runResultMessage(state.WorkerRun{ExitCode: 0, Result: worker.ResultPartial, Reason: "api only", Remaining: "ui", Evidence: "go test ./api ok"})
	if got != "worker reported partial (exit 0): api only · remaining: ui · evidence: go test ./api ok" {
		t.Fatalf("메시지 = %q", got)
	}
}
