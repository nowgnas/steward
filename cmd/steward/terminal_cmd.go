package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/worker"
)

const terminalUsage = "사용법: steward terminal launcher [--title <제목>] --dir <절대 경로> -- <셸 명령>"

// runTerminal은 설정 terminal(프리셋·명령 템플릿)을 steward 밖(steward-open)에서 쓰게 한다.
//
// launcher는 새 탭에서 dir을 작업 폴더로 셸 명령을 실행할 명령(argv)을 계산해 인자마다 NUL로 끝내 출력할 뿐
// 실행하지 않는다. 관리 세션 hook은 steward 하위 명령을 모두 허용하므로, 임의 명령을 새 탭에서 실행하는
// 하위 명령을 두면 hook을 우회하는 길이 된다. 실행은 hook이 허용하지 않는 steward-open이 맡는다.
func (a app) runTerminal(args []string) int {
	if len(args) == 0 || args[0] != "launcher" {
		return a.usage("%s", terminalUsage)
	}
	fs := newFlagSet("terminal launcher")
	title := fs.String("title", "steward", "")
	dir := fs.String("dir", "", "")
	if err := fs.Parse(args[1:]); err != nil {
		return a.usage("%s", flagError(err))
	}
	rest := fs.Args()
	if len(rest) != 1 || *dir == "" || rest[0] == "" {
		return a.usage("%s", terminalUsage)
	}
	if !filepath.IsAbs(*dir) {
		return a.usage("--dir는 절대 경로여야 합니다: %q", *dir)
	}
	for _, v := range []string{*title, *dir, rest[0]} {
		if strings.ContainsAny(v, "\x00\n\r") {
			return a.usage("제목·폴더·명령에 줄바꿈·NUL을 쓸 수 없습니다")
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	exists := a.appExists
	if exists == nil {
		exists = func(path string) bool { _, err := os.Stat(path); return err == nil }
	}
	choice, err := worker.ChooseTerminal(os.Getenv("STEWARD_TERMINAL"), cfg.Terminal, exists)
	if err != nil {
		if errors.Is(err, worker.ErrStartUnsupported) {
			return a.usage("%v", err)
		}
		return a.fail(err)
	}
	goos := a.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	if choice.MacOnly() && goos != "darwin" {
		return a.fail(fmt.Errorf("터미널 프리셋 %s는 macOS에서만 쓸 수 있습니다(설정 terminal.command로 명령 템플릿을 적으세요)", choice.Name))
	}
	launcher := worker.TerminalLauncher(choice, *title, *dir, rest[0])
	// 관리 세션·워커가 쓸 수 있는 곳의 실행 파일은 쓰지 않는다(worker start terminal과 같은 기준, 워커 기록이 없어 저장소는 모름).
	untrusted := append([]string{cfg.StateDir, cfg.WorktreeDir}, cfg.AllowedWritePaths...)
	if launcher, err = worker.ResolveLauncher(launcher, untrusted, a.lookPath); err != nil {
		return a.fail(fmt.Errorf("터미널 명령을 쓸 수 없습니다: %w", err))
	}
	for _, v := range launcher {
		if strings.ContainsRune(v, 0) {
			return a.fail(errors.New("터미널 명령에 NUL이 있습니다"))
		}
		fmt.Fprint(a.stdout, v, "\x00")
	}
	return exitOK
}
