package worker

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

type fakeNet struct {
	lookupErrs []error // 순서대로 돌려줄 DNS 오류(nil이면 성공)
	dialErrs   []error // 순서대로 돌려줄 연결 오류
	lookups    int
	dials      int
	addrs      []string
}

// files는 일반 파일로 있는 경로, noExec는 그중 실행 권한이 없는 파일이다(테스트 사이에 바꿈).
var files, noExec map[string]bool

type fakeInfo struct{ dir bool }

func (i fakeInfo) Name() string       { return "x" }
func (i fakeInfo) Size() int64        { return 0 }
func (i fakeInfo) Mode() fs.FileMode  { return 0 }
func (i fakeInfo) ModTime() time.Time { return time.Time{} }
func (i fakeInfo) IsDir() bool        { return i.dir }
func (i fakeInfo) Sys() any           { return nil }

func (f *fakeNet) probes(writable map[string]bool, exists map[string]bool, path map[string]bool) Probes {
	return Probes{
		LookupHost: func(ctx context.Context, host string) ([]string, error) {
			i := f.lookups
			f.lookups++
			if i < len(f.lookupErrs) && f.lookupErrs[i] != nil {
				return nil, f.lookupErrs[i]
			}
			return []string{"192.0.2.1"}, nil
		},
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			i := f.dials
			f.dials++
			f.addrs = append(f.addrs, addr)
			if i < len(f.dialErrs) && f.dialErrs[i] != nil {
				return nil, f.dialErrs[i]
			}
			c, s := net.Pipe()
			_ = s.Close()
			return c, nil
		},
		Writable: func(p string) error {
			if writable[p] {
				return nil
			}
			return syscall.EACCES
		},
		Stat: func(p string) (fs.FileInfo, error) {
			if exists[p] {
				return fakeInfo{dir: !strings.Contains(filepath.Base(p), ".") || strings.HasPrefix(filepath.Base(p), ".")}, nil
			}
			if files[p] {
				return fakeInfo{}, nil
			}
			return nil, fs.ErrNotExist
		},
		Executable: func(p string) error {
			if files[p] && !noExec[p] {
				return nil
			}
			return syscall.EACCES
		},
		LookPath: func(name string) (string, error) {
			if path[name] {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		Home:       func() (string, error) { return "/home/u", nil },
		Timeout:    time.Second,
		RetryDelay: time.Millisecond,
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func find(t *testing.T, ds []Diagnosis, kind string) Diagnosis {
	t.Helper()
	for _, d := range ds {
		if d.Kind == kind {
			return d
		}
	}
	t.Fatalf("%s 진단 없음: %+v", kind, ds)
	return Diagnosis{}
}

func need(t *testing.T, kind, v string) Need {
	t.Helper()
	n, err := ParseNeed(kind, v)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// 관리자 환경에서는 쓸 수 있는 캐시 폴더가 codex·cursor 워커에서는 막히는지(샌드박스), 쓰기 허용 경로에 있으면 되는지,
// 관리자 쪽 권한이 없으면 setup으로 나누는지 본다.
func TestDiagnoseWrite(t *testing.T) {
	writable := map[string]bool{"/wt": true, "/home/u/.gradle": true}
	exists := map[string]bool{"/wt": true, "/home/u/.gradle": true, "/home/u": true, "/": true, "/opt": true}
	cases := []struct {
		cli      string
		dirs     []string
		target   string
		category string
	}{
		{config.CLICodex, nil, "~/.gradle", DiagPolicy},
		{config.CLICodex, []string{"/home/u/.gradle"}, "~/.gradle", DiagOK},
		{config.CLICodex, nil, "/wt/build/cache", DiagOK},
		{config.CLICursor, nil, "~/.gradle", DiagPolicy},
		{config.CLIClaude, nil, "~/.gradle", DiagOK},
		{config.CLIAgy, nil, "~/.gradle", DiagUnverified},
		{config.CLIClaude, nil, "/opt/cache", DiagSetup}, // 관리자 쪽 권한부터 없음
	}
	for _, c := range cases {
		f := &fakeNet{}
		env := DoctorEnv{CLI: c.cli, Worktree: "/wt", CLIPath: "/usr/bin/x", WritableDirs: c.dirs}
		d := find(t, Diagnose(context.Background(), env, []Need{need(t, NeedWrite, c.target)}, f.probes(writable, exists, nil)), NeedWrite)
		if d.Category != c.category {
			t.Errorf("%s %v %s: %+v, want %s", c.cli, c.dirs, c.target, d, c.category)
		}
		if d.Category == DiagPolicy && !strings.Contains(d.Next, "workerWritableDirs") && c.cli == config.CLICodex {
			t.Errorf("codex 정책 차단은 workerWritableDirs를 안내해야 함: %+v", d)
		}
	}
	// 아직 없는 폴더는 만들 수 있는 상위 폴더로 판단한다.
	f := &fakeNet{}
	d := find(t, Diagnose(context.Background(), DoctorEnv{CLI: config.CLIClaude, Worktree: "/wt"},
		[]Need{need(t, NeedWrite, "/home/u/.gradle/caches/new")}, f.probes(writable, exists, nil)), NeedWrite)
	if d.Category != DiagOK || !strings.Contains(d.Host, "can be created under /home/u/.gradle") {
		t.Fatalf("%+v", d)
	}
}

func TestDiagnoseNet(t *testing.T) {
	dnsErr := &net.DNSError{Err: "no such host", Name: "github.com", IsNotFound: true}
	cases := []struct {
		name     string
		cli      string
		f        *fakeNet
		category string
		host     string
	}{
		{"연결됨(claude)", config.CLIClaude, &fakeNet{}, DiagOK, "connected"},
		{"연결됨(codex는 확인 못함)", config.CLICodex, &fakeNet{}, DiagUnverified, "connected"},
		{"일시 DNS 오류", config.CLIClaude, &fakeNet{lookupErrs: []error{dnsErr}}, DiagTransient, "failed once"},
		{"계속 DNS 실패", config.CLIClaude, &fakeNet{lookupErrs: []error{dnsErr, dnsErr}}, DiagNetwork, "DNS lookup failed twice"},
		{"연결 시간 초과", config.CLICodex, &fakeNet{dialErrs: []error{timeoutErr{}, timeoutErr{}}}, DiagNetwork, "timed out"},
		{"연결 거부", config.CLIClaude, &fakeNet{dialErrs: []error{syscall.ECONNREFUSED}}, DiagRefused, "refused"},
		{"원인 미상", config.CLIClaude, &fakeNet{dialErrs: []error{errors.New("weird"), errors.New("weird")}}, DiagUnknown, "weird"},
	}
	for _, c := range cases {
		env := DoctorEnv{CLI: c.cli, Worktree: "/wt", CLIPath: "/usr/bin/x"}
		d := find(t, Diagnose(context.Background(), env, []Need{need(t, NeedNet, "github.com")}, c.f.probes(map[string]bool{"/wt": true}, nil, nil)), NeedNet)
		if d.Category != c.category || !strings.Contains(d.Host, c.host) || d.Target != "github.com:443" {
			t.Errorf("%s: %+v, want %s", c.name, d, c.category)
		}
	}
}

func TestDiagnosePortAndCmd(t *testing.T) {
	writable := map[string]bool{"/wt": true}
	f := &fakeNet{dialErrs: []error{syscall.ECONNREFUSED}}
	env := DoctorEnv{CLI: config.CLIClaude, Worktree: "/wt", CLIPath: "/usr/bin/claude",
		Tools: []string{"Bash(go test ./...)", "Bash(make test)"}}
	ds := Diagnose(context.Background(), env, []Need{
		need(t, NeedPort, "5432"), need(t, NeedCmd, "go test ./..."), need(t, NeedCmd, "make lint"), need(t, NeedCmd, "gradle build"), need(t, NeedCmd, "./gradlew test"),
	}, withFiles(t, map[string]bool{"/wt/gradlew": true}, nil, func() Probes {
		return f.probes(writable, nil, map[string]bool{"go": true, "make": true})
	}))
	if d := find(t, ds, NeedPort); d.Category != DiagRefused || f.addrs[0] != "127.0.0.1:5432" {
		t.Fatalf("port: %+v %v", d, f.addrs)
	}
	want := []string{DiagOK, DiagPolicy, DiagSetup, DiagPolicy}
	i := 0
	for _, d := range ds {
		if d.Kind != NeedCmd {
			continue
		}
		if d.Category != want[i] {
			t.Errorf("cmd %s: %+v, want %s", d.Target, d, want[i])
		}
		i++
	}
	// codex는 명령은 샌드박스 안에서 실행되고, 열린 포트는 확인 못함으로 둔다.
	f = &fakeNet{}
	ds = Diagnose(context.Background(), DoctorEnv{CLI: config.CLICodex, Worktree: "/wt", CLIPath: "/usr/bin/codex"},
		[]Need{need(t, NeedPort, "8080"), need(t, NeedCmd, "make test")}, f.probes(writable, nil, map[string]bool{"make": true}))
	if find(t, ds, NeedPort).Category != DiagUnverified || find(t, ds, NeedCmd).Category != DiagOK {
		t.Fatalf("codex: %+v", ds)
	}
}

func TestDiagnoseCLIAndWorktree(t *testing.T) {
	f := &fakeNet{}
	ds := Diagnose(context.Background(), DoctorEnv{CLI: config.CLICodex, Worktree: "/wt", CLIErr: os.ErrNotExist}, nil, f.probes(nil, nil, nil))
	if find(t, ds, NeedCLI).Category != DiagSetup || find(t, ds, NeedWorktree).Category != DiagSetup {
		t.Fatalf("%+v", ds)
	}
	if !Blocking(DiagSetup) || Blocking(DiagUnverified) || Blocking(DiagTransient) || Blocking(DiagOK) {
		t.Fatal("Blocking 분류")
	}
}

func TestParseNeed(t *testing.T) {
	for _, c := range []struct{ kind, v, want string }{
		{NeedNet, "github.com", "github.com:443"},
		{NeedNet, "repo.example:8443", "repo.example:8443"},
		{NeedNet, "[::1]:22", "[::1]:22"},
		{NeedPort, "5432", "5432"},
		{NeedWrite, "~/.gradle", "~/.gradle"},
		{NeedCmd, "go test ./...", "go test ./..."},
	} {
		if n, err := ParseNeed(c.kind, c.v); err != nil || n.Target != c.want {
			t.Errorf("ParseNeed(%s, %q) = %+v %v", c.kind, c.v, n, err)
		}
	}
	for _, c := range [][2]string{{NeedNet, "https://github.com"}, {NeedNet, "host:99999"}, {NeedPort, "0"}, {NeedPort, "x"},
		{NeedWrite, "relative/path"}, {NeedCmd, " "}, {NeedCmd, "a\nb"}, {"bogus", "x"}} {
		if _, err := ParseNeed(c[0], c[1]); err == nil {
			t.Errorf("ParseNeed(%s, %q)는 거부해야 함", c[0], c[1])
		}
	}
}

// withFiles는 이 테스트 동안 일반 파일 목록을 정한다.
func withFiles(t *testing.T, f, ne map[string]bool, mk func() Probes) Probes {
	t.Helper()
	files, noExec = f, ne
	t.Cleanup(func() { files, noExec = nil, nil })
	return mk()
}

// 아직 없는 경로가 심볼릭 링크를 거쳐 worktree 안을 가리키면 허용 범위 안으로 본다(실제 파일 시스템 사용).
func TestDiagnoseWriteThroughSymlink(t *testing.T) {
	base := t.TempDir()
	realWT := filepath.Join(base, "real", "wt")
	if err := os.MkdirAll(realWT, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(filepath.Join(base, "real"), link); err != nil {
		t.Fatal(err)
	}
	real, _ := filepath.EvalSymlinks(realWT)
	env := DoctorEnv{CLI: config.CLICodex, Worktree: real, CLIPath: "/usr/bin/codex"}
	d := find(t, Diagnose(context.Background(), env, []Need{need(t, NeedWrite, filepath.Join(link, "wt", "build", "cache"))}, Probes{}), NeedWrite)
	if d.Category != DiagOK {
		t.Fatalf("링크를 거친 worktree 안 경로: %+v", d)
	}
	// 실재하는 링크가 밖을 가리키면 그대로 policy다.
	outside := filepath.Join(base, "outside")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realWT, "escape")); err != nil {
		t.Fatal(err)
	}
	d = find(t, Diagnose(context.Background(), env, []Need{need(t, NeedWrite, filepath.Join(realWT, "escape", "cache"))}, Probes{}), NeedWrite)
	if d.Category != DiagPolicy {
		t.Fatalf("밖을 가리키는 링크: %+v", d)
	}
}

// --write 대상이나 상위 구간이 파일이면 setup이고, 경로로 준 명령은 실행 권한까지 본다.
func TestDiagnoseFileInTheWayAndExec(t *testing.T) {
	writable := map[string]bool{"/wt": true, "/home/u": true}
	f := &fakeNet{}
	p := withFiles(t, map[string]bool{"/home/u/.gradle": true, "/wt/gradlew": true, "/wt/run.sh": true}, map[string]bool{"/wt/run.sh": true}, func() Probes {
		return f.probes(writable, map[string]bool{"/wt": true, "/home/u": true, "/wt/tools": true}, nil)
	})
	env := DoctorEnv{CLI: config.CLICodex, Worktree: "/wt", CLIPath: "/usr/bin/codex"}
	ds := Diagnose(context.Background(), env, []Need{
		need(t, NeedWrite, "~/.gradle"), need(t, NeedWrite, "~/.gradle/caches"),
		need(t, NeedCmd, "./gradlew test"), need(t, NeedCmd, "./run.sh"), need(t, NeedCmd, "./tools"),
	}, p)
	want := []string{DiagSetup, DiagSetup, DiagOK, DiagSetup, DiagSetup}
	i := 0
	for _, d := range ds {
		if d.Kind != NeedWrite && d.Kind != NeedCmd {
			continue
		}
		if d.Category != want[i] {
			t.Errorf("%s %s: %+v, want %s", d.Kind, d.Target, d, want[i])
		}
		i++
	}
}
