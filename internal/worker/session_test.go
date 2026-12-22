package worker

import (
	"errors"
	"reflect"
	"regexp"
	"testing"
)

var uuidV4 = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestNewSessionID(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewSessionID()
		if err != nil {
			t.Fatal(err)
		}
		if !uuidV4.MatchString(id) || !ValidSessionID(id) {
			t.Fatalf("UUID v4 형식이 아님: %q", id)
		}
		if seen[id] {
			t.Fatalf("같은 id가 다시 나옴: %q", id)
		}
		seen[id] = true
	}
}

func TestValidSessionID(t *testing.T) {
	for _, ok := range []string{"123e4567-e89b-42d3-a456-426614174000", "123E4567-E89B-12D3-A456-426614174000"} {
		if !ValidSessionID(ok) {
			t.Errorf("%q는 UUID", ok)
		}
	}
	for _, bad := range []string{"", "x", "../../etc/passwd", "123e4567e89b42d3a456426614174000",
		"123e4567-e89b-42d3-a456-426614174000\n", "-123e4567-e89b-42d3-a456-42661417400", "123e4567-e89b-42d3-a456-42661417400g"} {
		if ValidSessionID(bad) {
			t.Errorf("%q는 UUID가 아님", bad)
		}
	}
}

// TestWithSessionID는 claude 명령에만 --session-id를 넣고, --allowedTools 앞(없으면 끝)에 두며
// 지시문 위치를 바꾸지 않는지 확인한다.
func TestWithSessionID(t *testing.T) {
	const id = "123e4567-e89b-42d3-a456-426614174000"
	tools := []string{"Bash(make test)"}
	for _, tc := range []struct {
		cli, mode string
		tools     []string
		want      []string
	}{
		{"claude", ModeHeadless, tools, []string{"claude", "-p", "지시문", "--model", "m1", "--permission-mode", "acceptEdits",
			"--session-id", id, "--allowedTools", "Bash(make test)"}},
		{"claude", ModeHeadless, nil, []string{"claude", "-p", "지시문", "--model", "m1", "--permission-mode", "acceptEdits", "--session-id", id}},
		{"claude", ModeTerminal, nil, []string{"claude", "--model", "m1", "지시문", "--session-id", id}},
		{"codex", ModeHeadless, nil, []string{"codex", "exec", "-m", "m1", "--sandbox", "workspace-write", "지시문"}},
		{"codex", ModeTerminal, nil, []string{"codex", "-m", "m1", "지시문"}},
	} {
		argv, idx, err := StartArgv(tc.cli, tc.mode, "m1", "지시문", tc.tools)
		if err != nil {
			t.Fatal(err)
		}
		got := WithSessionID(tc.cli, argv, idx, id)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s %s = %q, want %q", tc.cli, tc.mode, got, tc.want)
		}
		if got[idx] != "지시문" {
			t.Errorf("%s %s 지시문 위치가 바뀜: %q", tc.cli, tc.mode, got)
		}
		if err := CheckCommand(tc.cli, got, nil); err != nil {
			t.Errorf("%s %s 명령 확인 실패: %v", tc.cli, tc.mode, err)
		}
	}
	// UUID가 아닌 값은 넣지 않는다.
	argv, idx, _ := StartArgv("claude", ModeTerminal, "m1", "x", nil)
	if got := WithSessionID("claude", argv, idx, "../x"); !reflect.DeepEqual(got, argv) {
		t.Fatalf("UUID 아닌 값을 넣음: %q", got)
	}
}

// TestCheckCommandSessionID는 claude --session-id가 UUID 값일 때만 허용되는지 확인한다.
func TestCheckCommandSessionID(t *testing.T) {
	const id = "123e4567-e89b-42d3-a456-426614174000"
	for _, argv := range [][]string{
		{"claude", "-p", "작업 지시", "--session-id", id},
		{"claude", "--session-id=" + id, "작업 지시"},
	} {
		if err := CheckCommand("claude", argv, nil); err != nil {
			t.Errorf("%q: %v", argv, err)
		}
	}
	for _, argv := range [][]string{
		{"claude", "-p", "x", "--session-id"},
		{"claude", "-p", "x", "--session-id", "/tmp/evil"},
		{"claude", "--session-id", "--add-dir", "/main"},
		{"claude", "--session-id=../x"},
		{"claude", "--session-id", id + " "},
	} {
		if err := CheckCommand("claude", argv, nil); !errors.Is(err, ErrCommandNotAllowed) {
			t.Errorf("%q: err=%v", argv, err)
		}
	}
}
