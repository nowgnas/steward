package bench

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func res(task, config string, pass bool, dur float64) Result {
	return Result{Version: 1, Task: task, Kind: "bug", Config: config, Commit: "aaa1111", DurationSec: dur, Grade: Grade{Pass: pass}}
}

// TestCompareMetrics는 같은 과제 집합에서 통과율·숨긴 테스트 결함·하네스 지표·시간의 증감을 정확히 계산하는지 본다.
func TestCompareMetrics(t *testing.T) {
	b1 := res("bug-a", "B", true, 100)
	b1.TestsPass = true // 숨긴 테스트 결함
	b1.Rework, b1.Interventions, b1.Workers = 2, 1, 1
	b2 := res("bug-b", "B", false, 200)
	b2.MustFix, b2.TimedOut, b2.HookDenied, b2.Blocked = 3, true, 4, 1
	b3 := res("bug-b", "B", false, 60)
	b3.Error = "/home/me/secret 실행 실패"

	a1 := res("bug-a", "B", true, 80)
	a1.TestsPass, a1.HiddenPass, a1.Workers = true, true, 1
	a2 := res("bug-b", "B", true, 260)
	a2.MustFix, a2.Interventions, a2.Asked = 1, 2, true
	a3 := res("bug-b", "B", true, 30)
	a3.Commit = "bbb2222"
	for _, r := range []*Result{&a1, &a2} {
		r.Commit = "bbb2222"
	}

	c, err := Compare([]Result{b1, b2, b3}, []Result{a1, a2, a3}, "")
	if err != nil {
		t.Fatal(err)
	}
	if c.Version != CompareVersion || len(c.Configs) != 1 || len(c.Warnings) != 0 {
		t.Fatalf("비교: %+v", c)
	}
	cc := c.Configs[0]
	if !cc.TaskSet.Same || cc.TaskSet.Common != 2 || len(cc.Warnings) != 0 {
		t.Fatalf("과제 집합: %+v %v", cc.TaskSet, cc.Warnings)
	}
	wantB := Metrics{Runs: 3, Tasks: 2, Passed: 1, PassRate: 1.0 / 3, HiddenDefects: 1, TimedOut: 1, Errors: 1, TimedRuns: 3, MeanSec: 120, MedianSec: 100,
		Workers: 1, Interventions: 1, Blocked: 1, HookDenied: 4, MustFix: 3, Rework: 2}
	if cc.Before != wantB {
		t.Fatalf("이전:\n got %+v\nwant %+v", cc.Before, wantB)
	}
	wantA := Metrics{Runs: 3, Tasks: 2, Passed: 3, PassRate: 1, TimedRuns: 3, MeanSec: 370.0 / 3, MedianSec: 80, Questions: 1, Workers: 1, Interventions: 2, MustFix: 1}
	if cc.After != wantA {
		t.Fatalf("이후:\n got %+v\nwant %+v", cc.After, wantA)
	}
	wantD := Metrics{Passed: 2, PassRate: 0.667, HiddenDefects: -1, TimedOut: -1, Errors: -1, MeanSec: 3.333, MedianSec: -20, Questions: 1,
		Interventions: 1, Blocked: -1, HookDenied: -4, MustFix: -2, Rework: -2}
	if cc.Delta != wantD {
		t.Fatalf("변화:\n got %+v\nwant %+v", cc.Delta, wantD)
	}
	if cc.CommonBefore != cc.Before || cc.CommonAfter != cc.After {
		t.Fatal("과제 집합이 같으면 공통 기준 집계가 전체와 같아야 함")
	}
	if cc.BeforeCommits != "aaa1111" || cc.AfterCommits != "bbb2222" {
		t.Fatalf("커밋: %s %s", cc.BeforeCommits, cc.AfterCommits)
	}

	// 과제별: bug-b는 통과율·꼭 고칠 것이 좋아지고 사람 개입이 늘어 혼합, bug-a는 개선. 회귀·혼합이 먼저다.
	if len(cc.Changes) != 2 {
		t.Fatalf("과제별 변화: %+v", cc.Changes)
	}
	bb, ba := cc.Changes[0], cc.Changes[1]
	if bb.Task != "bug-b" || bb.Verdict != VerdictMixed || !reflect.DeepEqual(bb.Improved, []string{"passRate", "mustFix"}) ||
		!reflect.DeepEqual(bb.Regressed, []string{"interventions"}) || bb.Before.Passed != 0 || bb.After.Passed != 2 || bb.Before.Runs != 2 {
		t.Fatalf("bug-b: %+v", bb)
	}
	if ba.Task != "bug-a" || ba.Verdict != VerdictImproved || !reflect.DeepEqual(ba.Improved, []string{"hiddenDefects", "rework", "interventions"}) || len(ba.Regressed) != 0 {
		t.Fatalf("bug-a: %+v", ba)
	}

	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	md := buf.String()
	for _, want := range []string{
		"### 구성 B",
		"- 커밋: 이전 `aaa1111` → 이후 `bbb2222`",
		"| 지표 | 이전 | 이후 | 변화 |",
		"| 통과율 | 1/3 (33.3%) | 3/3 (100.0%) | +66.7%p (개선) |",
		"| 숨긴 테스트 결함 | 1 | 0 | -1 (개선) |",
		"| 시간 초과 | 1 | 0 | -1 (개선) |",
		"| 시간(평균) | 2.0m | 2.1m | +3s (악화) |",
		"| 시간(중앙값) | 1.7m | 1.3m | -20s (개선) |",
		"| 재작업 | 2 | 0 | -2 (개선) |",
		"| 사람 개입 | 1 | 2 | +1 (악화) |",
		"| 꼭 고칠 것 | 3 | 1 | -2 (개선) |",
		"| hook 차단 | 4 | 0 | -4 (개선) |",
		"| 질문 | 0 | 1 | +1 |",
		"| 워커 | 1 | 1 | 0 |",
		"| bug-b | bug | 혼합 | 0/2 → 2/2 | 0 | 0 | 0 → 2 | 3 → 1 |",
		"| bug-a | bug | 개선 | 1/1 → 1/1 | 1 → 0 | 2 → 0 | 1 → 0 | 0 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown에 %q 없음:\n%s", want, md)
		}
	}
	if strings.Contains(md, "#### 공통 과제") || strings.Contains(md, "⚠️") {
		t.Errorf("과제 집합이 같으면 경고·공통 기준 표가 없어야 함:\n%s", md)
	}
	if strings.Contains(md, "/home/me") || strings.Contains(md, "실행 실패") {
		t.Errorf("오류 원문이 새면 안 됨:\n%s", md)
	}
}

// TestCompareTaskSetMismatch는 과제 집합이 다르면 공통 과제 기준 집계와 경고를 내는지 본다.
func TestCompareTaskSetMismatch(t *testing.T) {
	before := []Result{res("bug-a", "A", false, 10), res("old-task", "A", true, 10), res("gone-task", "A", true, 10)}
	after := []Result{res("bug-a", "A", true, 10), res("new-task", "A", false, 10)}
	c, err := Compare(before, after, "")
	if err != nil {
		t.Fatal(err)
	}
	cc := c.Configs[0]
	want := TaskSetDiff{Same: false, Common: 1, BeforeOnly: []string{"gone-task", "old-task"}, AfterOnly: []string{"new-task"}}
	if !reflect.DeepEqual(cc.TaskSet, want) {
		t.Fatalf("과제 집합: %+v", cc.TaskSet)
	}
	// 전체로는 2/3 → 1/2로 떨어져 보이지만 공통 과제(bug-a)만 보면 0/1 → 1/1로 좋아졌다.
	if cc.Before.Passed != 2 || cc.After.Passed != 1 || cc.CommonBefore.Passed != 0 || cc.CommonAfter.Passed != 1 || cc.CommonBefore.Runs != 1 {
		t.Fatalf("집계: 전체 %+v→%+v 공통 %+v→%+v", cc.Before, cc.After, cc.CommonBefore, cc.CommonAfter)
	}
	if len(cc.Warnings) != 2 || !strings.Contains(cc.Warnings[0], "과제 집합이 다릅니다: 공통 1개, 이전에만 2개, 이후에만 1개") ||
		!strings.Contains(cc.Warnings[1], "실행 수가 다릅니다(이전 3, 이후 2)") {
		t.Fatalf("경고: %v", cc.Warnings)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	md := buf.String()
	for _, want := range []string{
		"- 과제: 공통 1개 (이전 3개, 이후 2개) · 실행: 이전 3회, 이후 2회",
		"- 이전에만 있는 과제: `gone-task`, `old-task`",
		"- 이후에만 있는 과제: `new-task`",
		"> ⚠️ 과제 집합이 다릅니다",
		"#### 전체 실행 기준",
		"#### 공통 과제 1개 기준",
		"| 통과율 | 0/1 (0.0%) | 1/1 (100.0%) | +100.0%p (개선) |",
		// 실행 수가 다르면 횟수는 실행당 값을 같이 쓰고 실행당 값으로 판정한다.
		"| 오류 | 0 (실행당 0.00) | 0 (실행당 0.00) | 0 |",
		"| bug-a | bug | 개선 | 0/1 → 1/1 |",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown에 %q 없음:\n%s", want, md)
		}
	}

	// 공통 과제가 없으면 공통 기준 표 대신 안내한다.
	c, err = Compare([]Result{res("old-task", "A", true, 1)}, []Result{res("new-task", "A", true, 1)}, "")
	if err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	c.WriteMarkdown(&buf)
	if md := buf.String(); !strings.Contains(md, "공통 과제가 없어 과제 기준 비교를 할 수 없습니다") || !strings.Contains(md, "공통 과제가 없습니다: 전체 집계는") ||
		!strings.Contains(md, "공통 과제가 없어 과제별 변화를 비교하지 않았습니다") || strings.Contains(md, "달라진 과제가 없습니다") {
		t.Fatalf("공통 과제 없음:\n%s", md)
	}
}

// TestComparePerRunJudgement는 실행 수가 다를 때 합계가 아니라 실행당 값으로 과제별 판정을 하는지 본다.
func TestComparePerRunJudgement(t *testing.T) {
	b := res("bug-a", "B", true, 1)
	b.Rework = 1
	a1, a2, a3 := res("bug-a", "B", true, 1), res("bug-a", "B", true, 1), res("bug-a", "B", true, 1)
	a1.Rework = 2 // 합계 1 → 2지만 실행당 1 → 0.67로 줄었다
	c, err := Compare([]Result{b}, []Result{a1, a2, a3}, "B")
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Configs[0].Changes
	if len(ch) != 1 || ch[0].Verdict != VerdictImproved || !reflect.DeepEqual(ch[0].Improved, []string{"rework"}) {
		t.Fatalf("과제별 변화: %+v", ch)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	if !strings.Contains(buf.String(), "| 재작업 | 1 (실행당 1.00) | 2 (실행당 0.67) | -0.33/실행 (개선) |") {
		t.Fatalf("실행당 표:\n%s", buf.String())
	}
}

// TestCompareConfigs는 --config 필터와 한쪽에만 있는 구성의 처리를 본다.
func TestCompareConfigs(t *testing.T) {
	before := []Result{res("bug-a", "B", true, 1), res("bug-a", "A", true, 1), res("bug-a", "Old", true, 1)}
	after := []Result{res("bug-a", "C", true, 1), res("bug-a", "B", false, 1), res("bug-a", "A", true, 1)}

	c, err := Compare(before, after, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, cc := range c.Configs {
		names = append(names, cc.Config)
	}
	if !reflect.DeepEqual(names, []string{"A", "B"}) || !reflect.DeepEqual(c.BeforeOnlyConfigs, []string{"Old"}) || !reflect.DeepEqual(c.AfterOnlyConfigs, []string{"C"}) {
		t.Fatalf("구성: %v 이전에만 %v 이후에만 %v", names, c.BeforeOnlyConfigs, c.AfterOnlyConfigs)
	}
	if len(c.Warnings) != 2 || !strings.Contains(c.Warnings[0], "이전 결과에만 있는 구성은 비교하지 않았습니다: Old") ||
		!strings.Contains(c.Warnings[1], "이후 결과에만 있는 구성은 비교하지 않았습니다: C") {
		t.Fatalf("경고: %v", c.Warnings)
	}
	if len(c.Configs[0].Changes) != 0 || c.Configs[1].Changes[0].Verdict != VerdictRegressed {
		t.Fatalf("과제별 변화: A %+v B %+v", c.Configs[0].Changes, c.Configs[1].Changes)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	md := buf.String()
	if !strings.Contains(md, "> ⚠️ 이전 결과에만 있는 구성은 비교하지 않았습니다: Old") || !strings.Contains(md, "달라진 과제가 없습니다") ||
		!strings.Contains(md, "| bug-a | bug | 회귀 | 1/1 → 0/1 |") || strings.Index(md, "### 구성 A") > strings.Index(md, "### 구성 B") {
		t.Fatalf("Markdown:\n%s", md)
	}

	c, err = Compare(before, after, "B")
	if err != nil || len(c.Configs) != 1 || c.Configs[0].Config != "B" || c.Filter != "B" || len(c.Warnings) != 0 {
		t.Fatalf("--config B: %v %+v", err, c)
	}
	for _, tc := range []struct{ name, want string }{
		{"Old", "이후 결과에 없습니다"},
		{"C", "이전 결과에 없습니다"},
		{"Z", "어디에도 없습니다"},
	} {
		if _, err := Compare(before, after, tc.name); !errors.Is(err, ErrCompareConfig) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("--config %s: %v", tc.name, err)
		}
	}
	if _, err := Compare([]Result{res("bug-a", "A", true, 1)}, []Result{res("bug-a", "B", true, 1)}, ""); !errors.Is(err, ErrCompareConfig) ||
		!strings.Contains(err.Error(), "공통 구성이 없습니다(이전: A, 이후: B)") {
		t.Fatalf("공통 구성 없음: %v", err)
	}
}

// TestCompareUntrustedNames는 결과 파일의 이름이 정해진 모양이 아니면(경로·'|'·줄바꿈) 출력에 원문을 쓰지 않고,
// 같은 원문은 전후에서 같은 이름으로 짝지어지는지 본다. 음수 횟수는 0으로 본다.
func TestCompareUntrustedNames(t *testing.T) {
	odd := "/home/me/private repo|x\n"
	b := res(odd, "B", false, 1)
	b.Kind, b.Commit = "bug|`x`", "/tmp/abc"
	b.Rework = -5
	a := res(odd, "B", true, 1)
	a.Kind, a.Commit = b.Kind, "../evil"
	before := []Result{b, res("bug-a", "/etc/passwd", true, 1)}
	after := []Result{a, res("bug-a", "/etc/passwd", true, 1)}
	c, err := Compare(before, after, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Configs) != 2 {
		t.Fatalf("구성: %+v", c.Configs)
	}
	var stewardCfg ConfigComparison
	for _, cc := range c.Configs {
		if cc.Config == "B" {
			stewardCfg = cc
		} else if !strings.HasPrefix(cc.Config, "invalid-config-") {
			t.Fatalf("이상한 구성 이름이 그대로 남음: %q", cc.Config)
		}
	}
	if stewardCfg.Before.Rework != 0 || stewardCfg.TaskSet.Common != 1 || len(stewardCfg.Changes) != 1 ||
		!strings.HasPrefix(stewardCfg.Changes[0].Task, "invalid-task-") || stewardCfg.Changes[0].Kind != "other" ||
		stewardCfg.BeforeCommits != "other" || stewardCfg.AfterCommits != "other" {
		t.Fatalf("B: %+v", stewardCfg)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	js, _ := json.Marshal(c)
	for _, out := range []string{buf.String(), string(js)} {
		for _, leak := range []string{"/home/me", "private repo", "/etc/passwd", "/tmp/abc", "../evil", "`x`"} {
			if strings.Contains(out, leak) {
				t.Errorf("%q가 출력에 남음:\n%s", leak, out)
			}
		}
	}
}

// TestCompareJSONShape는 --json 출력이 version과 주요 키를 갖고 빈 목록을 null이 아닌 []로 쓰는지 본다.
func TestCompareJSONShape(t *testing.T) {
	c, err := Compare([]Result{res("bug-a", "A", true, 1)}, []Result{res("bug-a", "A", true, 1)}, "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	s := string(data)
	for _, want := range []string{`"version":1`, `"beforeOnlyConfigs":[]`, `"afterOnlyConfigs":[]`, `"warnings":[]`, `"changes":[]`,
		`"taskSet":{"same":true,"common":1,"beforeOnly":[],"afterOnly":[]}`, `"passRate":1`, `"commonDelta":`} {
		if !strings.Contains(s, want) {
			t.Errorf("JSON에 %s 없음: %s", want, s)
		}
	}
	if strings.Contains(s, `"configFilter"`) {
		t.Errorf("--config가 없으면 configFilter 키를 쓰지 않아야 함: %s", s)
	}
	for _, want := range []string{`"duplicates":{"before":0,"after":0}`, `"invalidDurations":{"before":0,"after":0}`, `"timedRuns":1`} {
		if !strings.Contains(s, want) {
			t.Errorf("JSON에 %s 없음: %s", want, s)
		}
	}
	c, err = Compare([]Result{res("bug-a", "A", true, 1)}, []Result{res("bug-a", "A", true, 1)}, "A")
	if err != nil {
		t.Fatal(err)
	}
	data, _ = json.Marshal(c)
	if !strings.Contains(string(data), `"configFilter":"A"`) || strings.Contains(string(data), `"config":"A","configs"`) {
		t.Errorf("--config A는 configFilter 키로 써야 함: %s", data)
	}
}

func repRes(task string, rep int, pass bool, dur float64) Result {
	r := res(task, "B", pass, dur)
	r.Rep = rep
	return r
}

// TestCompareDuplicateRuns는 같은 파일 안의 같은 (구성, 과제, 회차)는 마지막 줄만 쓰고 버린 수를 경고·JSON에 남기는지,
// 다른 구성이나 회차가 0 이하(어느 실행인지 모름)인 줄은 겹친 것으로 보지 않는지 본다.
func TestCompareDuplicateRuns(t *testing.T) {
	first := repRes("bug-a", 1, false, 10)
	first.Rework = 3
	other := res("bug-a", "A", true, 10) // 다른 구성의 같은 과제·회차
	other.Rep = 1
	before := []Result{first, repRes("bug-a", 2, true, 10), other, repRes("bug-a", 1, true, 20), repRes("bug-a", 0, true, 1), repRes("bug-a", 0, true, 1)}
	after := []Result{repRes("bug-a", 1, true, 10), repRes("bug-a", 2, true, 10), repRes("bug-a", 2, false, 10), repRes("bug-a", 2, true, 10)}
	c, err := Compare(before, after, "B")
	if err != nil {
		t.Fatal(err)
	}
	cc := c.Configs[0]
	if cc.Duplicates != (SideCounts{Before: 1, After: 2}) {
		t.Fatalf("중복 수: %+v", cc.Duplicates)
	}
	// 이전: rep1(마지막 줄: 통과, 재작업 0), rep2, rep0 두 줄 → 4회 모두 통과. 이후: rep1, rep2(마지막 줄: 통과) → 2회.
	if cc.Before.Runs != 4 || cc.Before.Passed != 4 || cc.Before.Rework != 0 || cc.After.Runs != 2 || cc.After.Passed != 2 {
		t.Fatalf("집계: %+v → %+v", cc.Before, cc.After)
	}
	var found bool
	for _, w := range cc.Warnings {
		if strings.Contains(w, "중복 실행 3건은 마지막 기록만 썼습니다(이전 1건, 이후 2건)") {
			found = true
		}
	}
	if !found {
		t.Fatalf("경고: %v", cc.Warnings)
	}
	js, _ := json.Marshal(c)
	if !strings.Contains(string(js), `"duplicates":{"before":1,"after":2}`) {
		t.Fatalf("JSON: %s", js)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	if !strings.Contains(buf.String(), "> ⚠️ 중복 실행 3건은 마지막 기록만 썼습니다") {
		t.Fatalf("Markdown:\n%s", buf.String())
	}

	c, err = Compare(before, before, "A")
	if err != nil || c.Configs[0].Duplicates != (SideCounts{}) || c.Configs[0].Before.Runs != 1 {
		t.Fatalf("다른 구성은 겹친 것이 아님: %v %+v", err, c.Configs)
	}
}

// TestCompareUnevenRuns는 공통 과제의 과제별 실행 수 비중이 전후로 다르면 경고하고, 모든 과제의 회차를 똑같이
// 바꾼 것은 이 경고를 내지 않는지 본다. 실행 수가 다른 과제의 과제별 변화 표에는 실행당 값이 같이 나온다.
func TestCompareUnevenRuns(t *testing.T) {
	b := []Result{res("bug-a", "B", true, 1), res("bug-b", "B", true, 1)}
	b[0].Rework = 1
	a := []Result{res("bug-a", "B", true, 1), res("bug-a", "B", true, 1), res("bug-a", "B", true, 1), res("bug-b", "B", true, 1)}
	a[0].Rework = 2
	c, err := Compare(b, a, "B")
	if err != nil {
		t.Fatal(err)
	}
	cc := c.Configs[0]
	var found string
	for _, w := range cc.Warnings {
		if strings.HasPrefix(w, "과제별 실행 수 분포가 다릅니다") {
			found = w
		}
	}
	if !strings.HasSuffix(found, ": bug-a 1→3, bug-b 1→1") {
		t.Fatalf("분포 경고: %v", cc.Warnings)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	if want := "| bug-a | bug | 개선 | 1/1 → 3/3 | 0 | 1 → 2 (실행당 1.00 → 0.67) | 0 | 0 |"; !strings.Contains(buf.String(), want) {
		t.Fatalf("Markdown에 %q 없음:\n%s", want, buf.String())
	}

	// 모든 과제를 1회 → 2회로 똑같이 늘리면 비중은 같다(실행 수 경고만 남는다).
	a = []Result{res("bug-a", "B", true, 1), res("bug-a", "B", true, 1), res("bug-b", "B", true, 1), res("bug-b", "B", true, 1)}
	c, _ = Compare(b, a, "B")
	for _, w := range c.Configs[0].Warnings {
		if strings.Contains(w, "분포") {
			t.Fatalf("균등한 회차 변화에 분포 경고: %v", c.Configs[0].Warnings)
		}
	}

	// 이름은 짧게: 다섯 개까지만 쓰고 나머지는 개수만.
	b, a = nil, nil
	for _, task := range []string{"t-1", "t-2", "t-3", "t-4", "t-5", "t-6", "t-7", "t-8"} {
		b = append(b, res(task, "B", true, 1))
		a = append(a, res(task, "B", true, 1))
	}
	a = append(a, res("t-1", "B", true, 1))
	c, _ = Compare(b, a, "B")
	found = ""
	for _, w := range c.Configs[0].Warnings {
		if strings.HasPrefix(w, "과제별 실행 수 분포가 다릅니다") {
			found = w
		}
	}
	if !strings.HasSuffix(found, ": t-1 1→2, t-2 1→1, t-3 1→1, t-4 1→1, t-5 1→1 외 3개") {
		t.Fatalf("긴 목록: %q", found)
	}
}

// TestCompareTiming은 오류로 끝나 시간이 0인 실행을 시간 집계에서 빼고 그 수를 표에 드러내는지, 아주 큰
// durationSec를 시간 집계에서 빼고 경고하며 --json 인코딩이 실패하지 않는지 본다. 음수도 비정상으로 본다.
func TestCompareTiming(t *testing.T) {
	failed := res("bug-a", "B", false, 0)
	failed.Error = "명령을 띄우지 못함"
	zeroOK := res("bug-b", "B", true, 0) // 오류 없이 0초는 그대로 센다
	b := []Result{res("bug-a", "B", true, 100), failed, zeroOK}
	huge := res("bug-a", "B", true, 1e308)
	a := []Result{huge, res("bug-a", "B", true, 1e308), res("bug-b", "B", true, -5)}
	c, err := Compare(b, a, "B")
	if err != nil {
		t.Fatal(err)
	}
	cc := c.Configs[0]
	if cc.Before.TimedRuns != 2 || cc.Before.MeanSec != 50 || cc.Before.MedianSec != 50 || cc.Before.Runs != 3 {
		t.Fatalf("이전 시간: %+v", cc.Before)
	}
	if cc.After.TimedRuns != 0 || cc.After.MeanSec != 0 || cc.InvalidDurations != (SideCounts{After: 3}) {
		t.Fatalf("이후 시간: %+v %+v", cc.After, cc.InvalidDurations)
	}
	var found bool
	for _, w := range cc.Warnings {
		if strings.Contains(w, "비정상") && strings.Contains(w, "실행 3건은 시간 집계에서 뺐습니다(이전 0건, 이후 3건)") {
			found = true
		}
	}
	if !found {
		t.Fatalf("경고: %v", cc.Warnings)
	}
	if _, err := json.Marshal(c); err != nil {
		t.Fatalf("JSON 인코딩: %v", err)
	}
	var buf bytes.Buffer
	c.WriteMarkdown(&buf)
	md := buf.String()
	for _, want := range []string{
		"| 시간(평균) | 50s (시간 집계 2/3회) | - (시간 집계 0/3회) | - |",
		"| 시간(중앙값) | 50s (시간 집계 2/3회) | - (시간 집계 0/3회) |",
		"시간은 오류로 끝나 기록된 시간이 0인 실행을 빼고 집계합니다.",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown에 %q 없음:\n%s", want, md)
		}
	}

	// 모든 실행이 시간 없이 오류로 끝나면 시간은 "-"다.
	c, _ = Compare([]Result{failed}, []Result{res("bug-a", "B", true, 30)}, "B")
	buf.Reset()
	c.WriteMarkdown(&buf)
	if want := "| 시간(평균) | - (시간 집계 0/1회) | 30s | - |"; !strings.Contains(buf.String(), want) {
		t.Fatalf("Markdown에 %q 없음:\n%s", want, buf.String())
	}
}

// TestCompareNegativeCounts는 결과 파일의 음수 횟수를 모두 0으로 보는지 본다.
func TestCompareNegativeCounts(t *testing.T) {
	b := res("bug-a", "B", true, 1)
	b.Workers, b.Interventions, b.Blocked, b.HookDenied, b.MustFix, b.Rework = -1, -2, -3, -4, -5, -6
	a := res("bug-a", "B", true, 1)
	a.Workers, a.Interventions, a.Blocked, a.HookDenied, a.MustFix, a.Rework = 1, 1, 1, 1, 1, 1
	c, err := Compare([]Result{b}, []Result{a}, "B")
	if err != nil {
		t.Fatal(err)
	}
	cc := c.Configs[0]
	got := cc.Before
	if got.Workers != 0 || got.Interventions != 0 || got.Blocked != 0 || got.HookDenied != 0 || got.MustFix != 0 || got.Rework != 0 {
		t.Fatalf("음수 횟수: %+v", got)
	}
	d := cc.Delta
	if d.Workers != 1 || d.Interventions != 1 || d.Blocked != 1 || d.HookDenied != 1 || d.MustFix != 1 || d.Rework != 1 {
		t.Fatalf("변화: %+v", d)
	}
	if len(cc.Changes) != 1 || cc.Changes[0].Before.Rework != 0 || cc.Changes[0].Verdict != VerdictRegressed {
		t.Fatalf("과제별 변화: %+v", cc.Changes)
	}
}
