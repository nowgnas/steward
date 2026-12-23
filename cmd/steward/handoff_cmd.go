package main

import (
	"fmt"
	"strings"

	"github.com/nowgnas/steward/internal/handoff"
	"github.com/nowgnas/steward/internal/route"
	"github.com/nowgnas/steward/internal/state"
)

// handoffOutput은 handoff check --json 출력이다.
type handoffOutput struct {
	Version int `json:"version"`
	handoff.Report
}

// runHandoff는 관리 세션 인계 메모를 검사한다(고치지 않음). 대체된 결정을 따르는 항목 등 충돌이 있으면 5.
func (a app) runHandoff(args []string) int {
	if len(args) == 0 || args[0] != "check" {
		return a.usage("사용법: steward handoff check [--json]")
	}
	fs := newFlagSet("handoff check")
	asJSON := fs.Bool("json", false, "")
	rest, err := parseInterspersed(fs, args[1:])
	if err != nil {
		return a.usage("%s", flagError(err))
	}
	if len(rest) > 0 {
		return a.usage("handoff check는 위치 인자를 받지 않습니다: %s", strings.Join(rest, " "))
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	store := state.Open(cfg.StateDir)
	workers, err := store.ListWorkers()
	if err != nil {
		return a.fail(err)
	}
	if workers == nil {
		workers = []state.Worker{}
	}
	managers, err := store.ListSessions()
	if err != nil {
		return a.fail(err)
	}
	rep, err := handoff.Load(cfg.StateDir, a.clock(), workers, managers)
	if err != nil {
		return a.fail(err)
	}
	code := exitOK
	if rep.Conflicts() > 0 {
		code = exitCheckFail
	}
	if *asJSON {
		if c := a.writeJSON(handoffOutput{Version: route.OutputVersion, Report: rep}); c != exitOK {
			return c
		}
		return code
	}
	if !rep.Exists {
		fmt.Fprintf(a.stdout, "인계 메모가 없습니다: %s\n", rep.Path)
		return code
	}
	head := "인계 메모: " + rep.Path
	var meta []string
	if rep.UpdatedAt != nil {
		meta = append(meta, "갱신 "+route.FormatKST(*rep.UpdatedAt))
	}
	if rep.Writer != "" {
		meta = append(meta, "작성 "+rep.Writer)
	}
	if len(meta) > 0 {
		head += " (" + strings.Join(meta, ", ") + ")"
	}
	fmt.Fprintln(a.stdout, head)
	if len(rep.Findings) == 0 {
		fmt.Fprintln(a.stdout, "충돌·주의 없음")
		return code
	}
	fmt.Fprintf(a.stdout, "충돌 %d건 · 주의 %d건 (메모는 고치지 않았습니다)\n", rep.Conflicts(), len(rep.Findings)-rep.Conflicts())
	for _, f := range rep.Findings {
		label := "주의"
		if f.Severity == handoff.SeverityConflict {
			label = "충돌"
		}
		where := ""
		if f.Item != "" {
			where = " " + f.Item
			if f.Line > 0 && !strings.HasPrefix(f.Item, "line ") {
				where += fmt.Sprintf(" (line %d)", f.Line)
			}
		}
		fmt.Fprintf(a.stdout, "[%s]%s %s\n", label, where, f.Message)
	}
	return code
}
