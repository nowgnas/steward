package hook

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nowgnas/steward/internal/config"
)

// Bash 판정은 허용 목록 방식이다. 셸 문법을 완전히 해석하지 않고,
// 해석이 애매한 구문은 모두 판단 불가로 보고 차단한다.

var errUnsafe = errors.New("판단할 수 없는 Bash 구문")

// 설정의 AllowedBashPrefixes로도 허용할 수 없는 명령(다른 명령을 대신 실행하는 것들).
var indirectCommands = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true,
	"xargs": true, "eval": true, "exec": true, "source": true, ".": true,
	"command": true, "builtin": true, "sudo": true, "doas": true, "nohup": true,
	"time": true, "nice": true, "timeout": true, "watch": true, "parallel": true,
}

// 인자 제한 없이 허용하는 읽기 전용 명령.
var readOnlyCommands = map[string]bool{
	"ls": true, "cat": true, "head": true, "tail": true, "wc": true, "pwd": true,
	"which": true, "echo": true, "printf": true, "grep": true, "stat": true,
	// env(환경 변수 출력)는 토큰이 대화에 그대로 노출될 수 있어 허용하지 않는다.
	"uname": true, "ps": true, "true": true, "false": true,
}

// 허용 리다이렉션: fd 접두어(없음/1/2/&)와 연산자 뒤 대상의 조합.
var allowedRedirects = map[string]bool{
	">/dev/null": true, "1>/dev/null": true, "2>/dev/null": true, "&>/dev/null": true,
	"2>&1": true, "1>&2": true, ">&1": true, ">&2": true,
}

// bashPolicy는 Bash 판정에 쓰는 입력이다.
type bashPolicy struct {
	prefixes   [][]string
	cwd        string   // hook 입력의 cwd. 상대 경로 해석에 쓴다
	writeRoots []string // 관리 세션이 쓸 수 있는 루트(심볼릭 링크 해제됨)
	// managers는 설정 managerCommands다(명령 → 허용 하위 명령). 이 명령은 경로 인자 검사를 받는다.
	managers map[string]map[string]bool
}

// evaluateBash는 쓰기 루트 없이 판정한다(테스트·단순 판정용).
func evaluateBash(command string, prefixes [][]string) bool {
	return bashPolicy{prefixes: prefixes}.allow(command)
}

// managerCommands는 설정 managerCommands를 판정용 표로 바꾼다. 설정 로드가 이미 거르지만,
// 검증을 거치지 않은 값이 와도 간접 실행 명령과 hook이 따로 판정하는 명령은 넣지 않는다.
func managerCommands(list []config.ManagerCommand) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, m := range list {
		if m.Command == "" || indirectCommands[m.Command] || config.ManagerCommandDenied[m.Command] ||
			strings.ContainsAny(m.Command, "/\\") || len(m.Subcommands) == 0 {
			continue
		}
		subs := out[m.Command]
		if subs == nil {
			subs = map[string]bool{}
			out[m.Command] = subs
		}
		for _, s := range m.Subcommands {
			if s != "" && !strings.HasPrefix(s, "-") {
				subs[s] = true
			}
		}
	}
	return out
}

// allow는 command의 모든 조각이 허용될 때만 true다.
func (p bashPolicy) allow(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	if strings.ContainsAny(command, "\n\r\x00`") {
		return false
	}
	for _, bad := range []string{"$(", "<(", ">("} {
		if strings.Contains(command, bad) {
			return false
		}
	}
	segments, err := splitCommand(command)
	if err != nil {
		return false
	}
	for _, words := range segments {
		if !p.allowSegment(words) {
			return false
		}
	}
	return true
}

// splitCommand는 따옴표 밖의 &&, ||, ;, | 로 명령을 나누고
// 허용된 리다이렉션을 제거한 단어 목록을 조각별로 돌려준다.
func splitCommand(s string) ([][]string, error) {
	lx := lexer{s: s}
	var segments [][]string
	var cur []string
	for {
		tok, err := lx.next()
		if err != nil {
			return nil, err
		}
		switch tok.kind {
		case tokEOF:
			if len(cur) == 0 {
				return nil, errUnsafe
			}
			return append(segments, cur), nil
		case tokOp:
			if len(cur) == 0 {
				return nil, errUnsafe
			}
			segments = append(segments, cur)
			cur = nil
		case tokWord:
			cur = append(cur, tok.text)
		}
	}
}

type tokKind int

const (
	tokEOF tokKind = iota
	tokWord
	tokOp
)

type token struct {
	kind tokKind
	text string
}

type lexer struct {
	s string
	i int
}

func (lx *lexer) peek(off int) byte {
	if lx.i+off < len(lx.s) {
		return lx.s[lx.i+off]
	}
	return 0
}

func (lx *lexer) skipSpace() {
	for lx.i < len(lx.s) && (lx.s[lx.i] == ' ' || lx.s[lx.i] == '\t') {
		lx.i++
	}
}

// next는 다음 단어나 연산자를 돌려준다. 허용된 리다이렉션은 건너뛰고,
// 그 밖의 리다이렉션·백그라운드·서브셸·주석·변수 확장은 errUnsafe다.
func (lx *lexer) next() (token, error) {
	for {
		lx.skipSpace()
		if lx.i >= len(lx.s) {
			return token{kind: tokEOF}, nil
		}
		c := lx.s[lx.i]
		switch {
		case c == '&' && lx.peek(1) == '&':
			lx.i += 2
			return token{kind: tokOp, text: "&&"}, nil
		case c == '|' && lx.peek(1) == '|':
			lx.i += 2
			return token{kind: tokOp, text: "||"}, nil
		case c == '|':
			if lx.peek(1) == '&' {
				return token{}, errUnsafe
			}
			lx.i++
			return token{kind: tokOp, text: "|"}, nil
		case c == ';':
			if lx.peek(1) == ';' {
				return token{}, errUnsafe
			}
			lx.i++
			return token{kind: tokOp, text: ";"}, nil
		case c == '&' && lx.peek(1) == '>':
			lx.i++
			if err := lx.redirect("&"); err != nil {
				return token{}, err
			}
			continue
		case c == '&':
			return token{}, errUnsafe // 백그라운드 실행
		case c == '>' || c == '<':
			if err := lx.redirect(""); err != nil {
				return token{}, err
			}
			continue
		case c == '#' || c == '(' || c == ')':
			return token{}, errUnsafe
		}

		if fd, ok := lx.fdPrefix(); ok {
			if err := lx.redirect(fd); err != nil {
				return token{}, err
			}
			continue
		}
		w, err := lx.word()
		if err != nil {
			return token{}, err
		}
		return token{kind: tokWord, text: w}, nil
	}
}

// fdPrefix는 단어 시작의 숫자 뒤에 바로 > 또는 < 가 오면 숫자를 소비하고 돌려준다.
func (lx *lexer) fdPrefix() (string, bool) {
	j := lx.i
	for j < len(lx.s) && lx.s[j] >= '0' && lx.s[j] <= '9' {
		j++
	}
	if j == lx.i || j >= len(lx.s) || (lx.s[j] != '>' && lx.s[j] != '<') {
		return "", false
	}
	fd := lx.s[lx.i:j]
	lx.i = j
	return fd, true
}

// redirect는 lx.i가 > 또는 < 를 가리킬 때 호출된다. 허용 목록에 있는 형태만 통과한다.
func (lx *lexer) redirect(fd string) error {
	if lx.s[lx.i] != '>' {
		return errUnsafe // 입력 리다이렉션과 <>, << 는 판정하지 않는다
	}
	lx.i++
	switch lx.peek(0) {
	case '>', '|':
		return errUnsafe // >>, >|
	case '&':
		lx.i++
		start := lx.i
		for lx.i < len(lx.s) && lx.s[lx.i] >= '0' && lx.s[lx.i] <= '9' {
			lx.i++
		}
		if !allowedRedirects[fd+">&"+lx.s[start:lx.i]] || !lx.atBoundary() {
			return errUnsafe
		}
		return nil
	}
	lx.skipSpace()
	if lx.i >= len(lx.s) {
		return errUnsafe
	}
	target, err := lx.word()
	if err != nil {
		return err
	}
	if !allowedRedirects[fd+">"+target] {
		return errUnsafe
	}
	return nil
}

func (lx *lexer) atBoundary() bool {
	if lx.i >= len(lx.s) {
		return true
	}
	return strings.IndexByte(" \t;&|", lx.s[lx.i]) >= 0
}

// word는 따옴표·이스케이프를 풀어 한 단어를 읽는다.
func (lx *lexer) word() (string, error) {
	var b strings.Builder
	for lx.i < len(lx.s) {
		c := lx.s[lx.i]
		switch c {
		case ' ', '\t', ';', '&', '|', '>', '<':
			return b.String(), nil
		case '(', ')':
			return "", errUnsafe
		case '{', '}':
			// 중괄호 확장(-{delete,true})으로 차단 대상 옵션을 숨기는 우회를 막는다.
			return "", errUnsafe
		case '\\':
			if lx.i+1 >= len(lx.s) {
				return "", errUnsafe
			}
			b.WriteByte(lx.s[lx.i+1])
			lx.i += 2
		case '\'':
			end := strings.IndexByte(lx.s[lx.i+1:], '\'')
			if end < 0 {
				return "", errUnsafe
			}
			b.WriteString(lx.s[lx.i+1 : lx.i+1+end])
			lx.i += end + 2
		case '"':
			lx.i++
			closed := false
			for lx.i < len(lx.s) {
				d := lx.s[lx.i]
				if d == '"' {
					lx.i++
					closed = true
					break
				}
				if d == '\\' && lx.i+1 < len(lx.s) {
					b.WriteByte(lx.s[lx.i+1])
					lx.i += 2
					continue
				}
				if d == '$' && isExpansionStart(lx.peek(1)) {
					return "", errUnsafe
				}
				b.WriteByte(d)
				lx.i++
			}
			if !closed {
				return "", errUnsafe
			}
		case '$':
			if isExpansionStart(lx.peek(1)) || lx.peek(1) == '\'' || lx.peek(1) == '"' {
				return "", errUnsafe
			}
			b.WriteByte(c)
			lx.i++
		default:
			b.WriteByte(c)
			lx.i++
		}
	}
	return b.String(), nil
}

// isExpansionStart는 $ 뒤에 오면 변수·특수 매개변수 확장이 되는 문자인지 본다.
// 변수로 명령 이름이나 플래그를 숨기는 우회를 막으려고 확장은 모두 판단 불가로 둔다.
func isExpansionStart(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	return strings.IndexByte("_{([@*#?$!-", c) >= 0
}

// allowSegment는 리다이렉션을 뺀 한 조각(명령과 인자)을 판정한다.
func (p bashPolicy) allowSegment(words []string) bool {
	if len(words) == 0 {
		return false
	}
	cmd, args := words[0], words[1:]
	if indirectCommands[cmd] {
		return false
	}
	// 관리 세션이 쓸 수 있는 폴더에 만든 저장소·설정을 git이나 managerCommands 명령이 읽어 명령을
	// 실행하게 하는 우회(core.fsmonitor, diff.external, 도구별 설정 파일 등)를 막는다.
	if !p.safeLocations(cmd, args) {
		return false
	}
	// steward retro의 쓰기(PR 생성·리포트 파일 저장)는 allowedBashPrefixes·managerCommands로도 넓히지 않는다.
	if cmd == "steward" && len(args) > 0 && args[0] == "retro" && !p.allowStewardRetro(args[1:]) {
		return false
	}
	if builtinAllowed(cmd, args) {
		return true
	}
	// find·rg·fd처럼 hook이 위험한 옵션(-delete, --pre, -x 등)을 따로 막는 명령은 managerCommands에 넣어도
	// 그 기본 거부를 넘지 못한다. 넓히려면 사람이 allowedBashPrefixes에 명시적으로 적는다.
	if subs, ok := p.managers[cmd]; ok && !optionRestrictedCommands[cmd] {
		if allowManagerCommand(subs, args) {
			return true
		}
	}
	rest, dirOK := p.dirFlagWords(words)
	for _, pre := range p.prefixes {
		if hasWordPrefix(words, pre) || (dirOK && hasWordPrefix(rest, pre)) {
			return true
		}
	}
	return false
}

// dirFlagCommands는 첫 인자 `-C <폴더>`로 그 폴더에서 실행하는 명령이다. 관리 세션은 cd가 막혀 있어
// allowedBashPrefixes의 `go test`·`make test`를 worktree에서 돌리려면 `go -C <worktree> test ./...`처럼 쓴다.
var dirFlagCommands = map[string]bool{"go": true, "make": true}

// dirFlagWords는 `go -C <폴더> …`·`make -C <폴더> …`에서 `-C <폴더>`를 뺀 단어 목록을 돌려준다. 폴더가
// 관리 세션이 쓸 수 있는 루트(notes/·allowedWritePaths) 아래이거나, glob·~user·..가 있거나, 해석할 수 없으면
// false다(관리 세션이 직접 만든 go.mod·Makefile을 allowedBashPrefixes로 실행하는 우회를 막음).
func (p bashPolicy) dirFlagWords(words []string) ([]string, bool) {
	if len(words) < 3 || !dirFlagCommands[words[0]] || words[1] != "-C" {
		return nil, false
	}
	dir := words[2]
	if dir == "" || unsafePathArg(dir) || hasComponent(dir, "..") {
		return nil, false
	}
	dir = expandHome(dir)
	if !filepath.IsAbs(dir) {
		if !filepath.IsAbs(p.cwd) {
			return nil, false
		}
		dir = filepath.Join(p.cwd, dir)
	}
	if underAny(dir, p.writeRoots) {
		return nil, false
	}
	return append([]string{words[0]}, words[3:]...), true
}

// safeLocations는 git이 동작할 저장소(cwd와 -C 대상)와 managerCommands 명령의 cwd·경로 인자가
// 쓰기 루트 밖인지 본다. 경로를 해석할 수 없으면 차단한다.
func (p bashPolicy) safeLocations(cmd string, args []string) bool {
	if len(p.writeRoots) == 0 {
		return true
	}
	switch cmd {
	case "git":
		return p.gitLocationsSafe(args)
	case "steward":
		// steward git은 git과 같은 규칙으로 cwd·-C 대상을 본다(외부 프로그램은 꺼져 있지만 경계는 같게 둔다).
		if len(args) > 0 && args[0] == "git" {
			return p.gitLocationsSafe(args[1:])
		}
		return true
	}
	if _, ok := p.managers[cmd]; ok {
		if p.cwd != "" && (!filepath.IsAbs(p.cwd) || underAny(p.cwd, p.writeRoots)) {
			return false
		}
		// file URL(file:notes, file:%2F...)을 먼저 로컬 경로로 풀어 둔다. 풀기 전 모양으로는 '/'가 없어
		// 경로로 보이지 않거나 상대 이름이 맨 이름 검사에서 빠진다.
		args, ok := resolveFileURLArgs(args)
		if !ok {
			return false
		}
		for _, pv := range pathArgValues(args) {
			v := pv.value
			if unsafePathArg(v) {
				return false
			}
			v = expandHome(v)
			if !pv.option && !strings.ContainsRune(v, '/') {
				continue
			}
			if !filepath.IsAbs(v) {
				if !filepath.IsAbs(p.cwd) {
					return false
				}
				v = filepath.Join(p.cwd, v)
			}
			if underAny(v, p.writeRoots) {
				return false
			}
		}
		if p.bareNameHitsRoot(args) {
			return false
		}
	}
	return true
}

// allowStewardRetro는 관리 세션의 `steward retro` 인자를 본다. 원격에 브랜치를 올리고 PR을 여는 --create-pr은
// 막고(값이 false로 해석될 때만 허용), --output 대상은 쓰기 루트(notes/·allowedWritePaths) 안일 때만 허용한다.
// steward는 Go flag 규칙이라 -x와 --x가 같고 값은 다음 인자나 = 뒤에 온다. `--` 뒤 인자도 retro가 다시
// 해석하므로(parseInterspersed) 끝까지 본다. 해석이 애매하면 막는다.
func (p bashPolicy) allowStewardRetro(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" || a == "--" {
			continue
		}
		name, value, hasValue := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		switch name {
		case "create-pr":
			if !hasValue {
				return false
			}
			if v, err := strconv.ParseBool(value); err != nil || v {
				return false
			}
		case "output":
			if !hasValue {
				if i+1 >= len(args) {
					return false
				}
				i++
				value = args[i]
			}
			if !p.insideWriteRoots(value) {
				return false
			}
		}
	}
	return true
}

// insideWriteRoots는 경로 v(cwd 기준)가 쓰기 루트 아래인지 본다. WriteAllowed와 같은 규칙이고, 판단할 수 없으면 false다.
func (p bashPolicy) insideWriteRoots(v string) bool {
	if v == "" || unsafePathArg(v) || hasComponent(v, "..") {
		return false
	}
	v = expandHome(v)
	if !filepath.IsAbs(v) {
		if !filepath.IsAbs(p.cwd) {
			return false
		}
		v = filepath.Join(p.cwd, v)
	}
	target, err := canonicalPath(v)
	if err != nil || hasComponent(target, ".git") {
		return false
	}
	for _, root := range p.writeRoots {
		if isStrictlyUnder(root, target) {
			return true
		}
	}
	return false
}

// fileURLPath는 file: URL(file:///p, file://localhost/p, file:p)이면 가리키는 로컬 경로를, 아니면 v를 그대로
// 돌려준다. git clone·fetch 같은 도구는 file URL을 로컬 경로로 읽으므로 경로와 같은 검사를 받아야 한다.
// 다른 호스트를 가리키거나, 퍼센트 인코딩을 풀 수 없거나, query·fragment가 있으면 판단할 수 없어 ok=false다.
func fileURLPath(v string) (string, bool) {
	if len(v) < 5 || !strings.EqualFold(v[:5], "file:") {
		return v, true
	}
	rest := v[5:]
	// query(?)·fragment(#)는 소비자마다 떼는 방식이 다르다. 표준 파서는 떼고 경로만 쓰지만(file:notes/x#/../../y →
	// notes/x) 경로째 검사하면 ..가 앞부분을 지워 보호 경로를 놓친다. 어느 해석이 맞는지 알 수 없으므로 퍼센트
	// 인코딩을 푼 뒤의 것까지 포함해 보수적으로 거부한다.
	if strings.ContainsAny(rest, "?#") {
		return "", false
	}
	if strings.HasPrefix(rest, "//") {
		host, path, _ := strings.Cut(rest[2:], "/")
		if host != "" && !strings.EqualFold(host, "localhost") {
			return "", false
		}
		rest = "/" + path
	}
	decoded, err := url.PathUnescape(rest)
	if err != nil || decoded == "" || strings.ContainsAny(decoded, "\x00\n\r?#") {
		return "", false
	}
	return decoded, true
}

// resolveFileURLArgs는 인자 안의 file: URL을 fileURLPath로 푼 인자 목록을 돌려준다. URL 위치는 인자 맨 앞,
// k=v의 = 바로 뒤, 짧은 옵션 묶음(-qcfile:...)의 옵션 글자 뒤다. 풀 수 없는 URL이 있으면 ok=false다.
func resolveFileURLArgs(args []string) ([]string, bool) {
	out := make([]string, len(args))
	for i, a := range args {
		at := fileURLIndex(a)
		if at < 0 {
			out[i] = a
			continue
		}
		v, ok := fileURLPath(a[at:])
		if !ok {
			return nil, false
		}
		out[i] = a[:at] + v
	}
	return out, true
}

// fileURLIndex는 a에서 file: URL이 시작하는 위치를, 없으면 -1을 돌려준다.
// "file:"은 ASCII라 원문 바이트를 ASCII 대소문자만 무시하고 비교한다. strings.ToLower는 바이트 길이를 바꾸는
// 글자(Ⱥ→ⱥ 등)가 있으면 위치가 원문과 어긋나므로 쓰지 않는다.
func fileURLIndex(a string) int {
	const scheme = "file:"
	shortOpt := strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--")
	for at := 0; at+len(scheme) <= len(a); at++ {
		if !asciiEqualFold(a[at:at+len(scheme)], scheme) {
			continue
		}
		prefix := a[:at]
		if prefix == "" || strings.HasSuffix(prefix, "=") || (shortOpt && at >= 2 && !strings.Contains(prefix, "=")) {
			return at
		}
	}
	return -1
}

// asciiEqualFold는 같은 길이의 s와 t를 ASCII 대소문자만 무시하고 바이트 단위로 비교한다.
func asciiEqualFold(s, t string) bool {
	if len(s) != len(t) {
		return false
	}
	for i := 0; i < len(s); i++ {
		c, d := s[i], t[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if 'A' <= d && d <= 'Z' {
			d += 'a' - 'A'
		}
		if c != d {
			return false
		}
	}
	return true
}

// bareNameHitsRoot는 '/' 없는 맨 이름 인자가 cwd 기준으로 쓰기 루트를 가리키는지 본다. cwd가 쓰기 루트의
// 상위 폴더면(예: cwd=상태 폴더, 인자 notes) 이름 하나로 쓰기 루트를 가리킬 수 있다. 위치 인자, k=v의 v,
// 짧은 옵션 묶음(-rnotes)의 뒷부분을 후보로 보고, glob 글자가 있으면 셸이 확장할 cwd의 이름들을 본다.
// cwd를 모르면 이전처럼 보지 않는다(경로처럼 보이는 인자는 safeLocations가 따로 막는다).
func (p bashPolicy) bareNameHitsRoot(args []string) bool {
	if !filepath.IsAbs(p.cwd) {
		return false
	}
	for _, a := range args {
		for _, name := range bareNameCandidates(a) {
			if !strings.ContainsAny(name, "*?[") {
				if underAny(filepath.Join(p.cwd, name), p.writeRoots) {
					return true
				}
				continue
			}
			matches, err := filepath.Glob(filepath.Join(p.cwd, name))
			if err != nil {
				return true
			}
			for _, m := range matches {
				if underAny(m, p.writeRoots) {
					return true
				}
			}
		}
	}
	return false
}

// bareNameCandidates는 인자 a에서 cwd 기준 이름으로 쓰일 수 있는 '/' 없는 값을 고른다.
func bareNameCandidates(a string) []string {
	var out []string
	add := func(s string) {
		if s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\x00") && !strings.HasPrefix(s, "~") {
			out = append(out, s)
		}
	}
	name, v, hasValue := strings.Cut(a, "=")
	switch {
	case !strings.HasPrefix(a, "-"):
		add(a)
	case !strings.HasPrefix(a, "--"):
		// 짧은 옵션 묶음: 어느 글자부터 값인지 모르므로 뒷부분을 모두 후보로 본다(-xrnotes → rnotes, notes, …).
		for j := 2; j < len(name); j++ {
			add(name[j:])
		}
	}
	if hasValue {
		add(v)
	}
	return out
}

// gitLocationsSafe는 git이 동작할 저장소(cwd와 -C 대상을 git처럼 이어 붙인 것)가 쓰기 루트 밖인지 본다.
func (p bashPolicy) gitLocationsSafe(args []string) bool {
	dir := p.cwd
	if dir != "" && (!filepath.IsAbs(dir) || underAny(dir, p.writeRoots)) {
		return false
	}
	for i := 0; i < len(args); i++ {
		if args[i] != "-C" || i+1 >= len(args) {
			continue
		}
		if unsafePathArg(args[i+1]) {
			return false
		}
		next := expandHome(args[i+1])
		if !filepath.IsAbs(next) {
			if !filepath.IsAbs(dir) {
				return false
			}
			next = filepath.Join(dir, next)
		}
		if underAny(next, p.writeRoots) {
			return false
		}
		dir = next
		i++
	}
	return true
}

// unsafePathArg는 셸이 확장하는데 hook은 그대로 보는 경로 인자인지 본다.
// glob(*?[...])과 ~user 형태는 검사한 경로와 실제 경로가 달라질 수 있어 판단 불가로 둔다.
// 따옴표 안이라 실제로는 확장되지 않는 경우도 구분할 수 없어 함께 막는다.
func unsafePathArg(s string) bool {
	if strings.HasPrefix(s, "~") && s != "~" && !strings.HasPrefix(s, "~/") {
		return true
	}
	return strings.ContainsAny(s, "*?[")
}

// pathArgValue는 managerCommands 명령 인자 중 경로로 쓰일 수 있는 값이다. option이면 경로 옵션의 값이다.
type pathArgValue struct {
	value  string
	option bool
}

// pathArgValues는 managerCommands 명령 인자 중 경로로 쓰일 수 있는 값만 고른다: 경로 옵션(pathOption)의 값과,
// '/'·'~'가 들었거나 '.'으로 시작하는 값(k=v의 v 포함. bash는 대입처럼 보이는 인자의 = 뒤 ~도 확장한다).
// 제목 같은 일반 인자(tool task add 'why?')는 여기서 고르지 않는다. 그런 인자가 셸에서 확장돼도
// cwd(쓰기 루트 밖으로 확인함) 안의 이름일 뿐이고, '/'가 없는 이름은 원래도 경로로 검사하지 않았다.
// 다만 인자 전체가 glob인 경우(*, ?, [a-z]*)는 allowManagerCommand가 따로 막는다(bareGlobArg).
//
// 경로 옵션 뒤에 '-'로 시작하는 인자가 오면 값으로 먹지 않는다. pathOption은 이름으로 넓게 잡아서
// --dirty·--outline 같은 불리언 옵션도 경로 옵션으로 보는데, 그 뒤의 --repo=<notes 경로>를 값으로
// 먹어 버리면 그 경로가 검사되지 않는다.
func pathArgValues(args []string) []pathArgValue {
	var out []pathArgValue
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, v, hasValue := strings.Cut(a, "=")
		if strings.HasPrefix(a, "-") && pathOption(name) {
			if hasValue {
				out = append(out, pathArgValue{v, true})
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				out = append(out, pathArgValue{args[i+1], true})
				i++
			}
			continue
		}
		// 붙여 쓴 짧은 옵션(-r/notes/x, -C../x)의 경로 부분도 본다. 불리언 옵션과 묶으면(-qr/notes, -xC../x)
		// 어느 글자부터 값인지 알 수 없으므로 경로처럼 보이는 뒷부분을 모두 후보로 본다.
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") {
			for j := 2; j < len(a); j++ {
				if pathLikeArg(a[j:]) {
					out = append(out, pathArgValue{a[j:], true})
				}
			}
		}
		if !strings.HasPrefix(a, "-") && pathLikeArg(a) {
			out = append(out, pathArgValue{a, false})
		}
		if hasValue && pathLikeArg(v) {
			out = append(out, pathArgValue{v, false})
		}
	}
	return out
}

// bareGlobArg는 인자 전체가 파일 이름 glob으로 동작할 수 있는지 본다(*, ?, ??, [ab]*, *.md).
// 이런 인자는 cwd의 파일 이름으로 확장되고, 그 이름이 --out=... 같은 옵션이면 명령이 옵션으로 읽는다.
// why?처럼 낱말 끝의 문장 부호 '?'는 glob이어도 cwd 안의 이름 하나만 가리키므로 막지 않는다.
func bareGlobArg(s string) bool {
	// 공백이 든 인자는 따옴표로 묶여 넘어온 것이라 셸이 확장하지 않는다(`[wip] 제목 *`).
	if s == "" || strings.ContainsAny(s, " \t\n") || !strings.ContainsAny(s, "*?[") {
		return false
	}
	// '?' 하나만 쓴 인자는 낱말 끝 문장 부호가 아니라 한 글자 이름 전부와 맞는 glob이다.
	if len(s) > 1 && strings.HasSuffix(s, "?") && !strings.ContainsAny(s[:len(s)-1], "*?[") {
		return false
	}
	return true
}

// pathOption은 이름으로 보아 경로를 받는 옵션인지 본다(--repo, --dir, --path 등과 -C).
// managerCommands 명령의 옵션 목록을 steward가 알지 못해 이름으로 넓게 잡는다.
func pathOption(name string) bool {
	if name == "-C" {
		return true
	}
	if !strings.HasPrefix(name, "--") {
		return false
	}
	lower := strings.ToLower(name)
	for _, k := range []string{"repo", "dir", "path", "root", "file", "cwd", "state", "vault", "out", "config"} {
		if strings.Contains(lower, k) {
			return true
		}
	}
	return false
}

func pathLikeArg(s string) bool {
	return strings.ContainsAny(s, "/~") || strings.HasPrefix(s, ".")
}

// expandHome은 셸이 하는 것처럼 단어 맨 앞의 ~/를 홈 디렉토리로 바꾼다.
func expandHome(s string) string {
	if s != "~" && !strings.HasPrefix(s, "~/") {
		return s
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s // 상대 경로로 남아 호출부에서 차단된다
	}
	return filepath.Join(home, strings.TrimPrefix(s, "~"))
}

func hasWordPrefix(words, prefix []string) bool {
	if len(prefix) == 0 || len(prefix) > len(words) {
		return false
	}
	for i, p := range prefix {
		if words[i] != p {
			return false
		}
	}
	return true
}

// optionRestrictedCommands는 builtinAllowed가 위험한 옵션만 골라 막는 명령이다. managerCommands로 이 거부를
// 넘을 수 없다(예: managerCommands에 find를 넣어도 find . -delete는 막힌다).
var optionRestrictedCommands = map[string]bool{
	"find": true, "rg": true, "fd": true, "tree": true, "file": true, "date": true,
}

func builtinAllowed(cmd string, args []string) bool {
	if readOnlyCommands[cmd] {
		return true
	}
	switch cmd {
	case "find":
		return allowFind(args)
	// GNU 계열은 긴 옵션 약어(--compi, --se 등)를 받으므로 접두어로 막는다.
	case "rg":
		return !anyArg(args, func(a string) bool { return longAbbrevOf(a, "--pre", "--p") })
	case "fd":
		// --exec, --exec-batch와 그 약어가 될 수 있는 --e, --ex, --exe…를 막고
		// --extension, --exclude처럼 완전한 다른 옵션은 허용한다.
		return !anyArg(args, func(a string) bool {
			name, _, _ := strings.Cut(a, "=")
			return strings.HasPrefix(name, "--exe") || name == "--e" || name == "--ex" || shortHas(a, "xX")
		})
	case "tree":
		return !anyArg(args, func(a string) bool { return isLong(a, "--output") || shortHas(a, "oR") })
	case "file":
		return !anyArg(args, func(a string) bool { return strings.HasPrefix(a, "--c") || shortHas(a, "C") })
	case "date":
		return !anyArg(args, func(a string) bool { return strings.HasPrefix(a, "--s") || shortHas(a, "s") })
	case "git":
		return allowGit(args)
	case "gh":
		return allowGh(args)
	case "steward":
		return true
	}
	return false
}

// allowManagerCommand는 managerCommands 명령을 판정한다. 첫 인자가 허용한 하위 명령이어야 하고,
// 경로로 쓰일 수 있는 인자에 glob·~user가 없어야 하며, 인자 전체가 glob인 인자가 없어야 한다.
// cwd와 경로 인자가 쓰기 루트 밖인지는 safeLocations가 먼저 본다.
func allowManagerCommand(subs map[string]bool, args []string) bool {
	if len(args) == 0 || !subs[args[0]] {
		return false
	}
	for _, pv := range pathArgValues(args[1:]) {
		if unsafePathArg(pv.value) {
			return false
		}
	}
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") && bareGlobArg(a) {
			return false
		}
	}
	return true
}

func anyArg(args []string, pred func(string) bool) bool {
	for _, a := range args {
		if pred(a) {
			return true
		}
	}
	return false
}

// beforeDoubleDash는 args에서 첫 `--` 앞부분(옵션이 올 수 있는 부분)이다. `--`가 없으면 args 전체다.
func beforeDoubleDash(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[:i]
		}
	}
	return args
}

func isLong(arg, name string) bool {
	return arg == name || strings.HasPrefix(arg, name+"=")
}

// longAbbrevOf는 arg의 옵션 이름(= 앞)이 min 이상 길이로 full을 약어로 가리키거나
// full로 시작하는지 본다(예: full=--pre면 --p, --pr, --pre, --pre-glob).
func longAbbrevOf(arg, full, min string) bool {
	name, _, _ := strings.Cut(arg, "=")
	if !strings.HasPrefix(name, min) {
		return false
	}
	return strings.HasPrefix(full, name) || strings.HasPrefix(name, full)
}

// shortHas는 `-abc` 형태의 짧은 플래그 묶음에 letters 중 하나가 들어 있는지 본다.
func shortHas(arg, letters string) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}
	return strings.ContainsAny(arg[1:], letters)
}

var findDenied = map[string]bool{
	"-delete": true, "-exec": true, "-execdir": true, "-ok": true, "-okdir": true,
	"-fprint": true, "-fprint0": true, "-fprintf": true, "-fls": true,
}

func allowFind(args []string) bool {
	return !anyArg(args, func(a string) bool { return findDenied[a] })
}

// git 전역 옵션 중 읽기에 쓰는 것만 건너뛴다. -c, --git-dir, --exec-path 등은
// 설정으로 명령을 실행시킬 수 있어(core.pager, core.fsmonitor) 판단 불가로 둔다.
var gitGlobalFlags = map[string]bool{
	"--no-pager": true, "-P": true, "--no-optional-locks": true, "--literal-pathspecs": true,
	"--no-replace-objects": true,
}

// gitSafeConfig는 전역 `-c`로 받는 정확한 설정 값이다. 모두 저장소 설정이 정한 외부 프로그램을
// 끄는 방향이다(fsmonitor 끄기, 서명 확인(gpg.program) 끄기, 훅 끄기). 그 밖의 -c는 core.pager처럼
// 명령을 실행하게 할 수 있어 판단 불가로 둔다.
var gitSafeConfig = map[string]bool{
	"core.fsmonitor=":          true,
	"log.showSignature=false":  true,
	"core.hooksPath=/dev/null": true,
}

// gitReadSubcommands는 평범한 git으로 허용하는 읽기 전용 조회다. 저장소 설정이 정한 외부 프로그램이
// 실행될 수 있는 것은 알려진 한계로 두고, 끈 채로 보고 싶으면 `steward git`을 쓴다.
var gitReadSubcommands = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "rev-parse": true, "ls-files": true,
}

// allowGit은 읽기 전용 조회를 평범한 형태 그대로 허용한다. 위험한 작업(쓰기 하위 명령, --output,
// 외부 프로그램을 켜는 옵션, 임의 -c)만 승인 대상으로 남긴다.
func allowGit(args []string) bool {
	i := 0
	for i < len(args) {
		a := args[i]
		switch {
		case a == "-C":
			if i+1 >= len(args) || unsafePathArg(args[i+1]) {
				return false
			}
			i += 2
			continue
		case a == "-c":
			if i+1 >= len(args) || !gitSafeConfig[args[i+1]] {
				return false
			}
			i += 2
			continue
		case gitGlobalFlags[a]:
			i++
			continue
		case strings.HasPrefix(a, "-"):
			return false
		}
		break
	}
	if i >= len(args) {
		return false
	}
	sub, rest := args[i], args[i+1:]
	if anyArg(rest, func(a string) bool { return isLong(a, "--output") }) {
		return false
	}
	switch {
	case gitReadSubcommands[sub]:
		// --help·remerge 계열은 옵션일 때만 프로그램을 부르므로 `--` 뒤(경로 인자)는 보지 않는다. steward git과
		// 같은 기준이다(git은 `--`를 옵션 값으로 받지 않아 `--` 뒤는 늘 경로다).
		return !anyArg(rest, func(a string) bool {
			return isLong(a, "--ext-diff") || isLong(a, "--textconv") || isLong(a, "--show-signature") ||
				gitFormatHasSignature(a)
		}) && !anyArg(beforeDoubleDash(rest), func(a string) bool { return gitRunsHelpOrMerge(sub, a) })
	case sub == "remote":
		return allowGitRemote(rest)
	case sub == "tag":
		return allowGitTag(rest)
	case sub == "branch":
		return allowGitBranch(rest)
	case sub == "worktree":
		return len(rest) > 0 && rest[0] == "list" && !anyArg(rest[1:], func(a string) bool {
			return !strings.HasPrefix(a, "-")
		})
	}
	return false
}

// gitSafeDiffMerges는 merge를 다시 하지 않는(merge 드라이버를 실행하지 않는) --diff-merges 값이다.
// on·m은 형식을 저장소 설정 log.diffMerges에서 가져와 remerge가 될 수 있으므로 넣지 않는다
// (steward git은 log.diffMerges=separate로 고정해 받지만 평범한 git은 그렇지 않다).
var gitSafeDiffMerges = map[string]bool{
	"off": true, "none": true, "first-parent": true, "1": true, "separate": true,
	"combined": true, "c": true, "dense-combined": true, "cc": true,
}

// gitRunsHelpOrMerge는 저장소 설정의 프로그램을 부를 수 있는 옵션인지 본다. --help는 git help가 되어
// help.format·man.<도구>.cmd를, --remerge-diff·--diff-merges=r은 merge.<이름>.driver를 실행한다.
// log·show의 -m은 --diff-merges=on과 같아 log.diffMerges=remerge면 merge 드라이버를 실행한다
// (ls-files -m 등 다른 하위 명령의 -m은 뜻이 달라 막지 않는다).
// --diff-merges는 값을 = 로 붙인 안전한 형식만 받는다(따로 쓴 값은 판단하지 않음).
func gitRunsHelpOrMerge(sub, a string) bool {
	if longAbbrevOf(a, "--help", "--he") || longAbbrevOf(a, "--remerge-diff", "--remer") {
		return true
	}
	if a == "-m" && (sub == "log" || sub == "show") {
		return true
	}
	if !longAbbrevOf(a, "--diff-merges", "--diff-m") {
		return false
	}
	_, v, ok := strings.Cut(a, "=")
	return !ok || !gitSafeDiffMerges[v]
}

// gitFormatHasSignature는 형식 문자열에 서명 자리표시자(%G…)가 있는지 본다(safegit과 같은 기준).
func gitFormatHasSignature(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		j := i + 1
		if j < len(s) && s[j] == '%' {
			i = j
			continue
		}
		if j < len(s) && strings.IndexByte("+- ", s[j]) >= 0 {
			j++
		}
		if j < len(s) && (s[j] == 'G' || s[j] == 'g') {
			return true
		}
	}
	return false
}

// allowGitRemote는 리모트 이름 목록(`git remote`)만 허용한다. -v, show, get-url은
// 토큰이 들어 있는 URL을 그대로 출력할 수 있어 허용하지 않는다.
func allowGitRemote(args []string) bool {
	return len(args) == 0
}

func allowGitTag(args []string) bool {
	if len(args) == 0 {
		return true
	}
	listMode := false
	for _, a := range args {
		switch {
		case a == "-l" || a == "--list":
			listMode = true
		case strings.HasPrefix(a, "-"):
			return false
		}
	}
	return listMode
}

var gitBranchFlags = map[string]bool{
	"-a": true, "--all": true, "-r": true, "--remotes": true, "-l": true, "--list": true,
	"-v": true, "-vv": true, "--verbose": true, "-q": true, "--quiet": true,
	"--show-current": true, "--color": true, "--no-color": true, "--column": true,
	"--no-column": true, "-i": true, "--ignore-case": true, "--omit-empty": true,
	"--abbrev": true, "--no-abbrev": true,
}

// 값을 하나 받는 읽기 전용 플래그. `--flag=value` 형태도 허용한다.
var gitBranchValueFlags = map[string]bool{
	"--merged": true, "--no-merged": true, "--contains": true, "--no-contains": true,
	"--points-at": true, "--sort": true, "--format": true,
}

// allowGitBranch는 목록 조회만 허용한다. 위치 인자는 -l/--list가 있을 때(패턴)만 허용한다.
// 그 밖의 위치 인자는 새 브랜치 생성이다.
func allowGitBranch(args []string) bool {
	listMode := false
	positional := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, hasValue := strings.Cut(a, "=")
		switch {
		case a == "-l" || a == "--list":
			listMode = true
		case gitBranchFlags[a]:
		case gitBranchValueFlags[name]:
			value, _ := strings.CutPrefix(a, name+"=")
			if !hasValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				value = args[i]
			}
			// --format=%(signature…)·--sort=signature는 커밋 서명을 확인하려고 gpg.program을 실행한다.
			if (name == "--format" || name == "--sort") && strings.Contains(strings.ToLower(value), "signature") {
				return false
			}
		case strings.HasPrefix(a, "--color=") || strings.HasPrefix(a, "--column=") || strings.HasPrefix(a, "--abbrev="):
		case strings.HasPrefix(a, "-"):
			return false
		default:
			positional++
		}
	}
	return positional == 0 || listMode
}

var ghAllowed = map[string]map[string]bool{
	"issue": {"view": true, "list": true},
	"pr":    {"view": true, "list": true, "diff": true, "checks": true, "status": true},
	"repo":  {"view": true},
	"run":   {"view": true, "list": true},
}

func allowGh(args []string) bool {
	if len(args) < 2 {
		return false
	}
	return ghAllowed[args[0]][args[1]]
}
