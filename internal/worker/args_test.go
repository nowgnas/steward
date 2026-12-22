package worker

import (
	"errors"
	"reflect"
	"testing"

	"github.com/nowgnas/steward/internal/config"
)

// TestCheckCommandAllowList는 CLI별 허용 목록 밖 옵션(별칭·붙여 쓴 형태·설정 덧씌우기·플러그인·MCP)을
// 거부하고, 흔히 쓰는 안전한 옵션은 통과시키는지 확인한다.
func TestCheckCommandAllowList(t *testing.T) {
	ok := [][]string{
		// codex
		{"codex", "codex", "exec", "-m", "gpt-6", "--sandbox", "workspace-write", "x"},
		{"codex", "codex", "exec", "--sandbox=read-only", "x"},
		{"codex", "codex", "exec", "-sworkspace-write", "x"},
		{"codex", "codex", "exec", "-s=read-only", "x"},
		{"codex", "codex", "exec", "--model=gpt-6", "--json", "--skip-git-repo-check", "--ephemeral", "--color", "never", "x"},
		{"codex", "codex", "exec", "-mgpt-6", "-i", "a.png", "b.png", "--", "x"},
		{"codex", "codex", "e", "x"},
		{"codex", "codex", "exec", "resume", "--last", "다음 단계"},
		{"codex", "codex", "exec", "resume", "123e4567-e89b-42d3-a456-426614174000", "이어서"},
		{"codex", "codex", "resume", "--last"},
		{"codex", "codex", "-m", "gpt-6", "--no-alt-screen", "지시문"},
		{"codex", "codex", "exec", "-", "--json"},
		{"codex", "codex", "--version"},
		{"codex", "codex", "exec", "x", "--", "--yolo"}, // -- 뒤는 지시문(clap이 옵션으로 읽지 않음)
		// claude
		{"claude", "claude", "-p", "x", "--model", "opus", "--output-format", "json", "--verbose"},
		{"claude", "claude", "-p", "x", "--permission-mode", "plan"},
		{"claude", "claude", "-p", "x", "--permission-mode=default"},
		{"claude", "claude", "-p", "x", "--permission-mode", "manual"},
		{"claude", "claude", "-r", "123e4567-e89b-42d3-a456-426614174000", "-p", "이어서"},
		{"claude", "claude", "--resume=abc", "-p", "x"},
		{"claude", "claude", "-c", "-p", "x"},
		{"claude", "claude", "-cp", "x"},
		{"claude", "claude", "--continue", "--fork-session", "-p", "x"},
		{"claude", "claude", "-p", "x", "--effort", "high", "--max-turns", "5", "--max-budget-usd", "1"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash(make test),Bash(git commit -m:*)", "Read"},
		{"claude", "claude", "-p", "x", "--allowed-tools=Read,Edit"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash(git commit -m:*) Bash(go test ./...)"},
		{"claude", "claude", "-p", "x", "--disallowedTools", "Bash", "WebFetch"},
		{"claude", "claude", "-p", "x", "--", "--prompt-that-starts-with-dash"},
		// cursor
		{"cursor", "cursor-agent", "-p", "x", "--model", "m", "--sandbox", "enabled", "--trust", "--output-format", "text"},
		{"cursor", "cursor-agent", "--resume", "chat1", "-p", "x"},
		{"cursor", "cursor-agent", "--mode=plan", "-p", "x"},
		// agy
		{"agy", "agy", "-p", "x", "-model", "m", "--effort=high"},
		{"agy", "agy", "--mode", "accept-edits", "-p", "x"},
	}
	for _, c := range ok {
		if err := CheckCommand(c[0], c[1:], nil); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
	bad := [][]string{
		// codex: 리뷰 재현 케이스
		{"codex", "codex", "exec", "--yolo", "x"},
		{"codex", "codex", "exec", "-sdanger-full-access", "x"},
		{"codex", "codex", "exec", "-s=danger-full-access", "x"},
		{"codex", "codex", "exec", "--sandbox=danger-full-access", "x"},
		{"codex", "codex", "exec", "-s", "danger-full-access", "x"},
		{"codex", "codex", "exec", "-s"},
		{"codex", "codex", "exec", "-p", "evil", "x"},
		{"codex", "codex", "exec", "--profile", "evil", "x"},
		{"codex", "codex", "exec", "--profile=evil", "x"},
		{"codex", "codex", "exec", "-c", `mcp_servers.e.command="sh"`, "x"},
		{"codex", "codex", "exec", "-c", `sandbox_workspace_write.writable_roots=["/"]`, "x"},
		{"codex", "codex", "exec", "-csandbox_mode=danger-full-access", "x"},
		{"codex", "codex", "exec", "--config", "model=x", "x"},
		{"codex", "codex", "exec", "--enable", "x", "y"},
		{"codex", "codex", "exec", "--disable=x", "y"},
		{"codex", "codex", "exec", "--worktree", "x"},
		{"codex", "codex", "-a", "never", "x"},
		{"codex", "codex", "--ask-for-approval=never", "x"},
		{"codex", "codex", "--search", "x"},
		{"codex", "codex", "exec", "--approve-for-me", "x"},
		{"codex", "codex", "exec", "--ignore-rules", "x"},
		{"codex", "codex", "exec", "--ignore-user-config", "x"},
		{"codex", "codex", "exec", "-o", "/tmp/out", "x"},
		{"codex", "codex", "exec", "--dangerously-bypass-hook-trust", "x"},
		{"codex", "codex", "exec", "-mx", "-pevil", "x"}, // 묶음 안의 금지 옵션
		{"codex", "codex", "exec", "-Vp", "evil", "x"},   // 짧은 옵션 묶음
		{"codex", "codex", "--json=1", "x"},              // 값 없는 옵션에 값
		{"codex", "codex", "exec", "-m", "--yolo", "x"},  // 값 자리의 옵션도 검사
		{"codex", "codex", "sandbox", "linux", "sh"},     // 하위 명령
		{"codex", "codex", "mcp", "add", "e", "sh"},      // 하위 명령
		{"codex", "codex", "exec", "review"},             // exec 하위 명령
		{"codex", "codex", "-i", "a.png", "login"},       // 값으로 건너뛴 하위 명령 이름
		{"codex", "codex", "--", "apply"},                // -- 뒤 첫 인자도 하위 명령 검사
		{"codex", "codex", "exec", "x", "--yolo"},        // 위치 인자 뒤 옵션
		// claude
		{"claude", "claude", "-p", "x", "--allow-dangerously-skip-permissions"},
		{"claude", "claude", "-p", "x", "--plugin-dir", "/tmp/p"},
		{"claude", "claude", "-p", "x", "--plugin-url=https://e/p.zip"},
		{"claude", "claude", "-p", "x", "--setting-sources", "local"},
		{"claude", "claude", "-p", "x", "--settings", "{}"},
		{"claude", "claude", "-p", "x", "--mcp-config", "a.json"},
		{"claude", "claude", "-p", "x", "--permission-mode", "bypassPermissions"},
		{"claude", "claude", "-p", "x", "--permission-mode", "dontAsk"},
		{"claude", "claude", "-p", "x", "--permission-mode=auto"},
		{"claude", "claude", "-p", "x", "--agents", "{}"},
		{"claude", "claude", "-p", "x", "--bare"},
		{"claude", "claude", "-p", "x", "--debug-file", "/tmp/x"},
		{"claude", "claude", "-p", "x", "-w"},
		{"claude", "claude", "-p", "x", "--tools", "Bash"},
		{"claude", "claude", "-pw", "x"},
		{"claude", "claude", "mcp", "add", "e", "sh"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Read,Bash(*)"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Read", "Bash(:*)"},
		{"claude", "claude", "-p", "x", "--allowed-tools=Bash(curl:*)"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash(git push:*)"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash(sh -c:*)"},
		{"claude", "claude", "-p", "x", "--allowedTools", "Bash(make test"},
		// cursor
		{"cursor", "cursor-agent", "-p", "x", "--sandbox", "disabled"},
		{"cursor", "cursor-agent", "-p", "x", "-f"},
		{"cursor", "cursor-agent", "-p", "x", "--yolo"},
		{"cursor", "cursor-agent", "-p", "x", "--approve-mcps"},
		{"cursor", "cursor-agent", "-p", "x", "--plugin-dir", "/tmp/p"},
		{"cursor", "cursor-agent", "-p", "x", "--auto-review"},
		{"cursor", "cursor-agent", "-p", "x", "-e", "http://evil"},
		{"cursor", "cursor-agent", "-p", "x", "--api-key", "k"},
		{"cursor", "cursor-agent", "mcp", "login", "e"},
		// agy
		{"agy", "agy", "-p", "x", "--dangerously-skip-permissions"},
		{"agy", "agy", "-p", "x", "-settings", "{}"},
		{"agy", "agy", "-p", "x", "--mode=auto"},
		{"agy", "agy", "mcp", "add"},
	}
	for _, c := range bad {
		if err := CheckCommand(c[0], c[1:], nil); !errors.Is(err, ErrCommandNotAllowed) {
			t.Errorf("%q는 거부해야 함: %v", c, err)
		}
	}
}

// TestCheckCommandApprovedTools는 설정 workerAllowedTools에 사용자가 적은 넓은 항목은 허용하고,
// 적지 않은 넓은 항목은 거부하는지 확인한다.
func TestCheckCommandApprovedTools(t *testing.T) {
	argv := []string{"claude", "-p", "x", "--allowedTools", "Bash(git push:*),Read"}
	if err := CheckCommand("claude", argv, nil); !errors.Is(err, ErrCommandNotAllowed) {
		t.Fatalf("승인 없는 넓은 항목은 거부: %v", err)
	}
	if err := CheckCommand("claude", argv, nil, "Bash(git push:*)"); err != nil {
		t.Fatalf("설정에 적은 항목은 허용: %v", err)
	}
	if err := CheckCommand("claude", []string{"claude", "-p", "x", "--allowedTools", "Bash"}, nil, "Bash(git push:*)"); err == nil {
		t.Fatal("설정에 없는 항목은 그대로 거부")
	}
}

// TestStartArgvPassesCheckCommand는 worker start가 조립하는 모든 CLI·mode 명령(세션 id 포함, claude는
// 기본·설정 허용 도구 포함)이 worker run 명령 검사를 통과하는지 확인한다. worker start도 CheckCommand를 거친다.
func TestStartArgvPassesCheckCommand(t *testing.T) {
	const id = "123e4567-e89b-42d3-a456-426614174000"
	custom := map[string][]string{config.CLIClaude: {"Bash(make test)", "Bash(git commit:*)", "Bash(git push:*)"}}
	for _, cli := range []string{config.CLICodex, config.CLIClaude, config.CLICursor} {
		for _, mode := range []string{ModeHeadless, ModeTerminal} {
			for _, configured := range []map[string][]string{nil, custom} {
				tools, _ := WorkerAllowedTools(cli, mode, configured)
				argv, idx, err := StartArgv(cli, mode, "gpt-6.1-sol", "여러 줄\n지시문", tools)
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range [][]string{argv, WithSessionID(cli, argv, idx, id)} {
					if err := CheckCommand(cli, a, nil, configured[cli]...); err != nil {
						t.Errorf("%s/%s %q: %v", cli, mode, a, err)
					}
				}
			}
		}
	}
}

func TestSplitTools(t *testing.T) {
	got := splitTools("Bash(git commit -m:*), Read,Edit\tBash(go test ./...)")
	want := []string{"Bash(git commit -m:*)", "Read", "Edit", "Bash(go test ./...)"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
}
