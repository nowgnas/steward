package status

import (
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

func TestEventColor(t *testing.T) {
	tests := []struct{ typ, status, want string }{
		{state.EventWorkerRunFailed, "", colorRed},
		{state.EventCLILimited, "", colorRed},
		{state.EventReviewFailed, "", colorRed},
		{state.EventReviewUnknown, "", colorRed},
		{state.EventNotifyFailed, "", colorRed},
		{state.EventWorkerRunCompleted, "", colorGreen},
		{state.EventCLIRecovered, "", colorGreen},
		{state.EventReviewPassed, "", colorGreen},
		{state.EventReviewSaved, "", colorGreen},
		{state.EventNotifySent, "", colorGreen},
		{state.EventWorkerRunStarted, "", colorBlue},
		{state.EventWorkerAdded, "", colorBlue},
		{state.EventWorkerUpdated, worker.StatusRunning, colorBlue},
		{state.EventWorkerUpdated, worker.StatusReviewing, colorYellow},
		{state.EventWorkerUpdated, worker.StatusReview, colorYellow},
		{state.EventWorkerUpdated, worker.StatusBlocked, colorRed},
		{state.EventWorkerUpdated, worker.StatusDone, colorGreen},
		{state.EventWorkerUpdated, worker.StatusWaiting, colorDim},
		{state.EventWorkerUpdated, "", colorDim},
		{state.EventWorkerUpdated, "unknown", colorDim},
		{state.EventReviewRecorded, "", colorDim},
		{state.EventWorkerRemoved, "", colorDim},
		{"unknown", worker.StatusRunning, colorDim},
	}
	for _, tt := range tests {
		t.Run(tt.typ+"/"+tt.status, func(t *testing.T) {
			if got := eventColor(state.Event{Type: tt.typ, Status: tt.status}); got != tt.want {
				t.Errorf("eventColor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestRenderEventColorScope(t *testing.T) {
	s := Snapshot{Events: []state.Event{{Type: state.EventWorkerUpdated, Status: worker.StatusRunning, Slug: "sample", Detail: "detail"}}}
	var on, off strings.Builder
	renderEvents(&on, painter{color: true, width: 120}, s)
	renderEvents(&off, painter{width: 120}, s)
	if !strings.Contains(on.String(), colorBlue+state.EventWorkerUpdated+colorReset) {
		t.Fatal("event type must be blue")
	}
	if !strings.Contains(on.String(), colorBold+"sample"+colorReset) || !strings.Contains(on.String(), "running · detail\n") {
		t.Fatal("slug and summary formatting changed")
	}
	stripped := on.String()
	for _, c := range []string{colorReset, colorDim, colorBold, colorBlue, colorCyan} {
		stripped = strings.ReplaceAll(stripped, c, "")
	}
	if stripped != off.String() || strings.Contains(off.String(), "\x1b[") {
		t.Fatal("color must not change plain output")
	}
}
