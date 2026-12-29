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
	from, to, msg := parsePeriod(a.clock(), *since, *fromArg, *toArg, false)
	if msg != "" {
		return a.usage("%s", msg)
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

// parsePeriod는 --since·--from·--to로 [from, to) 기간을 정한다(기본: 지금까지 7일). 잘못되면 사용법 오류 문장을 돌려준다.
// --since는 Go 기간 또는 <N>d, --from·--to는 RFC3339이고 allowDate면 YYYY-MM-DD(KST 0시)도 받는다.
func parsePeriod(now time.Time, since, fromArg, toArg string, allowDate bool) (from, to time.Time, msg string) {
	to = now.UTC()
	from = to.Add(-7 * 24 * time.Hour)
	if since != "" {
		if fromArg != "" || toArg != "" {
			return from, to, "--since conflicts with --from/--to"
		}
		value := since
		if strings.HasSuffix(value, "d") {
			n, e := strconv.ParseFloat(strings.TrimSuffix(value, "d"), 64)
			if e != nil || n <= 0 || n > 365000 {
				return from, to, "invalid duration"
			}
			value = fmt.Sprintf("%gh", n*24)
		}
		d, e := time.ParseDuration(value)
		if e != nil || d <= 0 {
			return from, to, "invalid duration"
		}
		return to.Add(-d), to, ""
	}
	if fromArg == "" && toArg == "" {
		return from, to, ""
	}
	parse := func(s string) (time.Time, error) {
		if allowDate {
			if d, err := time.ParseInLocation("2006-01-02", s, reportKST); err == nil {
				return d, nil
			}
		}
		return time.Parse(time.RFC3339, s)
	}
	var err error
	if from, err = parse(fromArg); err != nil {
		return from, to, "invalid --from"
	}
	if toArg != "" {
		to, err = parse(toArg)
	}
	if err != nil || !from.Before(to) {
		return from, to, "invalid --to"
	}
	return from.UTC(), to.UTC(), ""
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
