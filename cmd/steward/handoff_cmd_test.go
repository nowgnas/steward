package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/handoff"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/status"
)

func writeHandoff(t *testing.T, body string) string {
	t.Helper()
	p := handoff.Path(os.Getenv("STEWARD_STATE_DIR"))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestHandoffCheck(t *testing.T) {
	isolate(t)
	if code, out, _ := runAt(fixedNow, "handoff", "check"); code != exitOK || !strings.Contains(out, "인계 메모가 없습니다") {
		t.Fatalf("없는 메모: %d %q", code, out)
	}
	body := "# 관리 세션 인계 (갱신: " + fixedNow.In(route.KST).Format("2006-01-02 15:04") + " KST, 작성: abc123)\n" +
		"## 진행 중 요청\n- [R1] 이관 — slug: 없음, 다음: STG 검증, 근거: D1\n" +
		"## 결정 사항\n- [D1] STG 검증 (2026-12-20)\n- [D2] 단위 테스트만 (2026-12-21) 대체: D1\n"
	p := writeHandoff(t, body)
	code, out, stderr := runAt(fixedNow, "handoff", "check")
	if code != exitCheckFail || !strings.Contains(out, "충돌 1건") || !strings.Contains(out, "[충돌] R1 (line 3) R1 still follows D1, which D2 replaced") ||
		!strings.Contains(out, "작성 abc123") || strings.Contains(out, "STG") {
		t.Fatalf("text: %d %q %q", code, out, stderr)
	}
	code, out, _ = runAt(fixedNow, "handoff", "check", "--json")
	var rep struct {
		Version  int               `json:"version"`
		Exists   bool              `json:"exists"`
		Findings []handoff.Finding `json:"findings"`
	}
	if err := json.Unmarshal([]byte(out), &rep); err != nil || code != exitCheckFail || !rep.Exists || rep.Version != 1 ||
		len(rep.Findings) != 1 || rep.Findings[0].Kind != handoff.KindSupersededRef {
		t.Fatalf("json: %d %q %v", code, out, err)
	}
	before, _ := os.ReadFile(p)
	if string(before) != body {
		t.Fatal("검사가 메모를 바꾸면 안 됨")
	}

	// status는 충돌을 Attention에 올리고 handoff 결과를 담는다.
	code, out, _ = runAt(fixedNow, "status", "--json", "--repo", t.TempDir())
	var s status.Snapshot
	if err := json.Unmarshal([]byte(out), &s); err != nil || code != exitOK {
		t.Fatalf("status: %d %v", code, err)
	}
	found := false
	for _, a := range s.Attention {
		if a.Kind == status.AttentionHandoff && strings.Contains(a.Message, "R1 still follows D1") {
			found = true
		}
	}
	if !found || s.Handoff == nil || s.Handoff.Conflicts() != 1 {
		t.Fatalf("status attention = %+v handoff=%+v", s.Attention, s.Handoff)
	}

	// 최신 결정으로 고치면 통과한다.
	writeHandoff(t, strings.Replace(body, "다음: STG 검증, 근거: D1", "다음: 단위 테스트, 근거: D2", 1))
	if code, out, _ := runAt(fixedNow, "handoff", "check"); code != exitOK || !strings.Contains(out, "충돌·주의 없음") {
		t.Fatalf("고친 뒤: %d %q", code, out)
	}
	for _, args := range [][]string{{"handoff"}, {"handoff", "fix"}, {"handoff", "check", "extra"}} {
		if code, _, _ := runAt(fixedNow, args...); code != exitUsage {
			t.Errorf("%v: code %d", args, code)
		}
	}
}
