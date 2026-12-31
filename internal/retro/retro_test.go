package retro

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

const repoA = "github.com/me/proj"

var t0 = time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

func ev(min int, typ, slug string, f func(*state.Event)) state.Event {
	e := state.Event{Version: 1, At: at(min), Type: typ, Slug: slug, Repo: repoA}
	if f != nil {
		f(&e)
	}
	return e
}

func withStatus(s string) func(*state.Event) { return func(e *state.Event) { e.Status = s } }
func withKind(k string) func(*state.Event)   { return func(e *state.Event) { e.Kind = k } }
func withDetail(d string) func(*state.Event) { return func(e *state.Event) { e.Detail = d } }

// TestClassify는 이벤트 한 줄(또는 앞선 상태 이벤트와 함께)이 어떤 신호로 분류되는지와 제외 규칙을 표로 본다.
func TestClassify(t *testing.T) {
	added := ev(0, state.EventWorkerAdded, "job", withStatus("running"))
	cases := []struct {
		name   string
		events []state.Event
		want   string // "confidence/kind/source/category", 없으면 ""
	}{
		{"feedback redo", []state.Event{ev(10, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "redo"; e.Detail = "category spec" })}, "explicit/redo/user_feedback/spec"},
		{"feedback reject", []state.Event{ev(10, state.EventUserFeedback, "job", withKind("reject"))}, "explicit/reject/user_feedback/"},
		{"feedback wrong", []state.Event{ev(10, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "wrong"; e.Detail = "category verify" })}, "explicit/wrong/user_feedback/verify"},
		{"feedback 모르는 카테고리는 버림", []state.Event{ev(10, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "wrong"; e.Detail = "category /home/me/secret" })}, "explicit/wrong/user_feedback/"},
		{"feedback 모르는 kind", []state.Event{ev(10, state.EventUserFeedback, "job", withKind("meh"))}, ""},
		{"review → running", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("review")), ev(10, state.EventWorkerUpdated, "job", withStatus("running"))}, "inferred/redo/worker_rework/"},
		{"reviewing → running", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("reviewing")), ev(10, state.EventWorkerUpdated, "job", withStatus("running"))}, "inferred/redo/worker_rework/"},
		{"done → running", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("done")), ev(10, state.EventWorkerUpdated, "job", withStatus("running"))}, "inferred/redo/worker_rework/"},
		{"blocked → running은 재작업 아님", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("blocked")), ev(10, state.EventWorkerUpdated, "job", withStatus("running"))}, ""},
		{"intervene fix", []state.Event{ev(10, state.EventWorkerIntervened, "job", withKind("fix"))}, "inferred/wrong/intervene_fix/"},
		{"intervene rerun", []state.Event{ev(10, state.EventWorkerIntervened, "job", withKind("rerun"))}, "inferred/wrong/intervene_rerun/"},
		{"intervene test는 제외", []state.Event{ev(10, state.EventWorkerIntervened, "job", withKind("test"))}, ""},
		{"review_saved must fix 2", []state.Event{ev(10, state.EventReviewSaved, "job", withDetail("must fix 2 · improve 1"))}, "inferred/wrong/review_must_fix/"},
		{"review_saved must fix 0은 제외", []state.Event{ev(10, state.EventReviewSaved, "job", withDetail("must fix 0 · improve 3"))}, ""},
		{"review_failed 제외", []state.Event{ev(10, state.EventReviewFailed, "job", withDetail("review model x"))}, ""},
		{"review_dismissed 제외", []state.Event{ev(10, state.EventReviewDismissed, "job", withDetail("사유"))}, ""},
		{"cli_limited 제외", []state.Event{ev(10, state.EventCLILimited, "", func(e *state.Event) { e.CLI = "claude" })}, ""},
		{"시작 실패 제외", []state.Event{ev(10, state.EventWorkerRunFailed, "job", withDetail("start failed"))}, ""},
		{"review record --new면 직전 재작업 전이 제외", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("done")),
			ev(10, state.EventWorkerUpdated, "job", withStatus("running")), ev(11, state.EventReviewRecorded, "job", withKind("new"))}, ""},
		{"review record(--new 아님)는 재작업 유지", []state.Event{added, ev(5, state.EventWorkerUpdated, "job", withStatus("done")),
			ev(10, state.EventWorkerUpdated, "job", withStatus("running")), ev(11, state.EventReviewRecorded, "job", nil)}, "inferred/redo/worker_rework/"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Build(c.events, t0, at(60), Options{})
			got := ""
			if len(r.Signals) > 1 {
				t.Fatalf("신호 %d개: %+v", len(r.Signals), r.Signals)
			}
			if len(r.Signals) == 1 {
				s := r.Signals[0]
				got = s.Confidence + "/" + s.Kind + "/" + s.Source + "/" + s.Category
			}
			if got != c.want {
				t.Fatalf("분류 = %q, want %q", got, c.want)
			}
			if r.Summary.Total != len(r.Signals) {
				t.Fatalf("Total = %d", r.Summary.Total)
			}
		})
	}
}

// TestOperationalSeparate는 hook_denied가 작업 신호가 아닌 운영 지표로만 세지고, 결과 줄 누락·깨짐이 근거로만 쌓이는지 본다.
func TestOperationalSeparate(t *testing.T) {
	events := []state.Event{
		{Version: 1, At: at(1), Type: state.EventHookDenied, Tool: "Write", Detail: "write_tool"},
		{Version: 1, At: at(2), Type: state.EventHookDenied, Tool: "Bash", Detail: "bash_unknown"},
		{Version: 1, At: at(3), Type: state.EventHookDenied, Tool: "Bash", Detail: "rm -rf /home/me"},
		ev(4, state.EventWorkerRunCompleted, "job", withDetail("exit code 0 · result missing")),
		ev(5, state.EventWorkerRunFailed, "job", withDetail("exit code 1 · result invalid")),
		ev(6, state.EventWorkerRunCompleted, "job", withDetail("exit code 0 · result done")),
	}
	r := Build(events, t0, at(60), Options{})
	if r.Summary.Total != 0 || len(r.Signals) != 0 {
		t.Fatalf("운영 지표가 신호로 섞임: %+v", r.Signals)
	}
	op := r.Summary.Operational
	if op.HookDenied != 3 || op.HookDeniedByReason["write_tool"] != 1 || op.HookDeniedByReason["other"] != 1 || op.RunResultIssues != 2 {
		t.Fatalf("운영 지표 = %+v", op)
	}
}

// TestPeriodBoundaries는 [from, to) 경계와, 기간 앞 상태 이벤트로 재작업 전이를 판단하는지 본다.
func TestPeriodBoundaries(t *testing.T) {
	events := []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(5, state.EventWorkerUpdated, "job", withStatus("review")), // 기간 앞: 상태만 이어 감
		ev(10, state.EventWorkerUpdated, "job", withStatus("running")),
		ev(9, state.EventUserFeedback, "job", withKind("redo")),  // from 직전: 제외
		ev(20, state.EventUserFeedback, "job", withKind("redo")), // to와 같음: 제외
		ev(19, state.EventUserFeedback, "job", withKind("wrong")),
	}
	r := Build(events, at(10), at(20), Options{})
	if r.Summary.Total != 2 || r.Summary.Inferred.Redo != 1 || r.Summary.Explicit.Wrong != 1 || r.Summary.Explicit.Redo != 0 {
		t.Fatalf("집계 = %+v", r.Summary)
	}
	if r.IncompletePeriod || r.OldestEventAt == nil || !r.OldestEventAt.Equal(at(0)) {
		t.Fatalf("보존 기간 = %v %v", r.IncompletePeriod, r.OldestEventAt)
	}
}

// TestIncompletePeriod는 기간 시작이 가장 오래된 보존 이벤트보다 앞서면 incompletePeriod가 JSON·Markdown에 드러나는지 본다.
func TestIncompletePeriod(t *testing.T) {
	events := []state.Event{ev(30, state.EventUserFeedback, "job", withKind("redo"))}
	r := Build(events, at(0), at(60), Options{})
	if !r.IncompletePeriod {
		t.Fatal("회전 불완전 기간이어야 함")
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	if m["version"] != float64(1) || m["incompletePeriod"] != true {
		t.Fatalf("JSON = %s", data)
	}
	for name, md := range map[string]string{"local": Local(r), "doc": Document(r, at(60))} {
		if !strings.Contains(md, "로그 회전") {
			t.Errorf("%s에 회전 경고가 없음", name)
		}
	}
	complete := Build(events, at(40), at(60), Options{})
	if complete.IncompletePeriod || strings.Contains(Local(complete), "로그 회전") {
		t.Fatal("보존 기간 안이면 경고 없어야 함")
	}
	data, _ = json.Marshal(complete)
	if !strings.Contains(string(data), `"incompletePeriod":false`) {
		t.Fatalf("incompletePeriod는 false여도 있어야 함: %s", data)
	}
	if empty := Build(nil, at(0), at(60), Options{}); empty.IncompletePeriod || len(empty.Causes) != 0 || empty.Signals == nil {
		t.Fatalf("빈 로그 = %+v", empty)
	}
}

// TestRepoFilterFailClosed는 대상 저장소를 주면 repo가 같은 이벤트만 세고, repo가 비었거나 다른 이벤트는 빼는지 본다.
func TestRepoFilterFailClosed(t *testing.T) {
	events := []state.Event{
		ev(1, state.EventUserFeedback, "a", withKind("redo")),
		ev(2, state.EventUserFeedback, "b", func(e *state.Event) { e.Kind = "redo"; e.Repo = "" }),
		ev(3, state.EventUserFeedback, "c", func(e *state.Event) { e.Kind = "redo"; e.Repo = "github.com/me/other" }),
		ev(4, state.EventUserFeedback, "d", func(e *state.Event) { e.Kind = "redo"; e.Repo = "github.com/me/proj2" }),
		{Version: 1, At: at(5), Type: state.EventHookDenied, Detail: "write_tool"},
	}
	all := Build(events, t0, at(60), Options{})
	if all.Summary.Total != 4 || all.Summary.Operational.HookDenied != 1 {
		t.Fatalf("필터 없음 = %+v", all.Summary)
	}
	r := Build(events, t0, at(60), Options{External: true, Repo: repoA})
	if r.Summary.Total != 1 || r.Signals[0].Slug != "a" || r.Summary.Operational.HookDenied != 0 || r.Repo != repoA {
		t.Fatalf("필터 = %+v", r)
	}
	// 대상 저장소를 확인하지 못했으면(빈 값) repo가 빈 이벤트를 포함해 아무것도 세지 않는다.
	if none := Build(events, t0, at(60), Options{External: true}); none.Summary.Total != 0 || none.Summary.Operational.HookDenied != 0 {
		t.Fatalf("빈 대상 = %+v", none.Summary)
	}
}

// TestCauses는 원인 매핑 규칙(근거 2건 이상만 귀속, 나머지는 unattributed)과 반증 조건·대상 파일이 있는지 본다.
func TestCauses(t *testing.T) {
	fb := func(min int, kind, cat string) state.Event {
		return ev(min, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = kind; e.Detail = FeedbackDetail(cat) })
	}
	ids := func(r Report) string {
		var out []string
		for _, c := range r.Causes {
			out = append(out, c.ID)
		}
		return strings.Join(out, ",")
	}
	cases := []struct {
		name   string
		events []state.Event
		want   string
		unattr int
	}{
		{"spec·scope 2건", []state.Event{fb(1, "redo", "spec"), fb(2, "wrong", "scope")}, "task-spec", 0},
		{"spec 1건은 근거 부족", []state.Event{fb(1, "redo", "spec")}, "unattributed", 1},
		{"verify 피드백 + 반복 개입", []state.Event{fb(1, "wrong", "verify"), ev(2, state.EventWorkerIntervened, "job", withKind("fix")),
			ev(3, state.EventWorkerIntervened, "job", withKind("rerun"))}, "verify", 0},
		{"style·other는 귀속 불가", []state.Event{fb(1, "reject", "style"), fb(2, "reject", "other"), fb(3, "reject", "")}, "unattributed", 3},
		{"must fix 뒤 반복 재작업", []state.Event{
			ev(0, state.EventWorkerAdded, "job", withStatus("running")),
			ev(1, state.EventReviewSaved, "job", withDetail("must fix 1 · improve 0")),
			ev(2, state.EventWorkerUpdated, "job", withStatus("review")), ev(3, state.EventWorkerUpdated, "job", withStatus("running")),
			ev(4, state.EventWorkerUpdated, "job", withStatus("review")), ev(5, state.EventWorkerUpdated, "job", withStatus("running")),
		}, "task-spec", 0},
		{"재작업만으로는 귀속 안 함", []state.Event{
			ev(0, state.EventWorkerAdded, "job", withStatus("running")),
			ev(2, state.EventWorkerUpdated, "job", withStatus("review")), ev(3, state.EventWorkerUpdated, "job", withStatus("running")),
			ev(4, state.EventWorkerUpdated, "job", withStatus("review")), ev(5, state.EventWorkerUpdated, "job", withStatus("running")),
		}, "unattributed", 2},
		{"결과 줄 반복", []state.Event{ev(1, state.EventWorkerRunCompleted, "job", withDetail("exit code 0 · result missing")),
			ev(2, state.EventWorkerRunCompleted, "job", withDetail("exit code 0 · result invalid"))}, "result-line", 0},
		{"hook 거부 급증", func() []state.Event {
			var out []state.Event
			for i := 0; i < hookSurge; i++ {
				out = append(out, state.Event{Version: 1, At: at(i), Type: state.EventHookDenied, Detail: "write_tool"})
			}
			return out
		}(), "hook-boundary", 0},
		{"신호 없음", nil, "", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Build(c.events, t0, at(60), Options{})
			if got := ids(r); got != c.want {
				t.Fatalf("원인 = %q, want %q", got, c.want)
			}
			sum := 0
			for _, cause := range r.Causes {
				if cause.Falsification == "" || len(cause.Evidence) == 0 || len(cause.Suggestions) == 0 {
					t.Fatalf("근거·제안·반증 조건이 비어 있음: %+v", cause)
				}
				if cause.ID != CauseUnattributed && len(cause.Targets) == 0 {
					t.Fatalf("대상 파일 없음: %+v", cause)
				}
				if cause.ID == CauseUnattributed && cause.Signals != c.unattr {
					t.Fatalf("귀속 불가 %d, want %d", cause.Signals, c.unattr)
				}
				sum += cause.Signals
			}
			if sum != r.Summary.Total {
				t.Fatalf("귀속 합 %d != 신호 %d", sum, r.Summary.Total)
			}
		})
	}
}

// TestExternalRenderPrivacy는 개선안 문서·PR 본문에 slug·로컬/절대 경로·detail 원문·저장소 식별자가 들어가지 않는지 정규식으로 본다.
func TestExternalRenderPrivacy(t *testing.T) {
	secretDetail := "manual note about /home/alice/work/secret-proj and token xoxb-123"
	slugs := []string{"fix-login-bug", "secret-feature-x", "alice-task"}
	var events []state.Event
	for i, s := range slugs {
		events = append(events,
			ev(i*10, state.EventWorkerAdded, s, withStatus("running")),
			ev(i*10+1, state.EventUserFeedback, s, func(e *state.Event) { e.Kind = "redo"; e.Detail = "category spec" }),
			ev(i*10+2, state.EventWorkerIntervened, s, func(e *state.Event) { e.Kind = "fix"; e.Detail = secretDetail }),
			ev(i*10+3, state.EventReviewSaved, s, withDetail("must fix 1 · improve 0")),
			ev(i*10+4, state.EventReviewDismissed, s, withDetail(secretDetail)),
		)
	}
	events = append(events, state.Event{Version: 1, At: at(50), Type: state.EventHookDenied, Tool: "Bash", Detail: secretDetail, Repo: repoA})
	// 허용목록 모양(영문 소문자·밑줄)이지만 hook이 기록하지 않는 코드도 other로 묶여 외부 문서에 나오지 않아야 한다.
	const shapedSecret = "alice_secret_proj"
	for i := range hookSurge {
		events = append(events, state.Event{Version: 1, At: at(51 + i), Type: state.EventHookDenied, Tool: "Bash", Detail: shapedSecret, Repo: repoA})
	}
	r := Build(events, t0, at(60), Options{External: true, Repo: repoA})
	if r.Summary.Total < 3 {
		t.Fatalf("신호 = %+v", r.Summary)
	}
	day := at(60)
	forbidden := []*regexp.Regexp{
		regexp.MustCompile(`(^|[\s(\x60"'|])/[A-Za-z0-9._-]+/`), // 절대 경로
		regexp.MustCompile(`~/`),
		regexp.MustCompile(`(?i)/(home|users|tmp|var|private)/`),
		regexp.MustCompile(`xoxb-|secret|alice|manual note`),
		regexp.MustCompile(regexp.QuoteMeta(repoA)),
		regexp.MustCompile(shapedSecret),
	}
	for _, s := range slugs {
		forbidden = append(forbidden, regexp.MustCompile(`\b`+regexp.QuoteMeta(s)+`\b`))
	}
	for name, out := range map[string]string{"document": Document(r, day), "body": PRBody(r, day), "title": Title(day), "commit": CommitMessage(day)} {
		for _, re := range forbidden {
			if loc := re.FindStringIndex(out); loc != nil {
				t.Errorf("%s에 금지 패턴 %s: %q", name, re, out[max(0, loc[0]-20):min(len(out), loc[1]+20)])
			}
		}
	}
	if !strings.Contains(Document(r, day), "other") || r.Summary.Operational.HookDeniedByReason["other"] != hookSurge+1 {
		t.Fatalf("hook 사유는 other로 묶여 문서에 나와야 함: %+v", r.Summary.Operational)
	}
	if !strings.Contains(Document(r, day), "반증 조건") || !strings.Contains(Document(r, day), "skills/cos/SKILL.md") || !strings.Contains(Document(r, day), "- [ ] ") {
		t.Fatal("문서에 반증 조건·대상 파일·체크리스트가 있어야 함")
	}
	// 로컬 리포트는 slug를 보인다(외부 산출물과 구분).
	if !strings.Contains(Local(r), "fix-login-bug") {
		t.Fatal("로컬 리포트에는 작업별 신호가 있어야 함")
	}
}

func TestNames(t *testing.T) {
	day := time.Date(2026, 12, 29, 16, 0, 0, 0, time.UTC) // KST 12-30 01:00
	if Branch(day) != "retro/2026-12-30" || DocPath(day) != "docs/retro/2026-12-30.md" || !strings.HasSuffix(Title(day), "2026-12-30") {
		t.Fatal(Branch(day), DocPath(day), Title(day))
	}
}

func inRepo(repo string, f func(*state.Event)) func(*state.Event) {
	return func(e *state.Event) {
		e.Repo = repo
		if f != nil {
			f(e)
		}
	}
}

// TestStateKeyedByRepo는 작업 상태를 (repo, slug)로 따로 두어 다른 저장소의 같은 slug가 재작업 판단에 끼지 않는지 본다.
func TestStateKeyedByRepo(t *testing.T) {
	const repoB = "github.com/me/other"
	events := []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(1, state.EventWorkerUpdated, "job", withStatus("review")),
		// 다른 저장소의 같은 slug가 시작한다. A의 review 상태에서 이어진 재작업으로 세면 안 된다.
		ev(2, state.EventWorkerAdded, "job", inRepo(repoB, withStatus("queued"))),
		ev(3, state.EventWorkerUpdated, "job", inRepo(repoB, withStatus("running"))),
		// B를 지워도 A의 상태는 남는다.
		ev(4, state.EventWorkerRemoved, "job", inRepo(repoB, nil)),
		ev(5, state.EventWorkerUpdated, "job", withStatus("running")),
	}
	r := Build(events, t0, at(60), Options{})
	if len(r.Signals) != 1 || r.Signals[0].Repo != repoA || r.Signals[0].Source != SourceRework || !r.Signals[0].At.Equal(at(5)) {
		t.Fatalf("신호 = %+v", r.Signals)
	}
	// B의 must fix는 A의 재작업과 짝짓지 않는다.
	events = []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(1, state.EventReviewSaved, "job", inRepo(repoB, withDetail("must fix 2 · improve 0"))),
		ev(2, state.EventWorkerUpdated, "job", withStatus("review")), ev(3, state.EventWorkerUpdated, "job", withStatus("running")),
		ev(4, state.EventWorkerUpdated, "job", withStatus("review")), ev(5, state.EventWorkerUpdated, "job", withStatus("running")),
	}
	if r := Build(events, t0, at(60), Options{}); r.Summary.ReworkAfterMustFix != 0 || r.Summary.MustFixBeforeRework != 0 {
		t.Fatalf("다른 저장소 must fix와 짝지음: %+v", r.Summary)
	}
}

// TestReviewRecordNewBothOrders는 review record --new가 worker_updated running보다 먼저 와도, 나중에 와도
// 새 작업 시작을 재지시로 세지 않는지 본다.
func TestReviewRecordNewBothOrders(t *testing.T) {
	base := []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(5, state.EventWorkerUpdated, "job", withStatus("done")),
	}
	orders := map[string][]state.Event{
		"running 뒤 --new": {ev(10, state.EventWorkerUpdated, "job", withStatus("running")), ev(11, state.EventReviewRecorded, "job", withKind("new"))},
		"--new 뒤 running": {ev(10, state.EventReviewRecorded, "job", withKind("new")), ev(11, state.EventWorkerUpdated, "job", withStatus("running"))},
	}
	for name, tail := range orders {
		t.Run(name, func(t *testing.T) {
			r := Build(append(append([]state.Event(nil), base...), tail...), t0, at(60), Options{})
			if len(r.Signals) != 0 || r.Summary.Total != 0 {
				t.Fatalf("새 작업 시작을 재지시로 셈: %+v", r.Signals)
			}
		})
	}
	// --new 뒤 새 작업이 다시 리뷰에서 돌아오면 그것은 재작업이다. 앞 작업의 must fix와는 짝짓지 않는다.
	events := []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(1, state.EventReviewSaved, "job", withDetail("must fix 1 · improve 0")),
		ev(5, state.EventWorkerUpdated, "job", withStatus("done")),
		ev(10, state.EventReviewRecorded, "job", withKind("new")),
		ev(11, state.EventWorkerUpdated, "job", withStatus("running")),
		ev(12, state.EventWorkerUpdated, "job", withStatus("review")),
		ev(13, state.EventWorkerUpdated, "job", withStatus("running")),
	}
	r := Build(events, t0, at(60), Options{})
	if r.Summary.InferredBySource[SourceRework] != 1 || r.Summary.ReworkAfterMustFix != 0 {
		t.Fatalf("요약 = %+v", r.Summary)
	}
}

// TestReworkAfterMustFixOrder는 "must fix 뒤 재작업" 근거가 같은 (repo, slug)에서 must fix 리뷰가 먼저 있고
// 그 뒤에 일어난 재작업만 세는지 본다(순서 없는 합산이 아님).
func TestReworkAfterMustFixOrder(t *testing.T) {
	rework := func(min int, slug string) []state.Event {
		return []state.Event{ev(min, state.EventWorkerUpdated, slug, withStatus("review")), ev(min+1, state.EventWorkerUpdated, slug, withStatus("running"))}
	}
	join := func(parts ...[]state.Event) []state.Event {
		var out []state.Event
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	added := func(slug string) []state.Event {
		return []state.Event{ev(0, state.EventWorkerAdded, slug, withStatus("running"))}
	}
	mustFix := func(min int, slug string) []state.Event {
		return []state.Event{ev(min, state.EventReviewSaved, slug, withDetail("must fix 1 · improve 0"))}
	}
	cases := []struct {
		name            string
		events          []state.Event
		after, mustFixN int
		taskSpec        bool
	}{
		{"must fix 뒤 재작업 2건", join(added("job"), mustFix(1, "job"), rework(2, "job"), rework(4, "job")), 2, 1, true},
		{"재작업 2건 뒤 must fix", join(added("job"), rework(2, "job"), rework(4, "job"), mustFix(10, "job")), 0, 0, false},
		{"must fix 사이 재작업 1건씩", join(added("job"), rework(2, "job"), mustFix(4, "job"), rework(5, "job")), 1, 1, false},
		{"다른 slug의 must fix", join(added("a"), added("b"), mustFix(1, "b"), rework(2, "a"), rework(4, "a")), 0, 0, false},
		{"두 작업에서 한 번씩", join(added("a"), added("b"), mustFix(1, "a"), mustFix(1, "b"), rework(2, "a"), rework(2, "b")), 2, 2, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Build(c.events, t0, at(60), Options{})
			if r.Summary.ReworkAfterMustFix != c.after || r.Summary.MustFixBeforeRework != c.mustFixN {
				t.Fatalf("요약 = %+v", r.Summary)
			}
			var spec *Cause
			for i := range r.Causes {
				if r.Causes[i].ID == CauseTaskSpec {
					spec = &r.Causes[i]
				}
			}
			if (spec != nil) != c.taskSpec {
				t.Fatalf("task-spec 후보 = %v, want %v (%+v)", spec != nil, c.taskSpec, r.Causes)
			}
			if spec != nil {
				want := fmt.Sprintf("must fix) 뒤 검토·완료 상태에서 재작업으로 돌아간 전이 %d건(그 앞의 must fix 리뷰 %d건)", c.after, c.mustFixN)
				if !strings.Contains(strings.Join(spec.Evidence, "\n"), want) || spec.Signals != c.after+c.mustFixN {
					t.Fatalf("근거 = %+v", spec)
				}
			}
		})
	}
}

// TestMustFixExpiry는 must fix 0건 리뷰가 앞선 must fix를 만료시키고, 작업이 다시 시작되기 전 같은 must fix 결과를
// 다시 저장한 review_saved는 한 번만 세는지 본다.
func TestMustFixExpiry(t *testing.T) {
	added := ev(0, state.EventWorkerAdded, "job", withStatus("running"))
	saved := func(min int, d string) state.Event { return ev(min, state.EventReviewSaved, "job", withDetail(d)) }
	upd := func(min int, s string) state.Event { return ev(min, state.EventWorkerUpdated, "job", withStatus(s)) }
	cases := []struct {
		name               string
		events             []state.Event
		mustFix, after, mf int
	}{
		{"must fix 0건 리뷰 뒤 재작업은 짝짓지 않음", []state.Event{added, saved(1, "must fix 2 · improve 0"), upd(2, "review"), upd(3, "running"),
			saved(4, "must fix 0 · improve 1"), upd(5, "done"), upd(6, "running")}, 1, 1, 1},
		{"0건 뒤 다시 must fix면 새로 짝지음", []state.Event{added, saved(1, "must fix 1 · improve 0"), saved(2, "must fix 0 · improve 0"),
			saved(3, "must fix 1 · improve 0"), upd(4, "review"), upd(5, "running")}, 2, 1, 1},
		{"읽지 못하는 detail은 만료하지 않음", []state.Event{added, saved(1, "must fix 1 · improve 0"), saved(2, "garbled"), upd(3, "review"), upd(4, "running")}, 1, 1, 1},
		{"같은 결과 연속 저장은 한 번", []state.Event{added, saved(1, "must fix 2 · improve 1"), saved(2, "must fix 2 · improve 1"), saved(3, "must fix 2 · improve 1")}, 1, 0, 0},
		{"running 중 같은 상태 업데이트는 재시작이 아님", []state.Event{added, saved(1, "must fix 2 · improve 1"), upd(2, "running"), saved(3, "must fix 2 · improve 1")}, 1, 0, 0},
		{"결과가 다르면 따로 셈", []state.Event{added, saved(1, "must fix 2 · improve 1"), saved(2, "must fix 1 · improve 1")}, 2, 0, 0},
		{"재작업 뒤 같은 결과는 새 리뷰", []state.Event{added, saved(1, "must fix 1 · improve 0"), upd(2, "review"), upd(3, "running"), saved(4, "must fix 1 · improve 0")}, 2, 1, 1},
		{"기간 앞 저장의 중복은 기간 안에서도 세지 않음", []state.Event{ev(-10, state.EventWorkerAdded, "job", withStatus("running")), ev(-5, state.EventReviewSaved, "job", withDetail("must fix 1 · improve 0")), saved(1, "must fix 1 · improve 0")}, 0, 0, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Build(c.events, t0, at(60), Options{})
			s := r.Summary
			if s.InferredBySource[SourceReviewMustFix] != c.mustFix || s.ReworkAfterMustFix != c.after || s.MustFixBeforeRework != c.mf {
				t.Fatalf("요약 = %+v", s)
			}
		})
	}
}

// TestReviewRecordNewLater는 review record --new가 재작업 전이 바로 뒤가 아니어도(사이에 다른 상태 변경), 기간 뒤에
// 기록돼도 그 전이를 재지시에서 빼고, 그 사이 검토·완료 상태를 거쳤으면 빼지 않는지 본다.
func TestReviewRecordNewLater(t *testing.T) {
	base := []state.Event{
		ev(0, state.EventWorkerAdded, "job", withStatus("running")),
		ev(5, state.EventWorkerUpdated, "job", withStatus("done")),
		ev(10, state.EventWorkerUpdated, "job", withStatus("running")),
	}
	cases := []struct {
		name string
		tail []state.Event
		want int
	}{
		{"사이에 blocked", []state.Event{ev(11, state.EventWorkerUpdated, "job", withStatus("blocked")), ev(12, state.EventReviewRecorded, "job", withKind("new"))}, 0},
		{"기간 뒤에 기록", []state.Event{ev(90, state.EventReviewRecorded, "job", withKind("new"))}, 0},
		{"검토를 거친 뒤 기록", []state.Event{ev(11, state.EventWorkerUpdated, "job", withStatus("review")), ev(12, state.EventReviewRecorded, "job", withKind("new"))}, 1},
		{"--new 없음", nil, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := Build(append(append([]state.Event(nil), base...), c.tail...), t0, at(60), Options{})
			if r.Summary.InferredBySource[SourceRework] != c.want {
				t.Fatalf("재작업 = %d, want %d (%+v)", r.Summary.InferredBySource[SourceRework], c.want, r.Signals)
			}
		})
	}
	// 기간 뒤 이벤트는 신호로 세지 않는다.
	late := append(append([]state.Event(nil), base...), ev(70, state.EventWorkerUpdated, "job", withStatus("done")), ev(80, state.EventWorkerUpdated, "job", withStatus("running")))
	if r := Build(late, t0, at(60), Options{}); r.Summary.Total != 1 {
		t.Fatalf("기간 뒤 전이를 셈: %+v", r.Signals)
	}
}

// TestExternalRepoCaseInsensitive는 정규화 전에 대소문자 섞어 기록된 github.com 식별자도 같은 저장소로 세는지 본다.
func TestExternalRepoCaseInsensitive(t *testing.T) {
	events := []state.Event{
		ev(1, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "redo"; e.Repo = "github.com/Me/Proj" }),
		ev(2, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "redo" }),
		ev(3, state.EventUserFeedback, "job", func(e *state.Event) { e.Kind = "redo"; e.Repo = "git.example.com/Me/Proj" }),
	}
	if r := Build(events, t0, at(60), Options{External: true, Repo: repoA}); r.Summary.Total != 2 {
		t.Fatalf("신호 = %+v", r.Signals)
	}
}

func sampleTranscript() TranscriptSummary {
	t := NewTranscriptSummary()
	t.SessionsScanned, t.SessionsMatched, t.SessionsExcluded, t.Messages = 9, 3, 6, 12
	t.Kinds = KindCounts{Redo: 2, Reject: 1, Wrong: 4}
	t.ByCategory = map[string]int{"spec": 3, "verify": 4}
	t.ByRepo = map[string]TranscriptCounts{
		repoA:                     {Sessions: 2, Messages: 8, Kinds: KindCounts{Redo: 2, Wrong: 3}, ByCategory: map[string]int{"spec": 2, "verify": 3}},
		"github.com/me/other-xyz": {Sessions: 1, Messages: 4, Kinds: KindCounts{Reject: 1, Wrong: 1}, ByCategory: map[string]int{"spec": 1, "verify": 1}},
	}
	return t
}

// TestTranscriptForRepo는 외부용 집계가 대상 저장소의 종류별·카테고리별 개수만 남기고(세션·발화 수, 스캔·제외 수,
// 저장소별 표 없음) 카테고리 키를 모두 채우는지, 대상이 비었거나 없거나 합계가 minCount 미만이면 생략(Omitted)인지 본다.
func TestTranscriptForRepo(t *testing.T) {
	ts := sampleTranscript()
	got := ts.ForRepo("github.com/Me/Proj", 5)
	if got.Omitted || got.Kinds != (KindCounts{Redo: 2, Wrong: 3}) || got.ByCategory["verify"] != 3 || got.SessionsMatched != 0 || got.Messages != 0 ||
		got.SessionsScanned != 0 || got.SessionsExcluded != 0 || got.ByRepo != nil || got.Confidence != Transcript {
		t.Fatalf("ForRepo = %+v", got)
	}
	for _, c := range Categories() {
		if _, ok := got.ByCategory[c]; !ok {
			t.Fatalf("카테고리 %q 키 없음: %v", c, got.ByCategory)
		}
	}
	got.ByCategory["verify"] = 99
	if ts.ByRepo[repoA].ByCategory["verify"] != 3 {
		t.Fatal("ForRepo는 원본 맵을 공유하지 않아야 함")
	}
	for _, tc := range []struct {
		repo string
		min  int
	}{{"", 1}, {"github.com/me/none", 1}, {repoA, 6}} {
		z := ts.ForRepo(tc.repo, tc.min)
		if !z.Omitted || z.Kinds.Total() != 0 || len(z.ByCategory) != len(Categories()) {
			t.Fatalf("ForRepo(%q, %d) = %+v", tc.repo, tc.min, z)
		}
		for c, n := range z.ByCategory {
			if n != 0 {
				t.Fatalf("생략인데 %s = %d", c, n)
			}
		}
	}
}

// TestTranscriptRender는 transcript 집계가 합계·minCount 값(Total)·원인 후보에 들어가지 않고, 외부 문서에는 대상 저장소
// 개수만(저장소 식별자·스캔·제외 수 없이) 나오며 로컬 리포트에는 저장소별 표가 나오는지 본다. transcript가 없으면 절도 없다.
func TestTranscriptRender(t *testing.T) {
	events := []state.Event{ev(1, state.EventUserFeedback, "job", withKind("redo"))}
	r := Build(events, t0, at(60), Options{External: true, Repo: repoA})
	plain := Document(r, at(60))
	if strings.Contains(plain, "transcript") || strings.Contains(Local(r), "transcript") {
		t.Fatal("transcript가 없으면 절이 없어야 함")
	}
	before := r.Summary.Total
	r.Summary.Transcript = sampleTranscript().ForRepo(repoA, 3)
	if r.Summary.Total != before || len(mapCauses(r.Summary)) != len(r.Causes) {
		t.Fatal("transcript는 Total·원인 후보에 영향이 없어야 함")
	}
	doc := Document(r, at(60))
	for _, want := range []string{"## 대화 로그 보조 분류 (transcript)", "| 2 | 0 | 3 | 5 |", "| verify(검증) | 3 |", "| scope(범위) | 0 |", "minCount·원인 후보에 넣지 않습니다"} {
		if !strings.Contains(doc, want) {
			t.Errorf("문서에 %q 없음:\n%s", want, doc)
		}
	}
	for _, bad := range []string{repoA, "other-xyz", "제외 6", "9개", "귀속 3"} {
		if strings.Contains(doc, bad) || strings.Contains(PRBody(r, at(60)), bad) {
			t.Errorf("외부 문서에 %q", bad)
		}
	}
	for _, bad := range []string{"세션:", "발화 8건"} {
		if sec := transcriptPart(doc); strings.Contains(sec, bad) {
			t.Errorf("외부 transcript 절에 %q:\n%s", bad, sec)
		}
	}
	b, _ := json.Marshal(r.Summary)
	if !strings.Contains(string(b), `"transcript":{"confidence":"transcript","kinds":{"redo":2,"reject":0,"wrong":3},"byCategory":{`) {
		t.Fatalf("외부 JSON = %s", b)
	}
	for _, bad := range []string{"byRepo", "sessions", "messages", "omitted"} {
		if strings.Contains(strings.ToLower(string(b)), strings.ToLower(bad)) {
			t.Fatalf("외부 JSON에 %q: %s", bad, b)
		}
	}

	local := Build(events, t0, at(60), Options{})
	full := sampleTranscript()
	local.Summary.Transcript = &full
	out := Local(local)
	for _, want := range []string{"세션 9개 중 허용 저장소로 귀속 3개, 제외 6개", "| " + repoA + " | 2 | 8 | 2/0/3 |", "| github.com/me/other-xyz | 1 | 4 | 0/1/1 |"} {
		if !strings.Contains(out, want) {
			t.Errorf("로컬 리포트에 %q 없음:\n%s", want, out)
		}
	}
}

// TestTranscriptRenderBelowMinCount는 외부 산출물(문서·PR 본문·JSON)에서 대상 저장소의 transcript 합계가 minCount
// 미만이면 개수를 싣지 않고 생략 표시만 하는지 본다.
func TestTranscriptRenderBelowMinCount(t *testing.T) {
	events := []state.Event{ev(1, state.EventUserFeedback, "job", withKind("redo"))}
	r := Build(events, t0, at(60), Options{External: true, Repo: repoA})
	r.Summary.Transcript = sampleTranscript().ForRepo(repoA, 6) // 대상 저장소 합계 5 < 6
	for name, out := range map[string]string{"문서": Document(r, at(60)), "PR 본문": PRBody(r, at(60))} {
		sec := transcriptPart(out)
		if !strings.Contains(sec, "minCount 미만으로 생략") {
			t.Errorf("%s에 생략 표시 없음:\n%s", name, out)
		}
		for _, bad := range []string{"|", "세션:", "발화 8건"} {
			if strings.Contains(sec, bad) {
				t.Errorf("%s transcript 절에 %q:\n%s", name, bad, sec)
			}
		}
	}
	b, _ := json.Marshal(r.Summary)
	if !strings.Contains(string(b), `"transcript":{"confidence":"transcript","omitted":true}`) {
		t.Fatalf("외부 JSON = %s", b)
	}
}

// transcriptPart는 문서의 대화 로그 보조 분류 절(제목부터 다음 절 앞까지)이다. 절이 없으면 빈 문자열이다.
func transcriptPart(doc string) string {
	_, sec, ok := strings.Cut(doc, "## 대화 로그 보조 분류 (transcript)\n")
	if !ok {
		return ""
	}
	sec, _, _ = strings.Cut(sec, "\n## ")
	return sec
}
