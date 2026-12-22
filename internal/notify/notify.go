// Package notify는 워커 상태 전이를 Slack으로 알린다(선택 기능, 기본 꺼짐).
//
// 보안 경계:
//   - 설정 enabled가 false면 아무것도 보내지 않는다.
//   - 저장소가 allowedRepos에 명시적으로 맞을 때만 외부로 보낸다. 목록이 비었거나 맞지 않으면 보내지 않는다.
//   - 본문에는 slug와 상태만 넣는다(코드·경로·브랜치 없음).
//   - 토큰은 환경 변수에서 읽기만 하고 오류·로그·파일에 쓰지 않는다.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

// DefaultEndpoint는 Slack chat.postMessage API 주소다.
const DefaultEndpoint = "https://slack.com/api/chat.postMessage"

// sendTimeout은 알림 한 건의 최대 대기 시간이다. 알림이 본 명령을 오래 붙잡지 않게 한다.
const sendTimeout = 5 * time.Second

// 보내지 않은 이유. 상태 뷰·경고에 그대로 쓸 수 있는 짧은 코드다.
const (
	SkipDisabled       = "disabled"         // notify.enabled=false
	SkipStatus         = "status"           // 알림 대상 상태가 아님
	SkipRepoNotAllowed = "repo_not_allowed" // allowedRepos가 비었거나 맞지 않음
	SkipDuplicate      = "duplicate"        // 같은 키로 이미 보냄
)

// ErrNoToken은 slackTokenEnv 환경 변수가 비어 있는 경우다(변수 이름만 알린다).
var ErrNoToken = errors.New("Slack 토큰 환경 변수가 비어 있습니다")

// notifyStatuses는 알림을 보내는 워커 상태와 본문에 쓰는 이름이다.
// 에이전트 리뷰(reviewing)는 사람이 할 일이 없으므로 넣지 않는다.
var notifyStatuses = map[string]string{
	"done":    "완료",
	"review":  "사람 리뷰 대기",
	"blocked": "막힘",
}

// ShouldNotify는 status로 바뀌었을 때 알림 대상인지 본다.
func ShouldNotify(status string) bool {
	_, ok := notifyStatuses[status]
	return ok
}

// Message는 알림 한 건이다. RepoRoot는 허용 목록 판단에만 쓰고 본문에 넣지 않는다.
type Message struct {
	Slug     string
	Status   string
	RepoRoot string
	// At은 상태가 바뀐 시각이다. 중복 방지 키에 들어간다.
	At time.Time
}

// Key는 중복 방지 키(slug + status + 시각)다.
func (m Message) Key() string {
	return m.Slug + "|" + m.Status + "|" + m.At.UTC().Format(time.RFC3339)
}

// Text는 Slack 본문이다. slug와 상태만 넣는다.
func (m Message) Text() string {
	label := notifyStatuses[m.Status]
	if label == "" {
		label = m.Status
	}
	return fmt.Sprintf("[steward] %s: %s", m.Slug, label)
}

// Doer는 HTTP 요청을 보내는 쪽이다(*http.Client가 만족한다). 테스트에서 바꾼다.
type Doer interface {
	Do(*http.Request) (*http.Response, error)
}

// Notifier는 설정과 주입 가능한 의존성을 묶는다. 0 값 필드는 기본값을 쓴다.
type Notifier struct {
	Config   config.Notify
	Endpoint string // 비면 DefaultEndpoint
	Client   Doer   // 비면 시간 제한이 있는 http.Client
	Getenv   func(string) string
	// RemoteURL은 저장소의 origin URL을 돌려준다. 비면 git config로 읽는다.
	RemoteURL func(ctx context.Context, repoRoot string) (string, error)
	// Claim은 중복 방지 키를 처음 볼 때만 true다. 비면 중복 확인을 하지 않는다.
	// 동시에 보내는 쪽과 겹치지 않게 전송 전에 선점한다.
	Claim func(key string) (bool, error)
	// Release는 전송이 실패했을 때 선점한 키를 돌려놓는다(같은 전이를 다시 보낼 수 있게). 비어도 된다.
	Release func(key string) error
}

// Result는 Notify 결과다. Sent가 false면 Skipped에 이유가 있다.
type Result struct {
	Sent    bool
	Skipped string
}

// Notify는 정책을 확인한 뒤 알림을 보낸다. 보안 경계에 막히면 오류 없이 Skipped를 돌려준다.
// 오류는 보내려다 실패한 경우뿐이며, 메시지에 토큰을 넣지 않는다.
func (n *Notifier) Notify(ctx context.Context, m Message) (Result, error) {
	if !n.Config.Enabled {
		return Result{Skipped: SkipDisabled}, nil
	}
	if !ShouldNotify(m.Status) {
		return Result{Skipped: SkipStatus}, nil
	}
	if !n.repoAllowed(ctx, m.RepoRoot) {
		return Result{Skipped: SkipRepoNotAllowed}, nil
	}
	getenv := n.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	token := strings.TrimSpace(getenv(n.Config.SlackTokenEnv))
	if token == "" {
		return Result{}, fmt.Errorf("%w: %s", ErrNoToken, n.Config.SlackTokenEnv)
	}
	if n.Claim != nil {
		first, err := n.Claim(m.Key())
		if err != nil {
			return Result{}, fmt.Errorf("알림 중복 확인 실패: %w", err)
		}
		if !first {
			return Result{Skipped: SkipDuplicate}, nil
		}
	}
	if err := n.send(ctx, token, m.Text()); err != nil {
		if n.Claim != nil && n.Release != nil {
			if rerr := n.Release(m.Key()); rerr != nil {
				return Result{}, fmt.Errorf("%w (알림 키를 되돌리지 못했습니다: %v)", err, rerr)
			}
		}
		return Result{}, err
	}
	return Result{Sent: true}, nil
}

func (n *Notifier) send(ctx context.Context, token, text string) error {
	endpoint := n.Endpoint
	if endpoint == "" {
		endpoint = DefaultEndpoint
	}
	client := n.Client
	if client == nil {
		client = &http.Client{Timeout: sendTimeout}
	}
	body, err := json.Marshal(map[string]string{"channel": n.Config.SlackChannel, "text": text})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("Slack 요청을 만들 수 없습니다: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		// net/http 오류에는 URL만 들어간다(토큰은 헤더에만 있음). 그래도 원문 대신 종류만 남긴다.
		return fmt.Errorf("Slack 전송 실패: %s", redact(err.Error(), token))
	}
	defer resp.Body.Close()
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Slack 전송 실패: HTTP %d", resp.StatusCode)
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return errors.New("Slack 전송 실패: 응답을 해석할 수 없습니다")
	}
	if !out.OK {
		return fmt.Errorf("Slack 전송 실패: %s", redact(out.Error, token))
	}
	return nil
}

func redact(s, token string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[REDACTED]")
}

// repoAllowed는 저장소 경로나 origin URL이 allowedRepos의 한 항목과 맞는지 본다.
func (n *Notifier) repoAllowed(ctx context.Context, repoRoot string) bool {
	if len(n.Config.AllowedRepos) == 0 || repoRoot == "" {
		return false
	}
	remote := ""
	remoteURL := n.RemoteURL
	if remoteURL == nil {
		remoteURL = gitRemoteURL
	}
	if u, err := remoteURL(ctx, repoRoot); err == nil {
		remote = NormalizeRemote(u)
	}
	for _, p := range n.Config.AllowedRepos {
		if MatchRepo(p, repoRoot, remote) {
			return true
		}
	}
	return false
}

// MatchRepo는 패턴 하나가 저장소와 맞는지 본다.
//   - `/`나 `~/`로 시작하면 경로 패턴이다. 저장소 경로와 같거나 glob(path.Match)으로 맞아야 한다.
//     `/**`로 끝나면 그 폴더 아래 모든 저장소다.
//   - 그 밖은 remote 패턴이다. URL 형식(https·ssh·scp)을 `host/owner/repo`로 바꿔 같거나 glob으로 맞아야 한다.
func MatchRepo(pattern, repoRoot, normalizedRemote string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return false
	}
	if pattern == "~" || strings.HasPrefix(pattern, "~/") || strings.HasPrefix(pattern, "/") {
		if repoRoot == "" {
			return false
		}
		p := expandHome(pattern)
		root := filepath.Clean(repoRoot)
		if prefix, ok := strings.CutSuffix(p, "/**"); ok {
			prefix = filepath.Clean(prefix)
			return root == prefix || strings.HasPrefix(root, prefix+string(filepath.Separator))
		}
		return globOrEqual(filepath.Clean(p), root)
	}
	if normalizedRemote == "" {
		return false
	}
	return globOrEqual(NormalizeRemote(pattern), normalizedRemote)
}

func globOrEqual(pattern, s string) bool {
	if pattern == s {
		return true
	}
	ok, err := path.Match(pattern, s)
	return err == nil && ok
}

func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p // 홈을 모르면 맞는 저장소가 없게 둔다(보내지 않는 쪽)
	}
	return filepath.Join(home, strings.TrimPrefix(p, "~"))
}

// NormalizeRemote는 remote URL을 `host/owner/repo` 형식(소문자 host, .git·사용자 정보 제거)으로 바꾼다.
// 예: git@github.com:me/x.git, https://user:tok@github.com/me/x → github.com/me/x
func NormalizeRemote(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			s = strings.ToLower(u.Hostname()) + "/" + strings.TrimPrefix(u.Path, "/")
		}
	} else if host, rest, ok := strings.Cut(s, ":"); ok && !strings.Contains(host, "/") {
		// scp 형식: [user@]host:owner/repo
		if _, h, ok := strings.Cut(host, "@"); ok {
			host = h
		}
		s = strings.ToLower(host) + "/" + strings.TrimPrefix(rest, "/")
	}
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	return s
}

func gitRemoteURL(ctx context.Context, repoRoot string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "config", "--get", "remote.origin.url")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
