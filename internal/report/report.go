// Package report computes metrics from retained version 1 events.
package report

import (
	"sort"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

type Task struct {
	StartFailures int            `json:"startFailures"`
	HasDuration   bool           `json:"-"`
	Slug          string         `json:"slug"`
	AddedAt       time.Time      `json:"addedAt"`
	LeadTimeSec   *float64       `json:"leadTimeSec"`
	Runs          int            `json:"runs"`
	Failures      int            `json:"failures"`
	Rework        int            `json:"rework"`
	Blocked       int            `json:"blocked"`
	Reviews       int            `json:"reviews"`
	Interventions map[string]int `json:"interventions"`
	// RunResults는 끝난 실행을 작업 결과(워커 보고)별로 센다: done·partial·blocked·missing·invalid.
	// 프로세스 실패(Failures, 비0 종료)와 따로 센다. 이 기능 전 이벤트와 대화형 실행은 세지 않는다.
	RunResults  map[string]int `json:"runResults"`
	DurationSec float64        `json:"durationSec"`
	Cleaned     string         `json:"cleaned"`
	activeRuns  int
	status      string
	done        bool
	selected    bool
}
type Summary struct {
	StartFailures     int            `json:"startFailures"`
	HookDeniedByTool  map[string]int `json:"hookDeniedByTool"`
	Completed         int            `json:"completed"`
	MedianLeadTimeSec float64        `json:"medianLeadTimeSec"`
	MaxLeadTimeSec    float64        `json:"maxLeadTimeSec"`
	ReworkRatio       float64        `json:"reworkRatio"`
	RunFailureRate    float64        `json:"runFailureRate"`
	Interventions     map[string]int `json:"interventions"`
	// RunResults는 기간 안에 끝난 실행의 작업 결과별 개수다(Task.RunResults의 합).
	// RunFailureRate(프로세스 실패율)와 달리 종료 코드 0이어도 결과 줄이 없으면 missing으로 센다.
	RunResults   map[string]int `json:"runResults"`
	HookDenied   map[string]int `json:"hookDenied"`
	CLICooldowns map[string]int `json:"cliCooldowns"`
}
type Report struct {
	OldestEventAt *time.Time `json:"oldestEventAt"`
	Version       int        `json:"version"`
	From          time.Time  `json:"from"`
	To            time.Time  `json:"to"`
	Tasks         []Task     `json:"tasks"`
	Summary       Summary    `json:"summary"`
}

// Build uses [from,to). Tasks with activity in the window retain their prior
// lifecycle context, while counters count only events inside the window.
func Build(events []state.Event, from, to time.Time) Report {
	r := Report{Version: 1, From: from, To: to, Tasks: []Task{}, Summary: Summary{HookDeniedByTool: map[string]int{}, Interventions: map[string]int{}, RunResults: map[string]int{}, HookDenied: map[string]int{}, CLICooldowns: map[string]int{}}}
	events = append([]state.Event(nil), events...)
	sort.SliceStable(events, func(i, j int) bool { return events[i].At.Before(events[j].At) })
	if len(events) > 0 {
		at := events[0].At
		r.OldestEventAt = &at
	}
	leads := []float64{}
	tasks := []*Task{}
	current := map[string]*Task{}
	for _, e := range events {
		if !e.At.Before(to) {
			continue
		}
		inside := !e.At.Before(from)
		if inside {
			if e.Type == state.EventHookDenied {
				r.Summary.HookDenied[e.Detail]++
				r.Summary.HookDeniedByTool[e.Tool]++
			}
			if e.Type == state.EventCLILimited {
				r.Summary.CLICooldowns[e.CLI]++
			}
		}
		if e.Slug == "" {
			continue
		}
		t := current[e.Slug]
		if e.Type == state.EventWorkerAdded {
			t = &Task{Slug: e.Slug, AddedAt: e.At, Interventions: map[string]int{}, RunResults: map[string]int{}, Cleaned: "-"}
			current[e.Slug] = t
			tasks = append(tasks, t)
		}
		if t == nil {
			continue
		}
		if inside {
			t.selected = true
		}
		switch e.Type {
		case state.EventWorkerAdded, state.EventWorkerUpdated:
			if inside && e.Status == "running" && (t.status == "review" || t.status == "reviewing" || t.status == "done") {
				t.Rework++
			}
			if inside && e.Status == "blocked" && t.status != "blocked" {
				t.Blocked++
			}
			if e.Status == "done" && !t.done {
				sec := e.At.Sub(t.AddedAt).Seconds()
				t.LeadTimeSec = &sec
				t.done = true
				if inside {
					r.Summary.Completed++
					leads = append(leads, sec)
				}
			}
			t.status = e.Status
		case state.EventWorkerRunStarted:
			t.activeRuns++
			if inside {
				t.Runs++
			}
		case state.EventWorkerRemoved:
			delete(current, e.Slug)
		case state.EventWorkerRunFailed:
			if inside {
				countResult(&r, t, e.Detail)
				t.Failures++
				if t.activeRuns == 0 {
					t.StartFailures++
				}
				t.DurationSec += e.DurationSec
				t.HasDuration = t.HasDuration || e.DurationKnown || e.DurationSec != 0
			}
			if t.activeRuns > 0 {
				t.activeRuns--
			}
		case state.EventWorkerRunCompleted:
			if t.activeRuns > 0 {
				t.activeRuns--
			}
			if inside {
				countResult(&r, t, e.Detail)
				t.DurationSec += e.DurationSec
				t.HasDuration = t.HasDuration || e.DurationKnown || e.DurationSec != 0
			}
		case state.EventReviewSaved:
			if inside {
				t.Reviews++
			}
		case state.EventWorkerIntervened:
			if inside {
				t.Interventions[e.Kind]++
				r.Summary.Interventions[e.Kind]++
			}
		case state.EventWorktreeCleaned:
			if e.Detail == "merged" || e.Detail == "fresh" || e.Detail == "prune" {
				t.Cleaned = e.Detail
			}
		}
	}
	rework, runs, failures, added := 0, 0, 0, 0
	for _, t := range tasks {
		if !t.selected {
			continue
		}
		r.Tasks = append(r.Tasks, *t)
		runs += t.Runs + t.StartFailures
		r.Summary.StartFailures += t.StartFailures
		if !t.AddedAt.Before(from) {
			added++
		}
		failures += t.Failures
		if t.Rework > 0 && !t.AddedAt.Before(from) {
			rework++
		}
	}
	sort.Float64s(leads)
	if n := len(leads); n > 0 {
		r.Summary.MedianLeadTimeSec = (leads[(n-1)/2] + leads[n/2]) / 2
		r.Summary.MaxLeadTimeSec = leads[n-1]
	}
	if added > 0 {
		r.Summary.ReworkRatio = float64(rework) / float64(added)
	}
	if runs > 0 {
		r.Summary.RunFailureRate = float64(failures) / float64(runs)
	}
	return r
}

// RunResult는 worker_run_completed·worker_run_failed 이벤트 요약 끝의 " · result <값>"을 읽는다.
// 없으면(이 기능 전 이벤트·대화형 실행·시작 실패) 빈 문자열이다.
func RunResult(detail string) string {
	_, after, ok := strings.Cut(detail, " · result ")
	if !ok {
		return ""
	}
	switch after {
	case "done", "partial", "blocked", "missing", "invalid":
		return after
	}
	return ""
}

func countResult(r *Report, t *Task, detail string) {
	if res := RunResult(detail); res != "" {
		t.RunResults[res]++
		r.Summary.RunResults[res]++
	}
}
