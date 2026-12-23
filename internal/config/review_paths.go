package config

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"unicode"
)

// ReviewSensitiveRepo는 메인 저장소 경로(Repo)에 맞을 때 review risk가 민감 경로로 더 볼 경로 패턴(Paths)이다.
// Paths는 저장소 루트 기준 슬래시 경로 glob이다. 슬래시가 없으면 어느 폴더의 파일 이름에든 맞고(예: "*.tf"),
// 있으면 루트부터 맞춘다. "**"는 0개 이상의 폴더에 맞는다(예: "internal/billing/**").
type ReviewSensitiveRepo struct {
	Repo  string   `json:"repo"`
	Paths []string `json:"paths"`
}

func (c Config) validateReviewSensitivePaths() error {
	for i, rule := range c.ReviewSensitivePathsByRepo {
		key := fmt.Sprintf("reviewSensitivePathsByRepo[%d]", i)
		if !filepath.IsAbs(rule.Repo) {
			return fmt.Errorf("%s.repo는 절대 경로 또는 glob이어야 합니다", key)
		}
		if clean := filepath.Clean(rule.Repo); clean != rule.Repo {
			return fmt.Errorf("%s.repo는 정리된 경로여야 합니다: %q 대신 %q를 쓰세요", key, rule.Repo, clean)
		}
		if _, err := filepath.Match(rule.Repo, ""); err != nil {
			return fmt.Errorf("%s.repo: %w", key, err)
		}
		if len(rule.Paths) == 0 {
			return fmt.Errorf("%s.paths가 비어 있습니다", key)
		}
		for _, p := range rule.Paths {
			if err := ValidateSensitivePathPattern(p); err != nil {
				return fmt.Errorf("%s.paths: %w", key, err)
			}
		}
	}
	return nil
}

// ValidateSensitivePathPattern은 민감 경로 패턴 하나를 검사한다. 빈 값·제어 문자·앞뒤 공백·절대 경로·역슬래시·
// 빈 요소·"."·".." 요소·잘못된 glob은 받지 않는다.
func ValidateSensitivePathPattern(p string) error {
	switch {
	case strings.ContainsFunc(p, unicode.IsControl):
		// 패턴은 review risk 출력에 그대로 나가므로 터미널 제어 시퀀스가 될 글자를 받지 않는다.
		return fmt.Errorf("패턴에 제어 문자를 쓸 수 없습니다: %q", p)
	case p == "" || strings.TrimSpace(p) != p:
		return fmt.Errorf("패턴이 비었거나 앞뒤 공백이 있습니다: %q", p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("패턴은 저장소 루트 기준 상대 경로여야 합니다: %q", p)
	case strings.Contains(p, "\\"):
		return fmt.Errorf("패턴에 역슬래시를 쓸 수 없습니다(경로 구분자는 /): %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("패턴에 빈 요소나 . .. 요소가 있습니다: %q", p)
		}
		if seg == "**" {
			continue
		}
		if strings.Contains(seg, "**") {
			return fmt.Errorf("**는 경로 요소 전체로만 쓸 수 있습니다: %q", p)
		}
		if _, err := path.Match(seg, ""); err != nil {
			return fmt.Errorf("패턴 %q의 glob이 잘못되었습니다: %w", p, err)
		}
	}
	return nil
}

// MatchSensitivePath는 저장소 루트 기준 슬래시 경로 rel이 패턴 p(ValidateSensitivePathPattern을 통과한 값)에
// 맞는지 본다. 대소문자를 구분한다.
func MatchSensitivePath(p, rel string) bool {
	if !strings.Contains(p, "/") {
		ok, _ := path.Match(p, path.Base(rel))
		return ok
	}
	return matchSegments(strings.Split(p, "/"), strings.Split(rel, "/"))
}

func matchSegments(pat, segs []string) bool {
	for len(pat) > 0 {
		if pat[0] == "**" {
			for i := 0; i <= len(segs); i++ {
				if matchSegments(pat[1:], segs[i:]) {
					return true
				}
			}
			return false
		}
		if len(segs) == 0 {
			return false
		}
		if ok, _ := path.Match(pat[0], segs[0]); !ok {
			return false
		}
		pat, segs = pat[1:], segs[1:]
	}
	return len(segs) == 0
}

// ReviewSensitivePaths는 메인 저장소 경로 repo에 맞는 reviewSensitivePathsByRepo 항목의 패턴을 모두 합쳐
// 설정 순서대로 돌려준다(중복 제외). 기본 민감 경로를 대신하지 않고 더하는 값이다.
func (c Config) ReviewSensitivePaths(repo string) []string {
	var out []string
	seen := map[string]bool{}
	for _, rule := range c.ReviewSensitivePathsByRepo {
		if ok, _ := filepath.Match(rule.Repo, repo); !ok {
			continue
		}
		for _, p := range rule.Paths {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}
