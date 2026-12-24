package worker

import (
	"regexp"
	"strings"
)

const (
	TaskSectionGoal         = "goal"
	TaskSectionScope        = "scope"
	TaskSectionAcceptance   = "acceptance"
	TaskSectionVerification = "verification"
	TaskSectionStop         = "stop"
)

var requiredTaskSections = []string{
	TaskSectionGoal,
	TaskSectionScope,
	TaskSectionAcceptance,
	TaskSectionVerification,
	TaskSectionStop,
}

var taskSectionMissingMessage = map[string]string{
	TaskSectionGoal:         "목표 섹션이 없거나 비어 있습니다",
	TaskSectionScope:        "범위 섹션이 없거나 비어 있습니다",
	TaskSectionAcceptance:   "완료 기준 섹션이 없거나 비어 있습니다",
	TaskSectionVerification: "검증 명령 섹션이 없거나 비어 있습니다",
	TaskSectionStop:         "멈출 조건 섹션이 없거나 비어 있습니다",
}

type TaskCheckWarning struct {
	Kind    string `json:"kind"`
	Section string `json:"section,omitempty"`
	Message string `json:"message"`
}

// TaskCheck는 지시문에 필수 섹션이 있는지 보고, checkTools이면 허용 도구 밖 검증 명령 경고를 붙인다.
func TaskCheck(prompt string, tools []string, checkTools bool) (warnings []TaskCheckWarning) {
	for _, key := range requiredTaskSections {
		if !taskSectionFilled(prompt, key) {
			warnings = append(warnings, TaskCheckWarning{
				Kind:    "missing",
				Section: key,
				Message: taskSectionMissingMessage[key],
			})
		}
	}
	if checkTools {
		for _, msg := range VerificationWarnings(prompt, tools) {
			warnings = append(warnings, TaskCheckWarning{Kind: "tool", Message: msg})
		}
	}
	return warnings
}

// TaskCheckMissingMessages는 허용 도구 검사 없이 빠진 섹션 경고 문구만 돌려준다(worker start dry-run용).
func TaskCheckMissingMessages(prompt string) []string {
	var out []string
	for _, w := range TaskCheck(prompt, nil, false) {
		out = append(out, w.Message)
	}
	return out
}

var (
	atxHeading  = regexp.MustCompile(`^\s{0,3}(#{1,6})\s+(.+?)\s*#*\s*$`)
	boldHeading = regexp.MustCompile(`^\s*\*\*([^*]+)\*\*\s*:?\s*(.*)$`)
	listItem    = regexp.MustCompile(`^\s*[-*+]\s+(.+)$`)
	labelLine   = regexp.MustCompile(`^\s*([^:#][^:]*?)\s*:\s*(.*)$`)
)

var optionalSectionBoundaryLabels = []string{
	"참고", "refs", "references", "see also",
}

func taskSectionFilled(prompt, want string) bool {
	content := taskSectionBodies(prompt)[want]
	return strings.TrimSpace(content) != ""
}

func taskSectionBodies(prompt string) map[string]string {
	bodies := make(map[string]string)
	var current string
	var buf []string
	fence := ""
	flush := func() {
		if current == "" {
			buf = nil
			return
		}
		text := strings.TrimSpace(strings.Join(buf, "\n"))
		if text != "" {
			if prev, ok := bodies[current]; ok && strings.TrimSpace(prev) != "" {
				// 첫 비어 있지 않은 내용을 유지한다.
			} else {
				bodies[current] = text
			}
		}
		buf = nil
	}
	for _, line := range strings.Split(prompt, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			marker := trimmed[:3]
			if fence == "" {
				fence = marker
			} else if fence == marker {
				fence = ""
			}
			if current != "" {
				buf = append(buf, line)
			}
			continue
		}
		if fence != "" {
			if current != "" {
				buf = append(buf, line)
			}
			continue
		}
		if atxHeading.MatchString(line) {
			flush()
			key, inline, ok := taskATXSection(atxHeading.FindStringSubmatch(line)[2])
			if ok {
				current = key
				if strings.TrimSpace(inline) != "" {
					buf = append(buf, inline)
				}
			} else {
				current = ""
			}
			continue
		}
		if key, inline, ok := taskSectionHeaderExact(line); ok {
			flush()
			current = key
			if strings.TrimSpace(inline) != "" {
				buf = append(buf, inline)
			}
			continue
		}
		if taskOptionalBoundaryLabel(line) {
			flush()
			current = ""
			continue
		}
		if current != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return bodies
}

// taskATXSection은 ATX 제목이 필수 섹션인지 본다. "## 목표: 한 줄"처럼 콜론 앞이 섹션 이름이면
// 콜론 뒤를 인라인 본문으로 돌려준다(라벨·굵게 형식과 같은 규칙). 콜론이 없으면 제목 전체로 판정하고,
// "## 검증 방법 (로컬)"처럼 공백 뒤에 붙은 말은 제목의 일부로 보아 본문으로 치지 않는다.
func taskATXSection(title string) (key, inline string, ok bool) {
	if i := strings.IndexAny(title, ":："); i >= 0 {
		label := title[:i]
		rest := strings.TrimSpace(strings.TrimLeft(title[i:], ":："))
		if key, ok := taskSectionKeyFlexible(normalizeTaskSectionTitle(label)); ok {
			return key, rest, true
		}
	}
	if key, ok := taskSectionKeyFlexible(normalizeTaskSectionTitle(title)); ok {
		return key, "", true
	}
	return "", "", false
}

func taskSectionHeaderExact(line string) (key, inline string, ok bool) {
	if m := boldHeading.FindStringSubmatch(line); m != nil {
		if key, ok := taskSectionKeyExact(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	if m := listItem.FindStringSubmatch(line); m != nil {
		if key, inline, ok := taskLabelSectionExact(m[1]); ok {
			return key, inline, true
		}
	}
	if m := labelLine.FindStringSubmatch(line); m != nil {
		if key, ok := taskSectionKeyExact(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	return "", "", false
}

func taskLabelSectionExact(text string) (key, inline string, ok bool) {
	text = strings.TrimSpace(text)
	if m := boldHeading.FindStringSubmatch(text); m != nil {
		if key, ok := taskSectionKeyExact(normalizeTaskSectionTitle(m[1])); ok {
			return key, m[2], true
		}
	}
	if i := strings.Index(text, ":"); i >= 0 {
		label := strings.TrimSpace(text[:i])
		rest := strings.TrimSpace(text[i+1:])
		if key, ok := taskSectionKeyExact(normalizeTaskSectionTitle(label)); ok {
			return key, rest, true
		}
	}
	if key, ok := taskSectionKeyExact(normalizeTaskSectionTitle(text)); ok {
		return key, "", true
	}
	return "", "", false
}

func taskOptionalBoundaryLabel(line string) bool {
	if m := labelLine.FindStringSubmatch(line); m != nil {
		if optionalBoundaryLabel(normalizeTaskSectionTitle(m[1])) {
			return true
		}
	}
	if m := listItem.FindStringSubmatch(line); m != nil {
		text := strings.TrimSpace(m[1])
		if i := strings.Index(text, ":"); i >= 0 {
			label := strings.TrimSpace(text[:i])
			if optionalBoundaryLabel(normalizeTaskSectionTitle(label)) {
				return true
			}
		}
	}
	return false
}

func optionalBoundaryLabel(norm string) bool {
	for _, opt := range optionalSectionBoundaryLabels {
		if norm == strings.ToLower(opt) {
			return true
		}
	}
	return false
}

func normalizeTaskSectionTitle(title string) string {
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "*_")
	title = strings.TrimSpace(title)
	return strings.ToLower(title)
}

func taskSectionKeyExact(norm string) (string, bool) {
	for _, key := range requiredTaskSections {
		for _, syn := range taskSectionSynonyms[key] {
			if norm == strings.ToLower(syn) {
				return key, true
			}
		}
	}
	return "", false
}

func taskSectionKeyFlexible(norm string) (string, bool) {
	for _, key := range requiredTaskSections {
		for _, syn := range taskSectionSynonyms[key] {
			if sectionTitleMatches(norm, syn) {
				return key, true
			}
		}
	}
	return "", false
}

func sectionTitleMatches(norm, syn string) bool {
	syn = strings.ToLower(syn)
	if norm == syn {
		return true
	}
	if strings.HasPrefix(norm, syn+" ") || strings.HasPrefix(norm, syn+"(") || strings.HasPrefix(norm, syn+"（") {
		return true
	}
	if strings.HasSuffix(norm, " "+syn) {
		return true
	}
	return false
}

var taskSectionSynonyms = map[string][]string{
	TaskSectionGoal: {
		"목표", "목적", "goal", "goals",
	},
	TaskSectionScope: {
		"범위", "범위 밖", "비범위", "scope", "out of scope", "non-scope", "non scope",
	},
	TaskSectionAcceptance: {
		"완료 기준", "완료 조건", "done means", "acceptance criteria", "acceptance",
	},
	TaskSectionVerification: {
		"검증", "검증 명령", "검증 방법", "test plan", "verification", "tests",
	},
	TaskSectionStop: {
		"멈출 조건", "중단 조건", "멈추고 물어볼", "stop and ask", "stop conditions", "when to stop", "stop",
	},
}
