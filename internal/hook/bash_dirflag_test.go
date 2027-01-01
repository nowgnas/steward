package hook

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDirFlagPrefixes는 allowedBashPrefixes의 `go test`·`make test`가 `-C <worktree>`로 다른 폴더를 가리켜도 맞고,
// 가리킨 폴더가 쓰기 루트 아래이거나 glob·~user·..를 쓰면 막히는지, 접두어 밖 하위 명령은 여전히 막히는지 본다.
func TestDirFlagPrefixes(t *testing.T) {
	base := t.TempDir()
	notes := filepath.Join(base, "state", "notes")
	wt := filepath.Join(base, "wt", "job")
	for _, d := range []string{notes, wt} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	roots := []string{}
	for _, r := range []string{notes} {
		c, err := canonicalPath(r)
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, c)
	}
	p := bashPolicy{prefixes: splitPrefixes([]string{"go test", "go vet", "make test"}), cwd: filepath.Join(base, "wt"), writeRoots: roots}
	cases := map[string]bool{
		"go test ./...":                                true,
		"go -C " + wt + " test ./...":                  true,
		"go -C " + wt + " vet ./...":                   true,
		"go -C job test -run TestX ./cmd/...":          true,
		"make -C " + wt + " test":                      true,
		"go -C " + wt + " test ./... && git status":    true,
		"go -C " + wt + " run .":                       false,
		"go -C " + wt + " build ./...":                 false,
		"make -C " + wt + " deploy":                    false,
		"go -C " + notes + " test ./...":               false,
		"go -C " + filepath.Join(notes, "x") + " test": false,
		"go -C ../wt/job test ./...":                   false,
		"go -C ~other/x test ./...":                    false,
		"go -C " + base + "/w* test ./...":             false,
		"npm -C " + wt + " test":                       false,
	}
	for cmd, want := range cases {
		if got := p.allow(cmd); got != want {
			t.Errorf("allow(%q) = %v, want %v", cmd, got, want)
		}
	}
	// 접두어 설정이 없으면 -C 형태도 막힌다.
	if (bashPolicy{cwd: p.cwd, writeRoots: roots}).allow("go -C " + wt + " test ./...") {
		t.Error("allowedBashPrefixes 없이 go -C … test가 허용됨")
	}
	// 상대 폴더는 cwd가 절대 경로일 때만 푼다.
	if (bashPolicy{prefixes: p.prefixes}).allow("go -C job test ./...") {
		t.Error("cwd 없이 상대 -C 폴더가 허용됨")
	}
}
