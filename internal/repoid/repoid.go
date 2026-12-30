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

// ValidID는 s가 정규화된 원격 식별자 `host/owner/repo`(점이 있는 소문자 host, owner·repo는 영문·숫자·`_.-`)인지 본다.
// 설정 retro.allowedRepos와 이벤트의 repo처럼 이미 정규화한 값을 검사할 때만 쓴다. git 원격 URL은
// NormalizeRemoteURL로 읽는다(스킴 없는 `host/owner/repo`는 git에서 상대 로컬 경로일 수 있음).
// 와일드카드·스킴·로컬 경로·사용자 정보·포트는 받지 않는다.
func ValidID(s string) bool {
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

// remoteSchemes는 원격 URL로 받는 스킴과 그 기본 포트다(file·git·ext 등은 받지 않음).
// 포트가 다르면 같은 host라도 다른 서버일 수 있으므로 기본 포트만 받는다.
var remoteSchemes = map[string]string{"https": "443", "http": "80", "ssh": "22"}

// NormalizeRemoteURL은 git 원격 URL을 `host/owner/repo`로 바꾼다(github.com이면 Canonical로 소문자). 받는 모양은 스킴 URL(https·http·ssh)과
// scp 형식(`[user@]host:owner/repo`)뿐이다. 스킴 없는 `github.com/owner/repo`는 git이 상대 로컬 경로로 읽으므로
// 원격으로 보지 않는다. 스킴 URL의 포트는 스킴 기본 포트(https 443, http 80, ssh 22)만 받는다.
// 결과가 ValidID가 아니면(로컬 경로·file URL·하위 그룹·비기본 포트 등) 빈 문자열이다.
func NormalizeRemoteURL(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	var id string
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		defaultPort, ok := remoteSchemes[strings.ToLower(u.Scheme)]
		if !ok || (u.Port() != "" && u.Port() != defaultPort) {
			return ""
		}
		id = strings.ToLower(u.Hostname()) + "/" + strings.TrimPrefix(u.Path, "/")
	} else {
		// scp 형식: git은 첫 ':' 앞에 '/'가 없을 때만 원격으로 읽는다.
		host, rest, ok := strings.Cut(s, ":")
		if !ok || host == "" || strings.Contains(host, "/") {
			return ""
		}
		if _, h, ok := strings.Cut(host, "@"); ok {
			host = h
		}
		id = strings.ToLower(host) + "/" + strings.TrimPrefix(rest, "/")
	}
	id = strings.TrimSuffix(strings.TrimSuffix(id, "/"), ".git")
	if !ValidID(id) {
		return ""
	}
	return Canonical(id)
}

// GitHubHost는 개선안 PR(gh)이 다루는 유일한 host다.
const GitHubHost = "github.com"

// IsGitHub는 정규화 식별자 id의 host가 github.com인지 본다.
func IsGitHub(id string) bool { return strings.HasPrefix(id, GitHubHost+"/") }

// Canonical은 비교·저장에 쓰는 식별자다. github.com은 owner·repo 이름의 대소문자를 가리지 않으므로 소문자로 바꾸고,
// 다른 host는 대소문자 규칙을 알 수 없어 그대로 둔다.
func Canonical(id string) string {
	if IsGitHub(id) {
		return strings.ToLower(id)
	}
	return id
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
	id := NormalizeRemoteURL(string(out))
	if id == "" {
		return "", ErrNoOrigin
	}
	return id, nil
}
