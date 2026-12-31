package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// workerStatusOf는 workers.json의 slug 상태다.
func workerStatusOf(t *testing.T, slug string) string {
	t.Helper()
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range list {
		if w.Slug == slug {
			return w.Status
		}
	}
	return ""
}

// doneEvents는 slug가 done으로 바뀐 worker_updated 이벤트의 detail이다.
func doneEvents(t *testing.T, slug string) []string {
	t.Helper()
	evs, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		if e.Type == state.EventWorkerUpdated && e.Slug == slug && e.Status == worker.StatusDone {
			out = append(out, e.Detail)
		}
	}
	return out
}

// TestWorkerDoneOpenGateNeedsForce는 #109: 불통과·판단 불가 리뷰 게이트가 열려 있으면 --force 없는 done 전환을
// 거부하고(상태·이벤트 그대로), --force로 넘기면 경고와 함께 그 사실을 이벤트에 남기는지 본다.
func TestWorkerDoneOpenGateNeedsForce(t *testing.T) {
	for _, tc := range []struct{ name, model, label, result string }{
		{"불통과", "sonnet", "불통과", "failed"},
		{"판단 불가", "mystery-model-9", "판단 불가", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workerEnv(t)
			runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
			runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
			runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", tc.model)
			t1 := fixedNow.Add(time.Minute)
			code, stdout, stderr := runAt(t1, "worker", "update", "job", "--status", "done")
			if code != exitError || stdout != "" || !strings.Contains(stderr, tc.label) ||
				!strings.Contains(stderr, "steward review dismiss --slug job") || !strings.Contains(stderr, "--force") {
				t.Fatalf("열린 게이트 done: code=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if got := workerStatusOf(t, "job"); got != worker.StatusRunning {
				t.Fatalf("거부 뒤 상태 = %q", got)
			}
			if d := doneEvents(t, "job"); len(d) != 0 {
				t.Fatalf("거부 뒤 done 이벤트: %v", d)
			}
			if att, _ := statusGates(t, t1); strings.Join(att, ",") != "job" {
				t.Fatalf("거부 뒤 게이트는 열린 채: %v", att)
			}

			code, _, stderr = runAt(t1.Add(time.Minute), "worker", "update", "job", "--status", "done", "--force")
			if code != exitOK || !strings.Contains(stderr, "--force로 완료") || strings.Contains(stderr, "리뷰 기록(review check 판정)이 없습니다") {
				t.Fatalf("--force done: code=%d stderr=%q", code, stderr)
			}
			if d := doneEvents(t, "job"); len(d) != 1 || d[0] != "Running → Done · forced past open review gate ("+tc.result+")" {
				t.Fatalf("--force done 이벤트 detail: %q", d)
			}
			if att, closed := statusGates(t, t1.Add(2*time.Minute)); len(att) != 0 || !strings.HasPrefix(closed["job"], "worker_done|") {
				t.Fatalf("--force done 뒤 게이트: %v %v", att, closed)
			}
		})
	}
}

// TestWorkerDoneAfterDismissOrPass는 dismiss로 닫았거나 마지막 판정이 통과면 --force 없이 done이 되고 경고가 없는지 본다.
func TestWorkerDoneAfterDismissOrPass(t *testing.T) {
	for _, tc := range []struct {
		name  string
		after []string
	}{
		{"dismiss", []string{"review", "dismiss", "--slug", "job", "--reason", "사용자가 재리뷰 생략"}},
		{"재리뷰 통과", []string{"review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workerEnv(t)
			runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
			runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
			runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet")
			if code, _, stderr := runAt(fixedNow, tc.after...); code != exitOK {
				t.Fatalf("%v: %d %s", tc.after, code, stderr)
			}
			code, _, stderr := runAt(fixedNow.Add(time.Minute), "worker", "update", "job", "--status", "done")
			if code != exitOK || stderr != "" {
				t.Fatalf("done: code=%d stderr=%q", code, stderr)
			}
			if d := doneEvents(t, "job"); len(d) != 1 || d[0] != "Running → Done" {
				t.Fatalf("done 이벤트 detail: %q", d)
			}
		})
	}
}

// TestWorkerDoneWarnings는 근거 대조 불일치와 리뷰 기록 0건은 막지 않고 stderr 경고만 내며 종료 코드 0인지,
// "확인 못 함" 항목·이미 확인한 실행 결과는 경고하지 않는지 본다.
func TestWorkerDoneWarnings(t *testing.T) {
	setRun := func(t *testing.T, checked bool, findings ...string) {
		t.Helper()
		err := state.Open(os.Getenv("STEWARD_STATE_DIR")).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
			for i := range cur {
				cur[i].LastRun = &state.WorkerRun{At: fixedNow, Result: worker.ResultDone, Checked: checked,
					EvidenceCheck: &state.EvidenceCheck{Findings: findings}}
			}
			return cur, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	const noReview = "리뷰 기록(review check 판정)이 없습니다"
	cases := []struct {
		name     string
		reviewed bool
		checked  bool
		findings []string
		want     []string
		notWant  []string
	}{
		{name: "리뷰 0건", want: []string{noReview}},
		{name: "불일치", reviewed: true, findings: []string{worker.FindingNoTestChanges, worker.FindingEvidenceUnrecorded},
			want: []string{"확인하지 않은 불일치", worker.FindingNoTestChanges}, notWant: []string{worker.FindingEvidenceUnrecorded, noReview}},
		{name: "불일치+리뷰 0건", findings: []string{worker.FindingDoneWithoutChanges}, want: []string{worker.FindingDoneWithoutChanges, noReview}},
		{name: "확인 못 함만", reviewed: true, findings: []string{worker.FindingChangesUnknown}},
		{name: "이미 확인한 실행", reviewed: true, checked: true, findings: []string{worker.FindingNoTestChanges}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workerEnv(t)
			runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
			if tc.reviewed {
				runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
				runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
			}
			if tc.findings != nil {
				setRun(t, tc.checked, tc.findings...)
			}
			code, stdout, stderr := runAt(fixedNow.Add(time.Minute), "worker", "update", "job", "--status", "done")
			if code != exitOK || !strings.HasPrefix(stdout, "워커 job: Done") {
				t.Fatalf("done: code=%d stdout=%q stderr=%q", code, stdout, stderr)
			}
			if len(tc.want) == 0 && stderr != "" {
				t.Fatalf("경고가 없어야 함: %q", stderr)
			}
			for _, w := range tc.want {
				if !strings.Contains(stderr, w) {
					t.Fatalf("stderr에 %q 없음: %q", w, stderr)
				}
			}
			for _, w := range tc.notWant {
				if strings.Contains(stderr, w) {
					t.Fatalf("stderr에 %q가 있으면 안 됨: %q", w, stderr)
				}
			}
			if got := workerStatusOf(t, "job"); got != worker.StatusDone {
				t.Fatalf("상태 = %q", got)
			}
		})
	}
}

// TestWorkerDoneAgainSkipsGate는 이미 done인 워커를 다시 done으로 정하는 것은 전환이 아니므로(게이트를 닫지 않음)
// done 뒤에 나온 불통과 판정이 있어도 막거나 경고하지 않고 예전처럼 갱신만 하는지 본다.
func TestWorkerDoneAgainSkipsGate(t *testing.T) {
	workerEnv(t)
	runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
	runAt(fixedNow, "worker", "update", "job", "--status", "done")
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	runAt(fixedNow.Add(time.Minute), "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet")
	code, _, stderr := runAt(fixedNow.Add(2*time.Minute), "worker", "update", "job", "--status", "done")
	if code != exitOK || stderr != "" {
		t.Fatalf("다시 done: code=%d stderr=%q", code, stderr)
	}
	if att, _ := statusGates(t, fixedNow.Add(3*time.Minute)); strings.Join(att, ",") != "job" {
		t.Fatalf("다시 done은 게이트를 닫지 않음: %v", att)
	}
}
