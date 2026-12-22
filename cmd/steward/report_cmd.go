package main

import (
	"fmt"
	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/report"
	"github.com/nowgnas/steward/internal/state"
	"strconv"
	"strings"
	"time"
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
		to, err = time.Parse(time.RFC3339, *toArg)
		if err != nil || !from.Before(to) {
			return a.usage("invalid --to")
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	events, err := state.Open(cfg.StateDir).ListEvents(0)
	if err != nil {
		return a.fail(err)
	}
	r := report.Build(events, from, to)
	if *asJSON {
		return a.writeJSON(r)
	}
	a.printReport(r)
	return exitOK
}
func (a app) printReport(r report.Report) {
	fmt.Fprintf(a.stdout, "Report %s — %s\n", r.From.Format(time.RFC3339), r.To.Format(time.RFC3339))
	rows := [][]string{{"slug", "added", "lead(s)", "runs", "failed", "rework", "blocked", "reviews", "interventions", "run(s)", "cleaned"}}
	for _, t := range r.Tasks {
		lead := "-"
		if t.LeadTimeSec != nil {
			lead = fmt.Sprintf("%.1f", *t.LeadTimeSec)
		}
		rows = append(rows, []string{t.Slug, t.AddedAt.Format(time.RFC3339), lead, fmt.Sprint(t.Runs), fmt.Sprint(t.Failures), fmt.Sprint(t.Rework), fmt.Sprint(t.Blocked), fmt.Sprint(t.Reviews), fmt.Sprint(t.Interventions), fmt.Sprintf("%.3f", t.DurationSec), t.Cleaned})
	}
	writeTable(a.stdout, rows)
	s := r.Summary
	fmt.Fprintf(a.stdout, "\nCompleted: %d  Lead median/max(s): %.1f/%.1f  Rework ratio: %.2f  Run failure rate: %.2f\nInterventions: %v\nHook denied: %v\nCLI cooldowns: %v\n", s.Completed, s.MedianLeadTimeSec, s.MaxLeadTimeSec, s.ReworkRatio, s.RunFailureRate, s.Interventions, s.HookDenied, s.CLICooldowns)
}
