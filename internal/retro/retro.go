// Package retro는 이벤트 로그에서 재지시(redo)·불수용(reject)·오작업(wrong) 신호를 모아 분류하고,
// 반복 패턴을 개선 대상(스킬·하네스 코드·설정) 후보에 매핑한다. 판단은 결정론적 규칙만 쓴다.
//
// 사용자가 `steward worker feedback`으로 남긴 기록만 명시(explicit) 신호이고, 자동 이벤트에서 읽은 것은
// 관측 후보(inferred)다. hook 거부는 slug 없는 전역 이벤트라 운영 지표(operational)로 따로 센다.
package retro

import (
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/report"
	"github.com/nowgnas/steward/internal/state"
)

// Version은 retro --json 출력의 스키마 버전이다.
const Version = 1

// 신뢰도.
const (
	Explicit = "explicit"
	Inferred = "inferred"
)

// 신호 종류(steward worker feedback --kind와 같음).
const (
	KindRedo   = "redo"
	KindReject = "reject"
	KindWrong  = "wrong"
)

// 관측 후보의 출처.
const (
	SourceFeedback      = "user_feedback"
	SourceRework        = "worker_rework"   // review·reviewing·done → running 전이
	SourceInterveneFix  = "intervene_fix"   // worker intervene --kind fix
	SourceInterveneRun  = "intervene_rerun" // worker intervene --kind rerun
	SourceReviewMustFix = "review_must_fix" // review format --slug에서 must fix 1건 이상
)

// Kinds는 신호 종류 목록이다.
func Kinds() []string { return []string{KindRedo, KindReject, KindWrong} }

// Categories는 명시 피드백의 카테고리 목록이다.
func Categories() []string { return []string{"spec", "verify", "scope", "style", "other"} }

// ValidKind는 k가 신호 종류인지 본다.
func ValidKind(k string) bool { return k == KindRedo || k == KindReject || k == KindWrong }

// ValidCategory는 c가 명시 피드백 카테고리인지 본다.
func ValidCategory(c string) bool {
	for _, x := range Categories() {
		if c == x {
			return true
		}
	}
	return false
}

// FeedbackDetail은 user_feedback 이벤트의 detail이다(카테고리가 없으면 빈 문자열).
func FeedbackDetail(category string) string {
	if category == "" {
		return ""
	}
	return "category " + category
}

// feedbackCategory는 user_feedback detail에서 카테고리를 읽는다. 목록에 없는 값은 버린다(원문을 옮기지 않음).
func feedbackCategory(detail string) string {
	c, ok := strings.CutPrefix(detail, "category ")
	if !ok || !ValidCategory(c) {
		return ""
	}
	return c
}

// Signal은 분류된 신호 하나다. Slug·Repo는 로컬 리포트에만 쓰고 외부 산출물에는 넣지 않는다.
type Signal struct {
	At         time.Time `json:"at"`
	Slug       string    `json:"slug"`
	Repo       string    `json:"repo,omitempty"`
	Confidence string    `json:"confidence"`
	Kind       string    `json:"kind"`
	Source     string    `json:"source"`
	Category   string    `json:"category,omitempty"`
	dropped    bool
}

// KindCounts는 신호 종류별 개수다.
type KindCounts struct {
	Redo   int `json:"redo"`
	Reject int `json:"reject"`
	Wrong  int `json:"wrong"`
}

// Total은 세 종류의 합이다.
func (k KindCounts) Total() int { return k.Redo + k.Reject + k.Wrong }

func (k *KindCounts) add(kind string) {
	switch kind {
	case KindRedo:
		k.Redo++
	case KindReject:
		k.Reject++
	case KindWrong:
		k.Wrong++
	}
}

// Operational은 작업별 분류와 따로 보는 운영 지표다.
type Operational struct {
	HookDenied         int            `json:"hookDenied"`
	HookDeniedByReason map[string]int `json:"hookDeniedByReason"`
	// RunResultIssues는 워커 결과 줄이 없거나(missing) 깨진(invalid) 실행 수다. 신호가 아니라 원인 매핑의 근거로만 쓴다.
	RunResultIssues int `json:"runResultIssues"`
}

// Summary는 기간 안 신호의 집계다.
type Summary struct {
	// Total은 explicit + inferred 신호 수다(운영 지표 제외). minCount와 비교한다.
	Total              int            `json:"total"`
	Explicit           KindCounts     `json:"explicit"`
	Inferred           KindCounts     `json:"inferred"`
	ExplicitByCategory map[string]int `json:"explicitByCategory"`
	InferredBySource   map[string]int `json:"inferredBySource"`
	Operational        Operational    `json:"operational"`
}

// Report는 retro 분석 결과다.
type Report struct {
	Version       int        `json:"version"`
	From          time.Time  `json:"from"`
	To            time.Time  `json:"to"`
	OldestEventAt *time.Time `json:"oldestEventAt"`
	// IncompletePeriod는 기간 시작이 가장 오래된 보존 이벤트보다 앞선다는 뜻이다(회전으로 앞부분이 빠졌을 수 있음).
	IncompletePeriod bool `json:"incompletePeriod"`
	// Repo가 있으면 Event.Repo가 이 값과 정확히 같은 이벤트만 셌다(외부 산출물용 집계, Options.External).
	Repo    string   `json:"repo,omitempty"`
	Summary Summary  `json:"summary"`
	Causes  []Cause  `json:"causes"`
	Signals []Signal `json:"signals"`
}

// Options는 Build의 선택 사항이다.
type Options struct {
	// External이면 Event.Repo == Repo인 이벤트만 신호·지표로 센다(외부 산출물용). repo가 비었거나 다른 이벤트는
	// 무조건 빼고, Repo가 비어 있으면 아무것도 세지 않는다(fail-closed).
	External bool
	Repo     string
}

// Build는 [from, to) 안의 이벤트를 분류한다. 재작업 전이 판단에 쓰는 작업 상태는 기간 앞 이벤트로도 이어 간다
// (report.Build와 같은 규칙). 제외 대상(cli_limited, 시작 실패, review_failed·review_dismissed, review record --new로
// 다시 쓴 slug의 직전 전이, 워커 기록의 LastRun.EvidenceCheck)은 신호로 세지 않는다.
func Build(events []state.Event, from, to time.Time, opts Options) Report {
	r := Report{Version: Version, From: from, To: to, Repo: opts.Repo, Causes: []Cause{}, Signals: []Signal{}}
	events = append([]state.Event(nil), events...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.Before(events[j].At) })
	if len(events) > 0 {
		at := events[0].At
		r.OldestEventAt = &at
		r.IncompletePeriod = from.Before(at)
	}
	ops := Operational{HookDeniedByReason: map[string]int{}}
	status := map[string]string{}
	lastRework := map[string]int{} // slug → 마지막 worker_updated가 만든 재작업 신호의 위치(없으면 -1)
	var signals []Signal
	for _, e := range events {
		if !e.At.Before(to) {
			continue
		}
		inside := !e.At.Before(from)
		counted := inside && (!opts.External || (opts.Repo != "" && e.Repo == opts.Repo))
		add := func(confidence, kind, source, category string) int {
			signals = append(signals, Signal{At: e.At, Slug: e.Slug, Repo: e.Repo, Confidence: confidence, Kind: kind, Source: source, Category: category})
			return len(signals) - 1
		}
		switch e.Type {
		case state.EventWorkerAdded:
			if e.Slug != "" {
				status[e.Slug] = e.Status
				lastRework[e.Slug] = -1
			}
		case state.EventWorkerUpdated:
			if e.Slug == "" {
				continue
			}
			prev := status[e.Slug]
			lastRework[e.Slug] = -1
			if counted && e.Status == "running" && (prev == "review" || prev == "reviewing" || prev == "done") {
				lastRework[e.Slug] = add(Inferred, KindRedo, SourceRework, "")
			}
			status[e.Slug] = e.Status
		case state.EventWorkerRemoved:
			delete(status, e.Slug)
			delete(lastRework, e.Slug)
		case state.EventReviewRecorded:
			// review record --new는 slug를 다른 작업에 다시 쓴 것이라 바로 앞의 재작업 전이를 재지시로 보지 않는다.
			if e.Kind == "new" {
				if i, ok := lastRework[e.Slug]; ok && i >= 0 {
					signals[i].dropped = true
				}
				lastRework[e.Slug] = -1
			}
		case state.EventUserFeedback:
			if counted && e.Slug != "" && ValidKind(e.Kind) {
				add(Explicit, e.Kind, SourceFeedback, feedbackCategory(e.Detail))
			}
		case state.EventWorkerIntervened:
			if !counted || e.Slug == "" {
				continue
			}
			switch e.Kind {
			case "fix":
				add(Inferred, KindWrong, SourceInterveneFix, "")
			case "rerun":
				add(Inferred, KindWrong, SourceInterveneRun, "")
			}
		case state.EventReviewSaved:
			if counted && e.Slug != "" && mustFixCount(e.Detail) >= 1 {
				add(Inferred, KindWrong, SourceReviewMustFix, "")
			}
		case state.EventHookDenied:
			if counted {
				ops.HookDenied++
				ops.HookDeniedByReason[reasonCode(e.Detail)]++
			}
		case state.EventWorkerRunCompleted, state.EventWorkerRunFailed:
			if res := report.RunResult(e.Detail); counted && (res == "missing" || res == "invalid") {
				ops.RunResultIssues++
			}
		}
	}
	s := Summary{ExplicitByCategory: map[string]int{}, InferredBySource: map[string]int{}, Operational: ops}
	for _, sig := range signals {
		if sig.dropped {
			continue
		}
		r.Signals = append(r.Signals, sig)
		s.Total++
		if sig.Confidence == Explicit {
			s.Explicit.add(sig.Kind)
			cat := sig.Category
			if cat == "" {
				cat = "none"
			}
			s.ExplicitByCategory[cat]++
		} else {
			s.Inferred.add(sig.Kind)
			s.InferredBySource[sig.Source]++
		}
	}
	r.Summary = s
	r.Causes = mapCauses(s)
	return r
}

// mustFixCount는 review_saved detail("must fix N · improve M")의 N이다. 읽지 못하면 0이다.
func mustFixCount(detail string) int {
	rest, ok := strings.CutPrefix(detail, "must fix ")
	if !ok {
		return 0
	}
	num, _, _ := strings.Cut(rest, " ")
	n, err := strconv.Atoi(num)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// reasonCode는 hook 거부 detail을 사유 코드로 줄인다. 코드 모양(영문 소문자·밑줄)이 아니면 other로 묶는다(원문을 옮기지 않음).
func reasonCode(detail string) string {
	if detail == "" || len(detail) > 40 {
		return "other"
	}
	for _, r := range detail {
		if (r < 'a' || r > 'z') && r != '_' {
			return "other"
		}
	}
	return detail
}
