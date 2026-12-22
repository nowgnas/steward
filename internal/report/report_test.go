package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

func TestLifecycle(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	events := []state.Event{}
	add := func(sec int, typ, status string) {
		events = append(events, state.Event{Version: 1, At: base.Add(time.Duration(sec) * time.Second), Slug: "demo", Type: typ, Status: status})
	}
	add(0, state.EventWorkerAdded, "running")
	add(1, state.EventWorkerRunStarted, "")
	add(2, state.EventWorkerUpdated, "reviewing")
	add(3, state.EventWorkerUpdated, "running")
	add(4, state.EventWorkerUpdated, "review")
	add(5, state.EventWorkerUpdated, "running")
	add(6, state.EventWorkerUpdated, "blocked")
	add(7, state.EventWorkerRunFailed, "")
	events[len(events)-1].DurationSec = 6
	add(8, state.EventReviewSaved, "")
	add(9, state.EventWorkerIntervened, "")
	events[len(events)-1].Kind = "fix"
	add(10, state.EventWorkerUpdated, "done")
	add(11, state.EventWorktreeCleaned, "")
	events[len(events)-1].Detail = "merged"
	add(12, state.EventWorkerAdded, "running")
	add(13, state.EventWorkerUpdated, "done")
	dir := t.TempDir()
	for i, name := range []string{"events.jsonl.1", "events.jsonl"} {
		var data []byte
		part := events[:7]
		if i == 1 {
			part = events[7:]
		}
		for _, e := range part {
			b, _ := json.Marshal(e)
			data = append(data, append(b, '\n')...)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := state.Open(dir).ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	r := Build(loaded, base, base.Add(time.Minute))
	if len(r.Tasks) != 2 || r.Summary.Completed != 2 || r.Summary.MedianLeadTimeSec != 5.5 || r.Summary.MaxLeadTimeSec != 10 {
		t.Fatalf("%+v", r)
	}
	task := r.Tasks[0]
	if task.Rework != 2 || task.Blocked != 1 || task.Runs != 1 || task.Failures != 1 || task.DurationSec != 6 || task.Cleaned != "merged" || task.Reviews != 1 || task.Interventions["fix"] != 1 || r.Summary.ReworkRatio != 0.5 || r.Summary.RunFailureRate != 1 {
		t.Fatalf("%+v %+v", task, r.Summary)
	}
	r = Build(loaded, base.Add(10*time.Second), base.Add(12*time.Second))
	if len(r.Tasks) != 1 || r.Tasks[0].Runs != 0 || *r.Tasks[0].LeadTimeSec != 10 || r.Summary.Completed != 1 {
		t.Fatalf("filtered: %+v", r)
	}
	r = Build(nil, base, base.Add(time.Minute))
	if len(r.Tasks) != 0 || r.Tasks == nil || r.Summary.Completed != 0 {
		t.Fatal(r)
	}
}

func TestLifecycleBoundariesAndStartFailures(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	events := []state.Event{}
	add := func(n int, typ, status, detail string) {
		events = append(events, state.Event{At: base.Add(time.Duration(n) * time.Minute), Slug: "job", Type: typ, Status: status, Detail: detail})
	}
	add(0, state.EventWorkerAdded, "running", "")
	add(1, state.EventWorkerUpdated, "done", "")
	add(2, state.EventWorkerUpdated, "running", "")
	add(3, state.EventWorkerRunFailed, "", "start failed")
	add(4, state.EventWorkerRunStarted, "", "")
	add(5, state.EventWorkerRunCompleted, "", "")
	add(6, state.EventWorkerRemoved, "", "")
	add(7, state.EventWorkerRunFailed, "", "start failed")
	add(8, state.EventWorkerAdded, "running", "")
	add(9, state.EventWorktreeCleaned, "", "prune")
	r := Build(events, base, base.Add(time.Hour))
	if len(r.Tasks) != 2 || r.Tasks[0].Rework != 1 || *r.Tasks[0].LeadTimeSec != 60 || r.Tasks[0].HasDuration || r.Summary.StartFailures != 1 || r.Summary.RunFailureRate != 0.5 || r.Summary.ReworkRatio != 0.5 || r.Tasks[1].Cleaned != "prune" || r.OldestEventAt == nil {
		t.Fatalf("%+v %+v", r, r.Tasks)
	}
	r = Build(events, base.Add(time.Minute), base.Add(time.Hour))
	if r.Summary.ReworkRatio != 0 {
		t.Fatal(r.Summary)
	}
}
