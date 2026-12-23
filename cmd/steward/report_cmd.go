package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/report"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
)

func (a app) runReport(args []string) int {
	fs := newFlagSet("report")
	since := fs.String("since", "", "")
	fromArg := fs.String("from", "", "")
	toArg := fs.String("to", "", "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) > 0 {
		return a.usage("report [--since <duration>|--from <RFC3339> --to <RFC3339>] [--json]")
	}
	to := a.clock().UTC()
	from := to.Add(-7 * 24 * time.Hour)
	if *since != "" {
		if *fromArg != "" || *toArg != "" {
			return a.usage("--since conflicts with --from/--to")
		}
		value := *since
		if strings.HasSuffix(value, "d") {
			n, e := strconv.ParseFloat(strings.TrimSuffix(value, "d"), 64)
			if e != nil || n <= 0 || n > 365000 {
				return a.usage("invalid duration")
			}
			value = fmt.Sprintf("%gh", n*24)
		}
		d, e := time.ParseDuration(value)
		if e != nil || d <= 0 {
			return a.usage("invalid duration")
		}
		from = to.Add(-d)
	}
	if *fromArg != "" || *toArg != "" {
		from, err = time.Parse(time.RFC3339, *fromArg)
		if err != nil {
			return a.usage("invalid --from")
		}
		if *toArg != "" {
			to, err = time.Parse(time.RFC3339, *toArg)
		}
		if err != nil || !from.Before(to) {
			return a.usage("invalid --to")
		}
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	events, err := state.Open(cfg.StateDir).ListEvents(0)
	if err != nil {
		return a.fail(err)
	}
	r := report.Build(events, from.UTC(), to.UTC())
	if *asJSON {
		return a.writeJSON(r)
	}
	a.printReport(r)
	return exitOK
}

var reportKST = time.FixedZone("KST", 9*60*60)

func reportTime(t time.Time) string { return t.In(reportKST).Format("01-02 15:04") }
func counts(m map[string]int) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := []string{}
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", k, m[k]))
	}
	if len(parts) == 0 {
		return "-"
	}
	return strings.Join(parts, ", ")
}
func duration(sec float64) string {
	return status.ShortDuration(time.Duration(sec * float64(time.Second)))
}
func (a app) printReport(r report.Report) {
	fmt.Fprintf(a.stdout, "Report %s — %s (KST)\n", reportTime(r.From), reportTime(r.To))
	if r.OldestEventAt != nil && r.From.Before(*r.OldestEventAt) {
		fmt.Fprintf(a.stdout, "경고: 기간 시작이 가장 오래된 보존 이벤트(%s KST)보다 앞섭니다. 회전 등으로 기록이 누락되었을 수 있습니다.\n", reportTime(*r.OldestEventAt))
	}
	rows := [][]string{{"slug", "added", "lead", "runs", "failed", "start failed", "results", "rework", "blocked", "reviews", "interventions", "run", "cleaned"}}
	for _, t := range r.Tasks {
		lead, run := "-", "-"
		if t.LeadTimeSec != nil {
			lead = duration(*t.LeadTimeSec)
		}
		if t.HasDuration {
			run = duration(t.DurationSec)
		}
		rows = append(rows, []string{t.Slug, reportTime(t.AddedAt), lead, fmt.Sprint(t.Runs), fmt.Sprint(t.Failures), fmt.Sprint(t.StartFailures), counts(t.RunResults), fmt.Sprint(t.Rework), fmt.Sprint(t.Blocked), fmt.Sprint(t.Reviews), counts(t.Interventions), run, t.Cleaned})
	}
	writeTable(a.stdout, rows)
	s := r.Summary
	median, max := "-", "-"
	if s.Completed > 0 {
		median = duration(s.MedianLeadTimeSec)
		max = duration(s.MaxLeadTimeSec)
	}
	fmt.Fprintf(a.stdout, "\nCompleted: %d  Lead median/max: %s/%s  Rework ratio: %.2f  Run failure rate: %.2f  Start failures: %d\nInterventions: %s\nHook denied: %s\nHook denied by tool: %s\nCLI cooldowns: %s\n", s.Completed, median, max, s.ReworkRatio, s.RunFailureRate, s.StartFailures, counts(s.Interventions), counts(s.HookDenied), counts(s.HookDeniedByTool), counts(s.CLICooldowns))
	// 작업 결과는 워커 보고라 프로세스 실패율(Run failure rate)과 따로 보인다. missing·invalid는 완료로 세지 않는다.
	fmt.Fprintf(a.stdout, "Run results (worker-reported, separate from exit codes): %s\n", counts(s.RunResults))
}
