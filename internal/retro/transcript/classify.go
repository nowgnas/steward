package transcript

import (
	"regexp"
	"strings"

	"github.com/nowgnas/steward/internal/retro"
)

// redacted는 마스킹한 자리에 넣는 값이다. 분류 키워드와 겹치지 않는다.
const redacted = "[REDACTED]"

// secretPatterns는 분류 전에 지우는 민감 값이다. 마스킹한 결과도 결과에 넣지 않지만, 토큰 안의 글자가 키워드로
// 잡히지 않게 하고 이후 실수로 본문이 흘러도 비밀값이 남지 않게 한다.
var secretPatterns = []*regexp.Regexp{
	// PEM 블록(끝 표시가 없으면 끝까지).
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]+-----(?s:.*?)(-----END [A-Z0-9 ]+-----|\z)`),
	// URL 자격 증명(scheme://user:pass@ 또는 scheme://token@).
	regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s/@:]+(:[^\s/@]*)?@`),
	regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{10,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{10,}`),
	regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{6,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)\s*[:=]\s*\S+`),
}

// Mask는 text의 민감 값을 [REDACTED]로 바꾼다.
func Mask(text string) string {
	for _, re := range secretPatterns {
		text = re.ReplaceAllString(text, redacted)
	}
	return text
}

// rule은 한 분류의 키워드다. ko는 부분 문자열, en은 단어 경계 정규식이다(모두 소문자 기준).
type rule struct {
	name string
	ko   []string
	en   *regexp.Regexp
}

func (r rule) match(lower string) bool {
	for _, k := range r.ko {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return r.en != nil && r.en.MatchString(lower)
}

// kindRules는 신호 종류별 키워드다. 한 발화에서 같은 종류는 키워드가 여럿 걸려도 1건이다.
var kindRules = []rule{
	{retro.KindRedo, []string{"다시 해", "다시해", "다시 작성", "다시 짜", "다시 만들", "다시 진행", "다시 시도", "다시 고쳐", "재작업", "처음부터", "한 번 더", "한번 더"},
		regexp.MustCompile(`\b(redo|redo it|try again|do it again|start over|one more time|rewrite it|retry)\b`)},
	{retro.KindReject, []string{"그게 아니", "그거 아니", "이게 아니", "이건 아니", "아니야", "아니라고", "아니요", "싫어", "되돌려", "원복", "롤백", "취소해", "하지 마", "하지마", "받아들일 수 없"},
		regexp.MustCompile(`^no([\s,.!]|$)|\b(revert|undo|roll ?back|that's not|not what i|don't do that|do not do that|rejected|reject|nope)\b`)},
	{retro.KindWrong, []string{"틀렸", "틀린", "잘못", "버그", "깨졌", "깨져", "안 돼", "안돼", "작동 안", "동작 안", "실패했", "실패하", "오작동", "엉뚱"},
		regexp.MustCompile(`\b(wrong|incorrect|broken|bug|buggy|doesn't work|does not work|not working|failed|failing|mistake)\b`)},
}

// categoryRules는 보조 카테고리 키워드다. 앞에서부터 처음 걸린 것을 쓰고, 없으면 other다.
var categoryRules = []rule{
	{"spec", []string{"요구", "지시", "의도", "스펙", "명세", "말한 대로", "말했잖", "말한 거", "요청한", "시킨"},
		regexp.MustCompile(`\b(spec|specs|requirements?|instructions?|i asked|i said|as requested|intended)\b`)},
	{"verify", []string{"테스트", "빌드", "검증", "컴파일", "린트", "돌려 보", "돌려보", "실행해 보", "실행해보"},
		regexp.MustCompile(`\b(tests?|build|verify|verified|compile|lint|ci)\b`)},
	{"scope", []string{"범위", "건드리지", "손대지", "불필요", "필요 없는", "필요없는", "다른 파일", "상관없는", "관련 없는"},
		regexp.MustCompile(`\b(scope|unrelated|don't touch|do not touch|only change|too much)\b`)},
	{"style", []string{"스타일", "포맷", "네이밍", "이름", "들여쓰기", "주석", "컨벤션", "가독성"},
		regexp.MustCompile(`\b(style|format|formatting|naming|indent|indentation|convention|readable|readability|comments?)\b`)},
}

// classify는 사용자 발화 하나를 마스킹한 뒤 걸린 신호 종류(중복 없음, redo·reject·wrong 순)와 카테고리를 돌려준다.
func classify(text string) (kinds []string, category string) {
	lower := strings.ToLower(Mask(text))
	lower = strings.NewReplacer("’", "'", "‘", "'").Replace(lower)
	for _, r := range kindRules {
		if r.match(lower) {
			kinds = append(kinds, r.name)
		}
	}
	if len(kinds) == 0 {
		return nil, ""
	}
	for _, r := range categoryRules {
		if r.match(lower) {
			return kinds, r.name
		}
	}
	return kinds, "other"
}
