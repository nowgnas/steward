package hook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
}

// evaluateBash는 쓰기 루트 없이 판정한다(테스트·단순 판정용).
func evaluateBash(command string, prefixes [][]string) bool {
	return bashPolicy{prefixes: prefixes}.allow(command)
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
	// 관리 세션이 쓸 수 있는 폴더에 만든 저장소·설정을 git·forge가 읽어 명령을
	// 실행하게 하는 우회(core.fsmonitor, diff.external, commands.yaml 등)를 막는다.
	if !p.safeLocations(cmd, args) {
		return false
	}
	if builtinAllowed(cmd, args) {
		return true
	}
	for _, p := range p.prefixes {
		if hasWordPrefix(words, p) {
			return true
		}
	}
	return false
}

// safeLocations는 git이 동작할 저장소(cwd와 -C 대상)와 forge의 경로 인자가
// 쓰기 루트 밖인지 본다. 경로를 해석할 수 없으면 차단한다.
func (p bashPolicy) safeLocations(cmd string, args []string) bool {
	if len(p.writeRoots) == 0 {
		return true
	}
	switch cmd {
	case "git":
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
	case "forge":
		if p.cwd != "" && (!filepath.IsAbs(p.cwd) || underAny(p.cwd, p.writeRoots)) {
			return false
		}
		for _, pv := range forgePathValues(args) {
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

// forgePathValue는 forge 인자 중 경로로 쓰일 수 있는 값이다. option이면 경로 옵션의 값이다.
type forgePathValue struct {
	value  string
	option bool
}

// forgePathValues는 forge 인자 중 경로로 쓰일 수 있는 값만 고른다: 경로 옵션(forgePathOption)의 값과,
// '/'·'~'가 들었거나 '.'으로 시작하는 값(k=v의 v 포함. bash는 대입처럼 보이는 인자의 = 뒤 ~도 확장한다).
// 제목 같은 일반 인자(forge task add 'why?')는 여기서 고르지 않는다. 그런 인자가 셸에서 확장돼도
// cwd(쓰기 루트 밖으로 확인함) 안의 이름일 뿐이고, '/'가 없는 이름은 원래도 경로로 검사하지 않았다.
// 다만 인자 전체가 glob인 경우(*, ?, [a-z]*)는 builtinAllowed가 따로 막는다(forgeGlobArg).
//
// 경로 옵션 뒤에 '-'로 시작하는 인자가 오면 값으로 먹지 않는다. forgePathOption은 이름으로 넓게 잡아서
// --dirty·--outline 같은 불리언 옵션도 경로 옵션으로 보는데, 그 뒤의 --repo=<notes 경로>를 값으로
// 먹어 버리면 그 경로가 검사되지 않는다.
func forgePathValues(args []string) []forgePathValue {
	var out []forgePathValue
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, v, hasValue := strings.Cut(a, "=")
		if strings.HasPrefix(a, "-") && forgePathOption(name) {
			if hasValue {
				out = append(out, forgePathValue{v, true})
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				out = append(out, forgePathValue{args[i+1], true})
				i++
			}
			continue
		}
		// 붙여 쓴 짧은 옵션(-r/notes/x, -C../x)의 경로 부분도 본다.
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && !hasValue && len(a) > 2 && pathLikeArg(a[2:]) {
			out = append(out, forgePathValue{a[2:], true})
		}
		if !strings.HasPrefix(a, "-") && pathLikeArg(a) {
			out = append(out, forgePathValue{a, false})
		}
		if hasValue && pathLikeArg(v) {
			out = append(out, forgePathValue{v, false})
		}
	}
	return out
}

// forgeGlobArg는 인자 전체가 파일 이름 glob으로 동작할 수 있는지 본다(*, ?, ??, [ab]*, *.md).
// 이런 인자는 cwd의 파일 이름으로 확장되고, 그 이름이 --out=... 같은 옵션이면 forge가 옵션으로 읽는다.
// why?처럼 낱말 끝의 문장 부호 '?'는 glob이어도 cwd 안의 이름 하나만 가리키므로 막지 않는다.
func forgeGlobArg(s string) bool {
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

// forgePathOption은 이름으로 보아 경로를 받는 forge 옵션인지 본다(--repo, --dir, --path 등과 -C).
// forge 옵션 목록을 이 저장소가 갖고 있지 않아 이름으로 넓게 잡는다.
func forgePathOption(name string) bool {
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
	case "forge":
		if len(args) == 0 || !forgeSubcommands[args[0]] {
			return false
		}
		for _, pv := range forgePathValues(args[1:]) {
			if unsafePathArg(pv.value) {
				return false
			}
		}
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") && forgeGlobArg(a) {
				return false
			}
		}
		return true
	}
	return false
}

func anyArg(args []string, pred func(string) bool) bool {
	for _, a := range args {
		if pred(a) {
			return true
		}
	}
	return false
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

var forgeSubcommands = map[string]bool{
	"status": true, "list": true, "card": true, "verify": true, "task": true, "confirm-plan": true,
}

// git 전역 옵션 중 읽기에 쓰는 것만 건너뛴다. -c, --git-dir, --exec-path 등은
// 설정으로 명령을 실행시킬 수 있어(core.pager, core.fsmonitor) 판단 불가로 둔다.
var gitGlobalFlags = map[string]bool{
	"--no-pager": true, "-P": true, "--no-optional-locks": true, "--literal-pathspecs": true,
	"--no-replace-objects": true,
}

// gitSafeConfig는 전역 `-c`로 받는 정확한 설정 값이다. 모두 저장소 설정이 정한 외부 프로그램을
// 끄는 방향이다(fsmonitor 끄기, 서명 확인(gpg.program) 끄기, 훅 끄기). 그 밖의 -c는 core.pager처럼
// 명령을 실행하게 할 수 있어 판단 불가로 둔다. `-c diff.external=`(빈 값)은 git이 빈 이름의 프로그램을
// 실행하려다 실패하므로(git 2.47 확인) 넣지 않는다. 외부 diff는 --no-ext-diff로 끈다.
var gitSafeConfig = map[string]bool{
	"core.fsmonitor=":          true,
	"log.showSignature=false":  true,
	"core.hooksPath=/dev/null": true,
}

var gitReadSubcommands = map[string]bool{
	"status": true, "log": true, "diff": true, "show": true, "rev-parse": true, "ls-files": true,
}

// gitIndexSubcommands는 작업 트리와 index를 비교해 저장소 설정의 core.fsmonitor 프로그램을
// 실행할 수 있는 하위 명령이다(git 2.47 재현: status, diff --stat·--cached·--no-ext-diff, ls-files·-m에서
// 실행되고 log·show·rev-parse에서는 실행되지 않음). diff는 커밋끼리 비교하는 형태(`diff A B`)에서는
// 실행되지 않지만, 인자로 index를 읽는지 가리는 판정(pathspec·--no-index·--cached 조합)을 두지 않고
// diff 전체에 요구한다. 판정이 틀리면 우회가 되고, 요구가 넓으면 `-c core.fsmonitor=`를 붙이기만 하면 된다.
var gitIndexSubcommands = map[string]bool{"status": true, "diff": true, "ls-files": true}

func allowGit(args []string) bool {
	i := 0
	fsmonitorOff := false
	signatureOff := false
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
			if args[i+1] == "core.fsmonitor=" {
				fsmonitorOff = true
			}
			if args[i+1] == "log.showSignature=false" {
				signatureOff = true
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
	// 저장소 설정의 core.fsmonitor 프로그램이 실행되지 않게 끈 형태만 허용한다.
	// worktree는 .git/config를 공유하므로 워커가 심은 설정도 여기서 막힌다.
	if gitIndexSubcommands[sub] && !fsmonitorOff {
		return false
	}
	// log·show는 저장소 설정의 log.showSignature=true나 format.pretty/pretty.<이름>에 든 %G 때문에
	// gpg.program을 실행할 수 있다(서명된 커밋이 있을 때). -c log.showSignature=false로 서명 표시를 끄고,
	// 형식을 명령줄에서 명시해 설정된 형식이 쓰이지 않게 한 경우만 허용한다.
	if (sub == "log" || sub == "show") && (!signatureOff || !gitExplicitSafeFormat(rest)) {
		return false
	}
	switch {
	case gitReadSubcommands[sub]:
		// --ext-diff, --textconv는 설정된 외부 프로그램을, --show-signature와 서명 형식(%G?, %GG 등)은
		// gpg.program을 실행한다.
		if anyArg(rest, func(a string) bool {
			return isLong(a, "--ext-diff") || isLong(a, "--textconv") || isLong(a, "--show-signature") ||
				gitFormatHasSignature(a)
		}) {
			return false
		}
		// 패치를 내거나 pickaxe(-S, -G)로 내용을 비교하는 형태는 저장소 설정의 diff.external·textconv
		// 드라이버가 실행될 수 있어, 둘 다 끈 형태만 허용한다.
		if gitRunsDiffDriver(sub, rest) {
			return anyArg(rest, func(a string) bool { return a == "--no-ext-diff" }) &&
				anyArg(rest, func(a string) bool { return a == "--no-textconv" })
		}
		return true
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

// gitBuiltinPretty는 설정 pretty.<이름> 별칭이 아니라 git 내장 형식인 --pretty 이름이다.
var gitBuiltinPretty = map[string]bool{
	"oneline": true, "short": true, "medium": true, "full": true, "fuller": true,
	"reference": true, "email": true, "raw": true,
}

// gitExplicitSafeFormat은 log·show가 명령줄에서 형식을 명시했고 그 형식이 서명 정보(%G)를 찍지 않는지 본다.
// 형식을 명시하지 않으면 저장소 설정의 format.pretty나 pretty.<이름> 별칭이 쓰일 수 있어 false다.
// --oneline, 내장 이름의 --pretty, %G가 없는 형식 문자열(--format=..., --pretty=format:..., tformat:)만 받는다.
// --pretty·--format이 값을 다음 인자로 받는 형태도 본다. --no-notes처럼 형식을 정하지 않는 옵션은 무시한다.
func gitExplicitSafeFormat(rest []string) bool {
	found := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if a == "--" {
			break
		}
		switch {
		case a == "--oneline":
			found = true
		case a == "--pretty" || a == "--format":
			if i+1 >= len(rest) {
				// 값 없는 --pretty는 medium이다.
				if a == "--format" {
					return false
				}
				found = true
				continue
			}
			if !gitSafeFormatValue(a, rest[i+1], false) {
				return false
			}
			found = true
			i++
		case strings.HasPrefix(a, "--pretty=") || strings.HasPrefix(a, "--format="):
			name, v, _ := strings.Cut(a, "=")
			if !gitSafeFormatValue(name, v, true) {
				return false
			}
			found = true
		case strings.HasPrefix(a, "--pretty") || strings.HasPrefix(a, "--format") || strings.HasPrefix(a, "--oneline"):
			// 붙여 쓴 다른 형태나 알 수 없는 변형은 판단하지 않는다.
			return false
		}
	}
	return found
}

// gitSafeFormatValue는 --pretty/--format의 값 v가 안전한지 본다. 내장 이름이나 format:/tformat: 형식,
// %가 든 형식 문자열만 받는다. git은 --format=X도 --pretty=X와 똑같이 해석해서, %가 없는 X는 내장 이름이
// 아니면 설정 pretty.<X> 별칭으로 찾는다(별칭 안의 %G로 gpg.program이 실행될 수 있음). 그래서 둘을 같게 본다.
func gitSafeFormatValue(name, v string, inline bool) bool {
	if gitFormatHasSignature(v) {
		return false
	}
	if gitBuiltinPretty[v] || strings.HasPrefix(v, "format:") || strings.HasPrefix(v, "tformat:") {
		return true
	}
	// --pretty=%h, --format=%h처럼 형식 문자열을 바로 쓴 경우.
	return strings.Contains(v, "%")
}

// gitFormatHasSignature는 형식 문자열 s에 서명(%G…)이나 reflog(%g…) 자리표시자가 있는지 본다.
// git은 % 바로 뒤의 수식자 '+', '-', ' '(줄바꿈 추가·앞 줄바꿈 제거·공백 추가)를 건너뛰고 자리표시자를
// 읽으므로(%+G?, %-GG, '% GS') 수식자도 건너뛰고 본다. %%는 글자 %라 자리표시자가 아니다.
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

// gitPatchLong은 패치 본문을 내게 하거나 내용 비교(pickaxe)를 하는 긴 옵션이다(= 앞 이름).
// git 2.47에서 -U·--unified·--patch-with-stat·--patch-with-raw·--binary·-c·--cc·--dd·--remerge-diff가
// --stat과 함께여도 textconv·외부 diff를 실행함을 확인했다. --word-diff·--color-words·-W·
// --inter-hunk-context는 2.47에서 단독으로는 패치를 켜지 않았지만 패치 형식 옵션이라 함께 본다.
var gitPatchLong = map[string]bool{
	"--patch": true, "--unified": true, "--patch-with-raw": true, "--patch-with-stat": true,
	"--cc": true, "--dd": true, "--combined-all-paths": true, "--remerge-diff": true, "--binary": true,
	"--function-context": true, "--word-diff": true, "--color-words": true, "--inter-hunk-context": true,
	"--pickaxe-regex": true, "--pickaxe-all": true,
}

// gitPatchShort는 짧은 옵션 묶음(-sp 등)에 들어 있으면 패치·내용 비교로 보는 글자다.
// p·u(패치), U(문맥 줄 수), c·m(머지 diff), W(함수 문맥), L(줄 범위 이력), S·G(pickaxe).
// 묶음 안의 값 글자까지 보므로(-Sexpr) 넓게 잡히지만, 넓게 잡히면 두 --no-* 옵션을 요구할 뿐이다.
const gitPatchShort = "puUcmWLSG"

// gitNonPatchLong은 diff·show의 기본 패치 출력을 통계·이름·요약으로 바꾸는 옵션이다(= 앞 이름).
var gitNonPatchLong = map[string]bool{
	"--stat": true, "--shortstat": true, "--numstat": true, "--dirstat": true, "--dirstat-by-file": true,
	"--cumulative": true, "--name-only": true, "--name-status": true, "--summary": true,
	"--compact-summary": true, "--raw": true, "--check": true, "--no-patch": true,
}

// gitRunsDiffDriver는 diff/show/log가 외부 diff·textconv 드라이버를 거칠 수 있는 형태인지 본다.
// 패치를 내는 옵션이 하나라도 있으면 통계 옵션이 함께 있어도 패치로 본다(git diff --stat -p는 둘 다 낸다).
// diff·show는 기본이 패치 출력이라, 패치 옵션 없이 통계·이름·요약 옵션(-s 포함)만 있을 때만 비패치다.
// log·show의 머지 diff(--diff-merges=<off·none 외>)도 패치이고, show는 --first-parent도 머지 diff를 낸다.
func gitRunsDiffDriver(sub string, rest []string) bool {
	patch, nonPatch := false, false
	for _, a := range rest {
		if a == "--" {
			break
		}
		name, value, _ := strings.Cut(a, "=")
		switch {
		case gitPatchLong[name]:
			patch = true
		case name == "--diff-merges":
			patch = patch || (value != "off" && value != "none")
		case sub == "show" && name == "--first-parent":
			patch = true
		case gitNonPatchLong[name]:
			nonPatch = true
		case len(a) > 1 && a[0] == '-' && a[1] != '-':
			if strings.ContainsAny(a[1:], gitPatchShort) {
				patch = true
			} else if strings.ContainsRune(a[1:], 's') {
				nonPatch = true
			}
		}
	}
	switch sub {
	case "diff", "show":
		return patch || !nonPatch
	case "log":
		return patch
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
			if !hasValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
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
