package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/state"
)

const retroUsage = "사용법: steward retro [--since <기간>|--from <날짜> --to <날짜>] [--min-count <N>] [--output <경로>] [--json] [--dry-run] [--create-pr --repo <경로>]"

// retroTimeout은 --create-pr 한 번(정책 검사·fetch·push·PR 생성)에 쓰는 최대 시간이다.
const retroTimeout = 5 * time.Minute

// retroPreview는 --dry-run --json 출력이다.
type retroPreview struct {
	Version          int           `json:"version"`
	DryRun           bool          `json:"dryRun"`
	Policy           retro.Policy  `json:"policy"`
	Branch           string        `json:"branch"`
	File             string        `json:"file"`
	Title            string        `json:"title"`
	Body             string        `json:"body"`
	Signals          int           `json:"signals"`
	MinCount         int           `json:"minCount"`
	MeetsMinCount    bool          `json:"meetsMinCount"`
	IncompletePeriod bool          `json:"incompletePeriod"`
	Summary          retro.Summary `json:"summary"`
}

// retroPROutput은 --create-pr --json 출력이다.
type retroPROutput struct {
	Version  int          `json:"version"`
	Policy   retro.Policy `json:"policy"`
	Signals  int          `json:"signals"`
	MinCount int          `json:"minCount"`
	retro.PRResult
}

// runRetro는 재지시·불수용·오작업 신호를 분석한다. 기본은 읽기 전용 리포트이고, --dry-run은 PR 미리보기,
// --create-pr --repo는 정책(fail-closed)을 통과할 때만 개선안 Draft PR을 만든다. 머지는 하지 않는다.
func (a app) runRetro(args []string) int {
	fs := newFlagSet("retro")
	since := fs.String("since", "", "")
	fromArg := fs.String("from", "", "")
	toArg := fs.String("to", "", "")
	minCount := fs.Int("min-count", 0, "")
	output := fs.String("output", "", "")
	asJSON := fs.Bool("json", false, "")
	dryRun := fs.Bool("dry-run", false, "")
	createPR := fs.Bool("create-pr", false, "")
	repoPath := fs.String("repo", "", "")
	rest, err := parseInterspersed(fs, args)
	if err != nil {
		return a.usage("%s\n%s", flagError(err), retroUsage)
	}
	if len(rest) > 0 {
		return a.usage("retro는 위치 인자를 받지 않습니다: %s\n%s", strings.Join(rest, " "), retroUsage)
	}
	if *createPR && *repoPath == "" {
		return a.usage("--create-pr에는 --repo <저장소 경로>가 필요합니다")
	}
	if *repoPath != "" && !*createPR && !*dryRun {
		return a.usage("--repo는 --create-pr 또는 --dry-run과 함께 씁니다")
	}
	if *minCount < 0 {
		return a.usage("--min-count는 1 이상이어야 합니다: %d", *minCount)
	}
	from, to, msg := parsePeriod(a.clock(), *since, *fromArg, *toArg, true)
	if msg != "" {
		return a.usage("%s (--from·--to는 YYYY-MM-DD(KST) 또는 RFC3339)", msg)
	}
	cfg, err := a.loadConfig()
	if err != nil {
		return a.fail(err)
	}
	need := *minCount
	if need == 0 {
		need = cfg.Retro.MinCount
	}
	if need == 0 {
		need = config.DefaultRetroMinCount
	}
	events, err := state.Open(cfg.StateDir).ListEvents(0)
	if err != nil {
		return a.fail(err)
	}
	local := retro.Build(events, from, to, retro.Options{})
	if *output != "" {
		if code := a.writeRetroOutput(*output, local, *asJSON); code != exitOK {
			return code
		}
	}
	if !*dryRun && !*createPR {
		if *output != "" {
			return exitOK
		}
		if *asJSON {
			return a.writeJSON(local)
		}
		fmt.Fprint(a.stdout, retro.Local(local))
		return exitOK
	}

	ctx, cancel := context.WithTimeout(context.Background(), retroTimeout)
	defer cancel()
	run := a.runner()
	pol, err := retro.CheckPolicy(ctx, run, cfg.Retro, *repoPath)
	if err != nil {
		return a.fail(fmt.Errorf("--repo: %w", err))
	}
	day := a.clock()
	ext := retro.Build(events, from, to, retro.Options{External: true, Repo: pol.Repo})
	doc, body, title := retro.Document(ext, day), retro.PRBody(ext, day), retro.Title(day)
	enough := ext.Summary.Total >= need

	if *dryRun {
		p := retroPreview{Version: retro.Version, DryRun: true, Policy: pol, Branch: retro.Branch(day), File: retro.DocPath(day), Title: title, Body: body,
			Signals: ext.Summary.Total, MinCount: need, MeetsMinCount: enough, IncompletePeriod: ext.IncompletePeriod, Summary: ext.Summary}
		if *asJSON {
			return a.writeJSON(p)
		}
		a.printRetroPreview(p)
		return exitOK
	}

	if !pol.Allowed {
		fmt.Fprintf(a.stderr, "steward: retro 정책 차단(PR을 만들지 않음): %s\n", strings.Join(pol.Reasons, "; "))
		if *asJSON {
			a.writeJSON(retroPROutput{Version: retro.Version, Policy: pol, Signals: ext.Summary.Total, MinCount: need,
				PRResult: retro.PRResult{Status: "blocked", Branch: retro.Branch(day), File: retro.DocPath(day)}})
		}
		return exitPolicy
	}
	res := retro.PRResult{Status: retro.PRSkippedMinimum, Branch: retro.Branch(day), File: retro.DocPath(day)}
	if enough {
		res, err = retro.CreatePR(ctx, run, retro.PRRequest{Toplevel: pol.Toplevel, Repo: pol.Repo, Day: day, Document: doc, Title: title, Body: body})
		if err != nil {
			return a.fail(fmt.Errorf("개선안 PR: %w", err))
		}
	}
	if *asJSON {
		return a.writeJSON(retroPROutput{Version: retro.Version, Policy: pol, Signals: ext.Summary.Total, MinCount: need, PRResult: res})
	}
	switch res.Status {
	case retro.PRCreated:
		fmt.Fprintf(a.stdout, "개선안 Draft PR을 만들었습니다: %s (%s, 브랜치 %s, 머지는 사람이 합니다)\n", res.URL, res.File, res.Branch)
	case retro.PRRecovered:
		fmt.Fprintf(a.stdout, "원격에 이미 올라가 있던 브랜치 %s로 Draft PR을 다시 만들었습니다(다시 push하지 않음): %s\n", res.Branch, res.URL)
	case retro.PRSkippedMinimum:
		fmt.Fprintf(a.stdout, "건너뜀: %s로 귀속된 신호 %d건이 minCount %d보다 적습니다(PR을 만들지 않음)\n", pol.Repo, ext.Summary.Total, need)
	case retro.PRSkippedBranch:
		fmt.Fprintf(a.stdout, "건너뜀: 원격에 브랜치 %s가 이미 있는데 개선안 문서 커밋 1개가 아니라 손대지 않았습니다\n", res.Branch)
	case retro.PRSkippedOpen:
		fmt.Fprintln(a.stdout, "건너뜀: 열린 retro PR이 이미 있습니다(중복 생성 안 함)")
	case retro.PRSkippedExists:
		fmt.Fprintf(a.stdout, "건너뜀: 기본 브랜치에 %s가 이미 있습니다\n", res.File)
	}
	return exitOK
}

// writeRetroOutput은 로컬 리포트를 파일로 저장한다(작업 이름이 들어가므로 소유자만 읽기).
func (a app) writeRetroOutput(path string, r retro.Report, asJSON bool) int {
	var data []byte
	if asJSON {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(r); err != nil {
			return a.fail(err)
		}
		data = buf.Bytes()
	} else {
		data = []byte(retro.Local(r))
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return a.fail(fmt.Errorf("리포트를 저장하지 못했습니다: %w", err))
	}
	fmt.Fprintf(a.stderr, "steward: 저장했습니다: %s\n", path)
	return exitOK
}

func (a app) printRetroPreview(p retroPreview) {
	fmt.Fprintln(a.stdout, "미리보기(--dry-run): PR을 만들지 않습니다")
	verdict := "통과"
	if !p.Policy.Allowed {
		verdict = "차단(--create-pr이면 종료 코드 5)"
	}
	fmt.Fprintf(a.stdout, "정책 검사: %s\n", verdict)
	for _, r := range p.Policy.Reasons {
		fmt.Fprintf(a.stdout, "  - %s\n", r)
	}
	if p.Policy.Repo != "" {
		fmt.Fprintf(a.stdout, "대상 저장소: %s\n", p.Policy.Repo)
	}
	need := "충족"
	if !p.MeetsMinCount {
		need = "미달 → PR 건너뜀"
	}
	fmt.Fprintf(a.stdout, "신호: %d건 (minCount %d %s)\n", p.Signals, p.MinCount, need)
	fmt.Fprintf(a.stdout, "브랜치: %s\n파일: %s\n", p.Branch, p.File)
	fmt.Fprintln(a.stdout, "중복 검사(원격 브랜치·열린 retro PR)는 --create-pr 때 합니다.")
	fmt.Fprintf(a.stdout, "PR 제목: %s\n--- PR 본문 ---\n%s", p.Title, p.Body)
}
