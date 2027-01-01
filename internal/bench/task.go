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

// Source는 replay 과제(#45)의 시작점과 기준 해답이다. 예제 저장소 대신 실제 저장소의 지난 작업(머지된 PR 하나)을
// 다시 풀게 한다. 작업 폴더는 Base 커밋의 파일만 받는다(이력 없음). 기준 해답은 Base..Solution 변경이다.
//
//	repo          "self"(과제 폴더가 든 저장소, 보통 steward) 또는 로컬 저장소의 절대 경로(~ 허용). 네트워크는 쓰지 않는다
//	base          시작점 커밋(PR의 부모, 전체 SHA)
//	solution      기준 해답 커밋(PR 머지 결과, 전체 SHA)
//	acceptance    채점 때 Solution 시점 내용으로 덮어쓸 테스트 파일(저장소 루트 기준 경로, _test.go).
//	              과제 폴더에 acceptance/(동작만 보는 수용 테스트)를 두면 비우고, 그 폴더를 덮어쓴다
//	acceptTests   수용 테스트로 볼 테스트 함수 이름(PR이 더한 테스트나 acceptance/의 TestAccept…). 모두 통과해야 통과
//	testPackages  채점 때 go test에 넘길 패키지(기본 ./...). 오래 걸리거나 환경을 타는 패키지를 뺄 때 쓴다
type Source struct {
	Repo         string   `json:"repo"`
	Base         string   `json:"base"`
	Solution     string   `json:"solution"`
	Acceptance   []string `json:"acceptance"`
	AcceptTests  []string `json:"acceptTests"`
	TestPackages []string `json:"testPackages,omitempty"`

	repoPath string
}

// RepoPath는 Repo를 푼 로컬 저장소 경로다.
func (s *Source) RepoPath() string { return s.repoPath }

var (
	shaPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
	testNamePattern = regexp.MustCompile(`^Test[A-Za-z0-9_]*$`)
)

// checkSource는 replay 과제의 source 형식을 확인하고 저장소 경로를 푼다. tasksDir는 "self"를 풀 때 쓴다.
// acceptanceDir는 과제 폴더에 acceptance/가 있는지다. 있으면 source.acceptance 대신 그 폴더로 채점한다.
func checkSource(s *Source, tasksDir string, acceptanceDir bool) error {
	if !shaPattern.MatchString(s.Base) || !shaPattern.MatchString(s.Solution) {
		return errors.New("source.base·source.solution은 40자리 커밋 SHA여야 합니다")
	}
	switch {
	case len(s.AcceptTests) == 0:
		return errors.New("source.acceptTests가 필요합니다")
	case acceptanceDir && len(s.Acceptance) > 0:
		return errors.New("acceptance/를 둔 replay 과제는 source.acceptance를 비웁니다(둘 중 하나로 채점)")
	case !acceptanceDir && len(s.Acceptance) == 0:
		return errors.New("source.acceptance나 과제 폴더의 acceptance/가 필요합니다")
	}
	for _, p := range s.Acceptance {
		if !cleanRelPath(p) || !strings.HasSuffix(p, "_test.go") {
			return fmt.Errorf("source.acceptance %q는 저장소 루트 기준 _test.go 경로여야 합니다", p)
		}
	}
	for _, n := range s.AcceptTests {
		if !testNamePattern.MatchString(n) {
			return fmt.Errorf("source.acceptTests %q는 테스트 함수 이름이어야 합니다", n)
		}
	}
	for _, p := range s.TestPackages {
		rel, ok := strings.CutPrefix(p, "./")
		if p != "./..." && (!ok || !cleanRelPath(strings.TrimSuffix(rel, "/..."))) {
			return fmt.Errorf("source.testPackages %q는 ./로 시작하는 패키지 경로여야 합니다", p)
		}
	}
	switch {
	case s.Repo == "self":
		out, err := git(tasksDir, "rev-parse", "--show-toplevel")
		if err != nil {
			// 저장소 밖 --tasks-dir에 둔 과제가 흔히 겪는 경우라, git 출력보다 고칠 방법을 먼저 보인다.
			return fmt.Errorf(`source.repo "self"는 과제 폴더 %s가 든 git 저장소를 가리키는데, 이 폴더는 git 저장소 안에 있지 않습니다. `+
				`저장소 밖 과제 폴더(--tasks-dir)라면 source.repo에 로컬 저장소의 절대 경로를 적으세요 (%v)`, tasksDir, err)
		}
		s.repoPath = strings.TrimSpace(out)
	case strings.HasPrefix(s.Repo, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		s.repoPath = filepath.Join(home, s.Repo[2:])
	case filepath.IsAbs(s.Repo):
		s.repoPath = filepath.Clean(s.Repo)
	default:
		return errors.New(`source.repo는 "self"나 로컬 저장소의 절대 경로여야 합니다(URL은 받지 않음, 미리 클론해 두세요)`)
	}
	return nil
}

// cleanRelPath는 p가 "..", 절대 경로, 역슬래시 없이 정리된 상대 경로인지 본다.
func cleanRelPath(p string) bool {
	if p == "" || filepath.IsAbs(p) || strings.Contains(p, `\`) || filepath.Clean(p) != p {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "." || part == "" {
			return false
		}
	}
	return true
}

// Task는 과제 하나다. bench/tasks/<id>/ 폴더 구조:
//
//	task.json     {"kind", "title", "defects"(review만)}
//	prompt.md     에이전트에게 주는 요청
//	setup/        (선택) 실행 전에 예제 저장소에 덮어쓰고 커밋할 파일(리뷰 대상 변경)
//	acceptance/   (코드 과제) 채점 때 덮어쓸 수용 테스트. 테스트 이름은 TestAccept로 시작
//	hidden/       (코드 과제) 채점 때 덮어쓸 숨긴 테스트. 수용 테스트 밖 결함을 본다. 이름은 TestHidden으로 시작
//	solution/     기준 해답. 코드 과제는 덮어쓸 파일, 리뷰·모호 과제는 output.md(기대 답변 예시)
//
// replay 과제(task.json에 source)는 예제 저장소 대신 source의 저장소·커밋에서 시작하고, solution/ 폴더 없이
// source가 가리키는 커밋에서 기준 해답을 꺼낸다. 수용 테스트도 보통 그 커밋에서 꺼내지만(source.acceptance),
// PR 테스트가 구현 세부에 묶여 있으면 acceptance/에 동작만 보는 테스트를 두고 그것으로 채점한다. hidden/은 선택이다.
type Task struct {
	ID      string   `json:"-"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Defects []Defect `json:"defects,omitempty"`
	Source  *Source  `json:"source,omitempty"`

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
	case t.Source != nil:
		if t.Kind != KindBug && t.Kind != KindFeature {
			return Task{}, errors.New("source(replay 과제)는 bug·feature 과제에만 씁니다")
		}
		if has("solution") || has("setup") || len(t.Defects) > 0 {
			return Task{}, errors.New("replay 과제는 solution/·setup/·defects 없이 source로 채점합니다")
		}
		var accept map[string]bool
		if has("acceptance") {
			if accept, err = testNames(t.OverlayDir("acceptance"), "TestAccept"); err != nil {
				return Task{}, err
			}
		}
		if has("hidden") {
			if err := checkTestNames(t.OverlayDir("hidden"), "TestHidden"); err != nil {
				return Task{}, err
			}
		}
		if err := checkSource(t.Source, filepath.Dir(dir), has("acceptance")); err != nil {
			return Task{}, err
		}
		// acceptance/로 채점하면 PR 테스트는 덮어쓰지 않아 돌지 않는다. 그 이름이 acceptTests에 있으면 기준 해답
		// 검사는 통과해도 에이전트는 늘 떨어지므로, acceptTests가 모두 acceptance/의 테스트인지 로드 때 본다.
		if accept != nil {
			for _, n := range t.Source.AcceptTests {
				if !accept[n] {
					return Task{}, fmt.Errorf("source.acceptTests %q가 acceptance/의 테스트에 없습니다(acceptance/로 채점하면 그 안의 TestAccept… 이름만 적습니다)", n)
				}
			}
		}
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
	_, err := testNames(dir, prefix)
	return err
}

// testNames는 checkTestNames와 같은 검사를 하고, 찾은 테스트 함수 이름을 돌려준다.
func testNames(dir, prefix string) (map[string]bool, error) {
	names := map[string]bool{}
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
			names[m[1]] = true
			found++
		}
		return nil
	})
	if err == nil && found == 0 {
		err = fmt.Errorf("%s에 %s 테스트가 없습니다", dir, prefix)
	}
	if err != nil {
		return nil, err
	}
	return names, nil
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
