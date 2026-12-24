// Package harness는 관리 세션이 읽는 하네스 지시(스킬·로컬 규칙·배정표 등 Markdown)와 설정 파일을 읽기 전용으로
// 점검한다. 기계로 찾을 수 있는 것만 본다: 없는 steward 하위 명령·플래그를 가리키는 문장, 설정에 없는 키를 가리키는
// 문장, 설정 파일의 모르는 키. 파일은 고치지 않는다.
package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 점검 결과 종류.
const (
	KindUnknownCommand   = "unknown_command"    // 없는 steward 명령·하위 명령
	KindUnknownFlag      = "unknown_flag"       // 그 명령에 없는 플래그
	KindUnknownConfigRef = "unknown_config_ref" // 문서가 가리키는 설정 키가 설정에 없음
	KindUnknownConfigKey = "unknown_config_key" // 설정 파일에 steward가 모르는 키
	KindInvalidConfig    = "invalid_config"     // 설정 파일이 JSON 객체가 아님
)

// Finding은 점검 결과 하나다. Line은 1부터 센다(모르면 0).
type Finding struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Kind    string `json:"kind"`
	Command string `json:"command,omitempty"`
	Flag    string `json:"flag,omitempty"`
	Key     string `json:"key,omitempty"`
	Message string `json:"message"`
}

// Command는 steward 명령 하나의 모양이다.
type Command struct {
	// Subs는 하위 명령이다. 비어 있지 않으면 첫 위치 인자가 하위 명령이다.
	Subs map[string]Command
	// NeedsSub이면 하위 명령 없이 쓸 수 없다(첫 위치 인자가 하위 명령이 아니면 없는 하위 명령으로 본다).
	NeedsSub bool
	// Flags는 이 명령이 받는 플래그 이름(-- 없이)이다.
	Flags []string
	// PassThrough면 뒤 인자를 다른 프로그램에 넘기므로 플래그를 보지 않는다(steward git).
	PassThrough bool
}

// Spec은 steward 최상위 명령 표다.
type Spec map[string]Command

var (
	wordRe   = regexp.MustCompile(`^[a-z][a-z0-9-]*(\|[a-z][a-z0-9-]*)*$`)
	flagRe   = regexp.MustCompile(`^--([A-Za-z][A-Za-z0-9-]*)(=.*)?$`)
	keyRe    = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*`)
	cfgRefRe = regexp.MustCompile("설정(?:의|\\s*키)?\\s*`([^`]+)`")
	fenceRe  = regexp.MustCompile("^\\s*(```|~~~)")
)

// stopTokens는 한 steward 명령의 인자가 끝나는 셸 구분자다.
var stopTokens = map[string]bool{"|": true, "||": true, "&&": true, ";": true, ">": true, ">>": true, "<": true, "--": true, "2>&1": true}

// CheckDoc은 Markdown 문서에서 코드(백틱 구간·코드 블록)에 적힌 steward 명령과 "설정 `키`" 문장을 점검한다.
// configKeys가 nil이면 설정 키 문장은 보지 않는다.
func CheckDoc(file string, content []byte, spec Spec, configKeys map[string]bool) []Finding {
	var out []Finding
	sc := bufio.NewScanner(bytes.NewReader(content))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	inFence := false
	line := 0
	for sc.Scan() {
		line++
		text := sc.Text()
		if fenceRe.MatchString(text) {
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, checkCode(file, line, text, spec)...)
			continue
		}
		for _, span := range codeSpans(text) {
			out = append(out, checkCode(file, line, span, spec)...)
		}
		if configKeys != nil {
			for _, idx := range cfgRefRe.FindAllStringSubmatchIndex(text, -1) {
				if otherSettings(text[:idx[0]]) {
					continue
				}
				key := keyRe.FindString(text[idx[2]:idx[3]])
				if key == "" || configKeys[key] {
					continue
				}
				out = append(out, Finding{File: file, Line: line, Kind: KindUnknownConfigRef, Key: key,
					Message: fmt.Sprintf("설정에 없는 키 %q를 가리킴", key)})
			}
		}
	}
	return out
}

// otherQualifiers는 "전역 설정의 `core.excludesFile`"처럼 steward가 아닌 설정을 가리킬 때 "설정" 앞에 오는 말이다.
var otherQualifiers = map[string]bool{
	"전역": true, "저장소": true, "git": true, "Git": true, "에이전트": true, "사용자": true, "프로젝트": true,
	"시스템": true, "터미널": true, "Claude": true, "Codex": true, "IDE": true, "셸": true,
}

// otherSettings는 "설정" 바로 앞(before의 끝)이 steward 설정이 아님을 뜻하는지 본다: 글자에 붙은 "설정"(재설정 등)이거나
// 앞 낱말이 otherQualifiers다.
func otherSettings(before string) bool {
	if before != "" {
		r, _ := utf8.DecodeLastRuneInString(before)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	// 앞 낱말: 공백을 뺀 끝에서 글자·숫자가 이어진 부분("파일(전역 " → "전역").
	before = strings.TrimRightFunc(before, unicode.IsSpace)
	start := 0
	if i := strings.LastIndexFunc(before, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }); i >= 0 {
		_, size := utf8.DecodeRuneInString(before[i:])
		start = i + size
	}
	return otherQualifiers[before[start:]]
}

// codeSpans는 한 줄의 백틱 구간 안 글자를 돌려준다(짝이 없는 백틱 뒤는 버린다).
func codeSpans(line string) []string {
	var out []string
	for {
		i := strings.IndexByte(line, '`')
		if i < 0 {
			return out
		}
		n := 1
		for i+n < len(line) && line[i+n] == '`' {
			n++
		}
		fence := strings.Repeat("`", n)
		rest := line[i+n:]
		j := strings.Index(rest, fence)
		if j < 0 {
			return out
		}
		out = append(out, rest[:j])
		line = rest[j+n:]
	}
}

// checkCode는 코드 한 조각에서 steward 명령을 찾아 점검한다.
func checkCode(file string, line int, code string, spec Spec) []Finding {
	var out []Finding
	toks := strings.Fields(code)
	for i := 0; i < len(toks); i++ {
		if !isSteward(toks[i]) || !commandStart(toks[:i]) {
			continue
		}
		args := toks[i+1:]
		end := len(args)
		for k, t := range args {
			if stopTokens[t] || isSteward(t) {
				end = k
				break
			}
		}
		out = append(out, checkInvocation(file, line, args[:end], spec)...)
		i += end
	}
	return out
}

// commandStart는 앞 토큰들 뒤에 오는 토큰이 명령 이름 자리인지 본다(조각의 처음, 셸 구분자·프롬프트 뒤,
// 환경 변수 대입이나 env·sudo 뒤). 표 예시의 "steward" 같은 값은 명령으로 보지 않는다.
func commandStart(before []string) bool {
	for k := len(before) - 1; k >= 0; k-- {
		t := before[k]
		switch {
		case stopTokens[t], t == "$", t == "#", t == "&", t == "(", t == "`":
			return true
		case t == "env", t == "sudo", t == "exec", t == "time", t == "command":
			continue
		case strings.Contains(t, "=") && !strings.HasPrefix(t, "-"):
			continue // FOO=1 steward ...
		default:
			return false
		}
	}
	return true
}

func isSteward(t string) bool {
	return t == "steward" || strings.HasSuffix(t, "/steward")
}

// checkInvocation은 "steward" 뒤 인자를 점검한다.
func checkInvocation(file string, line int, args []string, spec Spec) []Finding {
	if len(args) == 0 {
		return nil
	}
	f := func(kind, cmd, flag, msg string) Finding {
		return Finding{File: file, Line: line, Kind: kind, Command: cmd, Flag: flag, Message: msg}
	}
	first := args[0]
	if strings.HasPrefix(first, "-") {
		// steward --version·--help 같은 최상위 플래그.
		if m := flagRe.FindStringSubmatch(first); m != nil && m[1] != "version" && m[1] != "help" {
			return []Finding{f(KindUnknownFlag, "steward", "--"+m[1], fmt.Sprintf("steward에 없는 플래그 --%s", m[1]))}
		}
		return nil
	}
	if !wordRe.MatchString(first) {
		return nil // <명령> 같은 자리 표시
	}
	var out []Finding
	tops := strings.Split(first, "|")
	for _, name := range tops {
		if _, ok := spec[name]; !ok {
			out = append(out, f(KindUnknownCommand, "steward "+name, "", fmt.Sprintf("없는 명령 steward %s", name)))
		}
	}
	if len(out) > 0 || len(tops) > 1 {
		return out
	}
	cmd := spec[first]
	path := "steward " + first
	rest := args[1:]
	leaf := cmd
	if len(cmd.Subs) > 0 {
		var second string
		if len(rest) > 0 && wordRe.MatchString(rest[0]) {
			second = rest[0]
		}
		switch {
		case second == "":
			if !cmd.NeedsSub {
				break
			}
			return nil // 하위 명령 자리 표시(<sub>)나 명령 이름만 언급
		default:
			subs := strings.Split(second, "|")
			unknown := 0
			for _, s := range subs {
				if _, ok := cmd.Subs[s]; !ok {
					unknown++
					if cmd.NeedsSub || len(subs) > 1 {
						out = append(out, f(KindUnknownCommand, path+" "+s, "", fmt.Sprintf("없는 하위 명령 %s %s", path, s)))
					}
				}
			}
			if len(subs) > 1 || len(out) > 0 {
				return out
			}
			if unknown == 0 {
				leaf = cmd.Subs[second]
				path += " " + second
				rest = rest[1:]
			}
			// 하위 명령이 아닌 위치 인자(steward route 뒤 값 등)면 최상위 명령의 플래그로 본다.
		}
	}
	if leaf.PassThrough {
		return out
	}
	known := map[string]bool{}
	for _, fl := range leaf.Flags {
		known[fl] = true
	}
	seen := map[string]bool{}
	for _, t := range rest {
		t = strings.Trim(t, "[](){},…\"'")
		for _, part := range strings.Split(t, "|") {
			part = strings.Trim(part, "[](){}")
			m := flagRe.FindStringSubmatch(part)
			if m == nil || known[m[1]] || seen[m[1]] {
				continue
			}
			seen[m[1]] = true
			out = append(out, f(KindUnknownFlag, path, "--"+m[1], fmt.Sprintf("%s에 없는 플래그 --%s", path, m[1])))
		}
	}
	return out
}

// CheckConfig는 설정 파일(JSON 객체)의 최상위 키 중 keys에 없는 것을 줄 번호와 함께 찾는다.
func CheckConfig(file string, content []byte, keys map[string]bool) []Finding {
	dec := json.NewDecoder(bytes.NewReader(content))
	invalid := func(err error) []Finding {
		line := 0
		var se *json.SyntaxError
		if errors.As(err, &se) {
			line = lineAt(content, int(se.Offset))
		}
		msg := "설정 파일이 JSON 객체가 아님"
		if err != nil {
			msg += ": " + err.Error()
		}
		return []Finding{{File: file, Line: line, Kind: KindInvalidConfig, Message: msg}}
	}
	tok, err := dec.Token()
	if err != nil {
		return invalid(err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return invalid(nil)
	}
	var out []Finding
	for dec.More() {
		start := dec.InputOffset()
		tok, err := dec.Token()
		if err != nil {
			return append(out, invalid(err)...)
		}
		key, _ := tok.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return append(out, invalid(err)...)
		}
		if keys[key] {
			continue
		}
		// InputOffset은 키 앞 구분자 위치일 수 있으니 실제 키 글자를 찾아 줄을 정한다.
		off := int(start)
		if k := bytes.Index(content[off:], []byte(`"`)); k >= 0 {
			off += k
		}
		out = append(out, Finding{File: file, Line: lineAt(content, off), Kind: KindUnknownConfigKey, Key: key,
			Message: fmt.Sprintf("steward가 모르는 설정 키 %q", key)})
	}
	return out
}

func lineAt(content []byte, off int) int {
	if off > len(content) {
		off = len(content)
	}
	if off < 0 {
		off = 0
	}
	return bytes.Count(content[:off], []byte("\n")) + 1
}

// ConfigKeys는 설정 구조체의 json 태그에서 최상위 키 이름을 모은다.
func ConfigKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	for i := 0; i < t.NumField(); i++ {
		fld := t.Field(i)
		name, _, _ := strings.Cut(fld.Tag.Get("json"), ",")
		if name == "-" || !fld.IsExported() {
			continue
		}
		if name == "" {
			name = fld.Name
		}
		keys[name] = true
	}
	return keys
}

// Sort는 결과를 파일·줄·종류 순으로 정렬한다.
func Sort(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		if fs[i].File != fs[j].File {
			return fs[i].File < fs[j].File
		}
		return fs[i].Line < fs[j].Line
	})
}
