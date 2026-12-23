package status

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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

// Open은 path(worktree 절대 경로)를 ide로 연다. PATH의 CLI를 먼저 쓰고, 없으면 macOS에서만 `open -a`로
// 앱 이름을 차례로 시도한다. 찾지 못하거나 실행이 곧바로 실패하면 이유를 담은 오류를 돌려준다.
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
	for _, name := range ide.CLIs {
		if exe, err := lookPath(name); err == nil {
			if err := start([]string{exe, path}); err != nil {
				return fmt.Errorf("%s(%s) 실행에 실패했습니다: %w", ide.Name, exe, err)
			}
			return nil
		}
	}
	goos := l.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	if goos == "darwin" && len(ide.MacApps) > 0 {
		if open, err := lookPath("open"); err == nil {
			var errs []string
			for _, app := range ide.MacApps {
				err := start([]string{open, "-a", app, path})
				if err == nil {
					return nil
				}
				errs = append(errs, fmt.Sprintf("%s: %v", app, err))
			}
			return fmt.Errorf("%s를 찾지 못했습니다(PATH에 %s 없음, open -a 실패 — %s). %s",
				ide.Name, strings.Join(ide.CLIs, "·"), strings.Join(errs, "; "), ide.Hint)
		}
	}
	return fmt.Errorf("%s 실행 파일(%s)을 PATH에서 찾지 못했습니다. %s", ide.Name, strings.Join(ide.CLIs, "·"), ide.Hint)
}

// startGrace는 StartDetached가 곧바로 끝나는 실패를 기다리는 시간이다. 그 안에 끝나지 않으면 실행된 것으로 본다.
var startGrace = 1500 * time.Millisecond

// StartDetached는 argv를 터미널과 떼어(새 세션, 입출력 없음) 실행한다. startGrace 안에 비0으로 끝나면 stderr
// 끝부분을 담은 오류를, 0으로 끝나거나 계속 실행 중이면 nil을 돌려준다. 계속 실행 중인 프로세스는 뒤에서 거둔다.
// IDE는 대시보드를 끝내도 계속 떠 있어야 하고, 대시보드 화면에 출력을 섞으면 안 되므로 이렇게 띄운다.
func StartDetached(argv []string) error {
	return startDetached(argv, startGrace)
}

func startDetached(argv []string, grace time.Duration) error {
	if len(argv) == 0 {
		return errors.New("실행할 명령이 없습니다")
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	var stderr limitedBuffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, &stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return nil
		}
		if msg := lastLine(StripControl(stderr.String())); msg != "" {
			return fmt.Errorf("%w: %s", err, msg)
		}
		return err
	case <-time.After(grace):
		return nil
	}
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

// limitedBuffer는 처음 4KiB까지만 담는 동시 쓰기 안전한 버퍼다(오래 떠 있는 IDE의 stderr가 메모리를 키우지 않게).
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

const limitedBufferMax = 4 << 10

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := limitedBufferMax - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
