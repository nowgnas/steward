package worker

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 워커가 스스로 보고하는 작업 결과다. 프로세스 종료 코드와 따로 기록한다.
// 종료 코드 0은 "프로세스가 정상 종료했다"는 뜻일 뿐 작업을 끝냈다는 뜻이 아니다(입력 파일을 못 찾아
// 아무것도 하지 않고 0으로 끝나는 CLI가 있다). 그래서 결과 줄이 없거나 형식이 틀리면 완료로 추정하지 않는다.
const (
	ResultDone    = "done"    // 맡은 일을 끝냈다고 보고함
	ResultPartial = "partial" // 일부만 끝냄(남은 일 있음)
	ResultBlocked = "blocked" // 막혀서 진행하지 못함
	// 아래 둘은 워커가 보고한 값이 아니라 steward가 붙이는 값이다(사람 확인 필요).
	ResultMissing = "missing" // 결과 줄이 없음
	ResultInvalid = "invalid" // 결과 줄이 있지만 형식이 틀림
	// ResultUnchecked는 대화형(터미널) 실행이라 출력을 읽지 않은 경우다. 확인 필요로 올리지 않는다.
	ResultUnchecked = "unchecked"
)

// ResultMarker는 워커가 출력 마지막 줄에 남기는 결과 줄의 머리다. 뒤에 JSON 객체 하나가 온다.
//
//	STEWARD_RESULT: {"status":"done","reason":"...","remaining":"...","evidence":"..."}
const ResultMarker = "STEWARD_RESULT:"

// 결과 필드 길이 한도(글자). 장문의 원문 로그가 상태 기록에 들어가지 않게 자른다.
const (
	maxResultLine = 4 << 10
	// resultTailLines는 결과 줄을 찾는 범위다(stdout의 마지막 비어 있지 않은 줄 몇 개). 결과 줄 뒤에 CLI가
	// 붙이는 짧은 꼬리말(토큰 사용량 등)만 허용하고, 결과 줄 뒤에 작업 출력이 더 이어지면 완료로 읽지 않는다.
	resultTailLines = 3
	maxResultReason = 200
	maxResultField  = 300
)

// RunReport는 워커가 보고한 결과다. 모든 문자열은 SanitizeResultText를 거친 값이다.
type RunReport struct {
	Status    string
	Reason    string
	Remaining string
	Evidence  string
}

// QuoteReportText는 워커가 쓴 결과 텍스트를 관리 쪽 출력에 실을 때 큰따옴표로 감싼다. 안의 큰따옴표·역슬래시·
// 제어 문자는 이스케이프되므로, 워커가 닫는 따옴표를 넣어 인용 밖의 steward 문장처럼 보이게 만들 수 없다.
// 워커 텍스트는 워커 스스로의 주장이라 관리 세션(AI일 수 있음)이 지시로 따르면 안 되는 데이터다.
func QuoteReportText(s string) string { return strconv.Quote(s) }

// NeedsCheck는 사람이 결과를 확인해야 하는 결과 값인지다(완료 보고와 대화형 실행만 아니다).
func NeedsCheck(result string) bool {
	switch result {
	case ResultDone, ResultUnchecked, "":
		return false
	}
	return true
}

// ResultInstruction은 worker start(headless)가 지시문 끝에 덧붙이는 안내다. 예시 줄의 status는
// 일부러 유효하지 않은 값(done|partial|blocked)이라, CLI가 지시문을 출력에 되풀이해도 완료로 읽히지 않는다.
const ResultInstruction = "\n\n---\n" + resultInstructionHead + " " +
	"작업을 마치면 출력의 맨 마지막 줄에 아래 형식의 결과 줄을 한 줄로 남기세요. " +
	"종료 코드와 별개로 이 줄로 완료·부분 완료·막힘을 판단합니다. 비밀(토큰·비밀번호)이나 긴 로그는 넣지 마세요.\n" +
	ResultMarker + ` {"status":"done|partial|blocked","reason":"한 줄 이유","remaining":"남은 일(없으면 빈 문자열)","evidence":"검증 근거(실행한 테스트 등)"}` + "\n" +
	"입력 파일을 찾지 못하는 등 시작하지 못했으면 status를 blocked로 적으세요."

// resultInstructionHead는 덧붙인 안내 문단의 머리다. 같은 지시문에 두 번 덧붙이지 않는 데 쓴다.
const resultInstructionHead = "[steward 결과 줄 안내]"

// WithResultInstruction은 지시문에 결과 줄 안내를 덧붙인다. 이미 steward가 덧붙인 안내가 있으면 그대로 둔다.
// 지시문이 결과 줄 표기(ResultMarker)를 언급만 해도(이 기능을 다루는 작업 등) 안내는 덧붙인다.
func WithResultInstruction(prompt string) string {
	if strings.Contains(prompt, resultInstructionHead) {
		return prompt
	}
	return strings.TrimRight(prompt, "\n") + ResultInstruction
}

// ParseResult는 워커 stdout(끝부분)의 마지막 비어 있지 않은 resultTailLines줄에서 마지막 결과 줄을 찾아 읽는다.
// 결과 줄이 없으면 ResultMissing, 결과 줄이 그보다 앞에만 있거나(결과 뒤에 출력이 더 이어짐) JSON이 아니거나
// status가 done·partial·blocked가 아니면 ResultInvalid를 돌려준다(이때 RunReport는 비어 있다).
func ParseResult(stdout string) (string, RunReport) {
	lines := strings.Split(stdout, "\n")
	seen := 0
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(strings.Trim(strings.TrimSpace(lines[i]), "`"))
		if line == "" {
			continue
		}
		seen++
		idx := strings.Index(line, ResultMarker)
		if idx < 0 {
			continue
		}
		if seen > resultTailLines {
			return ResultInvalid, RunReport{}
		}
		if len(line) > maxResultLine || !utf8.ValidString(line) {
			return ResultInvalid, RunReport{}
		}
		var v struct {
			Status    *string `json:"status"`
			Reason    *string `json:"reason"`
			Remaining *string `json:"remaining"`
			Evidence  *string `json:"evidence"`
		}
		dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(line[idx+len(ResultMarker):])))
		if err := dec.Decode(&v); err != nil || v.Status == nil || dec.More() {
			return ResultInvalid, RunReport{}
		}
		status := strings.ToLower(strings.TrimSpace(*v.Status))
		switch status {
		case ResultDone, ResultPartial, ResultBlocked:
		default:
			return ResultInvalid, RunReport{}
		}
		r := RunReport{Status: status}
		if v.Reason != nil {
			r.Reason = SanitizeResultText(*v.Reason, maxResultReason)
		}
		if v.Remaining != nil {
			r.Remaining = SanitizeResultText(*v.Remaining, maxResultField)
		}
		if v.Evidence != nil {
			r.Evidence = SanitizeResultText(*v.Evidence, maxResultField)
		}
		return status, r
	}
	return ResultMissing, RunReport{}
}

// secretPatterns는 결과 문자열에서 가리는 비밀 형태다. 완벽하지 않으므로 워커에게도 넣지 말라고 안내한다.
var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(api[_-]?key|access[_-]?key|secret|token|password|passwd|pwd)(\s*[:=]\s*)("[^"]*"|'[^']*'|\S+)`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]{8,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bxox[abprs]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
}

// SanitizeResultText는 제어 문자를 빼고 공백을 한 칸으로 줄인 뒤, 비밀로 보이는 값을 가리고 n글자로 자른다.
func SanitizeResultText(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == ' ' || r == '\u2028' || r == '\u2029'
	}), " ")
	for i, re := range secretPatterns {
		if i == 0 {
			s = re.ReplaceAllString(s, "${1}${2}[REDACTED]")
			continue
		}
		s = re.ReplaceAllString(s, "[REDACTED]")
	}
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
