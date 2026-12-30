// Package transcript는 로컬 대화 로그(Claude Code transcript·Codex rollout)의 사용자 발화를 결정론적 패턴으로
// 재지시(redo)·불수용(reject)·오작업(wrong) 보조 신호로 분류한다(retro의 transcript 등급).
//
// 돌려주는 값은 카테고리와 개수뿐이다. 대화 원문·로컬 경로·세션 ID·작업 slug·비밀값은 결과에 넣지 않고, 발화는 한 줄씩
// 읽어 마스킹·분류한 뒤 바로 버린다. 세션의 작업 폴더(cwd)가 retro.allowedRepos의 github.com 저장소로 확인될 때만 세고,
// 확인하지 못한 세션(cwd 없음·없는 폴더·git 저장소 아님·origin 없음·다른 host·허용 목록 밖)은 모두 뺀다(fail-closed).
// internal/session(본문을 읽지 않는 계약)과 달리 본문을 읽으므로 따로 둔다.
package transcript

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/repoid"
	"github.com/nowgnas/steward/internal/retro"
	"github.com/nowgnas/steward/internal/safegit"
)

// MaxLineBytes는 한 줄의 최대 크기다. 넘는 줄은 메모리에 모으지 않고 건너뛴다.
const MaxLineBytes = 4 << 20

// maxCwds는 한 세션에서 받는 서로 다른 cwd 수다. 넘으면 그 세션을 뺀다.
const maxCwds = 16

// resolveTimeout은 cwd 하나의 저장소를 확인하는 데 쓰는 최대 시간이다.
const resolveTimeout = 10 * time.Second

// Resolver는 cwd의 정규화 저장소 식별자(`host/owner/repo`)를 돌려준다. 확인하지 못하면 오류다.
type Resolver func(ctx context.Context, cwd string) (string, error)

// Options는 Scan의 입력이다.
type Options struct {
	// Roots는 CLI(config.CLIClaude·config.CLICodex)별 세션 기록 루트다. 빈 값이나 없는 루트는 건너뛴다.
	Roots map[string]string
	// AllowedRepos는 귀속을 허용할 저장소 식별자다(retro.allowedRepos). 비면 모든 세션을 뺀다.
	AllowedRepos []string
	// From·To는 사용자 발화 타임스탬프의 기간 [From, To)다.
	From, To time.Time
	// Resolve가 nil이면 safegit으로 git을 실행하는 DefaultResolver를 쓴다.
	Resolve Resolver
}

// Scan은 루트 아래 *.jsonl 세션 기록을 읽어 허용 저장소로 귀속된 세션의 사용자 발화를 분류한다. 읽지 못하거나
// 루트 밖을 가리키거나 심볼릭 링크인 파일은 건너뛴다. 비대화형 워커 세션(Codex exec·Claude Code SDK)은 사람이 쓴
// 대화가 아니라 세지 않는다. AllowedRepos가 비면 세션 파일을 열지 않고 빈 집계다. ctx가 끝나면 오류다(부분 집계를
// 돌려주지 않음).
func Scan(ctx context.Context, opts Options) (retro.TranscriptSummary, error) {
	sum := retro.NewTranscriptSummary()
	sum.ByRepo = map[string]retro.TranscriptCounts{}
	if len(opts.AllowedRepos) == 0 {
		return sum, ctx.Err()
	}
	allowed := make([]string, 0, len(opts.AllowedRepos))
	for _, r := range opts.AllowedRepos {
		allowed = append(allowed, repoid.Canonical(r))
	}
	resolve := opts.Resolve
	if resolve == nil {
		resolve = DefaultResolver
	}
	cache := map[string]string{} // cwd → 허용 저장소(귀속 못 하면 "")
	repoOf := func(cwd string) string {
		if repo, ok := cache[cwd]; ok {
			return repo
		}
		repo := ""
		if filepath.IsAbs(cwd) {
			rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
			id, err := resolve(rctx, cwd)
			cancel()
			id = repoid.Canonical(id)
			if err == nil && repoid.IsGitHub(id) && slices.Contains(allowed, id) {
				repo = id
			}
		}
		cache[cwd] = repo
		return repo
	}
	for _, cli := range []string{config.CLIClaude, config.CLICodex} {
		root := opts.Roots[cli]
		if root == "" {
			continue
		}
		err := walk(ctx, root, opts.From, func(path string, walked fs.FileInfo) error {
			s, err := readSession(ctx, path, walked, cli, opts.From, opts.To)
			if err != nil {
				return err
			}
			if s.headless || s.counts.Messages == 0 {
				return nil
			}
			sum.SessionsScanned++
			repo := ""
			if !s.tooManyCwds && len(s.cwds) > 0 {
				repo = sessionRepo(s.cwds, repoOf)
			}
			if repo == "" {
				sum.SessionsExcluded++
				return nil
			}
			sum.SessionsMatched++
			sum.Messages += s.counts.Messages
			addKinds(&sum.Kinds, s.counts.Kinds)
			for k, v := range s.counts.ByCategory {
				sum.ByCategory[k] += v
			}
			c := sum.ByRepo[repo]
			if c.ByCategory == nil {
				c.ByCategory = map[string]int{}
			}
			c.Sessions++
			c.Messages += s.counts.Messages
			addKinds(&c.Kinds, s.counts.Kinds)
			for k, v := range s.counts.ByCategory {
				c.ByCategory[k] += v
			}
			sum.ByRepo[repo] = c
			return nil
		})
		if err != nil {
			return retro.NewTranscriptSummary(), err
		}
	}
	return sum, nil
}

// sessionRepo는 세션의 모든 cwd가 같은 허용 저장소로 귀속될 때만 그 저장소다. 하나라도 귀속하지 못하거나 서로 다르면 ""다.
func sessionRepo(cwds []string, repoOf func(string) string) string {
	repo := ""
	for _, cwd := range cwds {
		r := repoOf(cwd)
		if r == "" || (repo != "" && r != repo) {
			return ""
		}
		repo = r
	}
	return repo
}

func addKinds(dst *retro.KindCounts, src retro.KindCounts) {
	dst.Redo += src.Redo
	dst.Reject += src.Reject
	dst.Wrong += src.Wrong
}

// walk는 root(심볼릭 링크를 푼 실제 경로) 아래 *.jsonl 일반 파일과 그 시점의 lstat 정보를 fn에 넘긴다. 심볼릭
// 링크(파일·폴더)는 따라가지 않고, 실제 경로가 루트 밖이면 건너뛴다. 수정 시각이 from보다 앞선 파일은 기간 안 기록이
// 없으므로 읽지 않는다. fn이 오류를 돌려주면 멈추고 그 오류다.
func walk(ctx context.Context, root string, from time.Time, fn func(path string, info fs.FileInfo) error) error {
	if !filepath.IsAbs(root) {
		return nil
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil
	}
	return filepath.WalkDir(realRoot, func(path string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if d != nil && d.IsDir() && path != realRoot {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || d.IsDir() || !d.Type().IsRegular() || filepath.Ext(path) != ".jsonl" {
			return nil
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path || !under(realRoot, real) {
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().Before(from) {
			return nil
		}
		return fn(real, info)
	})
}

func under(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// tally는 한 세션의 분류 개수다.
type tally struct {
	counts retro.TranscriptCounts
}

func newTally() tally { return tally{counts: retro.TranscriptCounts{ByCategory: map[string]int{}}} }

func (t *tally) add(text string) {
	kinds, category := classify(text)
	t.addClassified(kinds, category)
}

func (t *tally) addClassified(kinds []string, category string) {
	t.counts.Messages++
	for _, k := range kinds {
		switch k {
		case retro.KindRedo:
			t.counts.Kinds.Redo++
		case retro.KindReject:
			t.counts.Kinds.Reject++
		case retro.KindWrong:
			t.counts.Kinds.Wrong++
		}
		t.counts.ByCategory[category]++
	}
}

// session은 세션 파일 하나를 읽은 결과다. cwds는 저장소 판정에만 쓰고 결과에 넣지 않는다. headless는 비대화형
// 워커 실행(Codex exec·Claude Code SDK) 기록이라 통째로 빼야 한다는 뜻이다.
type session struct {
	counts      retro.TranscriptCounts
	cwds        []string
	tooManyCwds bool
	headless    bool
}

func (s *session) addCwd(cwd string) {
	if cwd == "" || slices.Contains(s.cwds, cwd) {
		return
	}
	if len(s.cwds) >= maxCwds {
		s.tooManyCwds = true
		return
	}
	s.cwds = append(s.cwds, cwd)
}

// openSession은 walk가 본 파일(walked)과 같은 일반 파일일 때만 연다. walk와 열기 사이에 경로가 심볼릭 링크·FIFO·
// 다른 파일로 바뀌면 열지 않는다: O_NOFOLLOW(링크면 실패)·O_NONBLOCK(FIFO에서 멈추지 않음)으로 연 뒤 fstat으로
// 일반 파일인지, walk 시점 파일과 같은지 확인한다.
func openSession(path string, walked fs.FileInfo) (*os.File, bool) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, false
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || walked == nil || !os.SameFile(info, walked) {
		f.Close()
		return nil, false
	}
	return f, true
}

// readSession은 세션 파일을 한 줄씩 읽는다. 열지 못하거나 walk 시점 파일과 다르면 빈 결과다. 오류는 ctx가 끝났을
// 때만 돌려준다(읽기 오류는 그때까지 읽은 줄로 셈).
func readSession(ctx context.Context, path string, walked fs.FileInfo, cli string, from, to time.Time) (session, error) {
	var s session
	f, ok := openSession(path, walked)
	if !ok {
		return s, nil
	}
	defer f.Close()
	inPeriod := func(ts string) bool {
		at, err := time.Parse(time.RFC3339Nano, ts)
		return err == nil && !at.Before(from) && at.Before(to)
	}
	switch cli {
	case config.CLIClaude:
		t := newTally()
		if err := eachLine(ctx, f, MaxLineBytes, func(line []byte) { claudeLine(line, &s, &t, inPeriod) }); err != nil && ctx.Err() != nil {
			return session{}, err
		}
		s.counts = t.counts
	case config.CLICodex:
		d := newCodexDedup(from, to)
		if err := eachLine(ctx, f, MaxLineBytes, func(line []byte) { codexLine(line, &s, &d) }); err != nil && ctx.Err() != nil {
			return session{}, err
		}
		counts, err := d.counts(ctx)
		if err != nil {
			return session{}, err
		}
		s.counts = counts
	}
	return s, nil
}

// claudeRecord는 Claude Code transcript 한 줄에서 읽는 값이다.
type claudeRecord struct {
	Type             string `json:"type"`
	Timestamp        string `json:"timestamp"`
	Cwd              string `json:"cwd"`
	IsMeta           bool   `json:"isMeta"`
	IsSidechain      bool   `json:"isSidechain"`
	IsCompactSummary bool   `json:"isCompactSummary"`
	Entrypoint       string `json:"entrypoint"`
	Message          *struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// claudeHeadlessEntrypoint는 Claude Code를 비대화형(`claude -p`·SDK)으로 실행한 기록의 entrypoint다. 워커 실행이라
// 사람이 쓴 발화가 아니다.
const claudeHeadlessEntrypoint = "sdk-cli"

// claudeLine은 Claude Code 한 줄을 처리한다. 사람이 입력한 user 발화(문자열 또는 text 블록)만 세고, tool_result 블록·
// 메타·사이드체인(서브에이전트 지시)·압축 요약·assistant는 무시한다. 비대화형 entrypoint 레코드가 하나라도 있으면
// 세션을 headless로 표시한다.
func claudeLine(line []byte, s *session, t *tally, inPeriod func(string) bool) {
	var r claudeRecord
	if json.Unmarshal(line, &r) != nil {
		return
	}
	if r.Entrypoint == claudeHeadlessEntrypoint {
		s.headless = true
		return
	}
	s.addCwd(r.Cwd)
	if r.Type != "user" || r.Message == nil || r.Message.Role != "user" || r.IsMeta || r.IsSidechain || r.IsCompactSummary {
		return
	}
	if !inPeriod(r.Timestamp) {
		return
	}
	if text := contentText(r.Message.Content, "text"); text != "" && !isNoise(text) {
		t.add(text)
	}
}

// codexRecord는 Codex rollout 한 줄에서 읽는 값이다.
type codexRecord struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   *struct {
		Type       string          `json:"type"`
		Role       string          `json:"role"`
		Cwd        string          `json:"cwd"`
		Source     json.RawMessage `json:"source"`
		Originator string          `json:"originator"`
		Message    json.RawMessage `json:"message"`
		Content    json.RawMessage `json:"content"`
	} `json:"payload"`
}

// codexLine은 Codex 한 줄을 처리한다. cwd는 session_meta·turn_context에서, 발화는 event_msg user_message와
// response_item message(role user)에서 읽어 d에 모은다. assistant·developer·system·도구 출력은 무시한다.
func codexLine(line []byte, s *session, d *codexDedup) {
	var r codexRecord
	if json.Unmarshal(line, &r) != nil || r.Payload == nil {
		return
	}
	p := r.Payload
	switch {
	case r.Type == "session_meta":
		if isCodexHeadless(p.Originator, p.Source) {
			s.headless = true // codex exec·subagent(비대화형 워커) 실행
		}
		s.addCwd(p.Cwd)
	case r.Type == "turn_context":
		s.addCwd(p.Cwd)
	case r.Type == "event_msg" && p.Type == "user_message":
		var text string
		if json.Unmarshal(p.Message, &text) == nil {
			d.add(true, strings.TrimSpace(text), r.Timestamp)
		}
	case r.Type == "response_item" && p.Type == "message" && p.Role == "user":
		d.add(false, contentText(p.Content, "input_text", "text"), r.Timestamp)
	}
}

// codexPairWindow는 같은 발화의 event_msg와 response_item 타임스탬프가 벌어질 수 있는 최대 간격이다.
const codexPairWindow = 5 * time.Second

// codexCancelEvery는 짝 맞추기 중 ctx를 확인하는 간격(발화 수)이다.
const codexCancelEvery = 1024

// codexDedup은 Codex 세션 하나의 사용자 발화를 모아 중복을 뺀다. 최근 rollout은 같은 발화를 event_msg(user_message)와
// response_item(role user) 두 줄로 남기고, 예전 rollout은 response_item만 남긴다(한 세션 안에 섞일 수 있음).
// 원문은 남기지 않고 공백을 정리한 내용의 해시별로 타임스탬프·분류 결과만 둔다. 기간 경계의 짝 맞추기에 필요한
// [from-codexPairWindow, to+codexPairWindow) 밖의 발화는 두지 않는다.
type codexDedup struct {
	from, to time.Time
	byKey    map[[sha256.Size]byte]*codexPair
}

func newCodexDedup(from, to time.Time) codexDedup {
	return codexDedup{from: from, to: to, byKey: map[[sha256.Size]byte]*codexPair{}}
}

// codexPair는 같은 내용의 event_msg·response_item 발화다.
type codexPair struct {
	events, items []codexUtterance
}

type codexUtterance struct {
	at       time.Time
	inPeriod bool
	kinds    []string
	category string
}

// add는 타임스탬프를 읽을 수 있는 non-noise 발화를 event(isEvent) 또는 item으로 둔다. 기간 밖(창 안) 발화는 짝을
// 맞추는 데만 쓰고 분류·집계하지 않는다.
func (d *codexDedup) add(isEvent bool, text, ts string) {
	if text == "" || isNoise(text) {
		return
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || at.Before(d.from.Add(-codexPairWindow)) || !at.Before(d.to.Add(codexPairWindow)) {
		return
	}
	text = strings.Join(strings.Fields(text), " ") // 두 줄의 공백 차이로 짝·분류가 갈리지 않게 한다.
	u := codexUtterance{at: at, inPeriod: !at.Before(d.from) && at.Before(d.to)}
	if u.inPeriod {
		u.kinds, u.category = classify(text)
	}
	key := sha256.Sum256([]byte(text))
	p := d.byKey[key]
	if p == nil {
		p = &codexPair{}
		d.byKey[key] = p
	}
	if isEvent {
		p.events = append(p.events, u)
	} else {
		p.items = append(p.items, u)
	}
}

// counts는 기간 안 event_msg 발화를 모두 세고, 기간 안 response_item 발화는 짝이 없을 때만 센다. 짝은 같은 내용끼리
// 시간 순으로 1:1로 맞춘다: item마다 아직 쓰지 않은 event 중 시간 차가 codexPairWindow 이하인 가장 이른 것과
// 짝짓는다(순서를 보존하므로 같은 말을 여러 번 해도 발화 수대로 셈). ctx가 끝나면 부분 집계 없이 오류다.
func (d *codexDedup) counts(ctx context.Context) (retro.TranscriptCounts, error) {
	t := newTally()
	steps := 0
	tick := func() error {
		if steps++; steps%codexCancelEvery == 0 {
			return ctx.Err()
		}
		return nil
	}
	byAt := func(a, b codexUtterance) int { return a.at.Compare(b.at) }
	for _, p := range d.byKey {
		slices.SortStableFunc(p.events, byAt)
		slices.SortStableFunc(p.items, byAt)
		for _, e := range p.events {
			if err := tick(); err != nil {
				return retro.TranscriptCounts{}, err
			}
			if e.inPeriod {
				t.addClassified(e.kinds, e.category)
			}
		}
		next := 0 // 아직 쓰지 않은 가장 이른 event
		for _, it := range p.items {
			if err := tick(); err != nil {
				return retro.TranscriptCounts{}, err
			}
			for next < len(p.events) && p.events[next].at.Before(it.at.Add(-codexPairWindow)) {
				next++ // 이후 item과도 창 밖이다(item이 시간 순).
			}
			if next < len(p.events) && !p.events[next].at.After(it.at.Add(codexPairWindow)) {
				next++
				continue
			}
			if it.inPeriod {
				t.addClassified(it.kinds, it.category)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return retro.TranscriptCounts{}, err
	}
	return t.counts, nil
}

// contentText는 content가 문자열이면 그 값, 블록 배열이면 types에 든 블록의 text를 이은 값이다(tool_result 등 제외).
func contentText(raw json.RawMessage, types ...string) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return strings.TrimSpace(str)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if slices.Contains(types, b.Type) {
			parts = append(parts, b.Text)
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

// noisePrefixes는 사람이 입력하지 않은(CLI가 넣은) user 메시지의 앞부분이다(소문자).
var noisePrefixes = []string{
	"<environment_context", "<user_instructions", "<permissions instructions", "# agents.md instructions",
	"<command-name>", "<command-message>", "<command-args>", "<local-command-stdout>", "<local-command-stderr>",
	"<system-reminder>", "<user_shell_command>", "<turn_aborted>", "[request interrupted by user", "caveat:",
	"<bash-input>", "<bash-stdout>", "<bash-stderr>", "<task-notification>",
}

func isNoise(text string) bool {
	lower := strings.ToLower(text)
	for _, p := range noisePrefixes {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}
	return false
}

// eachLine은 r의 비어 있지 않은 줄을 fn에 넘긴다. 개행을 뺀 길이가 max 바이트를 넘는 줄은 모으지 않고 다음 개행까지
// 버린다. ctx가 끝나면 멈추고 ctx 오류다.
func eachLine(ctx context.Context, r io.Reader, max int, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	skip := false
	emit := func() {
		if line := bytes.TrimSpace(buf); !skip && len(line) > 0 {
			fn(line)
		}
		buf, skip = buf[:0], false
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, err := br.ReadSlice('\n')
		if !skip {
			n := len(buf) + len(chunk)
			if err == nil {
				n-- // 줄 끝 개행
			}
			if n > max {
				skip, buf = true, nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		switch {
		case err == nil:
			emit()
		case errors.Is(err, bufio.ErrBufferFull):
		case errors.Is(err, io.EOF):
			emit()
			return nil
		default:
			return err
		}
	}
}

// DefaultResolver는 cwd의 심볼릭 링크를 푼 git toplevel의 origin을 정규화한다(retro.ResolveRepo와 같은 규칙:
// 설정 URL·fetch URL·push URL이 모두 같아야 함). git은 safegit 전역 옵션과 원격 전송을 막은 환경으로 실행한다.
func DefaultResolver(ctx context.Context, cwd string) (string, error) {
	_, id, err := retro.ResolveRepo(ctx, gitRunner{}, cwd)
	return id, err
}

// gitRunner는 저장소 설정의 외부 프로그램(훅·fsmonitor·filter·diff 드라이버)을 실행하지 않고 원격에 닿지 않는 git 실행기다.
// stderr 원문(경로가 들어갈 수 있음)은 버린다.
type gitRunner struct{}

func (gitRunner) Run(ctx context.Context, dir, name string, args ...string) (string, error) {
	if name != "git" {
		return "", errors.New("git만 실행합니다")
	}
	env := safegit.Env(os.Environ())
	global, err := safegit.GlobalArgs(ctx, "git", []string{dir}, env)
	if err != nil {
		return "", errors.New("git 설정을 읽지 못해 실행하지 않았습니다")
	}
	cmd := exec.CommandContext(ctx, "git", append(global, args...)...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return stdout.String(), errors.New("git 실행 실패")
	}
	return stdout.String(), nil
}

// isCodexHeadless는 비대화형 워커(exec·subagent) 세션인지 본다.
func isCodexHeadless(originator string, rawSource json.RawMessage) bool {
	if originator == "codex_exec" {
		return true
	}
	var s string
	if json.Unmarshal(rawSource, &s) == nil {
		return s == "exec"
	}
	var obj map[string]any
	if json.Unmarshal(rawSource, &obj) == nil {
		if _, ok := obj["subagent"]; ok {
			return true
		}
	}
	return false
}
