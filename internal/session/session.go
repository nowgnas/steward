// Package session은 Claude Code transcript·Codex rollout 기록 끝부분에서 컨텍스트 사용량만 읽는다.
// 숫자·모델 이름·시각만 다루고 메시지 본문은 돌려주거나 저장하지 않는다.
// 기록 파일은 CLI별 허용 루트 아래(심볼릭 링크를 푼 실제 경로 기준)일 때만 연다.
package session

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// TailBytes는 사용량을 찾으려고 기록 끝에서 읽는 최대 크기다.
const TailBytes = 256 << 10

// maxFirstLine은 codex rollout 첫 줄(session_meta)에서 읽는 최대 크기다. 넘으면 그 파일은 건너뛴다.
const maxFirstLine = 1 << 20

// ErrOutsideRoot는 기록 파일이 허용 루트 밖에 있는 경우다.
var ErrOutsideRoot = errors.New("세션 기록이 허용 루트 밖에 있습니다")

// Usage는 기록 끝에서 읽은 마지막 컨텍스트 사용량이다.
type Usage struct {
	// Known은 사용량 줄을 찾았는지다. false면 Tokens·Window는 0이다.
	Known  bool
	Tokens int
	Model  string
	// Window는 기록에 적힌 컨텍스트 창 크기다(codex의 model_context_window). 없으면 0.
	Window int
}

// Resolve는 path의 실제 경로(심볼릭 링크를 푼 경로)가 root의 실제 경로 아래면 그 경로를 돌려준다.
// root나 path가 없거나 밖이면 ErrOutsideRoot를 감싼 오류다.
func Resolve(root, path string) (string, error) {
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return "", ErrOutsideRoot
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOutsideRoot, err)
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOutsideRoot, err)
	}
	if !strictlyUnder(realRoot, real) {
		return "", ErrOutsideRoot
	}
	return real, nil
}

// ResolvePending은 Resolve와 같지만, path가 아직 없을 때도 판정한다. 있으면 (실제 경로, true, nil)이다.
// 없으면 가장 가까운 실재 상위 폴더를 실제 경로로 풀고 나머지를 붙여 root 아래인지 보고, 아래면 ("", false, nil)이다
// (기록 파일이 아직 만들어지지 않은 세션). root가 아직 없으면(처음 실행) root도 같은 방식으로 푼다.
// 아직 없는 경로에 ".." 구간이 있으면 거부한다.
// 그 밖의 경우(root 밖, 상대 경로, 빈 root, 읽기 오류)는 ErrOutsideRoot를 감싼 오류다.
// 아직 없는 경로는 돌려주지 않으므로 호출하는 쪽이 그 경로를 저장하거나 열 일이 없다.
func ResolvePending(root, path string) (string, bool, error) {
	if root == "" || !filepath.IsAbs(root) || !filepath.IsAbs(path) {
		return "", false, ErrOutsideRoot
	}
	if _, err := os.Lstat(path); err == nil {
		real, err := Resolve(root, path)
		return real, err == nil, err
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", false, fmt.Errorf("%w: %v", ErrOutsideRoot, err)
	}
	// 아직 없는 경로의 ".."는 어휘적으로 접으면 링크 뒤의 실제 위치와 달라질 수 있으므로(<root>/링크/..) 받지 않는다.
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." {
			return "", false, ErrOutsideRoot
		}
	}
	realRoot, err := resolveMissing(root)
	if err != nil {
		return "", false, err
	}
	real, err := resolveMissing(path)
	if err != nil {
		return "", false, err
	}
	if !strictlyUnder(realRoot, real) {
		return "", false, ErrOutsideRoot
	}
	return "", false, nil
}

// resolveMissing은 p의 가장 가까운 실재 상위 폴더(또는 p 자체)를 실제 경로로 풀고 나머지 구간을 붙인다.
func resolveMissing(p string) (string, error) {
	clean := filepath.Clean(p)
	probe := clean
	for {
		if _, err := os.Lstat(probe); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("%w: %v", ErrOutsideRoot, err)
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			return "", ErrOutsideRoot
		}
		probe = parent
	}
	realProbe, err := filepath.EvalSymlinks(probe)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOutsideRoot, err)
	}
	rest, err := filepath.Rel(probe, clean)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrOutsideRoot, err)
	}
	return filepath.Join(realProbe, rest), nil
}

func strictlyUnder(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// openUnder는 root 아래의 일반 파일만 연다.
func openUnder(root, path string) (*os.File, os.FileInfo, error) {
	real, err := Resolve(root, path)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return nil, nil, fmt.Errorf("일반 파일이 아닙니다: %s", filepath.Base(real))
	}
	return f, info, nil
}

// readTail은 파일 끝 TailBytes를 읽고, 중간에서 잘린 첫 줄은 버린다.
// 읽기 시작점 바로 앞 1바이트를 함께 읽어, 그 바이트가 개행이면(시작점이 줄의 처음이면) 첫 줄을 온전한 줄로 남긴다.
func readTail(f *os.File, size int64) ([]byte, error) {
	off := size - TailBytes
	if off < 0 {
		off = 0
	}
	start := off
	if off > 0 {
		start = off - 1
	}
	buf := make([]byte, size-start)
	n, err := f.ReadAt(buf, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	buf = buf[:n]
	if off > 0 {
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return nil, nil
		}
		buf = buf[i+1:]
	}
	return buf, nil
}

// eachLineReverse는 data의 비어 있지 않은 줄을 끝에서부터 fn에 넘긴다. fn이 true면 멈춘다.
func eachLineReverse(data []byte, fn func([]byte) bool) {
	for len(data) > 0 {
		i := bytes.LastIndexByte(data, '\n')
		line := bytes.TrimSpace(data[i+1:])
		if i < 0 {
			data = nil
		} else {
			data = data[:i]
		}
		if len(line) > 0 && fn(line) {
			return
		}
	}
}

// claudeLine은 Claude Code transcript 한 줄에서 쓰는 필드만이다(본문 content는 받지 않는다).
type claudeLine struct {
	Type        string `json:"type"`
	IsSidechain bool   `json:"isSidechain"`
	Message     *struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int `json:"input_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	} `json:"message"`
}

// syntheticModel은 Claude Code가 API 호출 없이 만든 assistant 줄(오류 안내 등)의 모델 이름이다. 사용량이 0이라 건너뛴다.
const syntheticModel = "<synthetic>"

// ClaudeUsage는 root 아래 transcript path 끝부분에서 마지막 assistant 줄의 입력 토큰 합계
// (input + cache_read + cache_creation)와 모델을 돌려준다. 깨진 줄·서브에이전트 줄은 건너뛴다.
func ClaudeUsage(root, path string) (Usage, error) {
	f, info, err := openUnder(root, path)
	if err != nil {
		return Usage{}, err
	}
	defer f.Close()
	data, err := readTail(f, info.Size())
	if err != nil {
		return Usage{}, err
	}
	return claudeUsage(data), nil
}

func claudeUsage(data []byte) Usage {
	var u Usage
	eachLineReverse(data, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"assistant"`)) {
			return false
		}
		var l claudeLine
		if json.Unmarshal(line, &l) != nil || l.Type != "assistant" || l.IsSidechain || l.Message == nil {
			return false
		}
		if l.Message.Usage == nil || l.Message.Model == syntheticModel {
			return false
		}
		m := l.Message.Usage
		u = Usage{Known: true, Model: l.Message.Model,
			Tokens: m.InputTokens + m.CacheReadInputTokens + m.CacheCreationInputTokens}
		return true
	})
	return u
}

// tokenInfo는 codex token_count 이벤트의 info다.
type tokenInfo struct {
	LastTokenUsage *struct {
		InputTokens int `json:"input_tokens"`
	} `json:"last_token_usage"`
	ModelContextWindow int `json:"model_context_window"`
}

// codexLine은 codex rollout 한 줄에서 쓰는 필드만이다.
// 최근 형식은 {"type":"event_msg","payload":{"type":"token_count","info":{...}}}이고,
// 예전 형식은 {"type":"token_count","info":{...}}처럼 최상위에 올 수 있어 둘 다 받는다.
type codexLine struct {
	Type    string     `json:"type"`
	Info    *tokenInfo `json:"info"`
	Payload *struct {
		Type  string     `json:"type"`
		Info  *tokenInfo `json:"info"`
		Model string     `json:"model"`
		ID    string     `json:"id"`
		Cwd   string     `json:"cwd"`
	} `json:"payload"`
}

// tokenCount는 줄이 token_count 이벤트면 그 info를 돌려준다.
func (l codexLine) tokenCount() *tokenInfo {
	switch {
	case l.Type == "event_msg" && l.Payload != nil && l.Payload.Type == "token_count":
		return l.Payload.Info
	case l.Type == "token_count":
		if l.Info != nil {
			return l.Info
		}
		if l.Payload != nil {
			return l.Payload.Info
		}
	}
	return nil
}

// CodexUsage는 root 아래 rollout path 끝부분에서 마지막 token_count 이벤트의
// last_token_usage.input_tokens와 model_context_window를 돌려준다. 모델은 그 token_count보다 앞선
// 마지막 turn_context에서, 없으면 첫 줄 session_meta에서 읽는다. 깨진 줄은 건너뛴다.
func CodexUsage(root, path string) (Usage, error) {
	f, info, err := openUnder(root, path)
	if err != nil {
		return Usage{}, err
	}
	defer f.Close()
	data, err := readTail(f, info.Size())
	if err != nil {
		return Usage{}, err
	}
	u := codexUsage(data)
	if u.Known && u.Model == "" {
		if meta, err := readCodexMeta(f); err == nil {
			u.Model = meta.Model
		}
	}
	return u, nil
}

func codexUsage(data []byte) Usage {
	var u Usage
	model := ""
	eachLineReverse(data, func(line []byte) bool {
		if !bytes.Contains(line, []byte(`"token_count"`)) && !bytes.Contains(line, []byte(`"turn_context"`)) {
			return false
		}
		var l codexLine
		if json.Unmarshal(line, &l) != nil {
			return false
		}
		if ti := l.tokenCount(); !u.Known && ti != nil && ti.LastTokenUsage != nil {
			u.Known, u.Tokens, u.Window = true, ti.LastTokenUsage.InputTokens, ti.ModelContextWindow
		}
		// token_count 뒤에 시작된 새 턴의 모델은 그 사용량의 모델이 아니므로 token_count를 찾은 뒤의(앞선) 줄만 본다.
		if u.Known && l.Type == "turn_context" && l.Payload != nil && model == "" {
			model = l.Payload.Model
		}
		return u.Known && model != ""
	})
	if u.Known {
		u.Model = model
	}
	return u
}

// codexMeta는 rollout 첫 줄 session_meta의 값이다.
type codexMeta struct {
	ID    string
	Cwd   string
	Model string
}

// readCodexMeta는 rollout 첫 줄이 session_meta면 id·cwd·model을 읽는다.
func readCodexMeta(f *os.File) (codexMeta, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return codexMeta{}, err
	}
	line, err := bufio.NewReader(io.LimitReader(f, maxFirstLine+1)).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return codexMeta{}, err
	}
	if len(line) > maxFirstLine {
		return codexMeta{}, errors.New("첫 줄이 너무 깁니다")
	}
	var l codexLine
	if err := json.Unmarshal(bytes.TrimSpace(line), &l); err != nil {
		return codexMeta{}, err
	}
	if l.Type != "session_meta" || l.Payload == nil {
		return codexMeta{}, errors.New("첫 줄이 session_meta가 아닙니다")
	}
	return codexMeta{ID: l.Payload.ID, Cwd: l.Payload.Cwd, Model: l.Payload.Model}, nil
}
