package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/project"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

const workerUsage = "사용법: steward worker <run|start|add|update|intervene|feedback|list|stale|remove|doctor> (steward help 참고)"

func (a app) runWorker(args []string) int {
	if len(args) == 0 {
		return a.usage(workerUsage)
	}
	switch args[0] {
	case "intervene":
		return a.workerIntervene(args[1:])
	case "feedback":
		return a.workerFeedback(args[1:])
	case "run":
		return a.runWorkerRun(args[1:])
	case "start":
		return a.workerStart(args[1:])
	case "add":
		return a.workerAdd(args[1:])
	case "update":
		return a.workerUpdate(args[1:])
	case "list":
		return a.workerList(args[1:])
	case "stale":
		return a.workerStale(args[1:])
	case "remove":
		return a.workerRemove(args[1:])
	case "doctor":
		return a.workerDoctor(args[1:])
	}
	return a.usage("알 수 없는 worker 하위 명령입니다: %s\n%s", args[0], workerUsage)
}

// workerListOutput은 worker list·stale의 --json 출력 형식이다.
type workerListOutput struct {
	Version int            `json:"version"`
	Workers []state.Worker `json:"workers"`
}

type staleOutput struct {
	Version int                `json:"version"`
	Idle    string             `json:"idle"`
	Workers []worker.StaleItem `json:"workers"`
}

type workerOutput struct {
	Version int `json:"version"`
	state.Worker
}

// workerFail은 worker 명령의 오류 중 사용법 오류(2)로 볼 것을 고른다.
func (a app) workerFail(err error) int {
	if errors.Is(err, worker.ErrUnknownStatus) {
		return a.usage("%v", err)
	}
	return a.fail(err)
}

func (a app) workerAdd(args []string) int {
	fs := newFlagSet("worker add")
	cli := fs.String("cli", "", "")
	wtPath := fs.String("worktree", "", "")
	session := fs.String("session", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	asJSON := fs.Bool("json", false, "")
	var resources []pathCheck
	fs.Var(pathCheckList{access: project.AccessRead, list: &resources}, "read", "")
	fs.Var(pathCheckList{access: project.AccessWrite, list: &resources}, "write", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 || !worktree.ValidSlug(rest[0]) {
		return a.usage("사용법: steward worker add <slug> --cli <%s> [--model <모델>] [--effort <%s>] [--worktree <경로>] [--session <id>] [--read <경로>]... [--write <폴더>]...", strings.Join(route.KnownCLIs(), "|"), strings.Join(worker.Efforts(), "|"))
	}
	effortSet := false
	fs.Visit(func(f *flag.Flag) { effortSet = effortSet || f.Name == "effort" })
	if *effort == "" && effortSet || !worker.ValidEffort(*effort) {
		return a.usage("--effort 값이 잘못되었습니다: %q (가능한 값: %s)", *effort, strings.Join(worker.Efforts(), ", "))
	}
	if !config.IsKnownCLI(*cli) {
		return a.usage("--cli가 필요합니다 (%s)", strings.Join(route.KnownCLIs(), "|"))
	}
	if *wtPath != "" && !filepath.IsAbs(*wtPath) {
		return a.usage("--worktree는 절대 경로여야 합니다: %q", *wtPath)
	}
	if len(resources) > 0 && !project.SupportsTaskResources(*cli) {
		return a.usage("--read·--write(작업 리소스)는 claude·codex 워커만 받습니다: %s", *cli)
	}
	slug := rest[0]

	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	wt, err := findWorktree(store, slug, *wtPath)
	if err != nil {
		return a.fail(err)
	}
	// 작업 리소스는 사용자가 승인한 범위(등록된 프로젝트, 쓰기는 그 프로젝트의 taskWritePaths) 안만 받는다.
	var taskResources []state.TaskResource
	for _, r := range resources {
		got, err := project.ResolveTaskResource(cfg, r.access, r.path, wt.Path, wt.RepoRoot)
		if err != nil {
			return a.fail(err)
		}
		taskResources = append(taskResources, got)
	}
	var added state.Worker
	err = store.UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		next, w, err := worker.Add(cur, state.Worker{
			Slug: slug, CLI: *cli, Model: strings.TrimSpace(*model), Effort: *effort, Worktree: wt.Path, RepoRoot: wt.RepoRoot, Branch: wt.Branch, Session: *session,
			Project: wt.Project, Resources: taskResources,
		}, cfg.MaxWorkers, a.clock())
		added = w
		return next, err
	})
	if err != nil {
		return a.workerFail(err)
	}
	a.recordEvent(cfg, state.Event{Type: state.EventWorkerAdded, Slug: slug, CLI: added.CLI, Status: added.Status})
	if *asJSON {
		return a.writeJSON(workerOutput{Version: route.OutputVersion, Worker: added})
	}
	fmt.Fprintf(a.stdout, "워커 %s를 %s 상태로 기록했습니다(%s, %s)\n", slug, worker.StatusLabel(added.Status), added.CLI, added.Worktree)
	if added.Project != "" {
		fmt.Fprintf(a.stdout, "  프로젝트: %s\n", added.Project)
	}
	for _, r := range added.Resources {
		fmt.Fprintf(a.stdout, "  작업 리소스: %s %s (프로젝트 %s)\n", accessLabel(r.Access), r.Path, r.Project)
	}
	if added.Status == worker.StatusWaiting {
		fmt.Fprintf(a.stdout, "동시 워커 상한(%d개)에 닿아 대기입니다. 다른 워커가 끝나면 steward worker update %s --status running으로 올리세요\n", cfg.MaxWorkers, slug)
	}
	return exitOK
}

func accessLabel(access string) string {
	if access == project.AccessWrite {
		return "쓰기"
	}
	return "읽기"
}

// findWorktree는 워커 기록에 붙일 steward worktree를 찾는다. path가 있으면 그 경로의 기록,
// 없으면 slug가 같은 기록(정확히 하나)을 쓴다.
func findWorktree(store *state.Store, slug, path string) (state.Worktree, error) {
	list, err := store.ListWorktrees()
	if err != nil {
		return state.Worktree{}, err
	}
	var matches []state.Worktree
	for _, w := range list {
		if path != "" {
			if samePath(w.Path, path) {
				matches = append(matches, w)
			}
			continue
		}
		if w.Slug == slug {
			matches = append(matches, w)
		}
	}
	switch {
	case len(matches) == 1:
		return matches[0], nil
	case path != "":
		return state.Worktree{}, fmt.Errorf("%s는 steward wt create로 만든 worktree 기록에 없습니다", path)
	case len(matches) == 0:
		return state.Worktree{}, fmt.Errorf("slug %s의 worktree 기록이 없습니다. steward wt create %s로 먼저 만드세요", slug, slug)
	}
	return state.Worktree{}, fmt.Errorf("slug %s인 worktree가 여러 저장소에 있습니다. --worktree로 경로를 지정하세요", slug)
}

func samePath(a, b string) bool {
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 != nil || err2 != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return ra == rb
}

func (a app) workerUpdate(args []string) int {
	fs := newFlagSet("worker update")
	status := fs.String("status", "", "")
	session := fs.String("session", "", "")
	model := fs.String("model", "", "")
	effort := fs.String("effort", "", "")
	force := fs.Bool("force", false, "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 {
		return a.usage("사용법: steward worker update <slug> [--status <%s>] [--model <모델>] [--effort <%s|%s>] [--session <id>] [--force]", strings.Join(worker.Statuses(), "|"), strings.Join(worker.Efforts(), "|"), worker.EffortDefault)
	}
	var ch worker.Change
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["status"] {
		if !worker.ValidStatus(*status) {
			return a.usage("%v: %q (가능한 값: %s)", worker.ErrUnknownStatus, *status, strings.Join(worker.Statuses(), ", "))
		}
		ch.Status = status
	}
	if set["session"] {
		ch.Session = session
	}
	if set["model"] {
		m := strings.TrimSpace(*model)
		ch.Model = &m
	}
	if set["effort"] {
		e := *effort
		if e == worker.EffortDefault {
			e = ""
		} else if e == "" || !worker.ValidEffort(e) {
			return a.usage("--effort 값이 잘못되었습니다: %q (가능한 값: %s, 기록을 지우려면 %s)", e, strings.Join(worker.Efforts(), ", "), worker.EffortDefault)
		}
		ch.Effort = &e
	}

	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	var updated state.Worker
	from := ""
	store := state.Open(cfg.StateDir)
	var done *doneGate
	if ch.Status != nil && *ch.Status == worker.StatusDone {
		done = &doneGate{}
	}
	var log *state.EventLog // done 전환일 때만 쓴다(WithEventLog 안)
	apply := func(cur []state.Worker) ([]state.Worker, error) {
		for _, w := range cur {
			if w.Slug == rest[0] {
				from = w.Status
			}
		}
		next, w, err := worker.Update(cur, rest[0], ch, cfg.MaxWorkers, *force, a.clock())
		if err != nil {
			return nil, err
		}
		if done != nil {
			if err := done.check(log, cur, rest[0], *force, a.clock()); err != nil {
				return nil, err
			}
		}
		// 실행이 끝난 뒤 --status로 상태를 정하면(같은 상태로 다시 정해도) 사람(관리 세션)이 결과를 보고 정한 것으로
		// 보고 status의 확인 필요 항목을 내린다. --model·--session만 바꾸거나 갱신 시각만 바꾸는 update는 내리지 않는다.
		// 실행 결과 자체는 그대로 둔다.
		for i := range next {
			if set["status"] && next[i].Slug == w.Slug && next[i].LastRun != nil && !next[i].LastRun.Checked {
				r := *next[i].LastRun
				r.Checked = true
				next[i].LastRun = &r
				w = next[i]
			}
		}
		updated = w
		return next, nil
	}
	ev := a.fillEvent(cfg, state.Event{Type: state.EventWorkerUpdated, Slug: rest[0]})
	updatedEvent := func() state.Event {
		ev.CLI, ev.Status, ev.Detail = updated.CLI, updated.Status, done.eventDetail(statusEventDetail(from, updated.Status))
		return ev
	}
	var eventErr error
	if done == nil {
		if err = store.UpdateWorkers(apply); err == nil {
			eventErr = store.AppendEvent(updatedEvent())
		}
	} else {
		// done 전환은 판정 확인부터 worker_updated 기록까지 events.jsonl 배타 잠금을 쥔다(doneGate.check 참고).
		err = store.WithEventLog(func(l *state.EventLog) error {
			log = l
			if err := store.UpdateWorkers(apply); err != nil {
				return err
			}
			eventErr = l.Append(updatedEvent())
			return nil
		})
	}
	if err != nil {
		return a.workerFail(err)
	}
	a.warnEventErr(ev, eventErr)
	done.warn(a, updated.Slug, eventErr)
	if from != updated.Status {
		a.notifyTransition(cfg, updated)
	}
	if *asJSON {
		return a.writeJSON(workerOutput{Version: route.OutputVersion, Worker: updated})
	}
	fmt.Fprintf(a.stdout, "워커 %s: %s (갱신 %s)\n", updated.Slug, worker.StatusLabel(updated.Status), route.FormatKST(updated.UpdatedAt))
	return exitOK
}

func (a app) workerList(args []string) int {
	fs := newFlagSet("worker list")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("worker list는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	if list == nil {
		list = []state.Worker{}
	}
	if *asJSON {
		return a.writeJSON(workerListOutput{Version: route.OutputVersion, Workers: list})
	}
	if len(list) == 0 {
		fmt.Fprintln(a.stdout, "워커 기록이 없습니다.")
		return exitOK
	}
	active := 0
	for _, w := range list {
		if worker.Active(w.Status) {
			active++
		}
	}
	fmt.Fprintf(a.stdout, "Active %d/%d (running · agent review · human review · blocked)\n\n", active, cfg.MaxWorkers)
	rows := [][]string{{"slug", "status", "CLI", "updated", "worktree"}}
	for _, w := range list {
		rows = append(rows, []string{w.Slug, worker.StatusLabel(w.Status), w.CLI, route.FormatKST(w.UpdatedAt), w.Worktree})
	}
	writeTable(a.stdout, rows)
	return exitOK
}

// writeTable은 열을 터미널 표시 폭 기준으로 맞춰 쓴다(한글은 2칸). tabwriter는 글자 수로 세어
// 한글 머리글이 있으면 열이 어긋난다.
func writeTable(w io.Writer, rows [][]string) {
	widths := map[int]int{}
	for _, r := range rows {
		for i, c := range r {
			if d := displayWidth(c); d > widths[i] {
				widths[i] = d
			}
		}
	}
	for _, r := range rows {
		var b strings.Builder
		for i, c := range r {
			b.WriteString(c)
			if i < len(r)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-displayWidth(c)+2))
			}
		}
		fmt.Fprintln(w, b.String())
	}
}

// displayWidth는 문자열의 터미널 표시 폭이다. 한글·CJK 등 넓은 글자는 2칸으로 센다.
func displayWidth(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case r >= 0x1100 && r <= 0x115F, r >= 0x2E80 && r <= 0xA4CF, r >= 0xAC00 && r <= 0xD7A3,
			r >= 0xF900 && r <= 0xFAFF, r >= 0xFE30 && r <= 0xFE4F, r >= 0xFF00 && r <= 0xFF60, r >= 0xFFE0 && r <= 0xFFE6:
			n += 2
		default:
			n++
		}
	}
	return n
}

func (a app) workerStale(args []string) int {
	fs := newFlagSet("worker stale")
	idleArg := fs.String("idle", "", "")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("worker stale은 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	var idle time.Duration
	if *idleArg != "" {
		idle, err = time.ParseDuration(*idleArg)
		if err != nil || idle <= 0 {
			return a.usage("--idle은 양의 기간이어야 합니다(예: 90m, 2h): %q", *idleArg)
		}
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	if idle == 0 {
		idle = time.Duration(cfg.StaleIdleMinutes) * time.Minute
	}
	list, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	items := worker.Stale(list, idle, a.clock())
	if items == nil {
		items = []worker.StaleItem{}
	}
	if *asJSON {
		return a.writeJSON(staleOutput{Version: route.OutputVersion, Idle: idle.String(), Workers: items})
	}
	if len(items) == 0 {
		fmt.Fprintf(a.stdout, "정리할 워커가 없습니다(유휴 기준 %s).\n", worker.FormatIdle(idle))
		return exitOK
	}
	fmt.Fprintf(a.stdout, "정리를 검토할 워커 %d개(유휴 기준 %s). 자동으로 종료하지 않습니다.\n", len(items), worker.FormatIdle(idle))
	for _, it := range items {
		fmt.Fprintf(a.stdout, "\n%s (%s)\n  이유:     %s\n  worktree: %s\n", it.Slug, it.CLI, it.Reason, it.Worktree)
		if it.Session != "" {
			fmt.Fprintf(a.stdout, "  세션:     %s\n", it.Session)
		}
	}
	return exitOK
}

func (a app) workerRemove(args []string) int {
	fs := newFlagSet("worker remove")
	force := fs.Bool("force", false, "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 {
		return a.usage("사용법: steward worker remove <slug> [--force]")
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	repoRoot := ""
	err = state.Open(cfg.StateDir).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		for _, w := range cur {
			if w.Slug == rest[0] {
				repoRoot = w.RepoRoot
			}
		}
		return worker.Remove(cur, rest[0], *force)
	})
	if err != nil {
		return a.workerFail(err)
	}
	// 지운 뒤에는 워커 기록으로 저장소를 찾을 수 없으므로 지우기 전 기록의 저장소로 귀속한다.
	a.recordEvent(cfg, state.Event{Type: state.EventWorkerRemoved, Slug: rest[0], Repo: a.repoIDOf(repoRoot)})
	fmt.Fprintf(a.stdout, "워커 기록 %s를 지웠습니다(worktree·세션은 그대로입니다)\n", rest[0])
	return exitOK
}

// touchWorker는 worker run이 실행한 worktree에 연결된 워커 기록(완료 제외)의 갱신 시각을 바꾸고,
// pid가 있으면 PID도 바꾼다(0이면 지움). 바꾼 워커의 slug를 돌려준다.
// slug가 아니라 worktree 경로로 찾는다(`worker add --worktree`로 다른 slug를 붙일 수 있음).
// 기록이 없거나 실패해도 실행에는 영향을 주지 않는다(실패만 경고).
func (a app) touchWorker(cfg config.Config, wt state.Worktree, pid *int) []string {
	var slugs []string
	err := state.Open(cfg.StateDir).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		next := cur
		slugs = nil
		for _, w := range cur {
			if w.Status == worker.StatusDone || !samePath(w.Worktree, wt.Path) {
				continue
			}
			var err error
			if next, _, err = worker.Update(next, w.Slug, worker.Change{PID: pid}, cfg.MaxWorkers, false, a.clock()); err != nil {
				return nil, err
			}
			slugs = append(slugs, w.Slug)
		}
		return next, nil
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 기록의 갱신 시각을 바꾸지 못했습니다: %v\n", err)
		return nil
	}
	return slugs
}

// finishWorker는 worker run이 끝났을 때 워커 기록을 정리한다. 이 실행이 기록한 PID(pid)와 같은 PID만 지운다
// (같은 worktree에서 다른 worker run이 이어 띄운 PID는 남긴다). 실행 도중 완료로 바뀐 워커도 PID는 지우되,
// 완료 기록의 갱신 시각은 바꾸지 않는다. 완료가 아닌 워커는 touchWorker처럼 갱신 시각을 바꾼다.
// run이 있으면 이 실행의 종료 코드·작업 결과를 LastRun에 남긴다(완료 워커도 남기되 상태는 바꾸지 않는다).
func (a app) finishWorker(cfg config.Config, wt state.Worktree, pid int, run *state.WorkerRun) {
	now := a.clock()
	err := state.Open(cfg.StateDir).UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		next := append([]state.Worker(nil), cur...)
		for _, w := range cur {
			if !samePath(w.Worktree, wt.Path) {
				continue
			}
			ours := pid > 0 && w.PID == pid
			if w.Status != worker.StatusDone {
				var ch worker.Change
				if ours {
					noPID := 0
					ch.PID = &noPID
				}
				var err error
				if next, _, err = worker.Update(next, w.Slug, ch, cfg.MaxWorkers, false, now); err != nil {
					return nil, err
				}
			}
			for i := range next {
				if next[i].Slug != w.Slug {
					continue
				}
				if ours && w.Status == worker.StatusDone {
					next[i].PID = 0
				}
				if run != nil {
					r := *run
					r.At = now
					next[i].LastRun = &r
				}
			}
		}
		return next, nil
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 워커 기록의 PID를 지우지 못했습니다: %v\n", err)
	}
}

func (a app) workerIntervene(args []string) int {
	fs := newFlagSet("worker intervene")
	kind := fs.String("kind", "", "")
	note := fs.String("note", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil || len(rest) != 1 {
		return a.usage("worker intervene <slug> --kind <test|commit|fix|rerun|other> [--note <text>] (--note에 경로·비밀을 넣지 마세요)")
	}
	if *kind == "" {
		return a.usage("--kind가 필요합니다")
	}
	switch *kind {
	case "test", "commit", "fix", "rerun", "other":
	default:
		return a.usage("unknown intervention kind: %s", *kind)
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	workers, err := state.Open(cfg.StateDir).ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	for _, w := range workers {
		if w.Slug == rest[0] {
			a.recordEvent(cfg, state.Event{Type: state.EventWorkerIntervened, Slug: w.Slug, Kind: *kind, Detail: *note})
			return exitOK
		}
	}
	return a.fail(fmt.Errorf("worker not found: %s", rest[0]))
}
