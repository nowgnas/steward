package worker

import (
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worktree"
)

// 근거 대조 항목 코드(state.EvidenceCheck.Findings). 워커가 적은 근거(evidence)는 워커 스스로의 주장이라,
// steward가 본 사실(worktree 변경, 기록된 검증 실행)과 어긋나는 부분만 결정적 규칙으로 표시한다.
const (
	// FindingNoTestChanges: 코드(테스트가 아닌 소스) 변경은 있는데 테스트 파일 변경이 없음.
	FindingNoTestChanges = "no_test_changes"
	// FindingDoneWithoutChanges: 완료(done) 보고인데 기록된 기준 커밋 대비 변경 파일이 하나도 없음.
	FindingDoneWithoutChanges = "done_without_changes"
	// FindingNoEvidence: 근거(evidence)가 비어 있음.
	FindingNoEvidence = "no_evidence"
	// FindingEvidenceUnrecorded: 근거에 적힌 검증 명령의 실행이 기록에 없음(확인 못 함. 실패로 단정하지 않음).
	FindingEvidenceUnrecorded = "evidence_unrecorded"
	// FindingChangesUnknown: 변경 파일을 읽지 못함(worktree 없음 등. 확인 못 함).
	FindingChangesUnknown = "changes_unknown"
)

// findingLabels는 사람에게 보이는 짧은 설명이다(stderr 안내용).
var findingLabels = map[string]string{
	FindingNoTestChanges:      "테스트 변경 없음",
	FindingDoneWithoutChanges: "완료 보고지만 변경 없음",
	FindingNoEvidence:         "검증 근거 없음",
	FindingEvidenceUnrecorded: "근거에 적힌 검증이 기록에 없음(확인 못 함)",
	FindingChangesUnknown:     "변경 확인 못 함",
	FindingCitedMissing:       "근거에 인용한 파일·줄·커밋이 없음",
	FindingCitedUnverified:    "근거에 인용한 파일·커밋을 확인 못 함",
}

// FindingLabel은 항목 코드의 한국어 설명이다. 모르는 코드는 그대로 돌려준다.
func FindingLabel(code string) string {
	if l, ok := findingLabels[code]; ok {
		return l
	}
	return code
}

// FindingIsUnknown은 "확인 못 함" 항목(기록·변경을 읽지 못해 판단하지 못한 것)인지다. 이런 항목만으로는
// 불일치로 보지 않는다(기록에 없다는 것이 검증하지 않았다는 뜻은 아니다).
func FindingIsUnknown(code string) bool {
	return code == FindingEvidenceUnrecorded || code == FindingChangesUnknown || code == FindingCitedUnverified
}

// AddCitations는 인용 확인 결과를 대조 결과에 더한다. 없는 인용은 불일치(cited_missing), 확인하지 못한 인용은
// 확인 못 함(cited_unverified) 항목이다. 인용이 없으면 바꾸지 않는다.
func AddCitations(c *state.EvidenceCheck, r CitationResult) {
	if c == nil || r.Checked == 0 {
		return
	}
	c.CitationsChecked, c.CitationsMissing, c.CitationsUnverified = r.Checked, r.Missing, r.Unverified
	if r.Missing > 0 {
		c.Findings = append(c.Findings, FindingCitedMissing)
	}
	if r.Unverified > 0 {
		c.Findings = append(c.Findings, FindingCitedUnverified)
	}
}

// EvidenceMismatch는 대조 결과에 불일치 항목("확인 못 함" 제외)이 있는지다. 있으면 확인 필요로 올린다.
func EvidenceMismatch(c *state.EvidenceCheck) bool {
	if c == nil {
		return false
	}
	for _, f := range c.Findings {
		if !FindingIsUnknown(f) {
			return true
		}
	}
	return false
}

// ShouldCheckEvidence는 결과 값이 근거 대조 대상인지다. 워커가 일을 했다고 보고한 완료·부분 완료만 대조한다
// (막힘·결과 줄 없음·형식 오류는 이미 확인 필요로 오르고, 대화형은 출력을 읽지 않는다).
func ShouldCheckEvidence(result string) bool {
	return result == ResultDone || result == ResultPartial
}

// ConfirmedCommands는 근거의 검증 명령 중 기록으로 확인한 것이다. 명령별 확인(CommandsConfirmed) 전 기록은
// CommandsRecorded가 참이면 모든 명령을 확인한 것으로 읽는다.
func ConfirmedCommands(c *state.EvidenceCheck) []string {
	if c == nil {
		return nil
	}
	if len(c.CommandsConfirmed) > 0 {
		return c.CommandsConfirmed
	}
	if c.CommandsRecorded {
		return c.Commands
	}
	return nil
}

// EvidenceInput은 CheckEvidence의 입력이다.
type EvidenceInput struct {
	Result   string
	Evidence string
	// Changes는 기록된 기준 커밋 대비 변경 파일이다. ChangesErr가 있으면 쓰지 않는다.
	Changes    []worktree.FileChange
	ChangesErr error
	// RecordedCommands는 이 실행 동안 기록(events.jsonl)에 남은 검증 개입(worker intervene --kind test)의 메모에서
	// 찾은 검증 명령 이름이다. 근거의 명령은 여기 있는 것만 확인됨으로 본다.
	RecordedCommands []string
	// UnspecifiedRecord는 이 실행 동안 명령 이름을 알 수 없는(메모 없음·메모에 명령 없음) 검증 개입 기록이
	// 있었는지다. 어떤 명령도 확인한 것으로 보지 않고 표시만 한다.
	UnspecifiedRecord bool
}

// CheckEvidence는 모델 호출 없이 결정적 규칙으로 근거를 대조한다. 파일 이름은 결과에 남기지 않는다.
func CheckEvidence(in EvidenceInput) *state.EvidenceCheck {
	c := &state.EvidenceCheck{}
	var findings []string
	if in.ChangesErr != nil {
		findings = append(findings, FindingChangesUnknown)
	} else {
		c.ChangesKnown = true
		code := 0
		for _, ch := range in.Changes {
			c.ChangedFiles++
			c.Additions += ch.Additions
			c.Deletions += ch.Deletions
			switch {
			case IsTestPath(ch.Path):
				c.TestFilesChanged++
			case IsCodePath(ch.Path):
				code++
			}
		}
		if code > 0 && c.TestFilesChanged == 0 {
			findings = append(findings, FindingNoTestChanges)
		}
		if in.Result == ResultDone && c.ChangedFiles == 0 {
			findings = append(findings, FindingDoneWithoutChanges)
		}
	}
	if strings.TrimSpace(in.Evidence) == "" {
		findings = append(findings, FindingNoEvidence)
	}
	c.Commands = VerificationCommands(in.Evidence)
	c.VerificationUnspecified = in.UnspecifiedRecord
	if len(c.Commands) > 0 {
		for _, cmd := range c.Commands {
			if slices.Contains(in.RecordedCommands, cmd) {
				c.CommandsConfirmed = append(c.CommandsConfirmed, cmd)
			}
		}
		c.CommandsRecorded = len(c.CommandsConfirmed) == len(c.Commands)
		if !c.CommandsRecorded {
			findings = append(findings, FindingEvidenceUnrecorded)
		}
	}
	c.Findings = findings
	return c
}

// verificationPatterns는 근거에서 찾는 흔한 검증 명령이다. 첫 캡처 묶음이 있으면 그 하위 명령까지 이름에 넣는다.
var verificationPatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"go test", regexp.MustCompile(`(?i)\bgo\s+test\b`)},
	{"go vet", regexp.MustCompile(`(?i)\bgo\s+vet\b`)},
	{"make", regexp.MustCompile(`(?i)\bmake\s+(test|check|e2e|lint|verify|ci)\b`)},
	{"pytest", regexp.MustCompile(`(?i)\bpytest\b`)},
	{"npm", regexp.MustCompile(`(?i)\bnpm\s+(?:run\s+)?(test|lint)\b`)},
	{"yarn", regexp.MustCompile(`(?i)\byarn\s+(?:run\s+)?(test|lint)\b`)},
	{"pnpm", regexp.MustCompile(`(?i)\bpnpm\s+(?:run\s+)?(test|lint)\b`)},
	{"cargo", regexp.MustCompile(`(?i)\bcargo\s+(test|clippy)\b`)},
	{"dotnet test", regexp.MustCompile(`(?i)\bdotnet\s+test\b`)},
	{"mvn", regexp.MustCompile(`(?i)\bmvnw?\s+(?:\S+\s+)*?(test|verify)\b`)},
	{"gradle", regexp.MustCompile(`(?i)\bgradlew?\s+(?:\S+\s+)*?(test|check)\b`)},
	{"jest", regexp.MustCompile(`(?i)\bjest\b`)},
	{"vitest", regexp.MustCompile(`(?i)\bvitest\b`)},
	{"rspec", regexp.MustCompile(`(?i)\brspec\b`)},
	{"phpunit", regexp.MustCompile(`(?i)\bphpunit\b`)},
	{"tox", regexp.MustCompile(`(?i)\btox\b`)},
	{"ctest", regexp.MustCompile(`(?i)\bctest\b`)},
	{"swift test", regexp.MustCompile(`(?i)\bswift\s+test\b`)},
}

// VerificationCommands는 근거 문자열에서 흔한 검증 명령 이름을 찾아 패턴 순서로 돌려준다(중복 없음).
func VerificationCommands(evidence string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range verificationPatterns {
		for _, m := range p.re.FindAllStringSubmatch(evidence, -1) {
			name := p.name
			if len(m) > 1 && m[1] != "" {
				name += " " + strings.ToLower(m[1])
			}
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// testDirs는 이 이름의 폴더 아래 파일을 테스트 파일로 보는 폴더 이름이다.
var testDirs = map[string]bool{
	"test": true, "tests": true, "__tests__": true, "spec": true, "specs": true, "testdata": true, "e2e": true,
}

// IsTestPath는 경로 이름만으로 테스트 파일인지 본다(언어별 흔한 규칙). 내용은 보지 않는다.
func IsTestPath(p string) bool {
	p = strings.ReplaceAll(p, "\\", "/")
	dir, base := path.Split(p)
	for _, seg := range strings.Split(strings.ToLower(dir), "/") {
		if testDirs[seg] {
			return true
		}
	}
	lower := strings.ToLower(base)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	switch {
	case strings.HasSuffix(lower, "_test.go"),
		strings.HasSuffix(lower, ".py") && (strings.HasPrefix(lower, "test_") || strings.HasSuffix(lower, "_test.py")),
		strings.HasSuffix(lower, "_spec.rb"), strings.HasSuffix(lower, "_test.rb"),
		strings.Contains(lower, ".test."), strings.Contains(lower, ".spec."),
		strings.HasSuffix(lower, "_test.rs"), strings.HasSuffix(lower, "_test.c"), strings.HasSuffix(lower, "_test.cc"),
		strings.HasSuffix(lower, "_test.cpp"), strings.HasSuffix(lower, ".bats"):
		return true
	}
	switch strings.ToLower(ext) {
	case ".java", ".kt", ".kts", ".cs", ".scala", ".groovy", ".swift", ".php":
		for _, suf := range []string{"Test", "Tests", "IT", "Spec", "TestCase"} {
			if strings.HasSuffix(stem, suf) && len(stem) > len(suf) {
				return true
			}
		}
	}
	return false
}

// codeExts는 "코드 변경"으로 세는 소스 파일 확장자다. 문서·설정 파일 변경만으로는 테스트 변경을 요구하지 않는다.
var codeExts = map[string]bool{
	".go": true, ".py": true, ".js": true, ".jsx": true, ".mjs": true, ".cjs": true, ".ts": true, ".tsx": true,
	".java": true, ".kt": true, ".kts": true, ".cs": true, ".scala": true, ".groovy": true, ".swift": true,
	".rb": true, ".rs": true, ".c": true, ".h": true, ".cc": true, ".cpp": true, ".hpp": true, ".m": true,
	".php": true, ".sh": true, ".bash": true, ".lua": true, ".ex": true, ".exs": true, ".erl": true,
	".dart": true, ".vue": true, ".svelte": true, ".sql": true,
}

// HasCodeExt는 경로가 소스 코드 확장자(codeExts)인지 본다. 테스트 경로 여부는 보지 않는다.
func HasCodeExt(p string) bool { return codeExts[strings.ToLower(path.Ext(p))] }

// IsCodePath는 테스트가 아닌 소스 코드 파일인지 확장자로 본다.
func IsCodePath(p string) bool {
	return !IsTestPath(p) && codeExts[strings.ToLower(path.Ext(p))]
}
