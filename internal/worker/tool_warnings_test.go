package worker

import "testing"

func TestVerificationWarnings(t *testing.T) {
	for _, tc := range []struct {
		name, prompt string
		tools        []string
		count        int
	}{
		{"missing", "검증: `make e2e`", nil, 1},
		{"allowed", "검증: `make e2e`", []string{"Bash(make e2e)"}, 0},
		{"prefix", "검증: `go test -run TestX ./...`", []string{"Bash(go test:*)"}, 0},
		{"prefix boundary", "검증: `make e2e-other`", []string{"Bash(make e2e:*)"}, 1},
		{"safe test options", "`go test -count=1 -race ./...`", nil, 1},
		{"commands", "`go test ./...` `gofmt -l .` `./gradlew test`", nil, 3},
		{"deduplicate", "`make e2e` 그리고 `make e2e`", nil, 1},
		{"unknown", "`npm test` `make` `go version`", nil, 0},
		{"shell", "`make e2e && go test ./...` `gofmt \"x.go\"` `go test $PKG`", nil, 0},
		{"fenced", "```sh\n`make e2e`\n```\n~~~\n`go test ./...`\n~~~", nil, 0},
		{"multiline", "`go test\n./...`", nil, 0},
		{"unclosed", "`make e2e", nil, 0},
		{"mismatched", "``make e2e`", nil, 0},
		{"double ticks", "``make e2e``", nil, 1},
		{"broad", "`make e2e`", []string{"Bash"}, 0},
		{"uncertain rule", "`make e2e`", []string{"Bash(make * e2e)"}, 0},
		{"other tool", "`make e2e`", []string{"Read", "mcp__example"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := VerificationWarnings(tc.prompt, tc.tools)
			if len(got) != tc.count {
				t.Fatalf("warnings=%v want count=%d", got, tc.count)
			}
		})
	}
}

func TestVerificationWarningsSkipUnsafeOptions(t *testing.T) {
	for _, cmd := range []string{
		"go test -exec=/bin/sh ./...", "go test --exec=/bin/sh ./...", "go test -exec /bin/sh ./...",
		"go test -toolexec=/bin/sh ./...", "go test -vettool=/bin/sh ./...",
		"go test -o /tmp/test ./...", "go test -o=/tmp/test ./...", "go test -o/tmp/test ./...",
		"go test -args -exec /bin/sh", "go test -coverprofile=/tmp/result ./...",
		"go test -test.cpuprofile=/tmp/result ./...", "gofmt -w /tmp/test.go",
		"./gradlew test --output=/tmp/result", "./gradlew test --output /tmp/result",
		"./gradlew test --init-script=/tmp/init.gradle", "./gradlew -I/tmp/init.gradle test",
	} {
		if got := VerificationWarnings("`"+cmd+"`", nil); len(got) != 0 {
			t.Errorf("unsafe command %q recommended: %v", cmd, got)
		}
	}
}
