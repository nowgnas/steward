package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/session"
	"github.com/nowgnas/steward/internal/status"
	"github.com/nowgnas/steward/internal/worker"
)

// defaultWatchInterval은 status --watch의 기본 갱신 주기다.
const defaultWatchInterval = 2 * time.Second

func (a app) runStatus(args []string) int {
	fs := newFlagSet("status")
	watch := fs.Bool("watch", false, "")
	fs.BoolVar(watch, "w", false, "")
	intervalArg := fs.String("interval", "", "")
	compact := fs.Bool("compact", false, "")
	asJSON := fs.Bool("json", false, "")
	noColor := fs.Bool("no-color", false, "")
	repo := fs.String("repo", "", "")
	events := fs.Int("events", 10, "")
	widthArg := fs.Int("width", 0, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("status는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	if *compact && *asJSON {
		return a.usage("--compact와 --json은 함께 쓸 수 없습니다")
	}
	if *watch && (*compact || *asJSON) {
		return a.usage("--watch는 --compact, --json과 함께 쓸 수 없습니다")
	}
	if *widthArg < 0 {
		return a.usage("--width는 0 이상이어야 합니다: %d", *widthArg)
	}
	if *events < 0 {
		return a.usage("--events는 0 이상이어야 합니다: %d", *events)
	}
	interval := defaultWatchInterval
	if *intervalArg != "" {
		if !*watch {
			return a.usage("--interval은 --watch와 함께 씁니다")
		}
		interval, err = time.ParseDuration(*intervalArg)
		if err != nil || interval <= 0 {
			return a.usage("--interval은 양의 기간이어야 합니다(예: 2s, 500ms): %q", *intervalArg)
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return a.fail(err)
	}
	// TERM=dumb 터미널은 색상·대체 화면·커서 이동을 해석하지 못하므로 파이프처럼 다룬다.
	tty := a.isTerminal(a.stdout) && os.Getenv("TERM") != "dumb"
	color := !*noColor && os.Getenv("NO_COLOR") == "" && tty
	// 폭은 --width > 터미널 열 수(watch면 매 프레임 다시 읽어 창 크기 변경을 따름) > COLUMNS > 기본값 순이다.
	width := func() int {
		if *widthArg > 0 {
			return *widthArg
		}
		f, _ := a.stdout.(*os.File)
		if !tty {
			f = nil
		}
		return status.TerminalWidth(f)
	}
	// --watch는 매 프레임 같은 캐시를 써서 크기·수정 시각이 바뀌지 않은 세션 기록을 다시 읽지 않는다.
	sessionCache := session.NewCache()
	logRoots := map[string]string{
		config.CLIClaude: cfg.SessionLogRoot(config.CLIClaude),
		config.CLICodex:  cfg.SessionLogRoot(config.CLICodex),
	}
	collect := func(ctx context.Context) status.Snapshot {
		return status.Collect(ctx, status.Input{
			StateDir: cfg.StateDir, Repo: *repo, WorktreeDir: cfg.WorktreeDir, Events: *events,
			Models: cfg.Models, StaleIdle: time.Duration(cfg.StaleIdleMinutes) * time.Minute,
			MaxWorkers: cfg.MaxWorkers, Grades: cfg.ModelGrades, Now: a.clock(),
			SessionLogRoots: logRoots, ContextWindows: cfg.ContextWindows,
			ContextWarnPercent: cfg.ContextWarnPercent, ContextAttentionPercent: cfg.ContextAttentionPercent,
			SessionCache: sessionCache,
		})
	}

	switch {
	case *asJSON:
		return a.writeJSON(collect(context.Background()))
	case *compact:
		fmt.Fprintln(a.stdout, status.Compact(collect(context.Background()), color))
		return exitOK
	case !*watch:
		if err := status.Render(a.stdout, collect(context.Background()), status.RenderOptions{Color: color, Width: width()}); err != nil {
			return a.fail(err)
		}
		return exitOK
	}

	// SIGINT·SIGTERM은 프로세스를 바로 끝내지 않고 ctx를 취소해 Watch가 터미널을 되돌린 뒤 끝나게 한다.
	ctx, stop := signal.NotifyContext(a.context(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	opts := status.RenderOptions{Color: color, Watch: true, Interval: interval}
	err = status.Watch(ctx, a.stdout, interval, tty, func() string {
		var b strings.Builder
		opts.Width = width()
		_ = status.Render(&b, collect(ctx), opts) // strings.Builder 쓰기는 실패하지 않는다
		return b.String()
	})
	if err != nil {
		return a.fail(err)
	}
	return exitOK
}

func (a app) context() context.Context {
	if a.ctx != nil {
		return a.ctx
	}
	return context.Background()
}

func (a app) isTerminal(w io.Writer) bool {
	if a.tty != nil {
		return a.tty(w)
	}
	return worker.IsTerminal(w)
}
