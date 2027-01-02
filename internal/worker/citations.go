package worker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/worktree"
)

// 인용 확인 항목 코드(#130). 워커가 결과 줄의 evidence·reason에 적은 파일·줄·커밋이 실제로 있는지 코드로 본다.
const (
	// FindingCitedMissing: 인용한 파일·줄·커밋 중 worktree에 없는 것이 있음(불일치).
	FindingCitedMissing = "cited_missing"
	// FindingCitedUnverified: 인용한 파일·커밋 중 확인하지 못한 것이 있음(worktree 밖 경로·심볼릭 링크·worktree 없음·
	// git 조회 실패 등. "없음"과 구분하는 "확인 못 함").
	FindingCitedUnverified = "cited_unverified"
)

// maxCitations는 한 결과에서 확인하는 인용 수 상한이다(종류마다). 나머지는 확인하지 않는다.
const maxCitations = 20

// citationCommitDeadline은 한 결과의 커밋 인용을 모두 확인하는 전체 기한이다.
var citationCommitDeadline = 30 * time.Second

// maxCitedReadBytes는 줄 번호를 확인하려고 읽는 파일 크기 상한이다. 넘으면 그 인용은 확인 못 함이다.
var maxCitedReadBytes int64 = 8 << 20

var (
	// urlPattern은 인용을 찾기 전에 지우는 URL이다(네트워크 주소는 확인하지 않음).
	urlPattern = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://\S+`)
	// citedPathPattern은 파일 경로(확장자 있음)와 선택 줄 번호다. 폴더 구분자가 있거나 줄 번호가 붙은 것만 인용으로 본다.
	citedPathPattern = regexp.MustCompile(`(?:^|[\s(\[{<>"'` + "`" + `,;=*|])((?:/|\.{1,2}/)?(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_-][A-Za-z0-9_.-]*\.[A-Za-z][A-Za-z0-9]{0,9})(?::(\d{1,7})(?:-(\d{1,7}))?)?`)
	// citedCommitPattern은 16진수 커밋 이름(7~40자)이다. 숫자와 글자가 모두 있어야 하고, UUID·버전의 일부는 뺀다.
	citedCommitPattern = regexp.MustCompile(`[0-9A-Za-z_]+`)
)

// Citation은 근거에서 찾은 인용 하나다. Commit이 있으면 커밋, 아니면 파일이다. HasLine이 참이면 Line~EndLine 줄을
// 인용한 것이다(범위가 없으면 EndLine은 Line과 같음). `a.go:0`처럼 적은 값 그대로라 0이나 거꾸로 된 범위일 수 있다.
type Citation struct {
	Path    string
	HasLine bool
	Line    int
	EndLine int
	Commit  string
}

// Citations는 텍스트에서 명확히 식별할 수 있는 파일 경로(`경로/이름.확장자`, `이름.확장자:줄`, `경로:줄-줄`)와 커밋
// 이름을 찾는다. URL과 도메인처럼 보이는 경로(첫 폴더 이름에 '.'이 있음, `.github`처럼 '.'로 시작하는 것은 제외)는 뺀다.
// 경로 바로 뒤에 이름이 이어지는 것(`internal/worktree.CommitExists`가 잘린 것), 확장자가 대문자로 시작하는 Go
// 식별자(`os/exec.Command`), 폴더 이름 안에 `..`이 든 범위 표기(`origin/main...HEAD`)도 뺀다.
// 같은 인용은 한 번만, 종류마다 maxCitations개까지다.
func Citations(text string) []Citation {
	return citations(text, nil)
}

// citations는 Citations와 같되, skip이 참인 파일 인용은 결과에 넣지 않고 maxCitations 상한에도 세지 않는다.
func citations(text string, skip func(Citation) bool) []Citation {
	text = urlPattern.ReplaceAllString(text, " ")
	var out []Citation
	seen := map[string]bool{}
	files := 0
	for _, m := range citedPathPattern.FindAllStringSubmatchIndex(text, -1) {
		group := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return text[m[2*i]:m[2*i+1]]
		}
		p, line, end := group(1), group(2), group(3)
		if !strings.Contains(p, "/") && line == "" {
			continue
		}
		if !pathEndBoundary(text, m[1]) || !plausiblePath(p, line != "") {
			continue
		}
		if !strings.Contains(p, "/") && hostLike(p) {
			continue // 호스트:포트처럼 보임(api.example.com:443)
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		if strings.Contains(p, "/") && strings.Contains(first, ".") && !strings.HasPrefix(first, ".") {
			continue // 도메인처럼 보임(example.com/a.html)
		}
		c := Citation{Path: p, HasLine: line != ""}
		c.Line, _ = strconv.Atoi(line)
		c.EndLine = c.Line
		if end != "" {
			c.EndLine, _ = strconv.Atoi(end)
		}
		key := p + ":" + line + "-" + end
		if seen[key] || files >= maxCitations || (skip != nil && skip(c)) {
			continue
		}
		seen[key] = true
		files++
		out = append(out, c)
	}
	commits := 0
	for _, loc := range citedCommitPattern.FindAllStringIndex(text, -1) {
		h := text[loc[0]:loc[1]]
		if !isCommitName(h) || !commitBoundary(text, loc[0], loc[1]) || seen["commit:"+h] || commits >= maxCitations {
			continue
		}
		seen["commit:"+h] = true
		commits++
		out = append(out, Citation{Commit: h})
	}
	return out
}

// pathEndBoundary는 경로 인용이 text[:end]에서 끝나는지 본다. 뒤에 이름 글자·'/'·'-'가 이어지거나 '.' 뒤에 이름
// 글자가 이어지면 더 긴 이름의 앞부분이다. 문장 끝 마침표, 닫는 괄호·따옴표, 한글 조사 등은 끝으로 본다.
func pathEndBoundary(text string, end int) bool {
	if end >= len(text) {
		return true
	}
	next := text[end]
	if next == '.' {
		return end+1 >= len(text) || !isPathByte(text[end+1])
	}
	return !isPathByte(next) && next != '/' && next != '\\'
}

func isPathByte(b byte) bool {
	return b == '_' || b == '-' || ('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

// plausiblePath는 경로 모양의 p가 파일 인용일 만한지 본다. `..` 폴더는 보안 확인(확인 못 함)으로 넘기려고 남기고,
// 이름 안의 `..`(`main...HEAD` 같은 커밋 범위)와 대문자로 시작하는 확장자(`exec.Command` 같은 Go 식별자)는 뺀다.
// 줄 번호가 붙으면(`x.R:3`) 식별자로 보지 않는다.
func plausiblePath(p string, hasLine bool) bool {
	for _, part := range strings.Split(p, "/") {
		if part != ".." && strings.Contains(part, "..") {
			return false
		}
	}
	ext := p[strings.LastIndexByte(p, '.')+1:]
	return hasLine || ext[0] < 'A' || ext[0] > 'Z'
}

// hostTLDs는 폴더 없는 `이름.끝:숫자`를 파일이 아닌 호스트:포트로 볼 흔한 최상위 도메인이다.
var hostTLDs = map[string]bool{
	"com": true, "net": true, "org": true, "io": true, "dev": true, "co": true, "ai": true, "app": true,
	"cloud": true, "kr": true, "jp": true, "cn": true, "uk": true, "de": true, "internal": true, "local": true,
	"localhost": true, "lan": true, "corp": true,
}

// hostLike는 폴더 없는 p가 호스트 이름처럼 보이는지(마지막 점 뒤가 흔한 최상위 도메인) 본다.
func hostLike(p string) bool {
	return hostTLDs[strings.ToLower(p[strings.LastIndexByte(p, '.')+1:])]
}

// isCommitName은 h가 숫자와 a~f 글자를 모두 가진 7~40자 소문자 16진수인지 본다.
func isCommitName(h string) bool {
	if len(h) < 7 || len(h) > 40 {
		return false
	}
	for _, c := range h {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return strings.ContainsAny(h, "0123456789") && strings.ContainsAny(h, "abcdef")
}

// commitBoundary는 text[start:end] 앞뒤가 UUID·경로·버전·이슈 번호의 일부가 아닌지 본다('-' '.' '/' ':' '#' '@'로 붙어 있지 않음).
func commitBoundary(text string, start, end int) bool {
	joined := func(b byte) bool { return strings.IndexByte("-./:#@", b) >= 0 }
	if start > 0 && joined(text[start-1]) {
		return false
	}
	return end >= len(text) || !joined(text[end])
}

// CitationResult는 인용 확인 결과의 개수다. 파일 이름·커밋 이름은 남기지 않는다.
type CitationResult struct {
	Checked    int
	Missing    int
	Unverified int
}

// CitationInput은 CheckCitations의 입력이다.
type CitationInput struct {
	// Dir은 worktree 경로다. 비었거나 없으면 모든 인용이 확인 못 함이다.
	Dir  string
	Text string
	// Changes는 이번 작업의 변경 파일이다(ChangesKnown이 참일 때만 씀). 이번 작업에서 지운 파일의 인용은 없음으로 보지 않는다.
	Changes      []worktree.FileChange
	ChangesKnown bool
	// CommitExists는 커밋 존재를 본다(nil이면 worktree.CommitExists).
	CommitExists func(ctx context.Context, dir, rev string) (bool, error)
}

// CheckCitations는 인용한 파일·줄·커밋이 worktree에 있는지 본다. 워커가 적은 경로는 신뢰하지 않는 입력이라
// 절대 경로·`..`·심볼릭 링크를 따라가지 않고(확인 못 함), 파일 내용은 줄 수만 세고 남기지 않는다.
func CheckCitations(ctx context.Context, in CitationInput) CitationResult {
	var r CitationResult
	dirOK := false
	if in.Dir != "" {
		if fi, err := os.Stat(in.Dir); err == nil && fi.IsDir() {
			dirOK = true
		}
	}
	// worktree가 없으면 a/·b/가 접두어인지 알 수 없으므로 빼지 않고 모두 확인 못 함으로 센다.
	var skip func(Citation) bool
	if dirOK {
		skip = func(c Citation) bool { return !c.HasLine && diffPrefixed(in.Dir, c.Path) }
	}
	cites := citations(in.Text, skip)
	if len(cites) == 0 {
		return r
	}
	exists := in.CommitExists
	if exists == nil {
		exists = worktree.CommitExists
	}
	// 커밋 조회는 인용마다 git을 실행하므로 전체 기한을 둔다. 넘기면 남은 커밋 인용은 확인 못 함이다.
	ctx, cancel := context.WithTimeout(ctx, citationCommitDeadline)
	defer cancel()
	changed := map[string]bool{}
	for _, c := range in.Changes {
		changed[filepath.ToSlash(filepath.Clean(c.Path))] = true
	}
	for _, c := range cites {
		r.Checked++
		if !dirOK {
			r.Unverified++
			continue
		}
		var st citeState
		if c.Commit != "" {
			ok, err := false, ctx.Err()
			if err == nil {
				ok, err = exists(ctx, in.Dir, c.Commit)
			}
			switch {
			case err != nil:
				st = citeUnverified
			case ok:
				st = citeOK
			default:
				st = citeMissing
			}
		} else {
			st = checkCitedFile(in.Dir, c, changed, in.ChangesKnown)
			// `a/foo.go:12`는 diff 줄(hunk)을 가리킨 것일 수 있어 worktree에 a가 없다고 없음으로 단정하지 않는다.
			if st == citeMissing && c.HasLine && diffPrefixed(in.Dir, c.Path) {
				st = citeUnverified
			}
		}
		switch st {
		case citeMissing:
			r.Missing++
		case citeUnverified:
			r.Unverified++
		}
	}
	return r
}

// diffPrefixed는 p가 diff 머리의 `a/`·`b/` 접두어가 붙은 경로(`a/foo.go b/foo.go`)로 보이는지 본다. worktree 맨 위에
// 실제로 `a`·`b`가 있으면(심볼릭 링크 포함) 접두어가 아니라 그 폴더의 인용으로 보고 그대로 확인한다. `..`·`.`·`.git`·
// 빈 폴더 이름이 든 경로는 접두어로 빼지 않는다(보안 확인으로 확인 못 함). dir은 있는 폴더여야 한다.
func diffPrefixed(dir, p string) bool {
	if !strings.HasPrefix(p, "a/") && !strings.HasPrefix(p, "b/") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "" || part == "." || part == ".git" {
			return false
		}
	}
	_, err := os.Lstat(filepath.Join(dir, p[:1]))
	return errors.Is(err, os.ErrNotExist)
}

type citeState int

const (
	citeOK citeState = iota
	citeMissing
	citeUnverified
)

// checkCitedFile은 파일 인용 하나를 본다. worktree 밖을 가리킬 수 있는 경로와 심볼릭 링크는 확인 못 함이다.
func checkCitedFile(dir string, c Citation, changed map[string]bool, changesKnown bool) citeState {
	p := filepath.ToSlash(c.Path)
	p = strings.TrimPrefix(p, "./")
	if strings.HasPrefix(p, "/") || filepath.IsAbs(c.Path) {
		return citeUnverified
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." || part == "" || part == "." || part == ".git" {
			return citeUnverified
		}
	}
	// 줄 번호 형식은 지운 파일 예외보다 먼저 본다(지운 파일의 `a.go:0`도 잘못된 인용).
	if c.HasLine && (c.Line < 1 || c.EndLine < c.Line) {
		return citeMissing
	}
	cur := dir
	parts := strings.Split(p, "/")
	var leaf os.FileInfo
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if !changesKnown {
				return citeUnverified // 이번 작업에서 지웠는지 알 수 없음
			}
			if changed[p] {
				return citeOK // 이번 작업에서 지운 파일
			}
			return citeMissing
		}
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return citeUnverified
		}
		if i < len(parts)-1 && !fi.IsDir() {
			return citeMissing
		}
		if i == len(parts)-1 && !fi.Mode().IsRegular() {
			return citeUnverified
		}
		leaf = fi
	}
	if !c.HasLine {
		return citeOK
	}
	n, err := countLines(cur, leaf)
	if err != nil {
		return citeUnverified
	}
	if c.EndLine > n {
		return citeMissing
	}
	return citeOK
}

// countLines는 파일의 줄 수다(마지막 줄에 줄바꿈이 없어도 센다). maxCitedReadBytes를 넘으면 오류다.
// want는 확인 단계에서 Lstat으로 본 일반 파일이다. 확인과 열기 사이에 심볼릭 링크로 바뀌면 worktree 밖을,
// FIFO로 바뀌면 열기에서 멈출 수 있으므로 countUntrackedLines와 같이 O_NOFOLLOW|O_NONBLOCK으로 열고,
// 연 파일이 일반 파일이며 확인한 파일과 같은지(os.SameFile) 다시 본다.
func countLines(path string, want os.FileInfo) (int, error) {
	if want == nil || !want.Mode().IsRegular() {
		return 0, errors.New("일반 파일이 아닙니다")
	}
	if want.Size() > maxCitedReadBytes {
		return 0, errors.New("파일이 너무 큽니다")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	got, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !got.Mode().IsRegular() || !os.SameFile(want, got) {
		return 0, errors.New("확인한 뒤 파일이 바뀌었습니다")
	}
	if got.Size() > maxCitedReadBytes {
		return 0, errors.New("파일이 너무 큽니다")
	}
	buf := make([]byte, 32<<10)
	var n, read int64
	var lastByte byte
	for {
		k, err := f.Read(buf)
		if k > 0 {
			read += int64(k)
			if read > maxCitedReadBytes {
				return 0, errors.New("파일이 너무 큽니다")
			}
			n += int64(bytes.Count(buf[:k], []byte{'\n'}))
			lastByte = buf[k-1]
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return 0, err
		}
	}
	if read > 0 && lastByte != '\n' {
		n++
	}
	return int(n), nil
}
