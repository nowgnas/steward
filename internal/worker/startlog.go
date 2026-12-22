package worker

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/route"
)

// headless 로그(worker start)의 실행 구분 줄. status는 이 줄로 로그가 지금 실행 중인 worker start의 것인지 본다.
const (
	logStartPrefix = "=== "
	logStartInfix  = " worker start "
	logExitPrefix  = "=== 종료 코드 "
	// logTailBytes는 실행 구분 줄을 찾으려고 로그 끝에서 읽는 최대 크기다(status --watch가 자주 읽으므로 제한한다).
	logTailBytes = 4 << 20
)

// LogStartLine은 worker start가 실행마다 로그에 먼저 쓰는 줄이다.
func LogStartLine(at time.Time, slug, cli, model string) string {
	return fmt.Sprintf("%s%s%s%s (%s, %s) ===\n", logStartPrefix, route.FormatKST(at), logStartInfix, slug, cli, model)
}

// LogExitLine은 worker start가 워커가 끝난 뒤 로그에 쓰는 줄이다.
func LogExitLine(code int) string {
	return fmt.Sprintf("%s%d ===\n", logExitPrefix, code)
}

// LogRun은 headless 로그의 마지막 실행 상태다.
type LogRun struct {
	// Running은 마지막 시작 줄 뒤에 종료 줄이 없다는 뜻이다(끝난 실행의 로그가 아님).
	Running bool
	// StartedAt은 마지막 시작 줄의 시각(분 단위)이다. 읽은 범위에 시작 줄이 없으면 0이다.
	StartedAt time.Time
}

// ReadLogRun은 slug의 headless 로그 끝(최대 logTailBytes)에서 마지막 시작·종료 줄을 찾는다.
// 읽은 범위가 파일 전체인데 시작 줄이 없으면 worker start 로그가 아니므로 Running은 false다.
// 파일이 커서 일부만 읽었고 그 안에 시작·종료 줄이 모두 없으면 긴 실행이 계속 출력 중인 것으로 보고 Running을 true로 둔다.
func ReadLogRun(path, slug string) (LogRun, error) {
	f, err := os.Open(path)
	if err != nil {
		return LogRun{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return LogRun{}, err
	}
	partial := info.Size() > logTailBytes
	if partial {
		if _, err := f.Seek(-logTailBytes, io.SeekEnd); err != nil {
			return LogRun{}, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, logTailBytes))
	if err != nil {
		return LogRun{}, err
	}
	if partial {
		// 중간에서 잘린 첫 줄은 구분 줄로 보지 않는다.
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			data = nil
		}
	}
	var run LogRun
	seen := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), logTailBytes)
	for sc.Scan() {
		line := sc.Text()
		if at, ok := parseLogStart(line, slug); ok {
			run, seen = LogRun{Running: true, StartedAt: at}, true
			continue
		}
		if strings.HasPrefix(line, logExitPrefix) {
			run, seen = LogRun{StartedAt: run.StartedAt}, true
		}
	}
	if err := sc.Err(); err != nil {
		return LogRun{}, err
	}
	if !seen && partial {
		run.Running = true
	}
	return run, nil
}

// parseLogStart는 slug의 시작 줄이면 그 시각을 돌려준다.
func parseLogStart(line, slug string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(line, logStartPrefix)
	if !ok {
		return time.Time{}, false
	}
	stamp, after, ok := strings.Cut(rest, logStartInfix)
	if !ok || !strings.HasPrefix(after, slug+" (") {
		return time.Time{}, false
	}
	at, err := time.ParseInLocation("2006-01-02 15:04 KST", stamp, route.KST)
	if err != nil {
		return time.Time{}, false
	}
	return at, true
}
