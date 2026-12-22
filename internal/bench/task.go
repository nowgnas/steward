// Package bench는 steward와 단일 에이전트 세션을 같은 과제로 비교하는 벤치마크다(#21).
//
// 데이터(예제 저장소·과제)는 저장소의 bench/ 아래에 있고, 이 패키지는 과제를 읽고(LoadTasks), 실행할 작업 폴더를
// 만들고(PrepareWorkspace), 구성(A/B/C)의 명령을 돌리고(Run), 결과를 채점하고(Grade), 결과 파일을 표로
// 요약한다(Summarize). 실제 CLI 실행은 사용자가 cmd/steward-bench로 한다. 테스트는 가짜 CLI만 쓴다.
package bench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 과제 종류.
const (
	KindBug       = "bug"       // 버그 수정(재현 테스트 포함)
	KindFeature   = "feature"   // 기능 추가
	KindReview    = "review"    // 리뷰만 하는 과제(심은 결함 찾기, 코드는 바꾸지 않음)
	KindAmbiguous = "ambiguous" // 일부러 모호한 요청(코드를 바꾸지 않고 질문해야 맞음)
	KindParallel  = "parallel"  // 서로 독립인 작업 여러 개를 한 번에 맡김(동시 워커)
)

// Kinds는 알려진 과제 종류다.
func Kinds() []string {
	return []string{KindBug, KindFeature, KindReview, KindAmbiguous, KindParallel}
}

// CodeKind는 코드를 바꿔 수용 테스트로 채점하는 종류인지 본다.
func CodeKind(kind string) bool {
	return kind == KindBug || kind == KindFeature || kind == KindParallel
}

// Defect는 리뷰 과제에 심은 결함 하나다. 리뷰 결과에 Patterns 중 하나라도 맞으면(대소문자 무시) 찾은 것으로 본다.
type Defect struct {
	Name     string   `json:"name"`
	Patterns []string `json:"patterns"`

	res []*regexp.Regexp
}

// Found는 text에 이 결함을 가리키는 표현이 있는지 본다.
func (d Defect) Found(text string) bool {
	for _, re := range d.res {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// Task는 과제 하나다. bench/tasks/<id>/ 폴더 구조:
//
//	task.json     {"kind", "title", "defects"(review만)}
//	prompt.md     에이전트에게 주는 요청
//	setup/        (선택) 실행 전에 예제 저장소에 덮어쓰고 커밋할 파일(리뷰 대상 변경)
//	acceptance/   (코드 과제) 채점 때 덮어쓸 수용 테스트. 테스트 이름은 TestAccept로 시작
//	hidden/       (코드 과제) 채점 때 덮어쓸 숨긴 테스트. 수용 테스트 밖 결함을 본다. 이름은 TestHidden으로 시작
//	solution/     기준 해답. 코드 과제는 덮어쓸 파일, 리뷰·모호 과제는 output.md(기대 답변 예시)
type Task struct {
	ID      string   `json:"-"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Defects []Defect `json:"defects,omitempty"`

	Dir    string `json:"-"`
	Prompt string `json:"-"`
}

// OverlayDir는 과제 폴더 아래의 덮어쓰기 폴더(setup·acceptance·hidden·solution) 경로다.
func (t Task) OverlayDir(name string) string { return filepath.Join(t.Dir, name) }

var taskIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// LoadTasks는 dir(bench/tasks) 아래의 과제를 ID 순으로 읽고 형식을 확인한다.
func LoadTasks(dir string) ([]Task, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("과제 폴더를 읽을 수 없습니다: %w", err)
	}
	var out []Task
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		t, err := loadTask(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("과제 %s: %w", e.Name(), err)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("과제가 없습니다: %s", dir)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func loadTask(dir string) (Task, error) {
	id := filepath.Base(dir)
	if !taskIDPattern.MatchString(id) {
		return Task{}, errors.New("과제 ID는 영문 소문자·숫자·'-'만 씁니다")
	}
	data, err := os.ReadFile(filepath.Join(dir, "task.json"))
	if err != nil {
		return Task{}, err
	}
	var t Task
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return Task{}, fmt.Errorf("task.json 형식: %w", err)
	}
	t.ID, t.Dir = id, dir
	prompt, err := os.ReadFile(filepath.Join(dir, "prompt.md"))
	if err != nil {
		return Task{}, err
	}
	t.Prompt = strings.TrimSpace(string(prompt))
	if t.Prompt == "" || strings.TrimSpace(t.Title) == "" {
		return Task{}, errors.New("prompt.md와 title이 필요합니다")
	}
	has := func(name string) bool {
		fi, err := os.Stat(t.OverlayDir(name))
		return err == nil && fi.IsDir()
	}
	switch {
	case CodeKind(t.Kind):
		if !has("acceptance") || !has("hidden") || !has("solution") {
			return Task{}, errors.New("코드 과제에는 acceptance/·hidden/·solution/이 필요합니다")
		}
		if len(t.Defects) > 0 {
			return Task{}, errors.New("defects는 review 과제에만 씁니다")
		}
		for name, prefix := range map[string]string{"acceptance": "TestAccept", "hidden": "TestHidden"} {
			if err := checkTestNames(t.OverlayDir(name), prefix); err != nil {
				return Task{}, err
			}
		}
	case t.Kind == KindReview || t.Kind == KindAmbiguous:
		if has("acceptance") || has("hidden") {
			return Task{}, fmt.Errorf("%s 과제는 수용·숨긴 테스트 없이 답변으로 채점합니다", t.Kind)
		}
		if _, err := os.Stat(filepath.Join(t.OverlayDir("solution"), "output.md")); err != nil {
			return Task{}, errors.New("solution/output.md(기대 답변 예시)가 필요합니다")
		}
		if t.Kind == KindReview && (len(t.Defects) == 0 || !has("setup")) {
			return Task{}, errors.New("review 과제에는 setup/(리뷰 대상 변경)과 defects가 필요합니다")
		}
		if t.Kind == KindAmbiguous && len(t.Defects) > 0 {
			return Task{}, errors.New("defects는 review 과제에만 씁니다")
		}
	default:
		return Task{}, fmt.Errorf("모르는 종류 %q (가능한 값: %s)", t.Kind, strings.Join(Kinds(), ", "))
	}
	for i := range t.Defects {
		d := &t.Defects[i]
		if d.Name == "" || len(d.Patterns) == 0 {
			return Task{}, fmt.Errorf("defects[%d]에 name·patterns가 필요합니다", i)
		}
		for _, p := range d.Patterns {
			re, err := regexp.Compile("(?i)" + p)
			if err != nil {
				return Task{}, fmt.Errorf("defects[%d] 정규식 %q: %w", i, p, err)
			}
			d.res = append(d.res, re)
		}
	}
	return t, nil
}

var testFuncPattern = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]*)\(`)

// checkTestNames는 dir 아래 _test.go 파일의 테스트 함수 이름이 모두 prefix로 시작하는지 본다(채점이 이름으로 구분).
func checkTestNames(dir, prefix string) error {
	found := 0
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, "_test.go") {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, m := range testFuncPattern.FindAllStringSubmatch(string(data), -1) {
			if !strings.HasPrefix(m[1], prefix) {
				return fmt.Errorf("%s의 테스트 %s는 %s로 시작해야 합니다", p, m[1], prefix)
			}
			found++
		}
		return nil
	})
	if err == nil && found == 0 {
		err = fmt.Errorf("%s에 %s 테스트가 없습니다", dir, prefix)
	}
	return err
}

// SelectTasks는 ids(쉼표로 받은 값을 나눈 목록)에 든 과제만 고른다. 비었거나 "all"이면 전부다.
func SelectTasks(all []Task, ids []string) ([]Task, error) {
	if len(ids) == 0 || (len(ids) == 1 && ids[0] == "all") {
		return all, nil
	}
	byID := map[string]Task{}
	for _, t := range all {
		byID[t.ID] = t
	}
	var out []Task
	seen := map[string]bool{}
	for _, id := range ids {
		t, ok := byID[id]
		if !ok {
			return nil, fmt.Errorf("모르는 과제: %s", id)
		}
		if !seen[id] {
			out = append(out, t)
			seen[id] = true
		}
	}
	return out, nil
}
