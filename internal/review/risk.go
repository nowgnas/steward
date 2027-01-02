package review

import (
	"context"
	"fmt"
	"path"
	"strings"
	"unicode"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

// 위험 등급(Risk.Level). 표시용이며 자동 머지·차단에 쓰지 않는다.
const (
	RiskLow    = "low"
	RiskMedium = "medium"
	RiskHigh   = "high"
)

// 등급 기준 점수: RiskHighScore 이상이면 높음, RiskMediumScore 이상이면 보통, 그 아래는 낮음.
const (
	RiskMediumScore = 2
	RiskHighScore   = 5
)

// 위험 근거 규칙(RiskReason.Rule).
const (
	RuleSizeLines         = "size_lines"
	RuleSizeFiles         = "size_files"
	RuleNoTestChanges     = "no_test_changes"
	RuleSensitiveAuth     = "sensitive_auth"
	RuleSensitivePayment  = "sensitive_payment"
	RuleSensitiveHook     = "sensitive_hook"
	RuleSensitiveSecurity = "sensitive_security"
	RuleSensitiveCI       = "sensitive_ci"
	RuleSensitiveDeps     = "sensitive_deps"
	RuleSensitiveMigrate  = "sensitive_migration"
	RuleSensitiveRepo     = "sensitive_repo_config"
)

// maxReasonPaths는 근거 하나에 담는 경로 수 상한이다(Count는 전체 수).
const maxReasonPaths = 10

// RiskReason은 점수 근거 하나다. 경로와 건수만 담고 파일 내용은 담지 않는다.
type RiskReason struct {
	Rule   string `json:"rule"`
	Points int    `json:"points"`
	// Count는 이 규칙에 걸린 파일 수(규모 규칙은 줄 수·파일 수)다.
	Count int `json:"count"`
	// Paths는 이 규칙에 걸린 경로(최대 maxReasonPaths개)다.
	Paths []string `json:"paths,omitempty"`
	// Patterns는 sensitive_repo_config에서 맞은 설정 패턴이다.
	Patterns []string `json:"patterns,omitempty"`
}

// Risk는 변경 위험도 판정이다.
type Risk struct {
	Level       string       `json:"level"`
	Score       int          `json:"score"`
	Reasons     []RiskReason `json:"reasons"`
	Files       int          `json:"files"`
	Additions   int          `json:"additions"`
	Deletions   int          `json:"deletions"`
	Lines       int          `json:"lines"`
	BinaryFiles int          `json:"binaryFiles"`
	CodeFiles   int          `json:"codeFiles"`
	// TestFiles는 테스트 변경으로 센 테스트 파일 수다(줄을 추가한 텍스트 테스트 파일만, countsAsTestChange).
	TestFiles int `json:"testFiles"`
	// TestsChanged는 테스트 파일 변경이 하나라도 있는지다.
	TestsChanged bool `json:"testsChanged"`
	// Focus는 감지된 위험 규칙에 맞춘 리뷰 관점이다(안내만, 점수와 무관). 대응하는 규칙이 없으면 빠진다.
	Focus []ReviewFocus `json:"focus,omitempty"`
}

// sensitiveRule은 기본 민감 경로 분류 하나다. 경로를 단어(폴더·파일 이름을 구분자와 camelCase로 나눈 소문자
// 조각)로 나눠 words에 있는 단어가 있거나, globs(config.MatchSensitivePath 형식)에 맞으면 걸린다.
type sensitiveRule struct {
	rule   string
	points int
	words  []string
	globs  []string
}

// defaultSensitive는 기본 민감 경로다. 저장소별 설정(reviewSensitivePathsByRepo)은 이 목록에 더한다.
// 분류마다 한 파일만 걸려도 높음(5점)이 되게 둔다. 의존성 파일도 공급망 경계라 같은 점수다.
var defaultSensitive = []sensitiveRule{
	{rule: RuleSensitiveAuth, points: 5, words: []string{
		"auth", "authn", "authz", "authentication", "authenticate", "authenticator", "authorization", "authorize",
		"oauth", "oauth2", "oidc", "login", "logout", "signin", "signup", "session", "sessions", "token", "tokens",
		"jwt", "saml", "sso", "password", "passwords", "passwd", "credential", "credentials", "mfa", "otp",
	}},
	{rule: RuleSensitivePayment, points: 5, words: []string{
		"payment", "payments", "pay", "billing", "invoice", "invoices", "checkout", "refund", "refunds",
		"stripe", "paypal", "wallet", "ledger",
	}},
	// 에이전트 CLI 설정 폴더·.mcp.json은 hook·자동 실행 도구·권한을 정하므로 hook으로 본다(하위 폴더 포함).
	{rule: RuleSensitiveHook, points: 5, words: []string{"hook", "hooks", "githooks", "husky"},
		globs: []string{".pre-commit-config.yaml", "lefthook.yml", "lefthook.yaml",
			"**/.claude/**", "**/.codex/**", "**/.gemini/**", "**/.cursor/**", ".mcp.json"}},
	{rule: RuleSensitiveSecurity, points: 5, words: []string{
		"permission", "permissions", "secret", "secrets", "crypto", "cipher", "encrypt", "encryption", "decrypt",
		"security", "sandbox", "acl", "rbac", "csrf", "cors", "sanitize", "allowlist", "denylist", "safegit",
	}, globs: []string{".env", ".env.*", "*.pem", "*.key", "*.p12", "*.pfx", "CODEOWNERS",
		// 에이전트 지시 파일은 워커 행동 경계, git 속성·설정은 filter·diff 드라이버로 외부 프로그램을 실행할 수 있다.
		"CLAUDE.md", "AGENTS.md", "GEMINI.md", ".gitattributes", ".gitconfig"}},
	{rule: RuleSensitiveCI, points: 5, globs: []string{
		"**/.github/**", ".gitlab-ci.yml", ".gitlab/**", ".circleci/**", ".buildkite/**", ".travis.yml",
		"Jenkinsfile", "azure-pipelines.yml", "bitbucket-pipelines.yml", ".drone.yml", "Dockerfile", "*.dockerfile",
		"docker-compose*.yml", "docker-compose*.yaml", "compose.yml", "compose.yaml", "*.tf",
	}},
	{rule: RuleSensitiveDeps, points: 5, globs: []string{
		"go.mod", "go.sum", "go.work", "go.work.sum", "package.json", "package-lock.json", "npm-shrinkwrap.json",
		"yarn.lock", "pnpm-lock.yaml", "bun.lock", "bun.lockb", "Cargo.toml", "Cargo.lock", "requirements*.txt", "Pipfile",
		"Pipfile.lock", "poetry.lock", "pyproject.toml", "uv.lock", "Gemfile", "Gemfile.lock", "composer.json",
		"composer.lock", "pom.xml", "build.gradle", "build.gradle.kts", "gradle.lockfile", "*.csproj",
		"packages.lock.json", "Directory.Packages.props", "mix.lock", "pubspec.yaml", "pubspec.lock",
		// 서브모듈 목록(URL·경로)과 포인터(SubmoduleChanges)는 외부 코드를 끌어오는 경계다.
		".gitmodules",
	}},
	{rule: RuleSensitiveMigrate, points: 5, words: []string{"migration", "migrations", "migrate", "alembic", "flyway", "liquibase"}},
}

// ruleLabels는 사람에게 보이는 근거 이름이다(한국어·영어).
var ruleLabels = map[string][2]string{
	RuleSizeLines:         {"변경 줄 수", "lines changed"},
	RuleSizeFiles:         {"변경 파일 수", "files changed"},
	RuleNoTestChanges:     {"테스트 변경 없음", "no test changes"},
	RuleSensitiveAuth:     {"인증", "auth"},
	RuleSensitivePayment:  {"결제", "payment"},
	RuleSensitiveHook:     {"hook", "hook"},
	RuleSensitiveSecurity: {"보안 경계", "security"},
	RuleSensitiveCI:       {"CI·인프라", "CI/infra"},
	RuleSensitiveDeps:     {"의존성 파일", "dependencies"},
	RuleSensitiveMigrate:  {"마이그레이션", "migration"},
	RuleSensitiveRepo:     {"저장소 설정 민감 경로", "repo sensitive paths"},
}

// RiskRuleLabel은 규칙의 사람용 이름이다. english가 참이면 영어(status용)다.
func RiskRuleLabel(rule string, english bool) string {
	l, ok := ruleLabels[rule]
	if !ok {
		return rule
	}
	if english {
		return l[1]
	}
	return l[0]
}

// RiskLevelLabel은 등급의 한국어 이름이다.
func RiskLevelLabel(level string) string {
	switch level {
	case RiskLow:
		return "낮음"
	case RiskMedium:
		return "보통"
	case RiskHigh:
		return "높음"
	}
	return level
}

// sizeLinePoints·sizeFilePoints는 규모 점수다. 줄 수(추가+삭제) 200·500·1000 이상에 1·2·3점,
// 파일 수 10·20 이상에 1·2점. 이진 파일·세지 못한 미추적 파일은 줄 수에 넣지 않는다.
func sizeLinePoints(lines int) int {
	switch {
	case lines >= 1000:
		return 3
	case lines >= 500:
		return 2
	case lines >= 200:
		return 1
	}
	return 0
}

func sizeFilePoints(files int) int {
	switch {
	case files >= 20:
		return 2
	case files >= 10:
		return 1
	}
	return 0
}

// AssessRisk는 변경 목록을 결정적 규칙으로 점수화한다. extra는 저장소별 민감 경로 패턴(검사를 통과한 값)이다.
// 모델을 호출하지 않고 파일 내용을 보지 않는다(경로·줄 수만).
func AssessRisk(changes []worktree.FileChange, extra []string) Risk {
	return assessRisk(changes, nil, extra)
}

// assessRisk는 AssessRisk에 서브모듈(gitlink) 변경 경로를 더해 점수화한다. 서브모듈 변경은 외부 코드를 통째로
// 바꾸는 것이라 의존성 파일(sensitive_deps)로 세고, 변경 파일 수에도 넣는다(이미 목록에 있으면 한 번만).
func assessRisk(changes []worktree.FileChange, submodules []string, extra []string) Risk {
	r := Risk{Reasons: []RiskReason{}}
	sensitive := make([]RiskReason, len(defaultSensitive))
	for i, s := range defaultSensitive {
		sensitive[i] = RiskReason{Rule: s.rule, Points: s.points}
	}
	repo := RiskReason{Rule: RuleSensitiveRepo, Points: 5}
	repoPatterns := map[string]bool{}
	seen := map[string]bool{}
	deps := map[string]bool{}
	for _, c := range changes {
		seen[c.Path] = true
		r.Files++
		if c.Binary {
			r.BinaryFiles++
		}
		r.Additions += c.Additions
		r.Deletions += c.Deletions
		switch {
		case worker.IsTestPath(c.Path):
			if countsAsTestChange(c) {
				r.TestFiles++
			}
		case worker.IsCodePath(c.Path):
			r.CodeFiles++
		}
		words := pathWords(c.Path)
		for i, s := range defaultSensitive {
			if s.matches(c.Path, words) {
				addPath(&sensitive[i], c.Path)
				if s.rule == RuleSensitiveDeps {
					deps[c.Path] = true
				}
			}
		}
		matched := false
		for _, p := range extra {
			if config.MatchSensitivePath(p, c.Path) {
				matched = true
				if !repoPatterns[p] {
					repoPatterns[p] = true
					repo.Patterns = append(repo.Patterns, p)
				}
			}
		}
		if matched {
			addPath(&repo, c.Path)
		}
	}
	for _, p := range submodules {
		if !seen[p] {
			seen[p] = true
			r.Files++
		}
		if deps[p] {
			continue
		}
		deps[p] = true
		for i := range sensitive {
			if sensitive[i].Rule == RuleSensitiveDeps {
				addPath(&sensitive[i], p)
			}
		}
	}
	r.Lines = r.Additions + r.Deletions
	r.TestsChanged = r.TestFiles > 0
	for _, s := range sensitive {
		if s.Count > 0 {
			r.Reasons = append(r.Reasons, s)
		}
	}
	if repo.Count > 0 {
		r.Reasons = append(r.Reasons, repo)
	}
	if r.CodeFiles > 0 && !r.TestsChanged {
		r.Reasons = append(r.Reasons, RiskReason{Rule: RuleNoTestChanges, Points: 2, Count: r.CodeFiles})
	}
	if p := sizeLinePoints(r.Lines); p > 0 {
		r.Reasons = append(r.Reasons, RiskReason{Rule: RuleSizeLines, Points: p, Count: r.Lines})
	}
	if p := sizeFilePoints(r.Files); p > 0 {
		r.Reasons = append(r.Reasons, RiskReason{Rule: RuleSizeFiles, Points: p, Count: r.Files})
	}
	for _, reason := range r.Reasons {
		r.Score += reason.Points
	}
	switch {
	case r.Score >= RiskHighScore:
		r.Level = RiskHigh
	case r.Score >= RiskMediumScore:
		r.Level = RiskMedium
	default:
		r.Level = RiskLow
	}
	r.Focus = reviewFocus(r.Reasons)
	return r
}

// AssessWorktree는 worktree 기록의 변경(worktree.Changes와 서브모듈 변경 worktree.SubmoduleChanges: 기록된 기준
// 커밋 대비)을 읽어 점수화한다. 먼저 worktree가 기록된 메인 저장소의 linked worktree인지 확인한다
// (worktree.VerifyGitDirs): 워커가 .git 파일·gitdir 메타데이터를 고쳐 다른 트리를 읽게 하면 변경 목록을 비워
// 위험도를 낮출 수 있기 때문이다. 확인하지 못하거나 무엇이든 읽지 못하면 위험도를 내지 않고 오류다.
func AssessWorktree(ctx context.Context, wt state.Worktree, extra []string) (Risk, error) {
	if err := worktree.VerifyGitDirs(ctx, wt); err != nil {
		return Risk{}, err
	}
	changes, err := worktree.Changes(ctx, wt)
	if err != nil {
		return Risk{}, err
	}
	submodules, err := worktree.SubmoduleChanges(ctx, wt)
	if err != nil {
		return Risk{}, fmt.Errorf("서브모듈 변경을 확인하지 못했습니다: %w", err)
	}
	return assessRisk(changes, submodules, extra), nil
}

// countsAsTestChange는 테스트 경로의 변경이 no_test_changes를 피하는 테스트 변경인지다. 추가한 줄이 있을 때만
// 센다: 삭제만 한 테스트 파일은 테스트를 줄인 것이고, 이진 파일·세지 못한 파일·줄 변경 없는 변경(이름·권한만)은
// 판단할 수 없어 더 높은 위험 쪽으로 세지 않는다. testdata·fixture 같은 데이터 파일도 세지 않는다: 코드
// 확장자이거나 파일 이름이 테스트 파일 규칙(폴더 제외)에 맞을 때만 센다.
func countsAsTestChange(c worktree.FileChange) bool {
	if c.Binary || c.Additions <= 0 {
		return false
	}
	return worker.HasCodeExt(c.Path) || worker.IsTestPath(path.Base(c.Path))
}

func addPath(r *RiskReason, p string) {
	r.Count++
	if len(r.Paths) < maxReasonPaths {
		r.Paths = append(r.Paths, p)
	}
}

func (s sensitiveRule) matches(p string, words map[string]bool) bool {
	for _, w := range s.words {
		if words[w] {
			return true
		}
	}
	for _, g := range s.globs {
		if config.MatchSensitivePath(g, p) {
			return true
		}
	}
	return false
}

// pathWords는 경로를 폴더·파일 이름의 단어로 나눈다. 영숫자가 아닌 문자와 camelCase 경계(소문자·숫자 뒤
// 대문자, 대문자 연속 뒤 대문자+소문자)에서 끊고 소문자로 바꾼다. 예: "internal/OAuthToken_store.go" →
// internal, o, auth, token, store, go. 마지막 확장자도 단어로 들어가지만 기본 단어 목록과 겹치지 않는다.
func pathWords(p string) map[string]bool {
	words := map[string]bool{}
	for _, seg := range strings.FieldsFunc(path.Clean(p), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		rs := []rune(seg)
		start := 0
		for i := 1; i < len(rs); i++ {
			prev, cur := rs[i-1], rs[i]
			nextLower := i+1 < len(rs) && unicode.IsLower(rs[i+1])
			if unicode.IsUpper(cur) && (unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && nextLower)) {
				words[strings.ToLower(string(rs[start:i]))] = true
				start = i
			}
		}
		words[strings.ToLower(string(rs[start:]))] = true
	}
	return words
}

// Summary는 위험도 한 줄 요약이다. english가 참이면 status용 영어, 아니면 한국어다.
// 예: "높음 (점수 12): hook 2개, CI·인프라 1개, 테스트 변경 없음"
func (r Risk) Summary(english bool) string {
	parts := make([]string, 0, len(r.Reasons))
	for _, reason := range r.Reasons {
		label := RiskRuleLabel(reason.Rule, english)
		switch reason.Rule {
		case RuleNoTestChanges:
			parts = append(parts, label)
		case RuleSizeLines, RuleSizeFiles:
			parts = append(parts, fmt.Sprintf("%s %d", label, reason.Count))
		default:
			if english {
				parts = append(parts, fmt.Sprintf("%s %d", label, reason.Count))
			} else {
				parts = append(parts, fmt.Sprintf("%s %d개", label, reason.Count))
			}
		}
	}
	var head string
	if english {
		head = fmt.Sprintf("%s (score %d)", r.Level, r.Score)
	} else {
		head = fmt.Sprintf("%s (점수 %d)", RiskLevelLabel(r.Level), r.Score)
	}
	if len(parts) == 0 {
		if english {
			return head + ": small change"
		}
		return head + ": 작은 변경"
	}
	return head + ": " + strings.Join(parts, ", ")
}
