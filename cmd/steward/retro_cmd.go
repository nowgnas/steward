package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/retro/transcript"
	"github.com/nowgnas/steward/internal/state"
)

const retroUsage = "사용법: steward retro [--since <기간>|--from <날짜> --to <날짜>] [--min-count <N>] [--output <경로>] [--json] [--include-transcripts] [--dry-run] [--create-pr --repo <경로>] [--patch]"

// retroTimeout은 --create-pr 한 번(정책 검사·fetch·push·PR 생성)에 쓰는 최대 시간이다.
const retroTimeout = 5 * time.Minute

// retroPatchTimeout은 --patch --create-pr 한 번(로컬 CLI 패치·go vet 포함)에 쓰는 최대 시간이다.
const retroPatchTimeout = 30 * time.Minute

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

// retroPatchPreview는 --patch --dry-run --json 출력이다.
type retroPatchPreview struct {
	Version          int             `json:"version"`
	DryRun           bool            `json:"dryRun"`
	Patch            bool            `json:"patch"`
	Policy           retro.Policy    `json:"policy"`
	Branch           string          `json:"branch"`
	Title            string          `json:"title"`
	Signals          int             `json:"signals"`
	MinCount         int             `json:"minCount"`
	MeetsMinCount    bool            `json:"meetsMinCount"`
	IncompletePeriod bool            `json:"incompletePeriod"`
	Plan             retro.PatchPlan `json:"plan"`
	// MissingTargets는 로컬 TargetsRef 트리에 일반 파일로 없어 계획에서 뺀 대상이다(TargetsRef가 비면 확인하지 않음).
	MissingTargets []string `json:"missingTargets"`
	TargetsRef     string   `json:"targetsRef,omitempty"`
	MaxFiles       int      `json:"maxFiles"`
	Prompt         string   `json:"prompt"`
}

// retroPatchOutput은 --patch --create-pr --json 출력이다.
type retroPatchOutput struct {
	Version  int          `json:"version"`
	Policy   retro.Policy `json:"policy"`
	Signals  int          `json:"signals"`
	MinCount int          `json:"minCount"`
	retro.PatchResult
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
	patch := fs.Bool("patch", false, "")
	includeTranscripts := fs.Bool("include-transcripts", false, "")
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
	if *patch && !*createPR && !*dryRun {
		return a.usage("--patch는 --dry-run(미리보기) 또는 --create-pr --repo <경로>와 함께 씁니다")
	}
	if *repoPath != "" && !*createPR && !*dryRun {
		return a.usage("--repo는 --create-pr 또는 --dry-run과 함께 씁니다")
	}
	minCountSet := false
	fs.Visit(func(f *flag.Flag) { minCountSet = minCountSet || f.Name == "min-count" })
	if minCountSet && *minCount < 1 {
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
	need := effectiveMinCount(cfg.Retro.MinCount, *minCount)
	events, err := state.Open(cfg.StateDir).ListEvents(0)
	if err != nil {
		return a.fail(err)
	}
	local := retro.Build(events, from, to, retro.Options{})
	var transcripts retro.TranscriptSummary
	if *includeTranscripts {
		transcripts, err = a.scanTranscripts(cfg, from, to)
		if err != nil {
			return a.fail(err)
		}
		local.Summary.Transcript = &transcripts
	}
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

	timeout := retroTimeout
	if *patch && *createPR {
		timeout = retroPatchTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	run := a.runner()
	pol, err := retro.CheckPolicy(ctx, run, cfg.Retro, *repoPath)
	if err != nil {
		return a.fail(fmt.Errorf("--repo: %w", err))
	}
	day := a.clock()
	ext := retro.Build(events, from, to, retro.Options{External: true, Repo: pol.Repo})
	if *includeTranscripts {
		// 보조 신호는 대상 저장소의 개수만 넣고(합계가 need 미만이면 생략) Summary.Total(minCount 비교 값)에는 더하지 않는다.
		ext.Summary.Transcript = transcripts.ForRepo(pol.Repo, need)
	}
	if *patch {
		return a.runRetroPatch(ctx, run, pol, ext, need, *dryRun, *asJSON)
	}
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
		if retro.RemoteConfigBlocked(err) {
			fmt.Fprintf(a.stderr, "steward: retro 정책 차단(PR을 만들지 않음): %v\n", err)
			if *asJSON {
				res.Status = "blocked"
				a.writeJSON(retroPROutput{Version: retro.Version, Policy: blockedLater(pol, err), Signals: ext.Summary.Total, MinCount: need, PRResult: res})
			}
			return exitPolicy
		}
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

// blockedLater는 정책 검사를 통과한 뒤 원격 호출 직전 재확인에서 막힌 경우의 JSON policy다. status "blocked"와 함께
// 읽히도록 처음부터 막힌 경우와 같은 모양(allowed false, reasons에 차단 사유)으로 바꾼다.
func blockedLater(pol retro.Policy, err error) retro.Policy {
	pol.Allowed = false
	pol.Reasons = append(slices.Clone(pol.Reasons), err.Error())
	return pol
}

// runRetroPatch는 --patch를 처리한다. --dry-run은 로컬 CLI·원격에 닿지 않고 계획만 보이고, --create-pr은 정책 통과·
// minCount 충족·대상 파일이 있는 원인 후보가 있을 때만 임시 worktree에서 로컬 CLI로 패치를 만들어 Draft PR을 연다.
func (a app) runRetroPatch(ctx context.Context, run retro.Runner, pol retro.Policy, ext retro.Report, need int, dryRun, asJSON bool) int {
	day := a.clock()
	plan := retro.PlanPatch(ext.Causes)
	enough := ext.Summary.Total >= need
	branch := retro.PatchBranch(day)
	if dryRun {
		missing, ref := []string{}, ""
		if pol.Toplevel != "" && len(plan.Targets) > 0 {
			var m []string
			var err error
			if plan, m, ref, err = retro.LocalPatchTargets(ctx, run, pol.Toplevel, plan); err != nil {
				return a.fail(fmt.Errorf("자동 패치 미리보기: %w", err))
			}
			missing = append(missing, m...)
		}
		p := retroPatchPreview{Version: retro.Version, DryRun: true, Patch: true, Policy: pol, Branch: branch, Title: retro.PatchTitle(day),
			Signals: ext.Summary.Total, MinCount: need, MeetsMinCount: enough, IncompletePeriod: ext.IncompletePeriod, Plan: plan,
			MissingTargets: missing, TargetsRef: ref, MaxFiles: retro.MaxPatchFiles, Prompt: retro.PatchPrompt(plan)}
		if asJSON {
			return a.writeJSON(p)
		}
		a.printRetroPatchPreview(p)
		return exitOK
	}
	out := retroPatchOutput{Version: retro.Version, Policy: pol, Signals: ext.Summary.Total, MinCount: need,
		PatchResult: retro.PatchResult{Branch: branch, Targets: plan.Targets, Files: []string{}}}
	if !pol.Allowed {
		fmt.Fprintf(a.stderr, "steward: retro 정책 차단(패치·PR을 만들지 않음): %s\n", strings.Join(pol.Reasons, "; "))
		if asJSON {
			out.Status = "blocked"
			a.writeJSON(out)
		}
		return exitPolicy
	}
	if !enough {
		out.Status, out.Skipped = retro.PRSkippedMinimum, true
	} else {
		res, err := retro.CreatePatchPR(ctx, run, retro.PatchRequest{Toplevel: pol.Toplevel, Repo: pol.Repo, Day: day, Report: ext,
			Patcher: a.patcher(), Verifier: a.verifier()})
		if retro.RemoteConfigBlocked(err) {
			fmt.Fprintf(a.stderr, "steward: retro 정책 차단(패치·PR을 만들지 않음): %v\n", err)
			if asJSON {
				out.Policy = blockedLater(pol, err)
				out.PatchResult = res
				out.Status = "blocked"
				a.writeJSON(out)
			}
			return exitPolicy
		}
		if err != nil {
			return a.fail(fmt.Errorf("자동 패치 PR: %w", err))
		}
		out.PatchResult = res
	}
	if asJSON {
		return a.writeJSON(out)
	}
	switch out.Status {
	case retro.PRCreated:
		fmt.Fprintf(a.stdout, "자동 패치 Draft PR을 만들었습니다: %s (브랜치 %s, 변경 파일 %d개: %s, 머지는 사람이 합니다)\n", out.URL, out.Branch, len(out.Files), strings.Join(out.Files, ", "))
	case retro.PRRecovered:
		fmt.Fprintf(a.stdout, "원격에 이미 올라가 있던 브랜치 %s로 자동 패치 Draft PR을 다시 만들었습니다(다시 push하지 않음): %s\n", out.Branch, out.URL)
	case retro.PRSkippedMinimum:
		fmt.Fprintf(a.stdout, "건너뜀: %s로 귀속된 신호 %d건이 minCount %d보다 적습니다(패치를 만들지 않음)\n", pol.Repo, ext.Summary.Total, need)
	case retro.PatchSkippedNoTargets:
		fmt.Fprintln(a.stdout, "건너뜀: 대상 파일이 있는 원인 후보가 없습니다(귀속 불가뿐이라 CLI를 실행하지 않음)")
	case retro.PatchSkippedMissingTargets:
		fmt.Fprintf(a.stdout, "건너뜀: 대상 파일이 기본 브랜치 %s에 일반 파일로 없습니다(CLI를 실행하지 않음): %s\n", out.Base, strings.Join(out.MissingTargets, ", "))
	case retro.PatchSkippedNoChanges:
		fmt.Fprintln(a.stdout, "건너뜀: CLI가 바꾼 파일이 없습니다(PR을 만들지 않음)")
	case retro.PRSkippedBranch:
		fmt.Fprintf(a.stdout, "건너뜀: 원격에 브랜치 %s가 이미 있는데 허용 범위 안의 커밋 1개가 아니라 손대지 않았습니다\n", out.Branch)
	case retro.PRSkippedOpen:
		fmt.Fprintf(a.stdout, "건너뜀: 열린 자동 패치 PR이 이미 있습니다(중복 생성 안 함): %s\n", out.URL)
	case retro.PatchSkippedClosedPR:
		fmt.Fprintf(a.stdout, "건너뜀: 원격 브랜치 %s로 연 PR이 이미 있습니다(닫히거나 머지된 PR은 다시 열지 않음): %s\n", out.Branch, out.URL)
	}
	return exitOK
}

func (a app) patcher() retro.Patcher {
	if a.retroPatcher != nil {
		return a.retroPatcher
	}
	return retro.ClaudePatcher
}

func (a app) verifier() retro.Verifier {
	if a.retroVerifier != nil {
		return a.retroVerifier
	}
	return retro.GoVet
}

func (a app) printRetroPatchPreview(p retroPatchPreview) {
	fmt.Fprintln(a.stdout, "미리보기(--patch --dry-run): 로컬 CLI를 실행하지 않고 원격에 닿지 않습니다")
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
		need = "미달 → 패치 건너뜀"
	}
	fmt.Fprintf(a.stdout, "신호: %d건 (minCount %d %s)\n", p.Signals, p.MinCount, need)
	fmt.Fprintf(a.stdout, "브랜치: %s\nPR 제목: %s (Draft, 머지 없음)\n", p.Branch, p.Title)
	if p.TargetsRef != "" && len(p.MissingTargets) > 0 {
		fmt.Fprintf(a.stdout, "로컬 %s에 일반 파일로 없어 뺀 대상: %s\n", p.TargetsRef, strings.Join(p.MissingTargets, ", "))
	}
	if len(p.Plan.Causes) == 0 {
		fmt.Fprintln(a.stdout, "패치 대상 원인 후보: 없음 → CLI를 실행하지 않고 건너뜀")
		return
	}
	fmt.Fprintln(a.stdout, "패치 대상 원인 후보:")
	for _, c := range p.Plan.Causes {
		fmt.Fprintf(a.stdout, "  - %s (%s)\n", c.Title, c.ID)
	}
	fmt.Fprintf(a.stdout, "허용 파일 범위(최대 %d개 변경, .git/·.github/·go.mod·go.sum·심볼릭 링크 거부):\n", p.MaxFiles)
	for _, f := range p.Plan.Allowed {
		fmt.Fprintf(a.stdout, "  - %s\n", f)
	}
	fmt.Fprintln(a.stdout, "중복 검사(원격 브랜치·열린 자동 패치 PR), 받아 온 기본 브랜치의 대상 파일 확인, go vet은 --create-pr 때 합니다.")
	fmt.Fprintf(a.stdout, "--- CLI 프롬프트 ---\n%s", p.Prompt)
}

// transcriptTimeout은 --include-transcripts의 세션 기록 스캔(저장소 확인 git 호출 포함)에 쓰는 최대 시간이다.
const transcriptTimeout = 5 * time.Minute

// scanTranscripts는 로컬 세션 기록의 사용자 발화를 보조 분류한다. retro.allowedRepos로 귀속된 세션만 센다.
func (a app) scanTranscripts(cfg config.Config, from, to time.Time) (retro.TranscriptSummary, error) {
	ctx, cancel := context.WithTimeout(context.Background(), transcriptTimeout)
	defer cancel()
	sum, err := transcript.Scan(ctx, transcript.Options{
		Roots: map[string]string{
			config.CLIClaude: cfg.SessionLogRoot(config.CLIClaude),
			config.CLICodex:  cfg.SessionLogRoot(config.CLICodex),
		},
		AllowedRepos: cfg.Retro.AllowedRepos,
		From:         from,
		To:           to,
		Resolve:      a.transcriptResolver,
	})
	if err != nil {
		return sum, transcriptScanError(err)
	}
	return sum, nil
}

// transcriptScanError는 스캔 실패를 원인별 문구로 바꾼다. 원래 오류 문자열(로컬 경로가 들어갈 수 있음)은 싣지 않는다.
func transcriptScanError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("대화 로그 보조 분류를 끝내지 못했습니다(시간 제한 %v 초과)", transcriptTimeout)
	case errors.Is(err, context.Canceled):
		return errors.New("대화 로그 보조 분류를 끝내지 못했습니다(취소됨)")
	default:
		return errors.New("대화 로그 보조 분류를 끝내지 못했습니다")
	}
}

// effectiveMinCount는 PR(미리보기 포함)에 쓰는 최소 신호 수다. 설정 retro.minCount(0이면 기본값)가 프라이버시
// 하한이라 --min-count는 그보다 높일 수만 있고 낮출 수 없다(flagMin이 0이면 지정하지 않은 것).
func effectiveMinCount(cfgMin, flagMin int) int {
	if cfgMin < 1 {
		cfgMin = config.DefaultRetroMinCount
	}
	return max(cfgMin, flagMin)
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
	if err := writePrivateFile(path, data); err != nil {
		return a.fail(fmt.Errorf("리포트를 저장하지 못했습니다: %w", err))
	}
	fmt.Fprintf(a.stderr, "steward: 저장했습니다: %s\n", path)
	return exitOK
}

// writePrivateFile은 data를 path에 소유자만 읽을 수 있게(0600) 쓴다. 같은 폴더의 0600 임시 파일에 쓴 뒤 rename하므로
// 기존 파일이 0644였어도 결과는 0600이고, 쓰는 도중 다른 사용자가 읽을 수 있는 순간이 없다.
func writePrivateFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // rename에 성공하면 이미 없음
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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
	if t := p.Summary.Transcript; t != nil && t.Omitted {
		fmt.Fprintln(a.stdout, "대화 로그 보조 분류(transcript): minCount 미만으로 생략")
	} else if t != nil {
		fmt.Fprintf(a.stdout, "대화 로그 보조 분류(transcript): redo %d · reject %d · wrong %d (minCount에 넣지 않음)\n",
			t.Kinds.Redo, t.Kinds.Reject, t.Kinds.Wrong)
	}
	fmt.Fprintf(a.stdout, "브랜치: %s\n파일: %s\n", p.Branch, p.File)
	fmt.Fprintln(a.stdout, "중복 검사(원격 브랜치·열린 retro PR)는 --create-pr 때 합니다.")
	fmt.Fprintf(a.stdout, "PR 제목: %s\n--- PR 본문 ---\n%s", p.Title, p.Body)
}
