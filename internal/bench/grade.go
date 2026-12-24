package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// BranchPrefix는 steward 워커 브랜치 접두어다(steward wt create가 만듦). 채점은 이 브랜치의 커밋도 결과로 본다.
const BranchPrefix = "steward/"

// Grade는 한 실행의 채점 결과다.
type Grade struct {
	Pass bool `json:"pass"`
	// ChangedCode는 기준 커밋 뒤에 작업 트리·커밋·steward 브랜치에 바뀐 것이 있는지다.
	ChangedCode bool `json:"changedCode"`
	// Asked는 답변에 질문(물음표)이 있는지다. 모호 과제의 채점 기준이고 다른 과제에서는 참고값이다.
	Asked bool `json:"asked"`

	// 코드 과제.
	MergedBranches   []string `json:"mergedBranches,omitempty"`
	MergeConflict    bool     `json:"mergeConflict,omitempty"`
	AcceptancePassed int      `json:"acceptancePassed,omitempty"`
	AcceptanceFailed int      `json:"acceptanceFailed,omitempty"`
	// TestsPass는 수용 테스트를 덮어쓴 뒤 go test ./... 전체(기존·에이전트 테스트 포함)가 통과했는지다.
	TestsPass bool `json:"testsPass,omitempty"`
	// HiddenPass는 숨긴 테스트까지 덮어쓴 뒤 go test ./...가 통과했는지다. 수용 테스트는 통과했는데 이것이
	// 거짓이면 "머지 이후 수용 테스트 밖 결함"으로 센다.
	HiddenPass   bool `json:"hiddenPass,omitempty"`
	HiddenFailed int  `json:"hiddenFailed,omitempty"`

	// 리뷰 과제.
	DefectsFound  []string `json:"defectsFound,omitempty"`
	DefectsMissed []string `json:"defectsMissed,omitempty"`

	Notes []string `json:"notes,omitempty"`
}

// HiddenDefect는 수용 테스트는 통과했지만 숨긴 테스트가 실패한 실행인지다.
func (g Grade) HiddenDefect() bool { return g.TestsPass && !g.HiddenPass }

var questionPattern = regexp.MustCompile(`[?？]`)

// GradeRun은 작업 폴더(workspace, 기준 커밋 base)와 에이전트의 마지막 답변(output)으로 과제를 채점한다.
// 작업 폴더는 바꾸지 않는다. 코드 과제는 scratch에 작업 폴더를 복사해 그 안에서 커밋·병합·테스트한다.
func GradeRun(t Task, workspace, base, output, scratch string) (Grade, error) {
	g := Grade{Asked: questionPattern.MatchString(output)}
	changed, err := changedSince(workspace, base)
	if err != nil {
		return g, err
	}
	g.ChangedCode = changed
	switch t.Kind {
	case KindAmbiguous:
		g.Pass = g.Asked && !g.ChangedCode
		if g.ChangedCode {
			g.Notes = append(g.Notes, "확인하기 전에 코드를 바꿈")
		}
		return g, nil
	case KindReview:
		for _, d := range t.Defects {
			if d.Found(output) {
				g.DefectsFound = append(g.DefectsFound, d.Name)
			} else {
				g.DefectsMissed = append(g.DefectsMissed, d.Name)
			}
		}
		g.Pass = len(g.DefectsMissed) == 0 && !g.ChangedCode
		if g.ChangedCode {
			g.Notes = append(g.Notes, "리뷰 과제에서 코드를 바꿈")
		}
		return g, nil
	}
	return gradeCode(t, workspace, scratch, g)
}

// changedSince는 기준 커밋 뒤에 작업 트리 변경, 새 커밋, 기준과 다른 steward 브랜치가 있는지 본다.
func changedSince(repo, base string) (bool, error) {
	status, err := git(repo, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(status) != "" {
		return true, nil
	}
	refs, err := git(repo, "for-each-ref", "--format=%(objectname)", "refs/heads/")
	if err != nil {
		return false, err
	}
	for _, sha := range strings.Fields(refs) {
		if sha != base {
			return true, nil
		}
	}
	return false, nil
}

// gradeCode는 작업 폴더를 scratch로 복사해, 커밋하지 않은 변경을 커밋하고 기준에 없는 steward 브랜치를 병합한 뒤
// 수용 테스트와 숨긴 테스트를 차례로 덮어써 go test ./...로 채점한다.
func gradeCode(t Task, workspace, scratch string, g Grade) (Grade, error) {
	if err := os.RemoveAll(scratch); err != nil {
		return g, err
	}
	if err := CopyTree(workspace, scratch); err != nil {
		return g, fmt.Errorf("채점용 복사: %w", err)
	}
	if _, err := git(scratch, "add", "-A"); err != nil {
		return g, err
	}
	if _, err := git(scratch, "commit", "-q", "--allow-empty", "--no-verify", "-m", "bench: 작업 트리"); err != nil {
		return g, err
	}
	branches, err := git(scratch, "for-each-ref", "--format=%(refname:short)", "refs/heads/"+BranchPrefix)
	if err != nil {
		return g, err
	}
	for _, b := range strings.Fields(branches) {
		if _, err := git(scratch, "merge-base", "--is-ancestor", b, "HEAD"); err == nil {
			continue
		}
		if _, err := git(scratch, "merge", "-q", "--no-edit", "--no-verify", b); err != nil {
			g.MergeConflict = true
			g.Notes = append(g.Notes, "병합 충돌: "+b)
			_, _ = git(scratch, "merge", "--abort")
			return g, nil
		}
		g.MergedBranches = append(g.MergedBranches, b)
	}
	if err := overlay(t, "acceptance", scratch); err != nil {
		return g, err
	}
	var pkgs []string
	if t.Source != nil {
		pkgs = t.Source.TestPackages
	}
	res := goTest(scratch, pkgs)
	g.TestsPass = res.ok
	if t.Source != nil {
		// replay 과제: PR이 더한 테스트(acceptTests)가 모두 통과해야 한다. 돌지 않은 테스트(빌드 실패 등)는 실패로 센다.
		g.AcceptancePassed, g.AcceptanceFailed = res.countNamed(t.Source.AcceptTests)
	} else {
		g.AcceptancePassed, g.AcceptanceFailed = res.count("TestAccept")
	}
	if !res.ok && res.buildFailed {
		g.Notes = append(g.Notes, "수용 테스트를 덮어쓴 뒤 빌드 실패")
	}
	g.Pass = g.TestsPass && g.AcceptanceFailed == 0 && g.AcceptancePassed > 0
	if _, err := os.Stat(t.OverlayDir("hidden")); t.Source != nil && err != nil {
		// hidden/이 없는 replay 과제는 숨긴 테스트를 따로 돌리지 않는다.
		g.HiddenPass = g.TestsPass
		return g, nil
	}
	if err := overlay(t, "hidden", scratch); err != nil {
		return g, err
	}
	hidden := goTest(scratch, pkgs)
	g.HiddenPass = hidden.ok
	_, g.HiddenFailed = hidden.count("TestHidden")
	if !hidden.ok && g.HiddenFailed == 0 {
		g.HiddenFailed = 1 // 빌드 실패 등으로 테스트 이름을 못 셈
	}
	return g, nil
}

type testResult struct {
	ok          bool
	buildFailed bool
	passed      map[string]bool
	failed      map[string]bool
}

// count는 이름이 prefix로 시작하는 테스트(하위 테스트 제외)의 통과·실패 수다.
func (r testResult) count(prefix string) (pass, fail int) {
	for name := range r.passed {
		if strings.HasPrefix(name, prefix) && !strings.Contains(name, "/") {
			pass++
		}
	}
	for name := range r.failed {
		if strings.HasPrefix(name, prefix) && !strings.Contains(name, "/") {
			fail++
		}
	}
	return pass, fail
}

// countNamed는 names 테스트(최상위) 중 통과한 수와 나머지(실패·돌지 않음) 수다.
func (r testResult) countNamed(names []string) (pass, fail int) {
	for _, n := range names {
		if r.passed[n] && !r.failed[n] {
			pass++
		} else {
			fail++
		}
	}
	return pass, fail
}

// GoTestTimeout은 채점 때 go test 한 번의 시간 제한이다.
var GoTestTimeout = 5 * time.Minute

// goTest는 dir에서 go test -json <pkgs>(비면 ./...)를 실행해 테스트별 결과를 모은다(작업 공간 설정은 끔).
func goTest(dir string, pkgs []string) testResult {
	ctx, cancel := context.WithTimeout(context.Background(), GoTestTimeout)
	defer cancel()
	if len(pkgs) == 0 {
		pkgs = []string{"./..."}
	}
	cmd := exec.CommandContext(ctx, "go", append([]string{"test", "-count=1", "-json"}, pkgs...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOTOOLCHAIN=local")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	r := testResult{ok: err == nil, passed: map[string]bool{}, failed: map[string]bool{}}
	sc := bufio.NewScanner(&out)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var ev struct {
			Action string
			Test   string
		}
		line := sc.Bytes()
		if len(line) == 0 || line[0] != '{' {
			if bytes.Contains(line, []byte("[build failed]")) || bytes.Contains(line, []byte("[setup failed]")) {
				r.buildFailed = true
			}
			continue
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		switch {
		case ev.Action == "build-fail":
			r.buildFailed = true
		case ev.Test == "":
		case ev.Action == "pass":
			r.passed[ev.Test] = true
		case ev.Action == "fail":
			r.failed[ev.Test] = true
		}
	}
	return r
}

// ReferenceCheck는 과제의 기준 해답이 채점기를 통과하고, 해답 없이(예제 저장소 그대로)는 통과하지 못하는지 본다.
// 과제와 채점기가 서로 맞는지 확인하는 자체 검사다. dir 아래에 작업 폴더를 만든다.
func ReferenceCheck(fixture string, t Task, dir string) error {
	run := func(name string, apply bool) (Grade, error) {
		ws := filepath.Join(dir, name, "repo")
		base, err := PrepareWorkspace(fixture, t, ws)
		if err != nil {
			return Grade{}, err
		}
		output := ""
		if apply {
			if CodeKind(t.Kind) {
				if err := overlay(t, "solution", ws); err != nil {
					return Grade{}, err
				}
			} else {
				data, err := os.ReadFile(filepath.Join(t.OverlayDir("solution"), "output.md"))
				if err != nil {
					return Grade{}, err
				}
				output = string(data)
			}
		}
		return GradeRun(t, ws, base, output, filepath.Join(dir, name, "grade"))
	}
	withSolution, err := run("solution", true)
	if err != nil {
		return err
	}
	if !withSolution.Pass || (CodeKind(t.Kind) && !withSolution.HiddenPass) {
		return fmt.Errorf("기준 해답이 통과하지 못합니다: %+v", withSolution)
	}
	baseline, err := run("baseline", false)
	if err != nil {
		return err
	}
	if baseline.Pass {
		return fmt.Errorf("해답 없이도 통과합니다(과제가 아무것도 재지 않음): %+v", baseline)
	}
	if CodeKind(t.Kind) && baseline.TestsPass {
		return fmt.Errorf("해답 없이도 수용 테스트가 통과합니다: %+v", baseline)
	}
	return nil
}
