package bench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

// ReadResults는 결과 파일(JSONL)들을 읽는다. 빈 줄은 건너뛰고, 해석할 수 없는 줄은 파일·줄 번호와 함께 오류다.
func ReadResults(paths []string) ([]Result, error) {
	var out []Result
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for n := 1; sc.Scan(); n++ {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			var r Result
			if err := json.Unmarshal([]byte(line), &r); err != nil {
				f.Close()
				return nil, fmt.Errorf("%s:%d: %w", p, n, err)
			}
			if r.Version != 1 {
				f.Close()
				return nil, fmt.Errorf("%s:%d: version %d는 모릅니다", p, n, r.Version)
			}
			out = append(out, r)
		}
		err = sc.Err()
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ConfigSummary는 구성 하나의 집계다.
type ConfigSummary struct {
	Config        string  `json:"config"`
	Commits       string  `json:"commits"`
	Runs          int     `json:"runs"`
	Passed        int     `json:"passed"`
	PassRate      float64 `json:"passRate"`
	MedianSec     float64 `json:"medianSec"`
	CostRuns      int     `json:"costRuns"`
	MeanCostUSD   float64 `json:"meanCostUSD"`
	MeanTokens    float64 `json:"meanTokens"`
	Interventions int     `json:"interventions"`
	Blocked       int     `json:"blocked"`
	HookDenied    int     `json:"hookDenied"`
	// HookDeniedBy는 hook 차단을 "도구:사유 코드"(Bash 차단은 "도구:사유 코드:명령 종류")별로 합친 것이다.
	// 사유가 기록되지 않은 예전 결과의 차단은 HookDeniedUnrecorded 키로 센다.
	HookDeniedBy  map[string]int `json:"hookDeniedBy,omitempty"`
	Questions     int            `json:"questions"`
	MustFix       int            `json:"mustFix"`
	Rework        int            `json:"rework"`
	HiddenDefects int            `json:"hiddenDefects"`
	TimedOut      int            `json:"timedOut"`
	Errors        int            `json:"errors"`
}

// HookDeniedUnrecorded는 사유 없이 횟수만 남은 hook 차단(hookDeniedBy가 없던 예전 결과)을 세는 키다.
// HookDeniedMismatch는 사유별 합이 hookDenied보다 많아 사유를 믿을 수 없는 결과의 차단을 세는 키다.
// 둘 다 "도구:사유" 모양이 아니므로 JSON에서 키를 나눠 읽는 쪽은 이 두 상수를 따로 다룬다.
const (
	HookDeniedUnrecorded = "(사유 기록 없음)"
	HookDeniedMismatch   = "(사유 합계 불일치)"
)

// HookDenialTopN은 Markdown 요약에 구성마다 보여 줄 hook 차단 사유 수다.
const HookDenialTopN = 5

// Summary는 결과 전체의 요약이다.
type Summary struct {
	Configs []ConfigSummary `json:"configs"`
	// Tasks[과제][구성] = 통과/실행 수.
	Tasks map[string]map[string][2]int `json:"tasks"`
	Kinds map[string]string            `json:"kinds"`
}

// Summarize는 결과를 구성별·과제별로 모은다.
func Summarize(results []Result) Summary {
	s := Summary{Tasks: map[string]map[string][2]int{}, Kinds: map[string]string{}}
	byConfig := map[string][]Result{}
	for _, r := range results {
		byConfig[r.Config] = append(byConfig[r.Config], r)
		if s.Tasks[r.Task] == nil {
			s.Tasks[r.Task] = map[string][2]int{}
		}
		c := s.Tasks[r.Task][r.Config]
		c[1]++
		if r.Pass {
			c[0]++
		}
		s.Tasks[r.Task][r.Config] = c
		s.Kinds[r.Task] = r.Kind
	}
	names := make([]string, 0, len(byConfig))
	for n := range byConfig {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		rs := byConfig[n]
		cs := ConfigSummary{Config: n, Runs: len(rs)}
		var durs []float64
		var cost, tokens float64
		commits := map[string]bool{}
		for _, r := range rs {
			if r.Pass {
				cs.Passed++
			}
			if r.Commit != "" {
				commits[r.Commit] = true
			}
			durs = append(durs, r.DurationSec)
			if r.Usage.Known {
				cs.CostRuns++
				cost += r.Usage.CostUSD
				tokens += float64(r.Usage.InputTokens + r.Usage.OutputTokens)
			}
			cs.Interventions += r.Interventions
			cs.Blocked += r.Blocked
			// 결과 파일을 믿지 않으므로 음수 차단 수는 0으로 본다(사유 합계와 차단 수가 늘 같도록).
			cs.HookDenied += max(r.HookDenied, 0)
			addHookDenials(&cs, r)
			cs.MustFix += r.MustFix
			cs.Rework += r.Rework
			if r.Asked {
				cs.Questions++
			}
			if r.HiddenDefect() {
				cs.HiddenDefects++
			}
			if r.TimedOut {
				cs.TimedOut++
			}
			if r.Error != "" {
				cs.Errors++
			}
		}
		cs.PassRate = float64(cs.Passed) / float64(cs.Runs)
		cs.MedianSec = median(durs)
		if cs.CostRuns > 0 {
			cs.MeanCostUSD = cost / float64(cs.CostRuns)
			cs.MeanTokens = tokens / float64(cs.CostRuns)
		}
		cs.Commits = strings.Join(sortedKeys(commits), ",")
		s.Configs = append(s.Configs, cs)
	}
	return s
}

// addHookDenials는 결과 하나의 사유별 hook 차단을 구성 집계에 더한다. 사유별 합계가 늘 HookDenied와 같도록 맞춘다.
//   - 키는 CleanHookDenialKey로 다시 거른다(결과 파일의 키를 믿지 않음). 0 이하 횟수는 버린다.
//   - 사유별 합이 HookDenied보다 적으면(예전 결과·일부 기록) 모자란 만큼을 HookDeniedUnrecorded로 센다.
//   - 사유별 합이 HookDenied보다 많으면 기록이 어긋난 것이라 사유를 버리고 HookDenied 전체를 HookDeniedMismatch로 센다.
func addHookDenials(cs *ConfigSummary, r Result) {
	if r.HookDenied <= 0 {
		return
	}
	by := map[string]int{}
	recorded := 0
	for k, n := range r.HookDeniedBy {
		if n <= 0 {
			continue
		}
		by[CleanHookDenialKey(k)] += n
		recorded += n
	}
	switch {
	case recorded > r.HookDenied:
		by = map[string]int{HookDeniedMismatch: r.HookDenied}
	case recorded < r.HookDenied:
		by[HookDeniedUnrecorded] += r.HookDenied - recorded
	}
	if cs.HookDeniedBy == nil {
		cs.HookDeniedBy = map[string]int{}
	}
	for k, n := range by {
		cs.HookDeniedBy[k] += n
	}
}

// HookDenialCount는 사유 하나와 그 횟수다.
type HookDenialCount struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// TopHookDenials는 구성의 hook 차단 사유를 횟수가 많은 순(같으면 이름 순)으로 n개까지 돌려준다. n<=0이면 모두다.
func (c ConfigSummary) TopHookDenials(n int) []HookDenialCount {
	out := make([]HookDenialCount, 0, len(c.HookDeniedBy))
	for k, v := range c.HookDeniedBy {
		out = append(out, HookDenialCount{k, v})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Reason < out[j].Reason
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	if len(s)%2 == 1 {
		return s[len(s)/2]
	}
	return (s[len(s)/2-1] + s[len(s)/2]) / 2
}

// WriteMarkdown은 요약을 Markdown 표 두 개(구성별 지표, 과제별 통과)로 쓴다.
func (s Summary) WriteMarkdown(w io.Writer) {
	fmt.Fprintln(w, "## 구성별 지표")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| 구성 | 실행 | 통과율 | 시간(중앙값) | 비용(평균) | 토큰(평균) | 사람 개입 | 막힘 | hook 차단 | 질문 | 꼭 고칠 것 | 재작업 | 숨긴 테스트 결함 | 시간 초과 | 오류 | 커밋 |")
	fmt.Fprintln(w, "| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |")
	for _, c := range s.Configs {
		cost, tokens := "-", "-"
		if c.CostRuns > 0 {
			cost = fmt.Sprintf("$%.3f", c.MeanCostUSD)
			tokens = fmt.Sprintf("%.0f", c.MeanTokens)
			if c.CostRuns < c.Runs {
				cost += fmt.Sprintf(" (%d/%d)", c.CostRuns, c.Runs)
			}
		}
		fmt.Fprintf(w, "| %s | %d | %d/%d (%.0f%%) | %s | %s | %s | %d | %d | %d | %d | %d | %d | %d | %d | %d | %s |\n",
			c.Config, c.Runs, c.Passed, c.Runs, c.PassRate*100, fmtDuration(c.MedianSec), cost, tokens,
			c.Interventions, c.Blocked, c.HookDenied, c.Questions, c.MustFix, c.Rework, c.HiddenDefects, c.TimedOut, c.Errors, c.Commits)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "비용·토큰은 명령이 출력한 값만 셉니다. steward 구성은 관리 세션 몫만 들어 있고 워커 몫은 빠집니다.")
	fmt.Fprintln(w)
	s.writeHookDenials(w)
	fmt.Fprintln(w, "## 과제별 통과")
	fmt.Fprintln(w)
	header := "| 과제 | 종류 |"
	sep := "| --- | --- |"
	for _, c := range s.Configs {
		header += " " + c.Config + " |"
		sep += " ---: |"
	}
	fmt.Fprintln(w, header)
	fmt.Fprintln(w, sep)
	tasks := make([]string, 0, len(s.Tasks))
	for t := range s.Tasks {
		tasks = append(tasks, t)
	}
	sort.Strings(tasks)
	for _, t := range tasks {
		row := "| " + t + " | " + s.Kinds[t] + " |"
		for _, c := range s.Configs {
			v, ok := s.Tasks[t][c.Config]
			if !ok {
				row += " - |"
				continue
			}
			row += fmt.Sprintf(" %d/%d |", v[0], v[1])
		}
		fmt.Fprintln(w, row)
	}
}

// writeHookDenials는 hook 차단이 있는 구성마다 상위 사유를 표로 쓴다. 차단이 하나도 없으면 쓰지 않는다.
func (s Summary) writeHookDenials(w io.Writer) {
	found := false
	for _, c := range s.Configs {
		if len(c.HookDeniedBy) > 0 {
			found = true
			break
		}
	}
	if !found {
		return
	}
	fmt.Fprintf(w, "## 구성별 hook 차단 사유(상위 %d개)\n\n", HookDenialTopN)
	fmt.Fprintln(w, "| 구성 | 도구:사유 | 횟수 | 비율 |")
	fmt.Fprintln(w, "| --- | --- | ---: | ---: |")
	for _, c := range s.Configs {
		all := c.TopHookDenials(0)
		total := 0
		for _, d := range all {
			total += d.Count
		}
		for i, d := range all {
			if i == HookDenialTopN {
				rest := 0
				for _, d := range all[i:] {
					rest += d.Count
				}
				fmt.Fprintf(w, "| %s | 그 밖의 사유 %d개 | %d | %s |\n", c.Config, len(all)-i, rest, percent(rest, total))
				break
			}
			fmt.Fprintf(w, "| %s | %s | %d | %s |\n", c.Config, d.Reason, d.Count, percent(d.Count, total))
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "사유는 hook 이벤트에 남은 도구 이름과 사유 코드입니다. 명령 원문·경로는 기록하지 않습니다.")
	fmt.Fprintln(w)
}

// percent는 n/total을 소수 첫째 자리까지의 백분율로 쓴다(0.4%가 0%로 보이지 않게).
func percent(n, total int) string {
	if total <= 0 {
		return "-"
	}
	return fmt.Sprintf("%.1f%%", float64(n)*100/float64(total))
}

func fmtDuration(sec float64) string {
	if sec >= 60 {
		return fmt.Sprintf("%.1fm", sec/60)
	}
	return fmt.Sprintf("%.0fs", sec)
}
