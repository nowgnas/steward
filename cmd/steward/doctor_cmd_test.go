package main

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
)

// TestWorkerDoctor는 관리자 쪽에서는 쓸 수 있는 캐시 폴더가 codex 워커에서는 샌드박스에 막히는 것을 진단하고,
// 결과를 워커 기록·status에 남기는지, 아무것도 바꾸지 않는지 본다(실제 시스템 호출 사용, 네트워크 없음).
func TestWorkerDoctor(t *testing.T) {
	wt, bin := workerEnv(t)
	writeScript(t, bin, "codex", "exit 0")
	writeScript(t, bin, "make", "exit 0")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+basePath(t))
	if code, _, stderr := runAt(fixedNow, "worker", "add", "job", "--cli", "codex", "--worktree", wt); code != exitOK {
		t.Fatalf("add: %s", stderr)
	}
	cache := filepath.Join(t.TempDir(), "gradle-cache")
	if err := os.Mkdir(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("listen:", err)
	}
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)

	code, out, stderr := runAt(fixedNow, "worker", "doctor", "job", "--write", cache, "--port", port, "--cmd", "make test", "--json")
	if code != exitCheckFail {
		t.Fatalf("code=%d out=%s stderr=%s", code, out, stderr)
	}
	var rep struct {
		Blocking  int                `json:"blocking"`
		Diagnoses []worker.Diagnosis `json:"diagnoses"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range rep.Diagnoses {
		got[d.Kind] = d.Category
	}
	want := map[string]string{worker.NeedCLI: worker.DiagOK, worker.NeedWorktree: worker.DiagOK, worker.NeedWrite: worker.DiagPolicy,
		worker.NeedPort: worker.DiagUnverified, worker.NeedCmd: worker.DiagOK}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %s, want %s (%+v)", k, got[k], v, rep.Diagnoses)
		}
	}
	if rep.Blocking != 1 {
		t.Fatalf("blocking = %d", rep.Blocking)
	}
	list, err := state.Open(os.Getenv("STEWARD_STATE_DIR")).ListWorkers()
	if err != nil || len(list) != 1 || list[0].LastCheck == nil || len(list[0].LastCheck.Issues) != 2 ||
		list[0].LastCheck.Issues[0] != "write "+cache+": policy" || list[0].Status != worker.StatusRunning {
		t.Fatalf("기록 = %+v %v", list, err)
	}
	entries, _ := os.ReadDir(cache)
	if len(entries) != 0 {
		t.Fatal("진단이 캐시 폴더에 무언가를 씀")
	}

	// status는 같은 요약을 워커 줄 아래에 보인다.
	code, out, _ = runAt(fixedNow, "status", "--repo", t.TempDir(), "--width", "200")
	if code != exitOK || !strings.Contains(out, "env check job") || !strings.Contains(out, "write "+cache+": policy") {
		t.Fatalf("status: %d %s", code, out)
	}
	var s status.Snapshot
	_, js, _ := runAt(fixedNow, "status", "--json", "--repo", t.TempDir())
	if err := json.Unmarshal([]byte(js), &s); err != nil || len(s.Workers) != 1 || s.Workers[0].LastCheck == nil {
		t.Fatalf("status json: %v %+v", err, s.Workers)
	}

	// 텍스트 출력과 사용법 오류.
	code, out, _ = runAt(fixedNow, "worker", "doctor", "job", "--cmd", "make test")
	if code != exitOK || !strings.Contains(out, "[ok] cmd make test") || !strings.Contains(out, "문제 없음") {
		t.Fatalf("text: %d %s", code, out)
	}
	for _, args := range [][]string{{"worker", "doctor"}, {"worker", "doctor", "job", "--net", "https://x"}, {"worker", "doctor", "job", "--write", "rel"}} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code %d", args, code)
		}
	}
	if code, _, _ := runAt(fixedNow, "worker", "doctor", "nope"); code != exitError {
		t.Errorf("없는 워커: code %d", code)
	}
}
