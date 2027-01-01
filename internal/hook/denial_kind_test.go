package hook

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// TestDenialKind는 막힌 Bash 명령의 종류를 고정 값으로만 남기고, 인자·경로·모르는 명령 이름은 남기지 않는지 본다.
func TestDenialKind(t *testing.T) {
	cases := map[string]string{
		"go test ./...":                            "go",
		"ls -la && make test":                      "make",
		"git status; npm run build":                "npm",
		"git status && ./scripts/run.sh":           "path",
		"/usr/local/bin/go test ./...":             "path",
		"bash -c 'go test'":                        "indirect",
		"echo $(id)":                               "syntax",
		"cat a\nrm b":                              "syntax",
		"secret-deploy --token abc123":             "other",
		"rm -rf /tmp/x":                            "rm",
		"cd /tmp/wt && go test ./...":              "go",
		"CI=true go test ./...":                    "go",
		"GOFLAGS=-mod=mod CGO_ENABLED=0 make test": "make",
		"export X=1 && go test ./...":              "go",
		"cd /tmp/wt && ls":                         "cd",
		"cd /tmp/wt":                               "cd",
		"export X=1":                               "export",
		"X=1":                                      "assign",
		"1X=2 go test":                             "other",
		"git status":                               "",
		"steward status --json | head -5":          "",
	}
	for cmd, want := range cases {
		if got := (bashPolicy{}).denialKind(cmd); got != want {
			t.Errorf("denialKind(%q) = %q, want %q", cmd, got, want)
		}
	}
	// allowedBashPrefixes로 허용한 조각은 건너뛰고 처음 막힌 조각을 본다.
	p := bashPolicy{prefixes: splitPrefixes([]string{"make test"})}
	if got := p.denialKind("make test && go vet ./..."); got != "go" {
		t.Errorf("허용 조각 뒤의 차단 = %q, want go", got)
	}
}

// TestRecordDenialBashKind는 Bash 차단 이벤트에 명령 종류가 Kind로 남고 명령 원문은 남지 않는지 본다.
func TestRecordDenialBashKind(t *testing.T) {
	cfg := config.Config{StateDir: t.TempDir()}
	raw, _ := json.Marshal(map[string]any{"tool_name": "Bash", "tool_input": map[string]string{"command": "go test ./internal/secretpkg -run TestX"}})
	var got state.Event
	recordDenial(cfg, raw, "", func(_ config.Config, e state.Event) { got = e })
	if got.Tool != "Bash" || got.Detail != "bash_unknown" || got.Kind != "go" {
		t.Fatalf("이벤트 = %+v", got)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "secretpkg") || strings.Contains(string(b), "TestX") {
		t.Fatalf("명령 원문이 남음: %s", b)
	}
	got = state.Event{}
	recordDenial(cfg, []byte(`{"tool_name":"Write"}`), "", func(_ config.Config, e state.Event) { got = e })
	if got.Kind != "" {
		t.Fatalf("Bash가 아닌 차단에 Kind: %+v", got)
	}
}
