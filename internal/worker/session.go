package worker

import (
	"crypto/rand"
	"fmt"
	"regexp"
	"strings"

	"github.com/nowgnas/steward/internal/config"
)

// sessionIDFlag는 claude가 새 세션의 id를 지정받는 옵션이다.
const sessionIDFlag = "--session-id"

// uuidPattern은 하이픈으로 나눈 32자리 16진수 UUID다(버전 무관). --session-id 값으로 받는 형식이다.
var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidSessionID는 id가 UUID 형식인지 본다. 경로·옵션 같은 다른 값은 받지 않는다.
func ValidSessionID(id string) bool { return uuidPattern.MatchString(id) }

// NewSessionID는 crypto/rand로 UUID v4(xxxxxxxx-xxxx-4xxx-[89ab]xxx-xxxxxxxxxxxx)를 만든다.
func NewSessionID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("세션 id를 만들 수 없습니다: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40 // 버전 4
	b[8] = b[8]&0x3f | 0x80 // RFC 4122 변형
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}

// SupportsSessionID는 worker start가 세션 id를 미리 정해 넘길 수 있는 CLI인지다(claude --session-id).
// codex는 id를 받는 옵션이 없어 실행 뒤 rollout에서 찾는다.
func SupportsSessionID(cli string) bool { return cli == config.CLIClaude }

// WithSessionID는 claude 명령에 `--session-id <id>`를 넣은 새 명령을 돌려준다. 지시문 위치는 바뀌지 않는다.
// 값을 여러 개 받는 --allowedTools가 id를 먹지 않게 그 앞에 두고, 없으면 맨 끝에 둔다.
// claude가 아니거나 id가 UUID가 아니면 그대로 돌려준다.
func WithSessionID(cli string, argv []string, promptIdx int, id string) []string {
	if !SupportsSessionID(cli) || !ValidSessionID(id) || len(argv) == 0 {
		return argv
	}
	at := len(argv)
	for i := promptIdx + 1; i < len(argv); i++ {
		if argv[i] == "--allowedTools" {
			at = i
			break
		}
	}
	out := make([]string, 0, len(argv)+2)
	out = append(append(append(out, argv[:at]...), sessionIDFlag, id), argv[at:]...)
	return out
}

// checkSessionArgs는 claude 명령의 --session-id 값이 UUID인지 본다. 다른 값(경로·옵션 등)은 거부한다.
func checkSessionArgs(cli string, args []string) error {
	if cli != config.CLIClaude {
		return nil
	}
	for i, arg := range args {
		var v string
		switch {
		case arg == sessionIDFlag:
			if i+1 < len(args) {
				v = args[i+1]
			}
		case strings.HasPrefix(arg, sessionIDFlag+"="):
			v = strings.TrimPrefix(arg, sessionIDFlag+"=")
		default:
			continue
		}
		if !ValidSessionID(v) {
			return fmt.Errorf("%w: %s 값은 UUID여야 합니다: %q", ErrCommandNotAllowed, sessionIDFlag, v)
		}
	}
	return nil
}
