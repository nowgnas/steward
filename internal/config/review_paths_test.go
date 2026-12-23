package config

import (
	"slices"
	"strings"
	"testing"
)

func TestReviewSensitivePathsConfig(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		wantErr    string // 비면 유효
	}{
		{"valid", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["internal/billing/**","*.tf","deploy/*.yaml"]}]}`, ""},
		{"relative repo", `{"reviewSensitivePathsByRepo":[{"repo":"src/*","paths":["a"]}]}`, "reviewSensitivePathsByRepo[0].repo"},
		{"unclean repo", `{"reviewSensitivePathsByRepo":[{"repo":"/src/","paths":["a"]}]}`, "정리된 경로"},
		{"bad repo glob", `{"reviewSensitivePathsByRepo":[{"repo":"/src/[","paths":["a"]}]}`, "reviewSensitivePathsByRepo[0].repo"},
		{"empty paths", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":[]}]}`, "paths가 비어"},
		{"bad glob", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["pay/[x"]}]}`, "glob이 잘못"},
		{"absolute path", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["/etc/x"]}]}`, "상대 경로"},
		{"dotdot", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["../x"]}]}`, ". .. 요소"},
		{"partial doublestar", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a/**x"]}]}`, "**는"},
		{"backslash", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a\\\\b"]}]}`, "역슬래시"},
		{"space", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":[" a"]}]}`, "공백"},
		{"escape", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a\u001b[31m"]}]}`, "제어 문자"},
		{"newline", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a\nb"]}]}`, "제어 문자"},
		{"c1", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a\u009bb"]}]}`, "제어 문자"},
		{"unknown key", `{"reviewSensitivePathsByRepo":[{"repo":"/src/*","paths":["a"],"mode":"replace"}]}`, "unknown field"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, t.TempDir())
			writeConfig(t, tc.body)
			_, err := Load()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err=%v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestReviewSensitivePathsMergesMatchingRepos(t *testing.T) {
	cfg := Config{ReviewSensitivePathsByRepo: []ReviewSensitiveRepo{
		{Repo: "/src/*", Paths: []string{"*.tf", "billing/**"}},
		{Repo: "/src/app", Paths: []string{"billing/**", "keys/*"}},
		{Repo: "/other/*", Paths: []string{"x"}},
	}}
	if got, want := cfg.ReviewSensitivePaths("/src/app"), []string{"*.tf", "billing/**", "keys/*"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := cfg.ReviewSensitivePaths("/elsewhere"); got != nil {
		t.Fatalf("맞는 저장소가 없으면 비어야 함: %v", got)
	}
}

func TestMatchSensitivePath(t *testing.T) {
	for _, tc := range []struct {
		pattern, rel string
		want         bool
	}{
		{"*.tf", "infra/main.tf", true},
		{"*.tf", "main.tf", true},
		{"*.tf", "main.tfvars", false},
		{"billing/**", "billing/a.go", true},
		{"billing/**", "billing/x/y/a.go", true},
		{"billing/**", "src/billing/a.go", false},
		{"**/billing/**", "src/billing/a.go", true},
		{"**/billing/*.go", "billing/a.go", true},
		{"deploy/*.yaml", "deploy/prod.yaml", true},
		{"deploy/*.yaml", "deploy/x/prod.yaml", false},
		{"Makefile", "sub/Makefile", true},
	} {
		if err := ValidateSensitivePathPattern(tc.pattern); err != nil {
			t.Fatalf("%q: %v", tc.pattern, err)
		}
		if got := MatchSensitivePath(tc.pattern, tc.rel); got != tc.want {
			t.Errorf("MatchSensitivePath(%q, %q) = %v, want %v", tc.pattern, tc.rel, got, tc.want)
		}
	}
}
