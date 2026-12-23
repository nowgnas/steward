package status

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// IDE는 status --watch에서 worktree를 열 수 있는 앱이다.
type IDE struct {
	// Name은 화면에 보이는 이름이다.
	Name string
	// CLIs는 PATH에서 차례로 찾는 실행 파일 이름이다(JetBrains Toolbox의 shell script, IDE의
	// "Create Command-line Launcher", Cursor의 "Install 'cursor' command" 등).
	CLIs []string
	// MacApps는 CLI가 없을 때 macOS에서 `open -a`로 차례로 시도하는 앱 이름이다.
	MacApps []string
	// Hint는 실행 파일을 찾지 못했을 때 붙이는 설치 안내다.
	Hint string
}

// IDEs는 메뉴에 보이는 순서다.
var IDEs = []IDE{
	{
		Name:    "IntelliJ IDEA",
		CLIs:    []string{"idea", "idea.sh", "intellij-idea-ultimate", "intellij-idea-community"},
		MacApps: []string{"IntelliJ IDEA", "IntelliJ IDEA Ultimate", "IntelliJ IDEA CE"},
		Hint:    "JetBrains Toolbox의 Shell scripts나 IDE의 Tools > Create Command-line Launcher로 idea 명령을 PATH에 두세요",
	},
	{
		Name:    "Rider",
		CLIs:    []string{"rider", "rider.sh"},
		MacApps: []string{"Rider"},
		Hint:    "JetBrains Toolbox의 Shell scripts나 IDE의 Tools > Create Command-line Launcher로 rider 명령을 PATH에 두세요",
	},
	{
		Name:    "Cursor",
		CLIs:    []string{"cursor"},
		MacApps: []string{"Cursor"},
		Hint:    "Cursor의 명령 팔레트에서 Shell Command: Install 'cursor' command를 실행하세요",
	},
}

// IDELauncher는 worktree 경로를 IDE로 연다. 필드는 테스트에서 바꾼다. 0 값이면 실제 값을 쓴다.
type IDELauncher struct {
	// GOOS는 macOS 앱 대체 실행(open -a)을 쓸지 정한다(빈 값이면 runtime.GOOS).
	GOOS string
	// LookPath는 실행 파일을 찾는다(nil이면 exec.LookPath).
	LookPath func(string) (string, error)
	// Start는 argv를 실행한다(nil이면 StartDetached). 실패를 알 수 있으면 오류를 돌려준다.
	Start func(argv []string) error
}

// ErrNotStarted는 실행 파일을 띄우지 못한 실패(권한·형식 오류, 깨진 shim 등)다. Open은 이 실패면 다음 후보로 넘어간다.
var ErrNotStarted = errors.New("실행하지 못했습니다")

// macAppMissing은 `open -a`가 앱을 찾지 못했을 때 stderr에 쓰는 문구다. 이 실패일 때만 다음 앱 이름으로 넘어간다.
const macAppMissing = "Unable to find application"

// Open은 path(worktree 절대 경로)를 ide로 연다. PATH의 CLI를 먼저 쓰고, 없으면 macOS에서만 `open -a`로
// 앱 이름을 차례로 시도한다. 다음 후보로 넘어가는 것은 실행 파일을 띄우지 못했을 때(ErrNotStarted)와 open -a가
// 앱을 찾지 못했을 때뿐이다. 실행된 앱이 곧바로 실패하면 다른 앱을 열지 않고 그 이유를 돌려준다.
func (l IDELauncher) Open(ide IDE, path string) error {
	if !filepath.IsAbs(path) {
		return fmt.Errorf("worktree 경로가 절대 경로가 아닙니다: %q", path)
	}
	if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
		return fmt.Errorf("worktree 폴더가 없습니다: %s", path)
	}
	lookPath, start := l.LookPath, l.Start
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if start == nil {
		start = StartDetached
	}
	var tried []string
	for _, name := range ide.CLIs {
		exe, err := lookPath(name)
		if err != nil {
			continue
		}
		err = start([]string{exe, path})
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrNotStarted) {
			return fmt.Errorf("%s(%s) 실행에 실패했습니다: %w", ide.Name, exe, err)
		}
		tried = append(tried, fmt.Sprintf("%s: %v", exe, err))
	}
	goos := l.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "darwin" && len(ide.MacApps) > 0 {
		if open, err := lookPath("open"); err == nil {
			for _, app := range ide.MacApps {
				err := start([]string{open, "-a", app, path})
				if err == nil {
					return nil
				}
				if !strings.Contains(err.Error(), macAppMissing) {
					return fmt.Errorf("%s(open -a %s) 실행에 실패했습니다: %w", ide.Name, app, err)
				}
				tried = append(tried, fmt.Sprintf("open -a %s: 앱 없음", app))
			}
		}
	}
	if len(tried) > 0 {
		return fmt.Errorf("%s를 열지 못했습니다(%s). %s", ide.Name, strings.Join(tried, "; "), ide.Hint)
	}
	return fmt.Errorf("%s 실행 파일(%s)을 PATH에서 찾지 못했습니다. %s", ide.Name, strings.Join(ide.CLIs, "·"), ide.Hint)
}

// startGrace는 StartDetached가 곧바로 끝나는 실패를 기다리는 시간이다. 그 안에 끝나지 않으면 실행된 것으로 본다.
var startGrace = 1500 * time.Millisecond

// stderrTail은 곧바로 실패했을 때 stderr에서 읽는 끝부분 크기다.
const stderrTail = 4 << 10

// StartDetached는 argv를 터미널과 떼어(새 세션, stdin·stdout은 /dev/null) 실행한다. startGrace 안에 비0으로 끝나면
// stderr 마지막 줄을 담은 오류를, 0으로 끝나거나 계속 실행 중이면 nil을 돌려준다. 띄우지 못하면 ErrNotStarted다.
//
// stderr는 파이프가 아니라 만들자마자 지운 임시 파일이다. 파이프면 steward가 끝난 뒤 앱이 stderr에 쓸 때 SIGPIPE를
// 받을 수 있고, 앱이 파이프를 물고 있어 기다림이 길어질 수 있다. 지운 파일은 남지 않으며, 계속 떠 있는 앱의 stderr
// 출력은 그 앱이 끝날 때 함께 사라진다.
func StartDetached(argv []string) error {
	return startDetached(argv, startGrace)
}

func startDetached(argv []string, grace time.Duration) error {
	if len(argv) == 0 {
		return fmt.Errorf("%w: 실행할 명령이 없습니다", ErrNotStarted)
	}
	errf, err := os.CreateTemp("", "steward-ide-*.log")
	if err != nil {
		// 임시 폴더 문제라 다른 후보로 넘어가도 소용없다. ErrNotStarted로 감싸지 않는다.
		return fmt.Errorf("stderr 임시 파일을 만들지 못했습니다: %w", err)
	}
	os.Remove(errf.Name()) //nolint:errcheck // 열린 fd로 계속 읽고 쓸 수 있다
	defer errf.Close()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, errf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: %v", ErrNotStarted, err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		if msg := StripControl(lastLine(readTail(errf, stderrTail))); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	case <-time.After(grace):
		return nil
	}
}

// readTail은 f의 마지막 n바이트까지를 읽는다.
func readTail(f *os.File, n int64) string {
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	off := fi.Size() - n
	if off < 0 {
		off = 0
	}
	buf := make([]byte, fi.Size()-off)
	k, _ := f.ReadAt(buf, off)
	return string(buf[:k])
}

// lastLine은 s에서 공백이 아닌 마지막 줄을 200자까지 돌려준다.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if r := []rune(l); len(r) > 200 {
		l = string(r[:200]) + "…"
	}
	return l
}
