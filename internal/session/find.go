package session

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// codexScanDays는 codex 세션을 찾을 때 훑는 최근 날짜 폴더 수다.
const codexScanDays = 7

// Record는 찾은 세션 기록 하나와 그 끝에서 읽은 사용량이다.
type Record struct {
	// Path는 허용 루트 아래의 실제 경로다.
	Path    string
	Usage   Usage
	ModTime time.Time
}

type usageEntry struct {
	size  int64
	mod   time.Time
	usage Usage
}

// Cache는 기록 파일의 크기·수정 시각이 같으면 다시 읽지 않도록 사용량과 codex 첫 줄 값을 기억한다.
// `status --watch`처럼 같은 프로세스에서 여러 번 읽을 때 쓴다. nil이면 캐시 없이 매번 읽는다.
// 프레임마다 Prune을 불러 그 프레임에 쓰지 않은 경로(지워진 기록, 탐색 범위를 벗어난 기록)를 버린다.
type Cache struct {
	mu    sync.Mutex
	usage map[string]usageEntry
	meta  map[string]codexMeta
	used  map[string]struct{} // 마지막 Prune 뒤에 조회한 경로
	reads int                 // 실제로 기록 끝을 읽은 횟수(테스트용)
}

// NewCache는 빈 캐시를 만든다.
func NewCache() *Cache {
	return &Cache{usage: map[string]usageEntry{}, meta: map[string]codexMeta{}, used: map[string]struct{}{}}
}

// Prune은 마지막 Prune 뒤에 조회하지 않은 경로의 값을 버린다. 한 프레임을 다 읽은 뒤 부른다.
func (c *Cache) Prune() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for p := range c.usage {
		if _, ok := c.used[p]; !ok {
			delete(c.usage, p)
		}
	}
	for p := range c.meta {
		if _, ok := c.used[p]; !ok {
			delete(c.meta, p)
		}
	}
	c.used = map[string]struct{}{}
}

// entries는 캐시에 남은 값 수다(테스트용).
func (c *Cache) entries() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.usage) + len(c.meta)
}

// Read는 root 아래 기록 path의 사용량을 읽는다. 크기·수정 시각이 지난번과 같으면 캐시를 돌려준다.
func (c *Cache) Read(cli, root, path string) (Record, error) {
	real, err := Resolve(root, path)
	if err != nil {
		return Record{}, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return Record{}, err
	}
	rec := Record{Path: real, ModTime: info.ModTime()}
	if c != nil {
		c.mu.Lock()
		c.used[real] = struct{}{}
		e, ok := c.usage[real]
		c.mu.Unlock()
		if ok && e.size == info.Size() && e.mod.Equal(info.ModTime()) {
			rec.Usage = e.usage
			return rec, nil
		}
	}
	var u Usage
	switch cli {
	case "claude":
		u, err = ClaudeUsage(root, real)
	case "codex":
		u, err = CodexUsage(root, real)
	default:
		return Record{}, ErrOutsideRoot
	}
	if err != nil {
		return Record{}, err
	}
	rec.Usage = u
	if c != nil {
		c.mu.Lock()
		c.reads++
		c.usage[real] = usageEntry{size: info.Size(), mod: info.ModTime(), usage: u}
		c.mu.Unlock()
	}
	return rec, nil
}

// FindWorker는 worktree에서 돌고 있는(돌았던) 워커 세션 기록을 찾는다. sessionID가 있으면 그 기록을 먼저 찾는다.
// 지원하지 않는 CLI이거나 찾지 못하면 빈 경로다.
func (c *Cache) FindWorker(cli, root, worktree, sessionID string, now time.Time) string {
	if root == "" || worktree == "" || !filepath.IsAbs(worktree) {
		return ""
	}
	if !SafeID(sessionID) {
		sessionID = ""
	}
	switch cli {
	case "claude":
		return findClaude(root, worktree, sessionID)
	case "codex":
		return c.findCodex(root, worktree, sessionID, now)
	}
	return ""
}

// ProjectDirName은 Claude Code가 작업 폴더 경로로 만드는 transcript 폴더 이름이다.
// 영문·숫자 밖의 글자(/, ., _ 등)는 모두 -로 바꾼다. 예: /Users/me/src/app.wt → -Users-me-src-app-wt
func ProjectDirName(cwd string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, cwd)
}

// pathVariants는 경로와 심볼릭 링크를 푼 실제 경로다(macOS /var → /private/var 등). 같으면 하나다.
func pathVariants(p string) []string {
	p = filepath.Clean(p)
	out := []string{p}
	if real, err := filepath.EvalSymlinks(p); err == nil && real != p {
		out = append(out, real)
	}
	return out
}

func findClaude(root, worktree, sessionID string) string {
	var best string
	var bestMod time.Time
	for _, wt := range pathVariants(worktree) {
		dir := filepath.Join(root, ProjectDirName(wt))
		if sessionID != "" {
			p := filepath.Join(dir, sessionID+".jsonl")
			if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
				return p
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			// agent-*.jsonl은 예전 Claude Code가 서브에이전트 대화를 따로 둔 파일이다.
			if filepath.Ext(name) != ".jsonl" || strings.HasPrefix(name, "agent-") || !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			if best == "" || info.ModTime().After(bestMod) {
				best, bestMod = filepath.Join(dir, name), info.ModTime()
			}
		}
	}
	return best
}

// findCodex는 최근 codexScanDays일의 YYYY/MM/DD 폴더에서 첫 줄 session_meta.cwd가 worktree인
// 가장 최근 rollout을 찾는다. sessionID가 있으면 파일 이름이 -<id>.jsonl로 끝나거나 첫 줄 session_meta.id가
// sessionID인(cwd도 같은) rollout을 먼저 찾는다.
func (c *Cache) findCodex(root, worktree, sessionID string, now time.Time) string {
	wts := pathVariants(worktree)
	idSuffix := "-" + sessionID + ".jsonl"
	var byID, byCwd string
	var idMod, cwdMod time.Time
	seen := map[string]bool{}
	for d := 0; d < codexScanDays; d++ {
		day := now.AddDate(0, 0, -d)
		dir := filepath.Join(root, day.Format("2006"), day.Format("01"), day.Format("02"))
		if seen[dir] {
			continue
		}
		seen[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "rollout-") || filepath.Ext(name) != ".jsonl" || !e.Type().IsRegular() {
				continue
			}
			info, err := e.Info()
			if err != nil {
				continue
			}
			p := filepath.Join(dir, name)
			if sessionID != "" && strings.HasSuffix(name, idSuffix) && (byID == "" || info.ModTime().After(idMod)) {
				byID, idMod = p, info.ModTime()
				continue
			}
			newerID := sessionID != "" && (byID == "" || info.ModTime().After(idMod))
			newerCwd := byCwd == "" || info.ModTime().After(cwdMod)
			// id로 찾을 때는 더 최근 cwd 후보가 이미 있어도 첫 줄을 읽어야 오래된 id 일치 rollout을 놓치지 않는다.
			if !newerID && !newerCwd {
				continue
			}
			meta, ok := c.codexMeta(root, p)
			if !ok || !matchCwd(meta.Cwd, wts) {
				continue
			}
			// 파일 이름에 id가 없어도 첫 줄 session_meta.id가 같으면 그 세션의 기록이다.
			if newerID && meta.ID == sessionID {
				byID, idMod = p, info.ModTime()
			}
			if newerCwd {
				byCwd, cwdMod = p, info.ModTime()
			}
		}
	}
	if byID != "" {
		return byID
	}
	return byCwd
}

func matchCwd(cwd string, wts []string) bool {
	if cwd == "" {
		return false
	}
	for _, wt := range wts {
		if filepath.Clean(cwd) == wt {
			return true
		}
	}
	return false
}

// newRolloutSlack은 새 rollout의 수정 시각을 실행 시작 시각과 비교할 때 두는 여유다(파일 시스템 시각의 거칠기).
const newRolloutSlack = 2 * time.Second

// CodexSnapshot은 codex 워커를 띄우기 직전의 rollout 목록이다. 실행 뒤 새로 생긴 rollout만 보려고 쓴다.
type CodexSnapshot struct {
	root   string
	since  time.Time
	before map[string]bool
}

// SnapshotCodex는 root 아래 최근 이틀(now 기준 날짜 폴더)의 rollout 경로와 시각 now를 기억한다.
func SnapshotCodex(root string, now time.Time) CodexSnapshot {
	s := CodexSnapshot{root: root, since: now, before: map[string]bool{}}
	eachRollout(root, now, now, func(p string, _ os.FileInfo) { s.before[p] = true })
	return s
}

// FindNew는 스냅샷 뒤에 생겼고 수정 시각이 스냅샷 시각 이후이며 첫 줄 session_meta.cwd가 worktree인
// rollout 중 가장 최근 것의 session_meta.id를 돌려준다. id가 SafeID가 아니거나 찾지 못하면 빈 값이다.
// 실행 전에 있던 같은 worktree의 rollout(이전 세션)은 고르지 않는다.
func (s CodexSnapshot) FindNew(worktree string, now time.Time) string {
	if s.root == "" || worktree == "" || !filepath.IsAbs(worktree) {
		return ""
	}
	wts := pathVariants(worktree)
	var id string
	var mod time.Time
	eachRollout(s.root, s.since, now, func(p string, info os.FileInfo) {
		if s.before[p] || info.ModTime().Before(s.since.Add(-newRolloutSlack)) {
			return
		}
		if id != "" && !info.ModTime().After(mod) {
			return
		}
		meta, ok := readCodexMetaFile(s.root, p)
		if !ok || !SafeID(meta.ID) || !matchCwd(meta.Cwd, wts) {
			return
		}
		id, mod = meta.ID, info.ModTime()
	})
	return id
}

// eachRollout은 from 전날부터 to까지의 YYYY/MM/DD 폴더에 있는 rollout 일반 파일을 fn에 넘긴다.
func eachRollout(root string, from, to time.Time, fn func(path string, info os.FileInfo)) {
	if root == "" {
		return
	}
	seen := map[string]bool{}
	for day := from.AddDate(0, 0, -1); !day.After(to.AddDate(0, 0, 1)); day = day.AddDate(0, 0, 1) {
		dir := filepath.Join(root, day.Format("2006"), day.Format("01"), day.Format("02"))
		if seen[dir] {
			continue
		}
		seen[dir] = true
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			name := e.Name()
			if !strings.HasPrefix(name, "rollout-") || filepath.Ext(name) != ".jsonl" || !e.Type().IsRegular() {
				continue
			}
			if info, err := e.Info(); err == nil {
				fn(filepath.Join(dir, name), info)
			}
		}
	}
}

// codexMeta는 rollout 첫 줄 값을 읽는다. 첫 줄은 바뀌지 않으므로 경로별로 기억한다.
func (c *Cache) codexMeta(root, path string) (codexMeta, bool) {
	if c != nil {
		c.mu.Lock()
		c.used[path] = struct{}{}
		m, ok := c.meta[path]
		c.mu.Unlock()
		if ok {
			return m, true
		}
	}
	m, ok := readCodexMetaFile(root, path)
	if !ok {
		return codexMeta{}, false
	}
	if c != nil {
		c.mu.Lock()
		c.meta[path] = m
		c.mu.Unlock()
	}
	return m, true
}

// CodexSessionID는 root 아래 rollout path의 첫 줄 session_meta.id다. 읽지 못했거나 SafeID가 아니면 빈 값이다.
func (c *Cache) CodexSessionID(root, path string) string {
	meta, ok := c.codexMeta(root, path)
	if !ok || !SafeID(meta.ID) {
		return ""
	}
	return meta.ID
}

// readCodexMetaFile은 캐시 없이 root 아래 rollout path의 첫 줄 값을 읽는다.
func readCodexMetaFile(root, path string) (codexMeta, bool) {
	f, _, err := openUnder(root, path)
	if err != nil {
		return codexMeta{}, false
	}
	defer f.Close()
	m, err := readCodexMeta(f)
	if err != nil {
		return codexMeta{}, false
	}
	return m, true
}

// SafeID는 세션 id가 파일 이름에 넣어도 되는 글자(영문·숫자·-·_)로만 되어 있는지 본다.
func SafeID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
