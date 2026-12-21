package route

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

var t0 = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC) // 14:00 KST

func lim(cli string, until time.Time) state.Limit { return state.Limit{CLI: cli, Until: until} }

func TestApplyReport(t *testing.T) {
	later := t0.Add(2 * time.Hour)
	cases := []struct {
		name    string
		cur     []state.Limit
		cli     string
		status  string
		reset   time.Time
		want    []state.Limit // CLI·Until만 비교
		wantErr error
	}{
		{name: "limited 리셋 없음 → 기본 쿨다운", cli: "claude", status: StatusLimited,
			want: []state.Limit{lim("claude", t0.Add(DefaultCooldown))}},
		{name: "limited 리셋 시각 사용", cli: "claude", status: StatusLimited, reset: later,
			want: []state.Limit{lim("claude", later)}},
		{name: "이미 지난 리셋 → 기본 쿨다운", cli: "codex", status: StatusLimited, reset: t0.Add(-time.Minute),
			want: []state.Limit{lim("codex", t0.Add(DefaultCooldown))}},
		{name: "재기록은 늦은 쪽 유지(기존이 늦음)", cur: []state.Limit{lim("claude", later)}, cli: "claude", status: StatusLimited,
			want: []state.Limit{lim("claude", later)}},
		{name: "재기록은 늦은 쪽 유지(새것이 늦음)", cur: []state.Limit{lim("claude", t0.Add(time.Minute))}, cli: "claude", status: StatusLimited, reset: later,
			want: []state.Limit{lim("claude", later)}},
		{name: "ok는 해제", cur: []state.Limit{lim("claude", later), lim("agy", later)}, cli: "claude", status: StatusOK,
			want: []state.Limit{lim("agy", later)}},
		{name: "지난 기록은 쓰기에서 정리", cur: []state.Limit{lim("agy", t0), lim("codex", t0.Add(-time.Hour))}, cli: "claude", status: StatusOK,
			want: []state.Limit{}},
		{name: "모르는 CLI", cli: "gemini", status: StatusOK, wantErr: ErrUnknownCLI},
		{name: "모르는 상태", cli: "claude", status: "busy", wantErr: ErrUnknownStatus},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, err := ApplyReport(tc.cur, tc.cli, tc.status, tc.reset, t0, DefaultCooldown)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("기록 = %+v, want %+v", got, tc.want)
			}
			byCLI := map[string]time.Time{}
			for _, l := range got {
				byCLI[l.CLI] = l.Until
			}
			for _, w := range tc.want {
				if !byCLI[w.CLI].Equal(w.Until) {
					t.Fatalf("%s until = %v, want %v", w.CLI, byCLI[w.CLI], w.Until)
				}
			}
		})
	}
}

func TestApplyReportStoresUTC(t *testing.T) {
	reset := time.Date(2026, 12, 21, 16, 10, 0, 0, KST)
	got, until, err := ApplyReport(nil, "claude", StatusLimited, reset, t0, DefaultCooldown)
	if err != nil {
		t.Fatal(err)
	}
	if until.Location() != time.UTC || got[0].Until.Location() != time.UTC || got[0].RecordedAt.Location() != time.UTC {
		t.Fatalf("UTC로 저장해야 함: %v", got[0])
	}
	if !until.Equal(reset) {
		t.Fatalf("until = %v, want %v", until, reset)
	}
}

func TestLive(t *testing.T) {
	soon, later := t0.Add(10*time.Minute), t0.Add(time.Hour)
	cases := []struct {
		name       string
		task, impl string
		limits     []state.Limit
		wantCLI    string
		wantCode   string
		wantFB     []string
		wantSkip   []string
	}{
		{name: "쿨다운 없음", task: "impl", wantCLI: "claude", wantCode: ReasonPrimary, wantFB: []string{"codex"}, wantSkip: []string{}},
		{name: "기본 쿨다운 → 폴백", task: "impl", limits: []state.Limit{lim("claude", later)},
			wantCLI: "codex", wantCode: ReasonCooldown, wantFB: []string{}, wantSkip: []string{"claude"}},
		{name: "만료된 쿨다운은 무시", task: "impl", limits: []state.Limit{lim("claude", t0)},
			wantCLI: "claude", wantCode: ReasonPrimary, wantFB: []string{"codex"}, wantSkip: []string{}},
		{name: "폴백만 쿨다운", task: "read", limits: []state.Limit{lim("claude", later)},
			wantCLI: "agy", wantCode: ReasonPrimary, wantFB: []string{"codex"}, wantSkip: []string{"claude"}},
		{name: "read 앞 둘 쿨다운", task: "read", limits: []state.Limit{lim("agy", soon), lim("claude", later)},
			wantCLI: "codex", wantCode: ReasonCooldown, wantFB: []string{}, wantSkip: []string{"agy", "claude"}},
		{name: "review impl codex", task: "review", impl: "codex", limits: []state.Limit{lim("claude", later)},
			wantCLI: "agy", wantCode: ReasonCooldown, wantFB: []string{}, wantSkip: []string{"claude"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Live(tc.task, tc.impl, tc.limits, nil, t0)
			if err != nil {
				t.Fatal(err)
			}
			if r.CLI != tc.wantCLI || r.ReasonCode != tc.wantCode {
				t.Fatalf("cli=%s code=%s, want %s %s (reason %q)", r.CLI, r.ReasonCode, tc.wantCLI, tc.wantCode, r.Reason)
			}
			if got := cliNames(r.Fallback); strings.Join(got, ",") != strings.Join(tc.wantFB, ",") {
				t.Fatalf("fallback = %v, want %v", got, tc.wantFB)
			}
			var skip []string
			for _, s := range r.Skipped {
				skip = append(skip, s.CLI)
			}
			if strings.Join(skip, ",") != strings.Join(tc.wantSkip, ",") {
				t.Fatalf("skipped = %v, want %v", skip, tc.wantSkip)
			}
			if r.AvailableAt != nil {
				t.Fatal("고른 CLI가 있으면 availableAt은 비어야 함")
			}
		})
	}
}

func cliNames(cs []LiveChoice) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, c.CLI)
	}
	return out
}

func TestLiveReasonMentionsKST(t *testing.T) {
	r, err := Live("impl", "", []state.Limit{lim("claude", time.Date(2026, 12, 21, 5, 10, 0, 0, time.UTC))}, nil, t0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Reason, "claude 쿨다운(리셋 2026-12-21 14:10 KST)") {
		t.Fatalf("reason = %q", r.Reason)
	}
}

func TestLiveAllCooldown(t *testing.T) {
	soon, later := t0.Add(10*time.Minute), t0.Add(time.Hour)
	r, err := Live("impl", "", []state.Limit{lim("claude", later), lim("codex", soon), lim("agy", t0.Add(time.Minute))}, nil, t0)
	if !errors.Is(err, ErrAllCooldown) {
		t.Fatalf("err = %v", err)
	}
	// impl 후보는 claude·codex뿐이라 agy(더 빨리 풀림)는 가장 빠른 해제 시각에 들어가면 안 된다.
	if r.ReasonCode != ReasonAllCooldown || r.AvailableAt == nil || !r.AvailableAt.Equal(soon) {
		t.Fatalf("결과 = %+v", r)
	}
	if r.CLI != "" || len(r.Skipped) != 2 {
		t.Fatalf("결과 = %+v", r)
	}
}

func TestLiveModelOverride(t *testing.T) {
	r, err := Live("impl", "", nil, map[string]string{"codex": "gpt-x"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != ModelClaude || r.ModelSource != ModelSourceDefault {
		t.Fatalf("기본 모델 = %s/%s", r.Model, r.ModelSource)
	}
	if fb := r.Fallback[0]; fb.Model != "gpt-x" || fb.ModelSource != ModelSourceConfig {
		t.Fatalf("폴백 모델 = %+v", fb)
	}
	for _, bad := range []map[string]string{{"gemini": "x"}, {"claude": " "}} {
		if _, err := Live("impl", "", nil, bad, t0); !errors.Is(err, ErrInvalidModels) {
			t.Fatalf("%v: err = %v", bad, err)
		}
	}
}

func TestLiveUsageErrorsPassThrough(t *testing.T) {
	if _, err := Live("deploy", "", nil, nil, t0); !errors.Is(err, ErrUnknownTask) {
		t.Fatalf("err = %v", err)
	}
	if _, err := Live("impl", "codex", nil, nil, t0); !errors.Is(err, ErrImplNotApplicable) {
		t.Fatalf("err = %v", err)
	}
}
