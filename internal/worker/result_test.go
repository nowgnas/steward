package worker

import (
	"strings"
	"testing"
)

func TestParseResult(t *testing.T) {
	long := ResultMarker + ` {"status":"done","reason":"` + strings.Repeat("x", 5000) + `"}`
	cases := []struct {
		name, out, want string
		report          RunReport
	}{
		{"정상 완료", "작업했습니다\n" + ResultMarker + ` {"status":"done","reason":"테스트 통과","remaining":"","evidence":"go test ./... ok"}` + "\n",
			ResultDone, RunReport{Status: ResultDone, Reason: "테스트 통과", Evidence: "go test ./... ok"}},
		{"부분 완료", ResultMarker + ` {"status":"partial","reason":"API 부분만","remaining":"UI 연결"}`,
			ResultPartial, RunReport{Status: ResultPartial, Reason: "API 부분만", Remaining: "UI 연결"}},
		{"입력 누락으로 막힘", "notes/job.md를 찾을 수 없습니다\n" + ResultMarker + ` {"status":"blocked","reason":"입력 파일 없음"}`,
			ResultBlocked, RunReport{Status: ResultBlocked, Reason: "입력 파일 없음"}},
		{"결과 줄 없음(종료 0이어도 완료 아님)", "Error: input file not found\n", ResultMissing, RunReport{}},
		{"빈 출력", "", ResultMissing, RunReport{}},
		{"JSON 손상", ResultMarker + ` {"status":"done",`, ResultInvalid, RunReport{}},
		{"status 없음", ResultMarker + ` {"reason":"x"}`, ResultInvalid, RunReport{}},
		{"모르는 status", ResultMarker + ` {"status":"finished"}`, ResultInvalid, RunReport{}},
		{"status가 문자열 아님", ResultMarker + ` {"status":1}`, ResultInvalid, RunReport{}},
		{"뒤에 다른 값", ResultMarker + ` {"status":"done"} {"status":"blocked"}`, ResultInvalid, RunReport{}},
		{"너무 긴 줄", long, ResultInvalid, RunReport{}},
		{"안내 예시 줄을 되풀이만 함", "prompt echo:\n" + strings.TrimPrefix(ResultInstruction, "\n"), ResultInvalid, RunReport{}},
		{"마지막 결과 줄을 씀", ResultMarker + ` {"status":"blocked"}` + "\n...\n" + ResultMarker + ` {"status":"done"}`, ResultDone, RunReport{Status: ResultDone}},
		{"결과 줄 뒤 짧은 꼬리말", ResultMarker + ` {"status":"done"}` + "\n\ntokens used: 1234\n\n", ResultDone, RunReport{Status: ResultDone}},
		{"결과 줄 뒤 꼬리말 두 줄", ResultMarker + ` {"status":"done"}` + "\nfooter 1\nfooter 2\n", ResultDone, RunReport{Status: ResultDone}},
		{"결과 줄 뒤 출력이 더 이어짐", ResultMarker + ` {"status":"done"}` + "\n테스트 실패\nFAIL ./...\n다시 시도\n", ResultInvalid, RunReport{}},
		{"코드 블록 표시·대문자", "`" + ResultMarker + ` {"status":"DONE","extra":1}` + "`", ResultDone, RunReport{Status: ResultDone}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, rep := ParseResult(c.out)
			if got != c.want || rep != c.report {
				t.Fatalf("ParseResult = %q %+v, want %q %+v", got, rep, c.want, c.report)
			}
		})
	}
}

func TestParseResultSanitizes(t *testing.T) {
	out := ResultMarker + ` {"status":"partial","reason":"a\u001b[2Jb\n\tc  d","remaining":"` + strings.Repeat("가", 400) + `","evidence":"token=abc123 sk-abcdefghijklmnopqrstuv ghp_abcdefghijklmnopqrstuvwxyz Authorization: Bearer abcdefghijkl"}`
	got, rep := ParseResult(out)
	if got != ResultPartial {
		t.Fatalf("결과 = %q", got)
	}
	if rep.Reason != "a [2Jb c d" {
		t.Fatalf("제어 문자·공백 정리: %q", rep.Reason)
	}
	if r := []rune(rep.Remaining); len(r) != maxResultField+1 || r[len(r)-1] != '…' {
		t.Fatalf("길이 제한: %d", len(r))
	}
	for _, secret := range []string{"abc123", "sk-abc", "ghp_abc", "abcdefghijkl"} {
		if strings.Contains(rep.Evidence, secret) {
			t.Fatalf("비밀이 남음(%s): %q", secret, rep.Evidence)
		}
	}
	if !strings.Contains(rep.Evidence, "token=[REDACTED]") {
		t.Fatalf("가린 표시: %q", rep.Evidence)
	}
}

func TestWithResultInstruction(t *testing.T) {
	p := WithResultInstruction("# 작업\n고치기\n\n")
	if !strings.HasPrefix(p, "# 작업\n고치기\n\n---\n") || !strings.Contains(p, ResultMarker) {
		t.Fatalf("안내 = %q", p)
	}
	if WithResultInstruction(p) != p {
		t.Fatal("두 번 덧붙이면 안 됨")
	}
	if got, _ := ParseResult(p); got != ResultInvalid {
		t.Fatalf("안내 자체는 결과로 읽히면 안 됨: %q", got)
	}
	// 결과 줄 표기를 언급만 한 지시문에도 안내를 덧붙인다(안내 없이 실행돼 missing이 되지 않게).
	mention := "# 작업\n" + ResultMarker + " 파서를 고친다\n"
	if got := WithResultInstruction(mention); !strings.HasSuffix(got, ResultInstruction) {
		t.Fatalf("표기만 언급한 지시문 = %q", got)
	}
}

func TestNeedsCheck(t *testing.T) {
	for r, want := range map[string]bool{ResultDone: false, ResultUnchecked: false, "": false,
		ResultPartial: true, ResultBlocked: true, ResultMissing: true, ResultInvalid: true} {
		if NeedsCheck(r) != want {
			t.Fatalf("NeedsCheck(%q) != %v", r, want)
		}
	}
}

func TestRunReadsResult(t *testing.T) {
	res, _, _ := runFake(t, `echo working; echo 'STEWARD_RESULT: {"status":"done","reason":"ok"}'; exit 0`, false)
	if res.ExitCode != 0 || res.Result != ResultDone || res.Report.Reason != "ok" || res.Checked {
		t.Fatalf("결과 = %+v", res)
	}
	res, _, _ = runFake(t, `echo "input missing" >&2; exit 0`, false)
	if res.ExitCode != 0 || res.Result != ResultMissing {
		t.Fatalf("종료 0·결과 없음 = %+v", res)
	}
	// stderr의 결과 줄은 읽지 않는다(지시문을 stderr에 되풀이하는 CLI가 있음).
	res, _, _ = runFake(t, `echo 'STEWARD_RESULT: {"status":"done"}' >&2; exit 0`, false)
	if res.Result != ResultMissing {
		t.Fatalf("stderr 결과 줄 = %+v", res)
	}
	res, _, _ = runFake(t, `echo 'STEWARD_RESULT: {"status":"blocked","reason":"no input"}'; exit 3`, false)
	if res.ExitCode != 3 || res.Result != ResultBlocked || !res.Checked {
		t.Fatalf("비0 종료 = %+v", res)
	}
	res, _, _ = runFake(t, `echo 'STEWARD_RESULT: {"status":"done"}'; exit 0`, true)
	if res.Result != ResultUnchecked {
		t.Fatalf("대화형 = %+v", res)
	}
}
