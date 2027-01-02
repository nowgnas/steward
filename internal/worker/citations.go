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

// maxCitedReadBytes는 줄 번호를 확인하려고 읽는 파일 크기 상한이다. 넘으면 그 인용은 확인 못 함이다.
var maxCitedReadBytes int64 = 8 << 20

var (
	// urlPattern은 인용을 찾기 전에 지우는 URL이다(네트워크 주소는 확인하지 않음).
	urlPattern = regexp.MustCompile(`\b[A-Za-z][A-Za-z0-9+.-]*://\S+`)
	// citedPathPattern은 파일 경로(확장자 있음)와 선택 줄 번호다. 폴더 구분자가 있거나 줄 번호가 붙은 것만 인용으로 본다.
	citedPathPattern = regexp.MustCompile(`(?:^|[\s(\[{<"'` + "`" + `,;])((?:/|\.{1,2}/)?(?:[A-Za-z0-9_.-]+/)*[A-Za-z0-9_-][A-Za-z0-9_.-]*\.[A-Za-z][A-Za-z0-9]{0,9})(?::(\d{1,7})(?:-(\d{1,7}))?)?`)
	// citedCommitPattern은 16진수 커밋 이름(7~40자)이다. 숫자와 글자가 모두 있어야 하고, UUID·버전의 일부는 뺀다.
	citedCommitPattern = regexp.MustCompile(`[0-9A-Za-z_]+`)
)

// Citation은 근거에서 찾은 인용 하나다. Commit이 있으면 커밋, 아니면 파일(Line·EndLine은 0이면 없음)이다.
type Citation struct {
	Path    string
	Line    int
	EndLine int
	Commit  string
}

// Citations는 텍스트에서 명확히 식별할 수 있는 파일 경로(`경로/이름.확장자`, `이름.확장자:줄`, `경로:줄-줄`)와 커밋
// 이름을 찾는다. URL과 도메인처럼 보이는 경로(첫 폴더 이름에 '.'이 있음, `.github`처럼 '.'로 시작하는 것은 제외)는 뺀다.
// 같은 인용은 한 번만, 종류마다 maxCitations개까지다.
func Citations(text string) []Citation {
	text = urlPattern.ReplaceAllString(text, " ")
	var out []Citation
	seen := map[string]bool{}
	files := 0
	for _, m := range citedPathPattern.FindAllStringSubmatch(text, -1) {
		p, line, end := m[1], m[2], m[3]
		if !strings.Contains(p, "/") && line == "" {
			continue
		}
		first, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
		if strings.Contains(p, "/") && strings.Contains(first, ".") && !strings.HasPrefix(first, ".") {
			continue // 도메인처럼 보임(example.com/a.html)
		}
		c := Citation{Path: p}
		c.Line, _ = strconv.Atoi(line)
		c.EndLine, _ = strconv.Atoi(end)
		key := p + ":" + line + "-" + end
		if seen[key] || files >= maxCitations {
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
	cites := Citations(in.Text)
	if len(cites) == 0 {
		return r
	}
	dirOK := false
	if in.Dir != "" {
		if fi, err := os.Stat(in.Dir); err == nil && fi.IsDir() {
			dirOK = true
		}
	}
	exists := in.CommitExists
	if exists == nil {
		exists = worktree.CommitExists
	}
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
			ok, err := exists(ctx, in.Dir, c.Commit)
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
	cur := dir
	parts := strings.Split(p, "/")
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if changesKnown && changed[p] {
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
	}
	if c.Line == 0 {
		return citeOK
	}
	last := max(c.Line, c.EndLine)
	n, err := countLines(cur)
	if err != nil {
		return citeUnverified
	}
	if c.Line < 1 || last > n || (c.EndLine != 0 && c.EndLine < c.Line) {
		return citeMissing
	}
	return citeOK
}

// countLines는 파일의 줄 수다(마지막 줄에 줄바꿈이 없어도 센다). maxCitedReadBytes를 넘으면 오류다.
func countLines(path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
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
