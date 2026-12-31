package bench

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// CompareVersion은 compare --json 출력의 version이다.
const CompareVersion = 1

// Metrics는 실행 묶음(구성 하나의 전체 또는 공통 과제만)의 집계다. 횟수는 실행마다 더한 합계다.
// MeanSec·MedianSec은 TimedRuns개 실행으로만 낸다: 오류로 끝나 시간이 0인 실행과 비정상 시간(음수·NaN·무한대·상한 초과)은 뺀다.
type Metrics struct {
	Runs          int     `json:"runs"`
	Tasks         int     `json:"tasks"`
	Passed        int     `json:"passed"`
	PassRate      float64 `json:"passRate"`
	HiddenDefects int     `json:"hiddenDefects"`
	TimedOut      int     `json:"timedOut"`
	Errors        int     `json:"errors"`
	TimedRuns     int     `json:"timedRuns"`
	MeanSec       float64 `json:"meanSec"`
	MedianSec     float64 `json:"medianSec"`
	Questions     int     `json:"questions"`
	// 비용·토큰은 usage.known인 CostRuns개 실행으로만 낸다(summary와 같은 기준, 토큰은 입력+출력). 비정상 값인 실행은 뺀다.
	// CostRuns가 0이면 평균은 0이고, delta에서는 한쪽이라도 0이면 두 평균의 변화를 0으로 둔다. UsageScope는 집계에 쓴
	// 실행의 usage.scope를 이름 순으로 쉼표로 이은 것이다(manager는 관리 세션 몫만, session은 세션 전체, none은 범위
	// 기록 없음). 모든 실행에 범위가 없으면 비운다.
	CostRuns    int     `json:"costRuns"`
	MeanCostUSD float64 `json:"meanCostUSD"`
	MeanTokens  float64 `json:"meanTokens"`
	UsageScope  string  `json:"usageScope,omitempty"`
	// 아래는 steward 구성에서만 기록되는 하네스 지표다(Result의 같은 이름 필드).
	Workers       int `json:"workers"`
	Interventions int `json:"interventions"`
	Blocked       int `json:"blocked"`
	HookDenied    int `json:"hookDenied"`
	MustFix       int `json:"mustFix"`
	Rework        int `json:"rework"`
}

// TaskMetrics는 과제 하나의 집계다(과제별 변화 표에 쓰는 지표만).
type TaskMetrics struct {
	Runs          int     `json:"runs"`
	Passed        int     `json:"passed"`
	PassRate      float64 `json:"passRate"`
	HiddenDefects int     `json:"hiddenDefects"`
	Rework        int     `json:"rework"`
	Interventions int     `json:"interventions"`
	MustFix       int     `json:"mustFix"`
}

// 과제별 변화의 판정.
const (
	VerdictImproved  = "improved"
	VerdictRegressed = "regressed"
	VerdictMixed     = "mixed"
)

// TaskChange는 공통 과제 중 지표가 달라진 과제 하나다. Improved·Regressed는 달라진 지표의 JSON 이름이다
// (passRate·hiddenDefects·rework·interventions·mustFix). 횟수는 실행 수가 달라도 맞게 실행당 값으로 판정한다.
type TaskChange struct {
	Task      string      `json:"task"`
	Kind      string      `json:"kind"`
	Verdict   string      `json:"verdict"`
	Improved  []string    `json:"improved,omitempty"`
	Regressed []string    `json:"regressed,omitempty"`
	Before    TaskMetrics `json:"before"`
	After     TaskMetrics `json:"after"`
}

// TaskSetDiff는 구성 하나에서 이전·이후 과제 집합의 차이다.
type TaskSetDiff struct {
	Same       bool     `json:"same"`
	Common     int      `json:"common"`
	BeforeOnly []string `json:"beforeOnly"`
	AfterOnly  []string `json:"afterOnly"`
}

// SideCounts는 이전·이후 파일 각각에서 센 건수다.
type SideCounts struct {
	Before int `json:"before"`
	After  int `json:"after"`
}

// ConfigComparison은 구성 하나의 전후 비교다. Before·After·Delta는 각 파일의 그 구성 실행 전체,
// CommonBefore·CommonAfter·CommonDelta는 양쪽에 다 있는 과제의 실행만 모은 것이다(과제 집합이 같으면 둘이 같다).
// Duplicates는 같은 파일 안에서 (과제, 회차)가 겹쳐 버린 앞쪽 기록 수, InvalidDurations는 durationSec가 비정상이라
// 0으로 본 실행 수, InvalidUsage는 비용·토큰이 비정상이라 비용 집계에서 뺀 실행 수다.
type ConfigComparison struct {
	Config           string       `json:"config"`
	BeforeCommits    string       `json:"beforeCommits"`
	AfterCommits     string       `json:"afterCommits"`
	TaskSet          TaskSetDiff  `json:"taskSet"`
	Before           Metrics      `json:"before"`
	After            Metrics      `json:"after"`
	Delta            Metrics      `json:"delta"`
	CommonBefore     Metrics      `json:"commonBefore"`
	CommonAfter      Metrics      `json:"commonAfter"`
	CommonDelta      Metrics      `json:"commonDelta"`
	Changes          []TaskChange `json:"changes"`
	Duplicates       SideCounts   `json:"duplicates"`
	InvalidDurations SideCounts   `json:"invalidDurations"`
	InvalidUsage     SideCounts   `json:"invalidUsage"`
	Warnings         []string     `json:"warnings"`
}

// Comparison은 두 결과 파일의 전후 비교 전체다.
type Comparison struct {
	Version           int                `json:"version"`
	Filter            string             `json:"configFilter,omitempty"`
	Configs           []ConfigComparison `json:"configs"`
	BeforeOnlyConfigs []string           `json:"beforeOnlyConfigs"`
	AfterOnlyConfigs  []string           `json:"afterOnlyConfigs"`
	Warnings          []string           `json:"warnings"`
}

// ErrCompareConfig는 비교할 구성이 없을 때의 오류다(--config가 한쪽에 없거나 공통 구성이 없음).
var ErrCompareConfig = errors.New("비교할 구성이 없습니다")

// 결과 파일은 손으로 고치거나 다른 버전이 쓸 수 있어 믿지 않는다. 비교 출력은 PR 본문에 붙이므로 이름이
// 정해진 모양이 아니면(경로·공백·'|' 등) 원문 대신 해시로 바꾼다. 같은 원문은 같은 해시라 전후 짝은 유지된다.
var (
	compareCommitPattern = regexp.MustCompile(`^(?:[0-9a-f]{4,40}|unknown)$`)
	compareKindPattern   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

func safeLabel(v string, ok *regexp.Regexp, prefix string) string {
	if ok.MatchString(v) {
		return v
	}
	sum := sha256.Sum256([]byte(v))
	return prefix + hex.EncodeToString(sum[:4])
}

func sanitizeResult(r Result) Result {
	r.Task = safeLabel(r.Task, taskIDPattern, "invalid-task-")
	r.Config = safeLabel(r.Config, configNamePattern, "invalid-config-")
	if r.Kind != "" && !compareKindPattern.MatchString(r.Kind) {
		r.Kind = "other"
	}
	if r.Commit != "" && !compareCommitPattern.MatchString(r.Commit) {
		r.Commit = "other"
	}
	if s := r.Usage.Scope; s != "" && s != "manager" && s != "session" {
		r.Usage.Scope = "other"
	}
	return r
}

// maxDurationSec보다 긴 durationSec는 믿지 않는다. 실행 하나는 시간 제한(분 단위) 안에 끝나므로 일주일이면 넉넉하고,
// 이 상한이 있어야 합계·평균이 Inf가 되어 --json 인코딩이 실패하는 일이 없다.
const maxDurationSec = 7 * 24 * 3600

// 실행 하나의 비용·토큰 상한이다. 이보다 크면 믿지 않는다(시간 상한과 같은 이유로 합계가 Inf가 되지 않게).
const (
	maxCostUSD = 10000
	maxTokens  = 1e10
)

func validUsage(u Usage) bool {
	c := u.CostUSD
	if math.IsNaN(c) || math.IsInf(c, 0) || c < 0 || c > maxCostUSD {
		return false
	}
	return u.InputTokens >= 0 && u.OutputTokens >= 0 && float64(u.InputTokens)+float64(u.OutputTokens) <= maxTokens
}

// side는 결과 파일 하나에서 구성 하나의 실행이다.
type side struct {
	runs        []Result
	duplicates  int
	badDuration int
	badUsage    int
}

// groupByConfig는 이름을 정리한 뒤 구성별로 나눈다. run --out은 기존 파일에 이어 쓰므로 같은 (구성, 과제, 회차)가
// 여러 번 있을 수 있는데, 그때는 마지막 줄만 쓰고(자리는 처음 나온 곳) 버린 수를 센다. 회차가 0 이하면 어느 실행인지
// 알 수 없어 겹친 것으로 보지 않는다.
func groupByConfig(rs []Result) map[string]*side {
	type key struct {
		task string
		rep  int
	}
	out := map[string]*side{}
	seen := map[string]map[key]int{}
	for _, r := range rs {
		r = sanitizeResult(r)
		s := out[r.Config]
		if s == nil {
			s = &side{}
			out[r.Config] = s
			seen[r.Config] = map[key]int{}
		}
		k := key{r.Task, r.Rep}
		if i, ok := seen[r.Config][k]; ok && r.Rep > 0 {
			s.runs[i] = r
			s.duplicates++
			continue
		}
		seen[r.Config][k] = len(s.runs)
		s.runs = append(s.runs, r)
	}
	for _, s := range out {
		for i := range s.runs {
			if d := s.runs[i].DurationSec; math.IsNaN(d) || math.IsInf(d, 0) || d > maxDurationSec || d < 0 {
				s.runs[i].DurationSec = -1 // 비정상 시간: 시간 집계에서 뺀다
				s.badDuration++
			}
			if u := s.runs[i].Usage; u.Known && !validUsage(u) {
				s.runs[i].Usage = Usage{} // 비정상 비용·토큰: 비용 집계에서 뺀다
				s.badUsage++
			}
		}
	}
	return out
}

func (s *side) results() []Result {
	if s == nil {
		return nil
	}
	return s.runs
}

// Compare는 이전(before)·이후(after) 결과를 구성별로 비교한다. config가 있으면 그 구성만 비교하고 양쪽에 다
// 있어야 한다. 없으면 양쪽에 다 있는 구성을 이름 순으로 비교하고, 한쪽에만 있는 구성은 목록과 경고로 남긴다.
func Compare(before, after []Result, config string) (Comparison, error) {
	b, a := groupByConfig(before), groupByConfig(after)
	c := Comparison{Version: CompareVersion, Filter: config, BeforeOnlyConfigs: []string{}, AfterOnlyConfigs: []string{}, Warnings: []string{}}
	var names []string
	if config != "" {
		_, inB := b[config]
		_, inA := a[config]
		switch {
		case !inB && !inA:
			return Comparison{}, fmt.Errorf("%w: 구성 %s가 이전·이후 결과 어디에도 없습니다", ErrCompareConfig, config)
		case !inB:
			return Comparison{}, fmt.Errorf("%w: 구성 %s가 이전 결과에 없습니다(이전 구성: %s)", ErrCompareConfig, config, listOrNone(mapKeys(b)))
		case !inA:
			return Comparison{}, fmt.Errorf("%w: 구성 %s가 이후 결과에 없습니다(이후 구성: %s)", ErrCompareConfig, config, listOrNone(mapKeys(a)))
		}
		names = []string{config}
	} else {
		names, c.BeforeOnlyConfigs, c.AfterOnlyConfigs = splitSets(mapKeys(b), mapKeys(a))
		if len(names) == 0 {
			return Comparison{}, fmt.Errorf("%w: 공통 구성이 없습니다(이전: %s, 이후: %s)", ErrCompareConfig, listOrNone(mapKeys(b)), listOrNone(mapKeys(a)))
		}
		if len(c.BeforeOnlyConfigs) > 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("이전 결과에만 있는 구성은 비교하지 않았습니다: %s", strings.Join(c.BeforeOnlyConfigs, ", ")))
		}
		if len(c.AfterOnlyConfigs) > 0 {
			c.Warnings = append(c.Warnings, fmt.Sprintf("이후 결과에만 있는 구성은 비교하지 않았습니다: %s", strings.Join(c.AfterOnlyConfigs, ", ")))
		}
	}
	for _, n := range names {
		cc := compareConfig(n, b[n].results(), a[n].results())
		cc.Duplicates = SideCounts{Before: b[n].duplicates, After: a[n].duplicates}
		cc.InvalidDurations = SideCounts{Before: b[n].badDuration, After: a[n].badDuration}
		cc.InvalidUsage = SideCounts{Before: b[n].badUsage, After: a[n].badUsage}
		if d := cc.Duplicates; d.Before+d.After > 0 {
			cc.Warnings = append(cc.Warnings, fmt.Sprintf("중복 실행 %d건은 마지막 기록만 썼습니다(이전 %d건, 이후 %d건): 같은 run --out 파일에 다시 이어 쓴 결과로 보입니다",
				d.Before+d.After, d.Before, d.After))
		}
		if d := cc.InvalidDurations; d.Before+d.After > 0 {
			cc.Warnings = append(cc.Warnings, fmt.Sprintf("durationSec가 비정상(음수·NaN·무한대·%d초 초과)인 실행 %d건은 시간 집계에서 뺐습니다(이전 %d건, 이후 %d건)",
				maxDurationSec, d.Before+d.After, d.Before, d.After))
		}
		if d := cc.InvalidUsage; d.Before+d.After > 0 {
			cc.Warnings = append(cc.Warnings, fmt.Sprintf("비용·토큰이 비정상(음수·NaN·무한대·실행당 $%d 또는 %.0f토큰 초과)인 실행 %d건은 비용 집계에서 뺐습니다(이전 %d건, 이후 %d건)",
				maxCostUSD, float64(maxTokens), d.Before+d.After, d.Before, d.After))
		}
		c.Configs = append(c.Configs, cc)
	}
	return c, nil
}

func compareConfig(name string, before, after []Result) ConfigComparison {
	bt, at := byTask(before), byTask(after)
	common, bOnly, aOnly := splitSets(mapKeys(bt), mapKeys(at))
	cc := ConfigComparison{
		Config:        name,
		BeforeCommits: commits(before),
		AfterCommits:  commits(after),
		TaskSet:       TaskSetDiff{Same: len(bOnly) == 0 && len(aOnly) == 0, Common: len(common), BeforeOnly: bOnly, AfterOnly: aOnly},
		Before:        metricsOf(before),
		After:         metricsOf(after),
		Changes:       []TaskChange{},
		Warnings:      []string{},
	}
	cc.Delta = cc.After.minus(cc.Before)
	var cb, ca []Result
	for _, t := range common {
		cb = append(cb, bt[t]...)
		ca = append(ca, at[t]...)
	}
	cc.CommonBefore, cc.CommonAfter = metricsOf(cb), metricsOf(ca)
	cc.CommonDelta = cc.CommonAfter.minus(cc.CommonBefore)
	for _, t := range common {
		if ch, ok := taskChange(t, bt[t], at[t]); ok {
			cc.Changes = append(cc.Changes, ch)
		}
	}
	sort.SliceStable(cc.Changes, func(i, j int) bool {
		ri, rj := verdictRank(cc.Changes[i].Verdict), verdictRank(cc.Changes[j].Verdict)
		if ri != rj {
			return ri < rj
		}
		return cc.Changes[i].Task < cc.Changes[j].Task
	})

	if !cc.TaskSet.Same {
		w := fmt.Sprintf("과제 집합이 다릅니다: 공통 %d개, 이전에만 %d개, 이후에만 %d개. 전체 집계는 다른 과제를 섞어 비교하므로 공통 과제 기준 표를 함께 보세요",
			len(common), len(bOnly), len(aOnly))
		if len(common) == 0 {
			w = "공통 과제가 없습니다: 전체 집계는 서로 다른 과제를 비교한 것이라 개선·악화로 읽을 수 없습니다"
		}
		cc.Warnings = append(cc.Warnings, w)
	}
	if cc.Before.Runs != cc.After.Runs {
		cc.Warnings = append(cc.Warnings, fmt.Sprintf("실행 수가 다릅니다(이전 %d, 이후 %d): 횟수 지표는 실행당 값으로 판정합니다", cc.Before.Runs, cc.After.Runs))
	}
	if uneven := unevenRuns(common, bt, at); len(uneven) > 0 {
		cc.Warnings = append(cc.Warnings, "과제별 실행 수 분포가 다릅니다(공통 과제 기준 집계에서 과제마다 비중이 달라집니다): "+shortList(uneven, unevenListLimit))
	}
	if w := scopeWarning("", cc.Before, cc.After); w != "" {
		cc.Warnings = append(cc.Warnings, w)
	}
	// 과제 집합이 다르면 공통 과제 기준 표도 따로 나오므로 그 집계의 범위도 따로 본다. 전체 범위가 같아도 공통
	// 과제끼리는 범위가 다를 수 있다(집합이 같으면 두 집계가 같아 중복 경고를 내지 않는다).
	if !cc.TaskSet.Same && cc.TaskSet.Common > 0 {
		if w := scopeWarning("공통 과제 기준 ", cc.CommonBefore, cc.CommonAfter); w != "" {
			cc.Warnings = append(cc.Warnings, w)
		}
	}
	if strings.Contains(cc.BeforeCommits, ",") || strings.Contains(cc.AfterCommits, ",") {
		cc.Warnings = append(cc.Warnings, "한 파일에 여러 커밋의 결과가 섞여 있습니다")
	}
	return cc
}

// unevenListLimit은 실행 수 분포 경고에 이름을 적는 과제 수다(나머지는 개수만).
const unevenListLimit = 5

// unevenRuns는 공통 과제 중 공통 과제 전체 실행에서 차지하는 비중이 전후로 다른 과제를 "과제 이전→이후"로 돌려준다.
// 회차를 모든 과제에서 똑같이 늘리거나 줄인 것은 비중이 같아 넣지 않는다(그건 실행 수 경고가 맡는다).
func unevenRuns(common []string, bt, at map[string][]Result) []string {
	var tb, ta int
	for _, t := range common {
		tb += len(bt[t])
		ta += len(at[t])
	}
	var out []string
	for _, t := range common {
		if len(bt[t])*ta != len(at[t])*tb {
			out = append(out, fmt.Sprintf("%s %d→%d", t, len(bt[t]), len(at[t])))
		}
	}
	return out
}

func shortList(v []string, limit int) string {
	if len(v) <= limit {
		return strings.Join(v, ", ")
	}
	return strings.Join(v[:limit], ", ") + fmt.Sprintf(" 외 %d개", len(v)-limit)
}

func byTask(rs []Result) map[string][]Result {
	out := map[string][]Result{}
	for _, r := range rs {
		out[r.Task] = append(out[r.Task], r)
	}
	return out
}

func metricsOf(rs []Result) Metrics {
	m := Metrics{Runs: len(rs)}
	tasks := map[string]bool{}
	var durs []float64
	var total, cost, tokens float64
	scopes := map[string]bool{}
	for _, r := range rs {
		tasks[r.Task] = true
		if r.Pass {
			m.Passed++
		}
		if r.HiddenDefect() {
			m.HiddenDefects++
		}
		if r.TimedOut {
			m.TimedOut++
		}
		if r.Error != "" {
			m.Errors++
		}
		if r.Asked {
			m.Questions++
		}
		if r.DurationSec >= 0 && (r.Error == "" || r.DurationSec != 0) {
			d := r.DurationSec
			durs = append(durs, d)
			total += d
		}
		if r.Usage.Known {
			m.CostRuns++
			cost += r.Usage.CostUSD
			tokens += float64(r.Usage.InputTokens) + float64(r.Usage.OutputTokens)
			scope := r.Usage.Scope
			if scope == "" {
				scope = scopeNone
			}
			scopes[scope] = true
		}
		// 결과 파일을 믿지 않으므로 음수 횟수는 0으로 본다(summary와 같음).
		m.Workers += max(r.Workers, 0)
		m.Interventions += max(r.Interventions, 0)
		m.Blocked += max(r.Blocked, 0)
		m.HookDenied += max(r.HookDenied, 0)
		m.MustFix += max(r.MustFix, 0)
		m.Rework += max(r.Rework, 0)
	}
	m.Tasks = len(tasks)
	if m.Runs > 0 {
		m.PassRate = float64(m.Passed) / float64(m.Runs)
	}
	m.TimedRuns = len(durs)
	if m.TimedRuns > 0 {
		m.MeanSec = total / float64(m.TimedRuns)
	}
	m.MedianSec = median(durs)
	if m.CostRuns > 0 {
		m.MeanCostUSD = cost / float64(m.CostRuns)
		m.MeanTokens = tokens / float64(m.CostRuns)
	}
	// 모든 실행에 범위가 없으면 범위를 비워 둔다(기록 없음끼리는 주석·경고를 쓰지 않는다). 일부만 없으면 none을 남겨
	// 기록된 범위가 전체 평균을 설명하는 것처럼 보이지 않게 한다.
	if len(scopes) > 1 || !scopes[scopeNone] {
		m.UsageScope = strings.Join(sortedKeys(scopes), ",")
	}
	return m
}

// scopeNone은 usage.scope가 기록되지 않은 실행이 비용 집계에 섞였음을 UsageScope에 나타내는 값이다.
const scopeNone = "none"

// minus는 m - o다. 비율·시간은 소수 셋째 자리에서 반올림해 부동소수 찌꺼기를 없앤다.
func (m Metrics) minus(o Metrics) Metrics {
	d := Metrics{
		Runs: m.Runs - o.Runs, Tasks: m.Tasks - o.Tasks, Passed: m.Passed - o.Passed,
		PassRate:      round3(m.PassRate - o.PassRate),
		HiddenDefects: m.HiddenDefects - o.HiddenDefects, TimedOut: m.TimedOut - o.TimedOut, Errors: m.Errors - o.Errors,
		TimedRuns: m.TimedRuns - o.TimedRuns,
		MeanSec:   round3(m.MeanSec - o.MeanSec), MedianSec: round3(m.MedianSec - o.MedianSec),
		Questions: m.Questions - o.Questions, Workers: m.Workers - o.Workers, Interventions: m.Interventions - o.Interventions,
		Blocked: m.Blocked - o.Blocked, HookDenied: m.HookDenied - o.HookDenied, MustFix: m.MustFix - o.MustFix, Rework: m.Rework - o.Rework,
		CostRuns: m.CostRuns - o.CostRuns,
	}
	if m.CostRuns > 0 && o.CostRuns > 0 {
		d.MeanCostUSD = usageDelta(o.MeanCostUSD, m.MeanCostUSD)
		d.MeanTokens = usageDelta(o.MeanTokens, m.MeanTokens)
	}
	return d
}

// usageDelta는 비용·토큰 평균의 변화 av - bv다. Markdown(writeUsageRow)도 이 값으로 쓰고 판정하므로 JSON과 같은
// 차이·판정이 된다: judgeLower가 0으로 보는 차이는 0으로, 나머지는 Markdown이 늘릴 수 있는 최대 자릿수(maxPrecision)에서
// 반올림해 부동소수 찌꺼기만 없앤다.
func usageDelta(bv, av float64) float64 {
	d := av - bv
	if math.Abs(d) < judgeEpsilon {
		return 0
	}
	return math.Round(d*1e12) / 1e12
}

func round3(v float64) float64 { return math.Round(v*1000) / 1000 }

func taskMetricsOf(rs []Result) TaskMetrics {
	m := metricsOf(rs)
	return TaskMetrics{Runs: m.Runs, Passed: m.Passed, PassRate: m.PassRate, HiddenDefects: m.HiddenDefects,
		Rework: m.Rework, Interventions: m.Interventions, MustFix: m.MustFix}
}

// taskChange는 과제 하나의 전후를 비교해 달라진 지표가 있으면 돌려준다. 통과율은 높을수록, 나머지는 실행당
// 값이 낮을수록 좋다.
func taskChange(task string, before, after []Result) (TaskChange, bool) {
	b, a := taskMetricsOf(before), taskMetricsOf(after)
	ch := TaskChange{Task: task, Kind: lastKind(after, before), Before: b, After: a}
	judge := func(key string, bv, av float64, higherBetter bool) {
		if math.Abs(av-bv) < judgeEpsilon {
			return
		}
		if (av > bv) == higherBetter {
			ch.Improved = append(ch.Improved, key)
		} else {
			ch.Regressed = append(ch.Regressed, key)
		}
	}
	judge("passRate", b.PassRate, a.PassRate, true)
	judge("hiddenDefects", perRun(b.HiddenDefects, b.Runs), perRun(a.HiddenDefects, a.Runs), false)
	judge("rework", perRun(b.Rework, b.Runs), perRun(a.Rework, a.Runs), false)
	judge("interventions", perRun(b.Interventions, b.Runs), perRun(a.Interventions, a.Runs), false)
	judge("mustFix", perRun(b.MustFix, b.Runs), perRun(a.MustFix, a.Runs), false)
	switch {
	case len(ch.Improved) == 0 && len(ch.Regressed) == 0:
		return TaskChange{}, false
	case len(ch.Regressed) == 0:
		ch.Verdict = VerdictImproved
	case len(ch.Improved) == 0:
		ch.Verdict = VerdictRegressed
	default:
		ch.Verdict = VerdictMixed
	}
	return ch, true
}

func perRun(n, runs int) float64 {
	if runs <= 0 {
		return 0
	}
	return float64(n) / float64(runs)
}

func verdictRank(v string) int {
	switch v {
	case VerdictRegressed:
		return 0
	case VerdictMixed:
		return 1
	}
	return 2
}

func lastKind(groups ...[]Result) string {
	for _, g := range groups {
		for i := len(g) - 1; i >= 0; i-- {
			if g[i].Kind != "" {
				return g[i].Kind
			}
		}
	}
	return ""
}

func commits(rs []Result) string {
	set := map[string]bool{}
	for _, r := range rs {
		if r.Commit != "" {
			set[r.Commit] = true
		}
	}
	return strings.Join(sortedKeys(set), ",")
}

func mapKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// splitSets는 정렬된 두 목록을 (공통, b에만, a에만)으로 나눈다. 셋 다 정렬돼 있고 nil이 아니다.
func splitSets(b, a []string) ([]string, []string, []string) {
	inA := map[string]bool{}
	for _, x := range a {
		inA[x] = true
	}
	inB := map[string]bool{}
	common, bOnly, aOnly := []string{}, []string{}, []string{}
	for _, x := range b {
		inB[x] = true
		if inA[x] {
			common = append(common, x)
		} else {
			bOnly = append(bOnly, x)
		}
	}
	for _, x := range a {
		if !inB[x] {
			aOnly = append(aOnly, x)
		}
	}
	return common, bOnly, aOnly
}

func listOrNone(v []string) string {
	if len(v) == 0 {
		return "없음"
	}
	return strings.Join(v, ", ")
}

// CompareTaskListLimit은 Markdown에서 한쪽에만 있는 과제 이름을 보여 줄 최대 수다(나머지는 개수만).
const CompareTaskListLimit = 20

// WriteMarkdown은 비교를 PR 본문에 그대로 붙일 수 있는 Markdown으로 쓴다. 과제·구성 이름과 수치, 짧은 커밋만
// 쓰고 결과 파일 경로·답변·오류 메시지는 쓰지 않는다.
func (c Comparison) WriteMarkdown(w io.Writer) {
	fmt.Fprintln(w, "## steward-bench 전후 비교")
	fmt.Fprintln(w)
	if len(c.Warnings) > 0 {
		for _, s := range c.Warnings {
			fmt.Fprintf(w, "> ⚠️ %s\n", s)
		}
		fmt.Fprintln(w)
	}
	for _, cc := range c.Configs {
		cc.writeMarkdown(w)
	}
	fmt.Fprintln(w, "통과율은 높을수록, 나머지는 낮을수록 개선으로 표시합니다(질문·워커 수는 판정하지 않음). 이전·이후 실행 수가 다르면 횟수 지표는 실행당 값으로 판정합니다.")
	fmt.Fprintln(w, "시간은 오류로 끝나 기록된 시간이 0인 실행을 빼고 집계합니다.")
	fmt.Fprintln(w, "비용·토큰은 명령이 출력한 값이 있는 실행만 평균합니다(토큰은 입력+출력). 한쪽에 비용 정보가 없으면 판정하지 않습니다.")
	fmt.Fprintln(w, "하네스 지표(재작업·사람 개입·꼭 고칠 것·막힘·hook 차단·워커)는 steward 구성에서만 기록됩니다.")
}

func (cc ConfigComparison) writeMarkdown(w io.Writer) {
	fmt.Fprintf(w, "### 구성 %s\n\n", cc.Config)
	fmt.Fprintf(w, "- 커밋: 이전 %s → 이후 %s\n", codeOrDash(cc.BeforeCommits), codeOrDash(cc.AfterCommits))
	fmt.Fprintf(w, "- 과제: 공통 %d개 (이전 %d개, 이후 %d개) · 실행: 이전 %d회, 이후 %d회\n",
		cc.TaskSet.Common, cc.Before.Tasks, cc.After.Tasks, cc.Before.Runs, cc.After.Runs)
	if len(cc.TaskSet.BeforeOnly) > 0 {
		fmt.Fprintf(w, "- 이전에만 있는 과제: %s\n", taskList(cc.TaskSet.BeforeOnly))
	}
	if len(cc.TaskSet.AfterOnly) > 0 {
		fmt.Fprintf(w, "- 이후에만 있는 과제: %s\n", taskList(cc.TaskSet.AfterOnly))
	}
	fmt.Fprintln(w)
	for _, s := range cc.Warnings {
		fmt.Fprintf(w, "> ⚠️ %s\n", s)
	}
	if len(cc.Warnings) > 0 {
		fmt.Fprintln(w)
	}
	if cc.TaskSet.Same {
		writeMetricsTable(w, cc.Before, cc.After)
	} else {
		fmt.Fprintln(w, "#### 전체 실행 기준")
		fmt.Fprintln(w)
		writeMetricsTable(w, cc.Before, cc.After)
		fmt.Fprintf(w, "#### 공통 과제 %d개 기준\n\n", cc.TaskSet.Common)
		if cc.TaskSet.Common == 0 {
			fmt.Fprintln(w, "공통 과제가 없어 과제 기준 비교를 할 수 없습니다.")
			fmt.Fprintln(w)
		} else {
			writeMetricsTable(w, cc.CommonBefore, cc.CommonAfter)
		}
	}
	fmt.Fprintln(w, "#### 과제별 변화")
	fmt.Fprintln(w)
	if cc.TaskSet.Common == 0 {
		fmt.Fprintln(w, "공통 과제가 없어 과제별 변화를 비교하지 않았습니다.")
		fmt.Fprintln(w)
		return
	}
	if len(cc.Changes) == 0 {
		fmt.Fprintln(w, "공통 과제에서 통과율·숨긴 테스트 결함·재작업·사람 개입·꼭 고칠 것이 달라진 과제가 없습니다.")
		fmt.Fprintln(w)
		return
	}
	fmt.Fprintln(w, "| 과제 | 종류 | 판정 | 통과 | 숨긴 테스트 결함 | 재작업 | 사람 개입 | 꼭 고칠 것 |")
	fmt.Fprintln(w, "| --- | --- | --- | ---: | ---: | ---: | ---: | ---: |")
	for _, ch := range cc.Changes {
		b, a := ch.Before, ch.After
		cell := func(bv, av int) string { return taskCountCell(bv, av, b.Runs, a.Runs) }
		fmt.Fprintf(w, "| %s | %s | %s | %d/%d → %d/%d | %s | %s | %s | %s |\n",
			ch.Task, dashIfEmpty(ch.Kind), verdictLabel(ch.Verdict), b.Passed, b.Runs, a.Passed, a.Runs,
			cell(b.HiddenDefects, a.HiddenDefects), cell(b.Rework, a.Rework), cell(b.Interventions, a.Interventions), cell(b.MustFix, a.MustFix))
	}
	fmt.Fprintln(w)
}

func writeMetricsTable(w io.Writer, b, a Metrics) {
	fmt.Fprintln(w, "| 지표 | 이전 | 이후 | 변화 |")
	fmt.Fprintln(w, "| --- | ---: | ---: | ---: |")
	fmt.Fprintf(w, "| 통과율 | %s | %s | %s |\n", passCell(b), passCell(a), rateDelta(b.PassRate, a.PassRate))
	sameRuns := b.Runs == a.Runs
	counts := []struct {
		label  string
		bv, av int
		judged bool
	}{
		{"숨긴 테스트 결함", b.HiddenDefects, a.HiddenDefects, true},
		{"시간 초과", b.TimedOut, a.TimedOut, true},
		{"오류", b.Errors, a.Errors, true},
	}
	for _, r := range counts {
		writeCountRow(w, r.label, r.bv, r.av, b.Runs, a.Runs, sameRuns, r.judged)
	}
	fmt.Fprintf(w, "| 시간(평균) | %s | %s | %s |\n", timeCell(b, b.MeanSec), timeCell(a, a.MeanSec), timeDelta(b, a, b.MeanSec, a.MeanSec))
	fmt.Fprintf(w, "| 시간(중앙값) | %s | %s | %s |\n", timeCell(b, b.MedianSec), timeCell(a, a.MedianSec), timeDelta(b, a, b.MedianSec, a.MedianSec))
	writeUsageRow(w, "평균 비용(USD)", b, a, b.MeanCostUSD, a.MeanCostUSD, 3, "$")
	writeUsageRow(w, "평균 토큰", b, a, b.MeanTokens, a.MeanTokens, 0, "")
	harness := []struct {
		label  string
		bv, av int
		judged bool
	}{
		{"재작업", b.Rework, a.Rework, true},
		{"사람 개입", b.Interventions, a.Interventions, true},
		{"꼭 고칠 것", b.MustFix, a.MustFix, true},
		{"막힘", b.Blocked, a.Blocked, true},
		{"hook 차단", b.HookDenied, a.HookDenied, true},
		{"질문", b.Questions, a.Questions, false},
		{"워커", b.Workers, a.Workers, false},
	}
	for _, r := range harness {
		writeCountRow(w, r.label, r.bv, r.av, b.Runs, a.Runs, sameRuns, r.judged)
	}
	fmt.Fprintln(w)
	if note := scopeNote(b.UsageScope, a.UsageScope); note != "" {
		fmt.Fprintln(w, note)
		fmt.Fprintln(w)
	}
}

// writeUsageRow는 비용·토큰 한 줄을 쓴다(낮을수록 개선). 한쪽이라도 비용 정보가 없으면 그쪽 칸과 변화는 "-"다.
func writeUsageRow(w io.Writer, label string, b, a Metrics, bv, av float64, base int, unit string) {
	p := precisionFor(bv, av, base)
	cell := func(m Metrics, v float64) string {
		if m.CostRuns == 0 {
			return "-"
		}
		s := unit + strconv.FormatFloat(v, 'f', p, 64)
		if m.CostRuns != m.Runs {
			s += fmt.Sprintf(" (비용 집계 %d/%d회)", m.CostRuns, m.Runs)
		}
		return s
	}
	delta := "-"
	if b.CostRuns > 0 && a.CostRuns > 0 {
		d := usageDelta(bv, av)
		sign := "+"
		if d < 0 {
			sign = "-"
		}
		delta = judgeLower(sign+unit+strconv.FormatFloat(math.Abs(d), 'f', p, 64), 0, d, true)
	}
	fmt.Fprintf(w, "| %s | %s | %s | %s |\n", label, cell(b, bv), cell(a, av), delta)
}

// scopeLabel은 usage.scope 목록(쉼표로 이은 것)을 사람이 읽는 말로 바꾼다.
func scopeLabel(scopes string) string {
	var out []string
	for _, s := range strings.Split(scopes, ",") {
		switch s {
		case "manager":
			out = append(out, "관리 세션 몫만(워커 몫 제외)")
		case "session":
			out = append(out, "세션 전체")
		case scopeNone:
			out = append(out, "기록 없음")
		default:
			out = append(out, "알 수 없음")
		}
	}
	return strings.Join(out, "·")
}

// scopeWarning은 두 집계의 비용·토큰 범위가 달라 비교가 의미 없을 수 있으면 경고 문구를 돌려준다. 어느 집계의 경고인지
// prefix로 앞에 적는다(전체 집계는 빈 문자열). 한쪽이라도 비용 정보가 없으면 판정하지 않으므로 경고하지 않는다.
func scopeWarning(prefix string, b, a Metrics) string {
	if b.CostRuns == 0 || a.CostRuns == 0 {
		return ""
	}
	bs, as := b.UsageScope, a.UsageScope
	switch {
	case bs != "" && as != "" && bs != as:
		return fmt.Sprintf("%s비용·토큰 범위가 다릅니다(이전 %s, 이후 %s): 같은 범위끼리 비교해야 의미가 있습니다", prefix, scopeLabel(bs), scopeLabel(as))
	case (bs == "") != (as == ""):
		return prefix + "비용·토큰 범위가 한쪽에만 기록돼 있어 같은 범위끼리 비교한 것인지 알 수 없습니다"
	}
	return ""
}

// scopeNote는 표 아래에 붙일 비용·토큰 범위 주석이다. 범위가 기록되지 않았으면 쓰지 않는다.
func scopeNote(b, a string) string {
	switch {
	case b == "" && a == "":
		return ""
	case b == a:
		return "비용·토큰 범위: " + scopeLabel(b)
	}
	label := func(s string) string {
		if s == "" {
			return "기록 없음"
		}
		return scopeLabel(s)
	}
	return fmt.Sprintf("비용·토큰 범위: 이전 %s, 이후 %s", label(b), label(a))
}

// judgeEpsilon보다 작은 차이는 변화 없음(0)으로 본다.
const judgeEpsilon = 1e-9

// maxPrecision은 precisionFor가 늘리는 소수 자릿수 상한이다. judgeLower가 1e-9 미만 차이는 0으로 보므로 충분하다.
const maxPrecision = 12

// precisionFor는 두 값을 쓸 소수 자릿수다. base자리부터 시작해, 두 값이 다른데 같은 숫자로 보이거나 차이가 0으로
// 보이면 보일 때까지 늘린다. 차이가 judgeLower의 0 기준(1e-9) 미만이면 base 그대로다.
func precisionFor(bv, av float64, base int) int {
	if math.Abs(av-bv) < judgeEpsilon {
		return base
	}
	p := base
	for p < maxPrecision && (fixed(bv, p) == fixed(av, p) || isZeroText(fixed(av-bv, p))) {
		p++
	}
	return p
}

func fixed(v float64, p int) string { return strconv.FormatFloat(v, 'f', p, 64) }

func isZeroText(s string) bool { return strings.Trim(s, "+-0.") == "" }

// writeCountRow는 횟수 지표 한 줄을 쓴다. 실행 수가 같으면 합계를, 다르면 합계와 실행당 값을 쓰고 실행당 값으로
// 변화를 판정한다(낮을수록 개선).
func writeCountRow(w io.Writer, label string, bv, av, bRuns, aRuns int, sameRuns, judged bool) {
	if sameRuns {
		fmt.Fprintf(w, "| %s | %d | %d | %s |\n", label, bv, av, judgeLower(fmt.Sprintf("%+d", av-bv), float64(bv), float64(av), judged))
		return
	}
	bp, ap := perRun(bv, bRuns), perRun(av, aRuns)
	p := precisionFor(bp, ap, 2)
	fmt.Fprintf(w, "| %s | %d (실행당 %.*f) | %d (실행당 %.*f) | %s |\n", label, bv, p, bp, av, p, ap,
		judgeLower(fmt.Sprintf("%+.*f/실행", p, ap-bp), bp, ap, judged))
}

// judgeLower는 낮을수록 좋은 지표의 변화 문구다. 같으면 "0"이다.
func judgeLower(text string, bv, av float64, judged bool) string {
	if math.Abs(av-bv) < judgeEpsilon {
		return "0"
	}
	if !judged {
		return text
	}
	if av < bv {
		return text + " (개선)"
	}
	return text + " (악화)"
}

// timeCell은 시간 칸이다. 오류로 시간 없이 끝난 실행을 빼서 집계에 쓴 실행 수가 전체와 다르면 그 수를 붙인다.
func timeCell(m Metrics, sec float64) string {
	if m.TimedRuns == 0 {
		return fmt.Sprintf("- (시간 집계 0/%d회)", m.Runs)
	}
	if m.TimedRuns != m.Runs {
		return fmt.Sprintf("%s (시간 집계 %d/%d회)", fmtDuration(sec), m.TimedRuns, m.Runs)
	}
	return fmtDuration(sec)
}

func timeDelta(b, a Metrics, bv, av float64) string {
	if b.TimedRuns == 0 || a.TimedRuns == 0 {
		return "-"
	}
	return durationDelta(bv, av)
}

// taskCountCell은 과제별 변화 표의 횟수 칸이다. 실행 수가 다르면 판정 근거인 실행당 값을 함께 쓴다.
func taskCountCell(bv, av, bRuns, aRuns int) string {
	if bRuns == aRuns || (bv == 0 && av == 0) {
		return arrow(bv, av)
	}
	bp, ap := perRun(bv, bRuns), perRun(av, aRuns)
	p := precisionFor(bp, ap, 2)
	return fmt.Sprintf("%d → %d (실행당 %.*f → %.*f)", bv, av, p, bp, p, ap)
}

func passCell(m Metrics) string {
	if m.Runs == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d (%.1f%%)", m.Passed, m.Runs, m.PassRate*100)
}

func rateDelta(b, a float64) string {
	d := (a - b) * 100
	if math.Abs(d) < 0.05 {
		return "0"
	}
	if d > 0 {
		return fmt.Sprintf("%+.1f%%p (개선)", d)
	}
	return fmt.Sprintf("%+.1f%%p (악화)", d)
}

func durationDelta(b, a float64) string {
	d := a - b
	if math.Abs(d) < 0.5 {
		return "0"
	}
	if d < 0 {
		return "-" + fmtDuration(-d) + " (개선)"
	}
	return "+" + fmtDuration(d) + " (악화)"
}

func arrow(b, a int) string {
	if a == b {
		return fmt.Sprintf("%d", a)
	}
	return fmt.Sprintf("%d → %d", b, a)
}

func verdictLabel(v string) string {
	switch v {
	case VerdictRegressed:
		return "회귀"
	case VerdictImproved:
		return "개선"
	}
	return "혼합"
}

func taskList(v []string) string {
	shown := v
	if len(v) > CompareTaskListLimit {
		shown = v[:CompareTaskListLimit]
	}
	s := "`" + strings.Join(shown, "`, `") + "`"
	if len(v) > len(shown) {
		s += fmt.Sprintf(" 외 %d개", len(v)-len(shown))
	}
	return s
}

func codeOrDash(s string) string {
	if s == "" {
		return "-"
	}
	return "`" + s + "`"
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
