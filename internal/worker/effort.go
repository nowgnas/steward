package worker

import (
	"errors"
	"fmt"

	"github.com/nowgnas/steward/internal/config"
)

// ErrUnknownEffort는 받지 않는 effort 값이다.
var ErrUnknownEffort = errors.New("알 수 없는 effort")

// efforts는 worker add·update --effort가 받는 추론 노력 값이다(claude CLI의 --effort와 같은 이름, #129).
var efforts = []string{"low", "medium", "high", "xhigh", "max"}

// EffortDefault는 worker update --effort에서 기록한 effort를 지워 CLI 기본값으로 되돌리는 값이다.
const EffortDefault = "default"

// Efforts는 받는 effort 값 목록이다(표시용).
func Efforts() []string { return append([]string(nil), efforts...) }

// ValidEffort는 v가 받는 effort 값인지 본다. 빈 값(지정 안 함)은 참이다.
func ValidEffort(v string) bool {
	if v == "" {
		return true
	}
	for _, e := range efforts {
		if v == e {
			return true
		}
	}
	return false
}

// SupportsEffort는 worker start가 cli·mode 조합에 effort를 넘길 수 있는지다. 지금은 claude 헤드리스만이다
// (codex는 막아 둔 -c 설정 옵션이 필요하고, 터미널 모드는 대화형이라 이번 범위에서 뺌).
func SupportsEffort(cli, mode string) bool {
	return cli == config.CLIClaude && mode == ModeHeadless
}

// WithEffort는 StartArgv의 claude 헤드리스 명령에 `--effort <값>`을 `--allowedTools`보다 앞에 넣는다.
// 지시문은 -p 바로 뒤라 위치가 바뀌지 않는다. effort가 비었거나 지원하지 않는 조합이면 argv를 그대로 돌려주고
// applied는 false다(호출하는 쪽이 경고). 값이 받는 값이 아니면 오류다.
func WithEffort(cli, mode string, argv []string, effort string) (out []string, applied bool, err error) {
	if effort == "" {
		return argv, false, nil
	}
	if !ValidEffort(effort) {
		return nil, false, fmt.Errorf("%w: effort %q", ErrStartUnsupported, effort)
	}
	if !SupportsEffort(cli, mode) {
		return argv, false, nil
	}
	at := len(argv)
	for i, a := range argv {
		if i > 2 && a == "--allowedTools" {
			at = i
			break
		}
	}
	out = make([]string, 0, len(argv)+2)
	out = append(out, argv[:at]...)
	out = append(out, "--effort", effort)
	return append(out, argv[at:]...), true, nil
}
