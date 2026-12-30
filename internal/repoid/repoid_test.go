package repoid

import (
	"context"
	"os/exec"
	"testing"
)

func TestNormalizeRemoteURL(t *testing.T) {
	cases := map[string]string{
		"git@github.com:nowgnas/steward.git":                 "github.com/nowgnas/steward",
		"https://user:secret@GitHub.com/nowgnas/steward.git": "github.com/nowgnas/steward",
		"ssh://git@github.com:22/nowgnas/steward":            "github.com/nowgnas/steward",
		"https://github.com/nowgnas/steward/":                "github.com/nowgnas/steward",
		"github.com/nowgnas/steward":                         "",
		"./github.com/nowgnas/steward":                       "",
		"http://github.com/nowgnas/steward":                  "github.com/nowgnas/steward",
		"github.com:nowgnas/steward":                         "github.com/nowgnas/steward",
		"git://github.com/nowgnas/steward":                   "",
		"ext::ssh -i x github.com/nowgnas/steward":           "",
		"git+ssh://github.com/nowgnas/steward":               "",
		"a/b:c@github.com:nowgnas/steward":                   "",
		" git@gitlab.example.com:team/app.git\n":             "gitlab.example.com/team/app",
		"git@github.com:Nowgnas/Steward.git":                 "github.com/nowgnas/steward",
		"https://GitHub.com/Nowgnas/Steward":                 "github.com/nowgnas/steward",
		"git@gitlab.example.com:Team/App.git":                "gitlab.example.com/Team/App",
		"":                                                   "",
		"/srv/git/steward.git":                               "",
		"file:///srv/git/steward.git":                        "",
		"FILE:///srv/git/steward.git":                        "",
		"~/repos/steward":                                    "",
		"./steward":                                          "",
		"../steward":                                         "",
		"https://gitlab.com/group/sub/app":                   "",
		"https://github.com/nowgnas":                         "",
		"https://github.com/me/x?token=abc":                  "",
		"localhost:me/x":                                     "",
		"https://github.com/me/../x":                         "",
		"C:\\repos\\x":                                       "",
		"git@github.com:nowgnas/steward.git/":                "github.com/nowgnas/steward",
		"https://github.com:443/nowgnas/steward":             "github.com/nowgnas/steward",
		"http://github.com:80/nowgnas/steward":               "github.com/nowgnas/steward",
		"https://github.com:8443/nowgnas/steward":            "",
		"ssh://git@github.com:2222/nowgnas/steward":          "",
		"https://github.com:22/nowgnas/steward":              "",
		"ssh://git@github.com:443/nowgnas/steward":           "",
		"http://github.com:443/nowgnas/steward":              "",
	}
	for in, want := range cases {
		if got := NormalizeRemoteURL(in); got != want {
			t.Errorf("NormalizeRemoteURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidID(t *testing.T) {
	ok := []string{"github.com/nowgnas/steward", "git.example.co.kr/a_b/c.d-e"}
	bad := []string{"", "github.com/nowgnas", "github.com/*/steward", "github.com/nowgnas/ste?ard", "github.com/[a]/b",
		"/home/me/steward", "~/steward", "./x/y", "https://github.com/a/b", "GitHub.com/a/b", "github.com/a/b.git",
		"github.com/a/b/c", "github.com:22/a/b", "user@github.com/a/b", "github.com/../b", "localhost/a/b"}
	for _, s := range ok {
		if !ValidID(s) {
			t.Errorf("ValidID(%q) = false", s)
		}
	}
	for _, s := range bad {
		if ValidID(s) {
			t.Errorf("ValidID(%q) = true", s)
		}
	}
}

func TestGitHubRepo(t *testing.T) {
	if got := GitHubRepo("github.com/nowgnas/steward"); got != "nowgnas/steward" {
		t.Fatal(got)
	}
	if got := GitHubRepo("git.example.com/a/b"); got != "git.example.com/a/b" {
		t.Fatal(got)
	}
}

func TestFromRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git 없음")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q")
	if _, err := FromRepo(context.Background(), dir); err != ErrNoOrigin {
		t.Fatalf("origin 없음 = %v", err)
	}
	run("remote", "add", "origin", "/srv/local/repo.git")
	if _, err := FromRepo(context.Background(), dir); err != ErrNoOrigin {
		t.Fatalf("로컬 경로 origin = %v", err)
	}
	run("remote", "set-url", "origin", "git@github.com:nowgnas/steward.git")
	got, err := FromRepo(context.Background(), dir)
	if err != nil || got != "github.com/nowgnas/steward" {
		t.Fatalf("FromRepo = %q %v", got, err)
	}
	if _, err := FromRepo(context.Background(), ""); err != ErrNoOrigin {
		t.Fatal("빈 경로는 ErrNoOrigin")
	}
}
