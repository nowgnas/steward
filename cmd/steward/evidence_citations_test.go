package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
)

// TestWorkerRunEvidenceCitations는 코드 변경 없는 조사·문서 작업에서도 결과 줄에 인용한 파일·줄·커밋을 확인하고,
// 없는 인용은 status 확인 필요로 올리며, 있는 인용만이면 올리지 않고, 기록에 파일 이름을 남기지 않는지 본다.
func TestWorkerRunEvidenceCitations(t *testing.T) {
	wt, bin := workerEnv(t)
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "codex", "--worktree", wt); code != exitOK {
		t.Fatalf("add: %s", stderr)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	// 전체 40자 해시를 쓴다. 짧은 해시는 실행마다 달라 숫자나 a~f 한쪽만으로 이뤄지면(9자에서 약 1.5%)
	// 커밋 인용으로 세지 않아 테스트가 간헐적으로 실패한다. 40자에서 그럴 확률은 무시할 만하다.
	out, err := exec.Command("git", "-C", wt, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	if err := os.MkdirAll(wt+"/docs", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wt+"/docs/found.md", []byte("a\nb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run := func(now time.Time, evidence string) (string, *state.EvidenceCheck) {
		t.Helper()
		writeScript(t, bin, "codex", `echo 'STEWARD_RESULT: {"status":"done","reason":"조사","evidence":"`+evidence+`"}'`)
		code, _, stderr := runAt(now, "worker", "run", "--cli", "codex", "--dir", wt, "--", "codex", "exec", "prompt text")
		if code != exitOK {
			t.Fatalf("exit = %d (%s)", code, stderr)
		}
		list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
		if err != nil || len(list) != 1 {
			t.Fatal(err)
		}
		return stderr, list[0].LastRun.EvidenceCheck
	}

	now := fixedNow.Add(time.Minute)
	stderr, c := run(now, "docs/found.md:2와 docs/secret-missing.md:3, 커밋 "+head+" 확인")
	if c == nil || c.CitationsChecked != 3 || c.CitationsMissing != 1 || c.CitationsUnverified != 0 ||
		!strings.Contains(strings.Join(c.Findings, ","), worker.FindingCitedMissing) {
		t.Fatalf("evidenceCheck = %+v", c)
	}
	if !strings.Contains(stderr, "근거에 인용한 파일·줄·커밋이 없음(1/3)") {
		t.Fatalf("stderr = %q", stderr)
	}
	if _, att, msg := runResultStatus(t, now, "job"); !att || !strings.Contains(msg, "cited files/lines/commits missing (1 of 3)") {
		t.Fatalf("attention = %v %q", att, msg)
	}
	// 대조 결과에는 개수만 남고 인용한 파일 이름은 없다(워커가 쓴 evidence 원문은 따로 보관됨).
	if raw, _ := json.Marshal(c); strings.Contains(string(raw), "secret-missing") || strings.Contains(string(raw), head) {
		t.Fatalf("대조 결과에 인용 이름이 남음: %s", raw)
	}

	// 있는 인용만이면 인용 때문에 확인 필요로 올리지 않는다(코드 변경이 없어도 확인함).
	now = fixedNow.Add(2 * time.Minute)
	_, c = run(now, "docs/found.md:1-2 확인, 커밋 "+head)
	if c == nil || c.CitationsChecked != 2 || c.CitationsMissing != 0 || strings.Contains(strings.Join(c.Findings, ","), "cited") {
		t.Fatalf("있는 인용: %+v", c)
	}
}
