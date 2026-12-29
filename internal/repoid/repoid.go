// Package repoid는 저장소를 로컬 경로 대신 정규화된 원격 식별자(`host/owner/repo`)로 가리킨다.
// 이벤트·외부 산출물에 로컬 경로를 남기지 않고, 허용 목록과 정확히 일치하는지 비교할 때 쓴다.
package repoid

import (
	"context"
	"errors"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// gitTimeout은 원격 URL 하나를 읽을 때 기다리는 최대 시간이다.
const gitTimeout = 3 * time.Second

var (
	hostPattern    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	segmentPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
)

// Valid는 s가 정규화된 원격 식별자 `host/owner/repo`(점이 있는 소문자 host, owner·repo는 영문·숫자·`_.-`)인지 본다.
// 와일드카드·스킴·로컬 경로·사용자 정보·포트는 받지 않는다.
func Valid(s string) bool {
	parts := strings.Split(s, "/")
	if len(parts) != 3 || !hostPattern.MatchString(parts[0]) {
		return false
	}
	for _, p := range parts[1:] {
		if p == "." || p == ".." || strings.HasSuffix(p, ".git") || !segmentPattern.MatchString(p) {
			return false
		}
	}
	return true
}

// Normalize는 원격 URL(https·ssh·scp 형식)을 `host/owner/repo`로 바꾼다. 결과가 Valid가 아니면(로컬 경로·file URL·
// 하위 그룹 등) 빈 문자열이다. 로컬 경로가 식별자로 새지 않게 한다.
func Normalize(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	if s == "" || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, ".") || strings.HasPrefix(strings.ToLower(s), "file:") {
		return ""
	}
	id := normalizeRemote(s)
	if !Valid(id) {
		return ""
	}
	return id
}

// normalizeRemote는 notify.NormalizeRemote와 같은 규칙이다(config가 이 패키지를 쓰므로 notify를 가져오지 않음).
func normalizeRemote(s string) string {
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		s = strings.ToLower(u.Hostname()) + "/" + strings.TrimPrefix(u.Path, "/")
	} else if host, rest, ok := strings.Cut(s, ":"); ok && !strings.Contains(host, "/") {
		// scp 형식: [user@]host:owner/repo
		if _, h, ok := strings.Cut(host, "@"); ok {
			host = h
		}
		s = strings.ToLower(host) + "/" + strings.TrimPrefix(rest, "/")
	}
	return strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
}

// GitHubRepo는 gh --repo에 넘길 저장소 이름이다. github.com이면 owner/repo, 아니면 host/owner/repo다.
func GitHubRepo(id string) string {
	if rest, ok := strings.CutPrefix(id, "github.com/"); ok {
		return rest
	}
	return id
}

// ErrNoOrigin은 저장소에 origin 원격이 없거나 식별자로 바꿀 수 없음을 뜻한다.
var ErrNoOrigin = errors.New("origin 원격이 없거나 host/owner/repo 형식이 아닙니다")

// FromRepo는 저장소 폴더(worktree 포함)의 origin URL을 정규화한 식별자를 돌려준다.
// git 오류 원문(경로가 들어갈 수 있음)은 돌려주지 않는다.
func FromRepo(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		return "", ErrNoOrigin
	}
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "config", "--get", "remote.origin.url").Output()
	if err != nil {
		return "", ErrNoOrigin
	}
	id := Normalize(string(out))
	if id == "" {
		return "", ErrNoOrigin
	}
	return id, nil
}
