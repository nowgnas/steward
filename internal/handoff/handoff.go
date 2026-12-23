// Package handoff는 관리 세션 인계 메모(notes/_session/handoff.md)에서 최신 결정과 어긋난 계획,
// 오래된 승인·요청, 작성자 충돌을 찾는다. 메모를 고치지 않고, 메모 본문을 출력하지 않는다
// (찾은 항목은 번호·slug·줄 번호로만 가리킨다).
package handoff

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// 심각도. conflict는 다음 세션이 잘못된 지시를 따를 수 있는 모순이라 status Attention에 올린다.
const (
	SeverityConflict = "conflict"
	SeverityWarn     = "warn"
)

// 찾은 문제의 종류.
const (
	KindSupersededRef    = "superseded_ref"    // 대체된 결정을 근거로 한 요청·질문·할 일
	KindDuplicateSlug    = "duplicate_slug"    // 같은 slug의 진행 중 요청이 둘 이상
	KindMultipleWriters  = "multiple_writers"  // 최근 활동한 관리 세션이 둘 이상(작성자는 하나여야 함)
	KindNoHeader         = "no_header"         // 갱신 시각 머리글이 없거나 읽을 수 없음
	KindStale            = "stale"             // 갱신 시각이 오래됨
	KindOldQuestion      = "old_question"      // 오래된 승인 대기·질문
	KindMissingWorker    = "missing_worker"    // 진행 중 요청의 slug에 워커 기록이 없음
	KindDoneWorker       = "done_worker"       // 진행 중 요청의 워커가 이미 완료
	KindUnknownDecision  = "unknown_decision"  // 없는 결정 번호를 근거로 듦
	KindDuplicateID      = "duplicate_id"      // 같은 항목 번호가 둘 이상
	KindSupersedeMissing = "supersede_missing" // 대체한다는 결정이 메모에 없음(이력 삭제는 괜찮지만 알림)
	KindUnreadable       = "unreadable"        // 메모를 끝까지 읽지 못함(너무 긴 줄 등), 뒤 항목은 검사하지 못함
	KindWriterInactive   = "writer_inactive"   // 머리글의 작성 세션이 최근 활동한 관리 세션에 없음(이어받았으면 작성을 바꿈)
)

// 판단 기준(변수: 테스트에서 바꿈).
var (
	StaleAfter       = 24 * time.Hour
	OldQuestionAfter = 7 * 24 * time.Hour
	// ManagerWindow 안에 활동한 관리 세션이 둘 이상이면 작성자 충돌로 본다(status의 관리 세션 표시 기준과 같음).
	ManagerWindow = 30 * time.Minute
)

// FileName은 상태 폴더 notes/ 아래 인계 메모의 상대 경로다.
const FileName = "_session/handoff.md"

// Path는 상태 폴더 stateDir의 인계 메모 경로다.
func Path(stateDir string) string {
	return filepath.Join(config.NotesDir(stateDir), filepath.FromSlash(FileName))
}

// Finding은 찾은 문제 하나다. Message에는 메모 본문을 넣지 않는다.
type Finding struct {
	Kind     string `json:"kind"`
	Severity string `json:"severity"`
	// Item은 항목 번호(R1·D2·Q3) 또는 "line N"이다.
	Item    string `json:"item,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// Report는 인계 메모 검사 결과다.
type Report struct {
	Path      string     `json:"path"`
	Exists    bool       `json:"exists"`
	UpdatedAt *time.Time `json:"updatedAt,omitempty"`
	Writer    string     `json:"writer,omitempty"`
	Findings  []Finding  `json:"findings"`
}

// Conflicts는 conflict 심각도 항목 수다.
func (r Report) Conflicts() int {
	n := 0
	for _, f := range r.Findings {
		if f.Severity == SeverityConflict {
			n++
		}
	}
	return n
}

// 인계 메모 템플릿의 구역.
const (
	sectionRequests   = "requests"
	sectionDecisions  = "decisions"
	sectionQuestions  = "questions"
	sectionNext       = "next"
	sectionUnverified = "unverified"
	sectionOther      = "other"
)

func sectionOf(title string) string {
	t := strings.TrimSpace(title)
	switch {
	case strings.HasPrefix(t, "진행 중 요청"):
		return sectionRequests
	case strings.HasPrefix(t, "결정"):
		return sectionDecisions
	case strings.HasPrefix(t, "사용자에게 물을") || strings.HasPrefix(t, "승인 대기"):
		return sectionQuestions
	case strings.HasPrefix(t, "새 세션의 첫 할 일"):
		return sectionNext
	case strings.HasPrefix(t, "미검증"):
		return sectionUnverified
	}
	return sectionOther
}

var (
	headerRe    = regexp.MustCompile(`갱신:\s*(\d{4}-\d{2}-\d{2} \d{2}:\d{2})\s*KST`)
	writerRe    = regexp.MustCompile(`작성:\s*([A-Za-z0-9._-]{1,64})`)
	idRe        = regexp.MustCompile(`^-\s*\[([RDQ]\d{1,4})\]`)
	supersedeRe = regexp.MustCompile(`대체:\s*((?:D\d{1,4}\s*(?:,\s*)?)+)`)
	// basisRe는 항목이 따르는 결정(근거:)이다. 본문의 다른 D번호(이전 결정 언급, 모델 이름 등)는 근거로 보지 않는다.
	basisRe = regexp.MustCompile(`근거:\s*((?:D\d{1,4}\s*(?:,\s*)?)+)`)
	// askedRe는 승인 대기·질문의 요청일이다. 본문의 다른 날짜는 보지 않는다.
	askedRe    = regexp.MustCompile(`요청일:?\s*(\d{4}-\d{2}-\d{2})`)
	decisionRe = regexp.MustCompile(`\bD\d{1,4}\b`)
	slugRe     = regexp.MustCompile(`slug:\s*([a-z0-9][a-z0-9-]{0,62})`)
)

var kst = time.FixedZone("KST", 9*60*60)

type item struct {
	id      string
	section string
	line    int
	text    string
}

func (it item) label() string {
	if it.id != "" {
		return it.id
	}
	return fmt.Sprintf("line %d", it.line)
}

// Check는 인계 메모 본문을 검사한다. workers는 워커 기록, managers는 관리 세션 기록이다(비면 그 검사는 건너뜀).
func Check(text string, now time.Time, workers []state.Worker, managers []state.Session) Report {
	var r Report
	var items []item
	section := sectionOther
	header := false
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "# ") && !header:
			header = true
			if m := headerRe.FindStringSubmatch(line); m != nil {
				if t, err := time.ParseInLocation("2006-01-02 15:04", m[1], kst); err == nil {
					r.UpdatedAt = &t
				}
			}
			if m := writerRe.FindStringSubmatch(line); m != nil {
				r.Writer = m[1]
			}
		case strings.HasPrefix(line, "## "):
			section = sectionOf(strings.TrimPrefix(line, "## "))
		case strings.HasPrefix(line, "- "):
			it := item{section: section, line: n, text: line}
			if m := idRe.FindStringSubmatch(line); m != nil {
				it.id = m[1]
			}
			items = append(items, it)
		}
	}
	unreadable := sc.Err()
	add := func(kind, sev string, it *item, msg string) {
		f := Finding{Kind: kind, Severity: sev, Message: msg}
		if it != nil {
			f.Item, f.Line = it.label(), it.line
		}
		r.Findings = append(r.Findings, f)
	}

	if unreadable != nil {
		add(KindUnreadable, SeverityWarn, nil, fmt.Sprintf("could not read the whole handoff (%v); items after line %d were not checked", unreadable, lastLine(items)))
	}
	switch {
	case r.UpdatedAt == nil:
		add(KindNoHeader, SeverityWarn, nil, "no readable header '# 관리 세션 인계 (갱신: YYYY-MM-DD HH:MM KST)'; cannot tell how old the handoff is")
	case now.Sub(*r.UpdatedAt) > StaleAfter:
		add(KindStale, SeverityWarn, nil, fmt.Sprintf("handoff last updated %s KST (over %s ago); say so when resuming and re-check pending items",
			r.UpdatedAt.In(kst).Format("2006-01-02 15:04"), formatAge(StaleAfter)))
	}

	// 결정 번호와 대체 관계.
	decisions := map[string]*item{}
	seenID := map[string]bool{}
	superseded := map[string]string{} // 대체된 결정 → 대체한 결정
	for i := range items {
		it := &items[i]
		if it.id != "" {
			if seenID[it.id] {
				add(KindDuplicateID, SeverityWarn, it, fmt.Sprintf("item number %s is used more than once; give each item its own number", it.id))
			}
			seenID[it.id] = true
		}
		if it.section != sectionDecisions || !strings.HasPrefix(it.id, "D") {
			continue
		}
		decisions[it.id] = it
		if m := supersedeRe.FindStringSubmatch(it.text); m != nil {
			for _, old := range decisionRe.FindAllString(m[1], -1) {
				if old != it.id {
					superseded[old] = it.id
				}
			}
		}
	}
	for _, old := range sortedKeys(superseded) {
		if _, ok := decisions[old]; !ok {
			it := decisions[superseded[old]]
			add(KindSupersedeMissing, SeverityWarn, it, fmt.Sprintf("%s replaces %s, which is no longer in the handoff (fine if removed on purpose)", it.id, old))
		}
	}
	// latest는 대체를 따라가 최신 결정을 찾는다(순환은 끊는다).
	latest := func(d string) string {
		seen := map[string]bool{}
		for {
			next, ok := superseded[d]
			if !ok || seen[next] {
				return d
			}
			seen[d] = true
			d = next
		}
	}

	slugs := map[string][]*item{}
	for i := range items {
		it := &items[i]
		switch it.section {
		case sectionRequests, sectionQuestions, sectionNext, sectionUnverified:
		default:
			continue
		}
		var basis []string
		for _, m := range basisRe.FindAllStringSubmatch(it.text, -1) {
			basis = append(basis, decisionRe.FindAllString(m[1], -1)...)
		}
		for _, d := range uniq(basis) {
			if _, ok := decisions[d]; !ok {
				if _, replaced := superseded[d]; !replaced {
					add(KindUnknownDecision, SeverityWarn, it, fmt.Sprintf("%s refers to decision %s, which is not in the decisions section", it.label(), d))
					continue
				}
			}
			if cur := latest(d); cur != d {
				add(KindSupersededRef, SeverityConflict, it, fmt.Sprintf("%s still follows %s, which %s replaced; update or remove %s so the next session does not act on the old decision",
					it.label(), d, cur, it.label()))
			}
		}
		if it.section == sectionQuestions {
			if m := askedRe.FindStringSubmatch(it.text); m != nil {
				if t, err := time.ParseInLocation("2006-01-02", m[1], kst); err == nil && now.Sub(t) > OldQuestionAfter {
					add(KindOldQuestion, SeverityWarn, it, fmt.Sprintf("%s has been pending since %s; ask again instead of resuming it", it.label(), m[1]))
				}
			}
		}
		if it.section == sectionRequests {
			if m := slugRe.FindStringSubmatch(it.text); m != nil {
				slugs[m[1]] = append(slugs[m[1]], it)
			}
		}
	}

	byslug := map[string]state.Worker{}
	for _, w := range workers {
		byslug[w.Slug] = w
	}
	for _, slug := range sortedKeys(slugs) {
		list := slugs[slug]
		if len(list) > 1 {
			labels := make([]string, len(list))
			for i, it := range list {
				labels[i] = it.label()
			}
			add(KindDuplicateSlug, SeverityConflict, list[1], fmt.Sprintf("slug %s appears in more than one open request (%s); keep one line with the latest state",
				slug, strings.Join(labels, ", ")))
		}
		if workers == nil {
			continue
		}
		w, ok := byslug[slug]
		switch {
		case !ok:
			add(KindMissingWorker, SeverityWarn, list[0], fmt.Sprintf("%s names slug %s, but there is no worker record; check before resuming it", list[0].label(), slug))
		case w.Status == "done":
			add(KindDoneWorker, SeverityWarn, list[0], fmt.Sprintf("%s names slug %s, whose worker is done; remove the request if it is finished", list[0].label(), slug))
		}
	}

	var active []string
	for _, m := range managers {
		if m.Role == "manager" && now.Sub(m.LastSeen) <= ManagerWindow {
			active = append(active, shortID(m.ID))
		}
	}
	if r.Writer != "" && len(managers) > 0 && !writerActive(managers, r.Writer, now) {
		add(KindWriterInactive, SeverityWarn, nil, fmt.Sprintf("the handoff was written by session %s, which has not been active in the last %s; if this session takes it over, set 작성: to this session",
			r.Writer, formatAge(ManagerWindow)))
	}
	if len(active) > 1 {
		sort.Strings(active)
		add(KindMultipleWriters, SeverityConflict, nil, fmt.Sprintf("%d manager sessions were active in the last %s (%s); only one may write the handoff, close the others",
			len(active), formatAge(ManagerWindow), strings.Join(active, ", ")))
	}
	if r.Findings == nil {
		r.Findings = []Finding{}
	}
	return r
}

// Load는 상태 폴더의 인계 메모를 읽어 검사한다. 메모가 없으면 Exists가 거짓인 빈 결과다.
func Load(stateDir string, now time.Time, workers []state.Worker, managers []state.Session) (Report, error) {
	p := Path(stateDir)
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return Report{Path: p, Findings: []Finding{}}, nil
	}
	if err != nil {
		return Report{Path: p, Findings: []Finding{}}, err
	}
	if !info.Mode().IsRegular() {
		return Report{Path: p, Findings: []Finding{}}, fmt.Errorf("인계 메모가 일반 파일이 아닙니다: %s", p)
	}
	if info.Size() > 1<<20 {
		return Report{Path: p, Findings: []Finding{}}, fmt.Errorf("인계 메모가 너무 큽니다(%d바이트): %s", info.Size(), p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return Report{Path: p, Findings: []Finding{}}, err
	}
	r := Check(string(b), now, workers, managers)
	r.Path, r.Exists = p, true
	return r, nil
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func formatAge(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int(d/time.Hour))
	}
	return fmt.Sprintf("%dm", int(d/time.Minute))
}

func uniq(list []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// writerActive는 작성 표시(writer, 세션 id 앞부분)가 최근 활동한 관리 세션 중 하나와 맞는지 본다.
func writerActive(managers []state.Session, writer string, now time.Time) bool {
	for _, m := range managers {
		if m.Role == "manager" && now.Sub(m.LastSeen) <= ManagerWindow && strings.HasPrefix(m.ID, writer) {
			return true
		}
	}
	return false
}

func lastLine(items []item) int {
	if len(items) == 0 {
		return 0
	}
	return items[len(items)-1].line
}
