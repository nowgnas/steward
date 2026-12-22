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
	Questions     int     `json:"questions"`
	MustFix       int     `json:"mustFix"`
	Rework        int     `json:"rework"`
	HiddenDefects int     `json:"hiddenDefects"`
	TimedOut      int     `json:"timedOut"`
	Errors        int     `json:"errors"`
}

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
			cs.HookDenied += r.HookDenied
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

func fmtDuration(sec float64) string {
	if sec >= 60 {
		return fmt.Sprintf("%.1fm", sec/60)
	}
	return fmt.Sprintf("%.0fs", sec)
}
