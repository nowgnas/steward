package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
)

// statusGates는 status --json의 Attention 중 리뷰 게이트 slug와 reviewGates의 닫힘 이유를 돌려준다.
func statusGates(t *testing.T, now time.Time) (attention []string, closed map[string]string) {
	t.Helper()
	code, out, stderr := runAt(now, "status", "--json", "--repo", t.TempDir())
	if code != exitOK {
		t.Fatalf("status: %d %s", code, stderr)
	}
	var s struct {
		Attention []struct {
			Kind, Slug string
		} `json:"attention"`
		ReviewGates []struct {
			Slug, Closed, Reason string
		} `json:"reviewGates"`
	}
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatal(err)
	}
	closed = map[string]string{}
	for _, a := range s.Attention {
		if a.Kind == "review_gate" {
			attention = append(attention, a.Slug)
		}
	}
	for _, g := range s.ReviewGates {
		closed[g.Slug] = g.Closed + "|" + g.Reason
	}
	return attention, closed
}

// TestReviewDismiss는 이슈 #54의 사람 결정 경로를 확인한다: 불통과 판정만 사유와 함께 닫을 수 있고, 닫으면 Attention에서
// 빠지지만 통과로 바뀌지 않으며(reviewGates에 dismissed와 사유), 새 불통과는 다시 Attention에 오른다.
func TestReviewDismiss(t *testing.T) {
	workerEnv(t) // worktree job이 있는 저장소
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	// 판정 전: 닫을 것이 없다.
	if code, _, stderr := runAt(fixedNow, "review", "dismiss", "--slug", "job", "--reason", "x"); code != exitError || !strings.Contains(stderr, "닫을 리뷰 게이트") {
		t.Fatalf("판정 없음: %d %q", code, stderr)
	}
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet"); code != exitCheckFail {
		t.Fatalf("불통과여야 함: %d", code)
	}
	// 사용법 오류: 사유 없음·공백뿐·너무 김·잘못된 slug·위치 인자.
	for _, args := range [][]string{
		{"--slug", "job"},
		{"--slug", "job", "--reason", "   "},
		{"--slug", "job", "--reason", strings.Repeat("가", maxDismissReason+1)},
		{"--slug", "Bad Slug", "--reason", "x"},
		{"--slug", "job", "--reason", "x", "extra"},
	} {
		if code, _, _ := runAt(fixedNow, append([]string{"review", "dismiss"}, args...)...); code != exitUsage {
			t.Errorf("%v: 사용법 오류여야 함: %d", args, code)
		}
	}
	later := fixedNow.Add(time.Minute)
	if att, _ := statusGates(t, later); strings.Join(att, ",") != "job" {
		t.Fatalf("dismiss 전 attention = %v", att)
	}
	code, out, _ := runAt(later, "review", "dismiss", "--slug", "job", "--reason", "  사용자가 리뷰를\n직접 하기로 함 ", "--json")
	var res struct {
		Slug, Result, Reason string
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil || code != exitOK || res.Result != "failed" || res.Reason != "사용자가 리뷰를 직접 하기로 함" {
		t.Fatalf("dismiss: %d %q", code, out)
	}
	att, closed := statusGates(t, later.Add(time.Minute))
	if len(att) != 0 || closed["job"] != "dismissed|사용자가 리뷰를 직접 하기로 함" {
		t.Fatalf("dismiss 뒤: attention=%v gates=%v", att, closed)
	}
	// 이미 닫힌 판정은 다시 닫지 않는다(처음 사유가 바뀌지 않음).
	if code, _, stderr := runAt(later.Add(time.Minute), "review", "dismiss", "--slug", "job", "--reason", "다른 사유"); code != exitError || !strings.Contains(stderr, "이미 닫혀") {
		t.Fatalf("두 번째 dismiss: %d %q", code, stderr)
	}
	if _, closed := statusGates(t, later.Add(time.Minute)); closed["job"] != "dismissed|사용자가 리뷰를 직접 하기로 함" {
		t.Fatalf("사유가 바뀜: %v", closed)
	}
	// 새 불통과는 다시 Attention에 오른다.
	if code, _, _ := runAt(later.Add(2*time.Minute), "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet"); code != exitCheckFail {
		t.Fatal("두 번째 check")
	}
	if att, _ := statusGates(t, later.Add(3*time.Minute)); strings.Join(att, ",") != "job" {
		t.Fatalf("새 불통과는 다시 열려야 함: %v", att)
	}
	// 통과 뒤에는 닫을 것이 없다.
	runAt(later.Add(4*time.Minute), "review", "check", "--slug", "job", "--cli", "codex", "--model", "gpt-6-sol")
	if code, _, _ := runAt(later.Add(5*time.Minute), "review", "dismiss", "--slug", "job", "--reason", "x"); code != exitError {
		t.Fatalf("통과 뒤 dismiss는 오류: %d", code)
	}
	evs, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range evs {
		if e.Type == state.EventReviewDismissed {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("review_dismissed 이벤트 %d개", n)
	}
}

// TestWorkerDoneRemoveKeepsWorktree는 #54 수용 기준: 완료한 워커의 기록을 지워도 worktree와 미커밋 변경은 그대로이고,
// 그 워커의 지난 리뷰 게이트 불통과는 Attention에서 빠진다.
func TestWorkerDoneRemoveKeepsWorktree(t *testing.T) {
	wt, _ := workerEnv(t)
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet")
	dirty := filepath.Join(wt, "uncommitted.txt")
	if err := os.WriteFile(dirty, []byte("keep me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t1 := fixedNow.Add(time.Minute)
	if code, _, stderr := runAt(t1, "worker", "update", "job", "--status", "done", "--force"); code != exitOK {
		t.Fatalf("done: %d %s", code, stderr)
	}
	if att, closed := statusGates(t, t1); len(att) != 0 || !strings.HasPrefix(closed["job"], "worker_done|") {
		t.Fatalf("done 뒤: %v %v", att, closed)
	}
	if code, _, stderr := runAt(t1.Add(time.Minute), "worker", "remove", "job"); code != exitOK {
		t.Fatalf("remove: %d %s", code, stderr)
	}
	if att, closed := statusGates(t, t1.Add(2*time.Minute)); len(att) != 0 || !strings.HasPrefix(closed["job"], "worker_removed|") {
		t.Fatalf("remove 뒤: %v %v", att, closed)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "keep me\n" {
		t.Fatalf("미커밋 파일이 남아야 함: %v %q", err, data)
	}
	if out, err := exec.Command("git", "-C", wt, "status", "--porcelain").Output(); err != nil || !strings.Contains(string(out), "uncommitted.txt") {
		t.Fatalf("worktree가 남아야 함: %v %q", err, out)
	}
}

// TestReviewDismissAppendFailure는 dismiss 이벤트를 기록하지 못하면 명령이 실패하고 성공 출력을 내지 않는지 본다.
func TestReviewDismissAppendFailure(t *testing.T) {
	workerEnv(t)
	runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet")
	for _, asJSON := range []bool{false, true} {
		var stdout, stderr bytes.Buffer
		a := app{stdin: strings.NewReader(""), stdout: &stdout, stderr: &stderr, now: func() time.Time { return fixedNow.Add(time.Minute) },
			appendEvent: func(state.Event) error { return errors.New("disk full") }}
		args := []string{"review", "dismiss", "--slug", "job", "--reason", "x"}
		if asJSON {
			args = append(args, "--json")
		}
		if code := a.run(args); code != exitError || stdout.Len() != 0 || !strings.Contains(stderr.String(), "disk full") {
			t.Fatalf("json=%v: code=%d stdout=%q stderr=%q", asJSON, code, stdout.String(), stderr.String())
		}
	}
	if att, _ := statusGates(t, fixedNow.Add(2*time.Minute)); strings.Join(att, ",") != "job" {
		t.Fatalf("기록 실패면 열린 채여야 함: %v", att)
	}
}

// TestReviewDismissRejectsClosedByDone은 판정 뒤 done으로 닫힌 판정을 dismiss로 덮어쓰지 않는지 본다.
func TestReviewDismissRejectsClosedByDone(t *testing.T) {
	workerEnv(t)
	runAt(fixedNow, "worker", "add", "job", "--cli", "claude")
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet")
	runAt(fixedNow.Add(time.Minute), "worker", "update", "job", "--status", "done", "--force")
	if code, _, stderr := runAt(fixedNow.Add(2*time.Minute), "review", "dismiss", "--slug", "job", "--reason", "x"); code != exitError || !strings.Contains(stderr, "worker_done") {
		t.Fatalf("done으로 닫힌 판정 dismiss: %d %q", code, stderr)
	}
}

// TestReviewGateSurvivesEventRotation은 이슈 #111: 불통과 판정 뒤 events.jsonl이 1MB 회전을 여러 번 해도(한 세대만
// 남음) 활성 워커의 게이트가 Attention에 남고, review dismiss가 그 판정을 찾아 닫으며, 닫은 결정도 다시 회전한 뒤 남는지 본다.
func TestReviewGateSurvivesEventRotation(t *testing.T) {
	workerEnv(t)
	dir := os.Getenv("STEWARD_STATE_DIR")
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "claude"); code != exitOK {
		t.Fatalf("worker add: %d %s", code, stderr)
	}
	runAt(fixedNow, "review", "record", "--slug", "job", "--cli", "claude", "--model", "opus")
	if code, _, _ := runAt(fixedNow, "review", "check", "--slug", "job", "--cli", "claude", "--model", "sonnet"); code != exitCheckFail {
		t.Fatalf("불통과여야 함: %d", code)
	}
	// 다른 작업의 이벤트가 1MB를 넘게 쌓인 뒤 새 이벤트가 남으면 한 번 돌아간다.
	line := `{"version":1,"at":"2026-12-21T05:00:00Z","type":"worker_updated","slug":"other","status":"running"}` + "\n"
	filler := []byte(strings.Repeat(line, (1<<20)/len(line)+1))
	at := fixedNow
	rotate := func() {
		t.Helper()
		f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(filler); err != nil {
			t.Fatal(err)
		}
		f.Close()
		at = at.Add(time.Minute)
		if code, _, stderr := runAt(at, "review", "record", "--slug", "other", "--cli", "claude", "--model", "opus"); code != exitOK {
			t.Fatalf("record: %d %s", code, stderr)
		}
	}
	hasVerdict := func() bool {
		evs, err := state.Open(dir).ListEvents(0)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evs {
			if e.Type == state.EventReviewFailed && e.Slug == "job" {
				return true
			}
		}
		return false
	}
	for i := 0; i < 3; i++ {
		rotate()
	}
	if hasVerdict() {
		t.Fatal("테스트 전제: 판정이 events.jsonl·.1에서 지워졌어야 함")
	}
	if att, closed := statusGates(t, at); strings.Join(att, ",") != "job" || closed["job"] != "|" {
		t.Fatalf("회전 뒤 활성 워커의 불통과는 열려 있어야 함: attention=%v gates=%v", att, closed)
	}
	if code, _, stderr := runAt(at, "review", "dismiss", "--slug", "job", "--reason", "사람이 직접 리뷰"); code != exitOK {
		t.Fatalf("회전 뒤 dismiss: %d %q", code, stderr)
	}
	for i := 0; i < 3; i++ {
		rotate()
	}
	att, closed := statusGates(t, at)
	if len(att) != 0 || closed["job"] != "dismissed|사람이 직접 리뷰" {
		t.Fatalf("회전 뒤에도 dismiss가 남아야 함: attention=%v gates=%v", att, closed)
	}
	if code, _, stderr := runAt(at, "review", "dismiss", "--slug", "job", "--reason", "다른 사유"); code != exitError || !strings.Contains(stderr, "이미 닫혀") {
		t.Fatalf("두 번째 dismiss: %d %q", code, stderr)
	}
}

// TestReviewDismissHistoryUnreadable은 Codex 리뷰(#111): review-gates.json을 읽지 못하면 '판정 없음'으로 처리하지 않고
// 확인할 수 없다며 실패하고, dismiss 이벤트도 남기지 않는지 본다.
func TestReviewDismissHistoryUnreadable(t *testing.T) {
	workerEnv(t)
	dir := os.Getenv("STEWARD_STATE_DIR")
	if err := os.WriteFile(filepath.Join(dir, "review-gates.json"), []byte(`{"version":1,"events":[`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runAt(fixedNow, "review", "dismiss", "--slug", "job", "--reason", "사람이 직접 리뷰")
	if code != exitError || !strings.Contains(stderr, "확인할 수 없어") || strings.Contains(stderr, "판정이 없습니다") {
		t.Fatalf("dismiss: %d %q", code, stderr)
	}
	evs, err := state.Open(dir).ListEvents(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range evs {
		if e.Type == state.EventReviewDismissed {
			t.Fatalf("dismiss 이벤트를 남김: %+v", e)
		}
	}
}
