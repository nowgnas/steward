package main

import (
	"context"
	"fmt"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
	"github.com/nowgnas/steward/internal/worker"
	"github.com/nowgnas/steward/internal/worktree"
)

// needList는 반복해서 받는 --write·--net·--port·--cmd 값이다.
type needList struct {
	kind  string
	needs *[]worker.Need
}

func (l needList) String() string { return "" }
func (l needList) Set(v string) error {
	n, err := worker.ParseNeed(l.kind, v)
	if err != nil {
		return err
	}
	*l.needs = append(*l.needs, n)
	return nil
}

// doctorOutput은 worker doctor --json 출력이다.
type doctorOutput struct {
	Version   int                `json:"version"`
	Slug      string             `json:"slug"`
	CLI       string             `json:"cli"`
	Worktree  string             `json:"worktree"`
	Blocking  int                `json:"blocking"`
	Diagnoses []worker.Diagnosis `json:"diagnoses"`
}

// maxCheckIssues는 워커 기록에 남기는 진단 요약 항목 수다.
const maxCheckIssues = 8

// workerDoctor는 워커가 실제로 쓸 실행 환경(실행 파일·쓰기 경로·네트워크·로컬 포트·명령 허용)을 미리 진단한다.
// 아무것도 고치지 않고, 권한을 넓히지 않는다. 막는 항목이 있으면 종료 코드 5.
func (a app) workerDoctor(args []string) int {
	fs := newFlagSet("worker doctor")
	asJSON := fs.Bool("json", false, "")
	var needs []worker.Need
	for _, k := range []string{worker.NeedWrite, worker.NeedNet, worker.NeedPort, worker.NeedCmd} {
		fs.Var(needList{kind: k, needs: &needs}, k, "")
	}
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) != 1 {
		return a.usage("사용법: steward worker doctor <slug> [--write <경로>]... [--net <host[:port]>]... [--port <n>]... [--cmd <명령>]... [--json]")
	}
	slug := rest[0]
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	list, err := store.ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	var w state.Worker
	found := false
	for _, x := range list {
		if x.Slug == slug {
			w, found = x, true
		}
	}
	if !found {
		return a.fail(fmt.Errorf("%w: %s", worker.ErrWorkerNotFound, slug))
	}
	if w.Worktree == "" {
		return a.fail(fmt.Errorf("워커 %s의 기록에 worktree가 없습니다", slug))
	}
	rec, err := worktree.LookupWorker(context.Background(), w.Worktree, cfg.StateDir)
	if err != nil {
		return a.fail(err)
	}
	untrusted := untrustedRoots(cfg, rec)
	env := worker.DoctorEnv{CLI: w.CLI, Worktree: rec.Path}
	env.CLIPath, env.CLIErr = worker.ResolveCommand(config.Command(w.CLI, cfg.CLICommands), untrusted, nil)
	env.WritableDirs = append(a.findWritableDirs(cfg, w.CLI, rec.Path, rec, untrusted), a.findGitDirs(w.CLI, rec.Path, rec.RepoRoot, untrusted)...)
	env.Tools, _ = worker.ResolveWorkerAllowedTools(w.CLI, worker.ModeHeadless, cfg, rec.RepoRoot)

	diags := worker.Diagnose(context.Background(), env, needs, a.doctorProbes)
	blocking := 0
	var issues []string
	for _, d := range diags {
		if worker.Blocking(d.Category) {
			blocking++
		}
		if d.Category != worker.DiagOK && len(issues) < maxCheckIssues {
			issues = append(issues, fmt.Sprintf("%s %s: %s", d.Kind, d.Target, d.Category))
		}
	}
	now := a.clock()
	if err := store.UpdateWorkers(func(cur []state.Worker) ([]state.Worker, error) {
		for i := range cur {
			if cur[i].Slug == slug && cur[i].CreatedAt.Equal(w.CreatedAt) {
				cur[i].LastCheck = &state.WorkerCheck{At: now, Issues: issues}
			}
		}
		return cur, nil
	}); err != nil {
		fmt.Fprintf(a.stderr, "steward: 경고: 진단 결과를 워커 기록에 남기지 못했습니다: %v\n", err)
	}

	code := exitOK
	if blocking > 0 {
		code = exitCheckFail
	}
	if *asJSON {
		if c := a.writeJSON(doctorOutput{Version: route.OutputVersion, Slug: slug, CLI: w.CLI, Worktree: rec.Path, Blocking: blocking, Diagnoses: diags}); c != exitOK {
			return c
		}
		return code
	}
	fmt.Fprintf(a.stdout, "워커 %s (%s, headless 기준) 실행 환경 진단 — 아무것도 고치지 않습니다\n", slug, w.CLI)
	for _, d := range diags {
		fmt.Fprintf(a.stdout, "\n[%s] %s %s\n  관리자 쪽: %s\n  워커 쪽:   %s\n", d.Category, d.Kind, d.Target, d.Host, d.Worker)
		if d.Next != "" {
			fmt.Fprintf(a.stdout, "  다음:     %s\n", d.Next)
		}
	}
	switch {
	case blocking > 0:
		fmt.Fprintf(a.stdout, "\n막는 항목 %d개. 고친 뒤 다시 진단하세요(steward는 권한을 넓히지 않습니다).\n", blocking)
	case len(issues) > 0:
		fmt.Fprintln(a.stdout, "\n막는 항목은 없지만 확인하지 못한 항목이 있습니다(unverified·transient).")
	default:
		fmt.Fprintln(a.stdout, "\n문제 없음.")
	}
	return code
}
