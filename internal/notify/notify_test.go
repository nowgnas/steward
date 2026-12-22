package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

const testToken = "xoxb-test-token-should-never-leak"

var at = time.Date(2026, 12, 21, 5, 0, 0, 0, time.UTC)

type received struct {
	mu    sync.Mutex
	auth  []string
	posts []map[string]string
}

// slackServer는 Slack API를 흉내 내는 httptest 서버다. 실제 외부 통신은 하지 않는다.
func slackServer(t *testing.T, reply string) (*httptest.Server, *received) {
	t.Helper()
	rec := &received{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var m map[string]string
		_ = json.Unmarshal(body, &m)
		rec.mu.Lock()
		rec.auth = append(rec.auth, r.Header.Get("Authorization"))
		rec.posts = append(rec.posts, m)
		rec.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func newNotifier(srv *httptest.Server, cfg config.Notify) *Notifier {
	return &Notifier{
		Config:    cfg,
		Endpoint:  srv.URL,
		Client:    srv.Client(),
		Getenv:    func(k string) string { return map[string]string{"STEWARD_SLACK_TOKEN": testToken}[k] },
		RemoteURL: func(context.Context, string) (string, error) { return "git@github.com:me/side.git", nil },
	}
}

func enabled(repos ...string) config.Notify {
	return config.Notify{Enabled: true, SlackTokenEnv: "STEWARD_SLACK_TOKEN", SlackChannel: "#steward", AllowedRepos: repos}
}

func msg(status string) Message {
	return Message{Slug: "fix-login", Status: status, RepoRoot: "/src/side", At: at}
}

func TestDisabledByDefault(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	n := newNotifier(srv, config.Notify{SlackTokenEnv: "STEWARD_SLACK_TOKEN", SlackChannel: "#x", AllowedRepos: []string{"github.com/me/*"}})
	res, err := n.Notify(context.Background(), msg("done"))
	if err != nil || res.Sent || res.Skipped != SkipDisabled {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(rec.posts) != 0 {
		t.Fatal("꺼져 있으면 보내면 안 됨")
	}
}

func TestAllowedReposGate(t *testing.T) {
	cases := []struct {
		name  string
		repos []string
		sent  bool
	}{
		{"빈 목록은 차단", nil, false},
		{"맞지 않는 remote", []string{"github.com/company/*"}, false},
		{"맞지 않는 경로", []string{"/work/**"}, false},
		{"remote glob", []string{"github.com/me/*"}, true},
		{"remote https 표기", []string{"https://github.com/me/side.git"}, true},
		{"경로 정확히", []string{"/src/side"}, true},
		{"경로 하위 전체", []string{"/src/**"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, rec := slackServer(t, `{"ok":true}`)
			res, err := newNotifier(srv, enabled(tc.repos...)).Notify(context.Background(), msg("review"))
			if err != nil {
				t.Fatal(err)
			}
			if res.Sent != tc.sent || (len(rec.posts) == 1) != tc.sent {
				t.Fatalf("sent=%v posts=%d, want %v", res.Sent, len(rec.posts), tc.sent)
			}
			if !tc.sent && res.Skipped != SkipRepoNotAllowed {
				t.Fatalf("skipped=%q", res.Skipped)
			}
		})
	}
}

func TestRemoteUnknownBlocksRemotePattern(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	n := newNotifier(srv, enabled("github.com/me/*"))
	n.RemoteURL = func(context.Context, string) (string, error) { return "", errors.New("remote 없음") }
	if res, _ := n.Notify(context.Background(), msg("done")); res.Sent || len(rec.posts) != 0 {
		t.Fatal("remote를 모르면 remote 패턴으로 보내면 안 됨")
	}
}

func TestSendsSlugAndStatusOnly(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	res, err := newNotifier(srv, enabled("github.com/me/*")).Notify(context.Background(), msg("blocked"))
	if err != nil || !res.Sent {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if rec.auth[0] != "Bearer "+testToken {
		t.Fatalf("Authorization 헤더 = %q", rec.auth[0])
	}
	p := rec.posts[0]
	if p["channel"] != "#steward" || p["text"] != "[steward] fix-login: 막힘" {
		t.Fatalf("본문 = %v", p)
	}
	if strings.Contains(p["text"], "/src/side") || len(p) != 2 {
		t.Fatalf("본문에 slug·상태 외 정보가 있음: %v", p)
	}
}

func TestOnlyNotifyStatuses(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	n := newNotifier(srv, enabled("github.com/me/*"))
	for _, s := range []string{"running", "waiting", "reviewing"} {
		if res, _ := n.Notify(context.Background(), msg(s)); res.Skipped != SkipStatus {
			t.Fatalf("%s: %+v", s, res)
		}
	}
	if len(rec.posts) != 0 {
		t.Fatal("알림 대상 상태가 아니면 보내면 안 됨")
	}
	if ShouldNotify("reviewing") || !ShouldNotify("review") {
		t.Fatal("에이전트 리뷰는 알리지 않고 사람 리뷰만 알려야 함")
	}
	if got := msg("review").Text(); got != "[steward] fix-login: 사람 리뷰 대기" {
		t.Fatalf("사람 리뷰 본문 = %q", got)
	}
}

func TestDuplicateSuppressed(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	store := state.Open(t.TempDir())
	n := newNotifier(srv, enabled("github.com/me/*"))
	n.Claim = func(key string) (bool, error) { return store.ClaimNotifyKey(key, at) }

	first, err := n.Notify(context.Background(), msg("done"))
	if err != nil || !first.Sent {
		t.Fatalf("첫 알림: %+v %v", first, err)
	}
	again, err := n.Notify(context.Background(), msg("done"))
	if err != nil || again.Sent || again.Skipped != SkipDuplicate {
		t.Fatalf("같은 키: %+v %v", again, err)
	}
	later := msg("done")
	later.At = at.Add(time.Minute)
	if res, _ := n.Notify(context.Background(), later); !res.Sent {
		t.Fatal("다른 시각의 전이는 보내야 함")
	}
	if len(rec.posts) != 2 {
		t.Fatalf("보낸 수 = %d", len(rec.posts))
	}
}

// TestFailedSendReleasesKey는 전송이 실패하면 선점한 키를 되돌려 같은 전이를 다시 보낼 수 있는지 확인한다.
func TestFailedSendReleasesKey(t *testing.T) {
	fail := true
	var mu sync.Mutex
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		posts++
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(srv.Close)
	store := state.Open(t.TempDir())
	n := newNotifier(srv, enabled("github.com/me/*"))
	n.Claim = func(key string) (bool, error) { return store.ClaimNotifyKey(key, at) }
	n.Release = store.ReleaseNotifyKey

	// 다른 키는 해제에 영향받지 않아야 한다.
	if ok, err := store.ClaimNotifyKey("other|done|x", at); !ok || err != nil {
		t.Fatalf("다른 키 선점: %v %v", ok, err)
	}
	if _, err := n.Notify(context.Background(), msg("done")); err == nil {
		t.Fatal("HTTP 500이면 오류여야 함")
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	res, err := n.Notify(context.Background(), msg("done"))
	if err != nil || !res.Sent {
		t.Fatalf("실패한 전이는 다시 보내야 함: %+v %v", res, err)
	}
	if res, _ := n.Notify(context.Background(), msg("done")); res.Skipped != SkipDuplicate {
		t.Fatalf("성공한 뒤에는 중복으로 막아야 함: %+v", res)
	}
	if ok, _ := store.ClaimNotifyKey("other|done|x", at); ok {
		t.Fatal("다른 키는 남아 있어야 함")
	}
	if posts != 2 {
		t.Fatalf("보낸 수 = %d", posts)
	}
	if err := store.ReleaseNotifyKey("missing"); err != nil {
		t.Fatalf("없는 키 해제는 오류가 아님: %v", err)
	}
}

func TestClaimNotifyKeyConcurrent(t *testing.T) {
	store := state.Open(t.TempDir())
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := store.ClaimNotifyKey("a|done|x", at)
			if err != nil {
				t.Error(err)
			}
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("한 번만 true여야 함: %d", wins)
	}
}

func TestTokenNeverInErrors(t *testing.T) {
	// Slack이 오류 문자열에 토큰을 되돌려 보내도 오류 메시지에는 남지 않아야 한다.
	srv, _ := slackServer(t, `{"ok":false,"error":"invalid_auth `+testToken+`"}`)
	_, err := newNotifier(srv, enabled("github.com/me/*")).Notify(context.Background(), msg("done"))
	if err == nil {
		t.Fatal("ok:false면 오류여야 함")
	}
	if strings.Contains(err.Error(), testToken) {
		t.Fatalf("오류에 토큰이 들어감: %v", err)
	}

	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv2.Close()
	n := newNotifier(srv2, enabled("github.com/me/*"))
	n.Endpoint = srv2.URL
	_, err = n.Notify(context.Background(), msg("done"))
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("HTTP 오류 = %v", err)
	}

	// 닫힌 서버(연결 실패)도 마찬가지다.
	srv3 := httptest.NewServer(http.NotFoundHandler())
	srv3.Close()
	n.Endpoint = srv3.URL
	_, err = n.Notify(context.Background(), msg("done"))
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("연결 오류 = %v", err)
	}
}

func TestMissingTokenNamesVariableOnly(t *testing.T) {
	srv, rec := slackServer(t, `{"ok":true}`)
	n := newNotifier(srv, enabled("github.com/me/*"))
	n.Getenv = func(string) string { return "" }
	_, err := n.Notify(context.Background(), msg("done"))
	if !errors.Is(err, ErrNoToken) || !strings.Contains(err.Error(), "STEWARD_SLACK_TOKEN") {
		t.Fatalf("err = %v", err)
	}
	if len(rec.posts) != 0 {
		t.Fatal("토큰이 없으면 보내면 안 됨")
	}
}

func TestNormalizeRemote(t *testing.T) {
	cases := map[string]string{
		"git@github.com:me/x.git":                 "github.com/me/x",
		"https://user:secret@GitHub.com/me/x.git": "github.com/me/x",
		"ssh://git@github.com/me/x":               "github.com/me/x",
		"github.com/me/x":                         "github.com/me/x",
		"":                                        "",
	}
	for in, want := range cases {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchRepoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, "personal", "side")
	if !MatchRepo("~/personal/**", root, "") || !MatchRepo("~/personal/*", root, "") {
		t.Fatal("~/ 경로 패턴이 맞아야 함")
	}
	if MatchRepo("~/work/**", root, "") || MatchRepo("~/personal-evil/**", filepath.Join(home, "personal-evilx"), "") {
		t.Fatal("다른 폴더는 맞으면 안 됨")
	}
}
