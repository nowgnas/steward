package worker

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/config"
)

// 진단 분류. 근거가 있을 때만 policy(샌드박스·허용 목록)로 본다. 워커 CLI 안의 제한을 steward가 직접
// 확인할 수 없으면 unverified로 둔다(권한 문제로 단정하지 않음).
const (
	DiagOK         = "ok"
	DiagPolicy     = "policy"     // steward가 띄우는 설정(샌드박스·허용 목록)이 막음
	DiagSetup      = "setup"      // 실행 파일·경로·권한이 이 계정에서 갖춰지지 않음
	DiagNetwork    = "network"    // DNS·연결 실패(두 번 시도해도 실패)
	DiagTransient  = "transient"  // 처음엔 실패했지만 다시 시도해 성공(일시 오류)
	DiagRefused    = "refused"    // 포트에 듣는 프로세스가 없음(연결 거부)
	DiagUnverified = "unverified" // 관리자 환경에서는 되지만 워커 CLI 안에서 되는지는 확인하지 못함
	DiagUnknown    = "unknown"    // 원인을 나누지 못한 실패
)

// 진단 항목 종류.
const (
	NeedCLI      = "cli"
	NeedWorktree = "worktree"
	NeedWrite    = "write"
	NeedNet      = "net"
	NeedPort     = "port"
	NeedCmd      = "cmd"
)

// Blocking은 워커가 그대로는 이 일을 하지 못할 분류인지다(진단 명령의 종료 코드에 씀).
func Blocking(category string) bool {
	switch category {
	case DiagPolicy, DiagSetup, DiagNetwork, DiagRefused, DiagUnknown:
		return true
	}
	return false
}

// Need는 사람이 지정한 작업에 필요한 접근 하나다.
type Need struct {
	Kind   string
	Target string
}

// Diagnosis는 진단 결과 하나다. Host는 steward(관리자 쪽)에서 본 결과, Worker는 워커 CLI의 실행 설정으로
// 본 판단이다. 자격 증명·설정 파일 내용은 읽거나 넣지 않는다.
type Diagnosis struct {
	Kind     string `json:"kind"`
	Target   string `json:"target"`
	Category string `json:"category"`
	Host     string `json:"host"`
	Worker   string `json:"worker"`
	Next     string `json:"next,omitempty"`
}

// DoctorEnv는 워커가 실제로 쓸 실행 환경이다(worker start headless와 같은 설정에서 구함).
type DoctorEnv struct {
	CLI      string
	Worktree string
	// CLIPath·CLIErr는 워커 CLI 실행 파일을 찾은 결과다(관리 세션·워커가 쓸 수 있는 곳의 실행 파일은 거부).
	CLIPath string
	CLIErr  error
	// WritableDirs는 worktree 밖에서 워커에 쓰기를 허용하는 경로다(설정 workerWritableDirs, codex git 경로).
	WritableDirs []string
	// Tools는 claude headless의 --allowedTools 목록이다(그 밖은 nil).
	Tools []string
}

var execLookPath = exec.LookPath

// Probes는 진단에 쓰는 시스템 호출이다(테스트에서 바꿈). 비어 있는 값은 기본 구현을 쓴다.
type Probes struct {
	LookupHost func(ctx context.Context, host string) ([]string, error)
	Dial       func(ctx context.Context, network, addr string) (net.Conn, error)
	Writable   func(path string) error
	Executable func(path string) error
	Stat       func(path string) (fs.FileInfo, error)
	LookPath   func(file string) (string, error)
	Home       func() (string, error)
	Timeout    time.Duration
	RetryDelay time.Duration
}

func (p Probes) withDefaults() Probes {
	if p.LookupHost == nil {
		p.LookupHost = net.DefaultResolver.LookupHost
	}
	if p.Dial == nil {
		var d net.Dialer
		p.Dial = d.DialContext
	}
	if p.Writable == nil {
		p.Writable = func(path string) error { return syscall.Access(path, 2) } // W_OK: 쓰지 않고 권한만 본다
	}
	if p.Executable == nil {
		p.Executable = func(path string) error { return syscall.Access(path, 1) } // X_OK
	}
	if p.Stat == nil {
		p.Stat = os.Stat
	}
	if p.LookPath == nil {
		p.LookPath = execLookPath
	}
	if p.Home == nil {
		p.Home = os.UserHomeDir
	}
	if p.Timeout == 0 {
		p.Timeout = 3 * time.Second
	}
	if p.RetryDelay == 0 {
		p.RetryDelay = 500 * time.Millisecond
	}
	return p
}

// ParseNeed는 --write·--net·--port·--cmd 값을 확인한다.
func ParseNeed(kind, value string) (Need, error) {
	v := strings.TrimSpace(value)
	if v == "" || strings.ContainsAny(v, "\x00\n\r") {
		return Need{}, fmt.Errorf("--%s 값이 비었거나 줄바꿈이 있습니다", kind)
	}
	switch kind {
	case NeedWrite:
		if !filepath.IsAbs(v) && !strings.HasPrefix(v, "~/") {
			return Need{}, fmt.Errorf("--write는 절대 경로나 ~/로 시작하는 경로여야 합니다: %q", v)
		}
	case NeedNet:
		host, port := v, "443"
		if h, p, err := net.SplitHostPort(v); err == nil {
			host, port = h, p
		}
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 || host == "" || strings.ContainsAny(host, "/ @") {
			return Need{}, fmt.Errorf("--net은 host 또는 host:port여야 합니다: %q", v)
		}
		v = net.JoinHostPort(host, port)
	case NeedPort:
		if n, err := strconv.Atoi(v); err != nil || n < 1 || n > 65535 {
			return Need{}, fmt.Errorf("--port는 1~65535 숫자여야 합니다: %q", v)
		}
	case NeedCmd:
	default:
		return Need{}, fmt.Errorf("알 수 없는 진단 종류: %s", kind)
	}
	return Need{Kind: kind, Target: v}, nil
}

// Diagnose는 워커 실행 파일·worktree 쓰기를 항상 보고, needs의 쓰기 경로·네트워크·로컬 포트·명령을 본다.
// 관리자 쪽(steward 프로세스, 워커와 같은 계정·환경 변수)에서 실제로 시도하고, 워커 CLI 안의 제한은 steward가
// 띄우는 설정(샌드박스 모드·허용 도구·쓰기 허용 경로)으로 판단한다. 네트워크는 연결만 열고 아무것도 보내지 않는다.
func Diagnose(ctx context.Context, env DoctorEnv, needs []Need, p Probes) []Diagnosis {
	p = p.withDefaults()
	var out []Diagnosis
	cli := Diagnosis{Kind: NeedCLI, Target: env.CLI, Category: DiagOK, Worker: "-"}
	if env.CLIErr != nil {
		cli.Category, cli.Host = DiagSetup, "not usable: "+env.CLIErr.Error()
		cli.Next = "install the CLI on PATH outside the state folder, repos and worktrees (or set cliCommands), then rerun"
	} else {
		cli.Host = "found " + env.CLIPath
	}
	out = append(out, cli)

	wt := Diagnosis{Kind: NeedWorktree, Target: env.Worktree, Category: DiagOK, Worker: "writable (worker workspace)"}
	if err := p.Writable(env.Worktree); err != nil {
		wt.Category, wt.Host = DiagSetup, "not writable: "+errText(err)
		wt.Next = "fix the worktree permissions, or recreate it with steward wt create"
	} else {
		wt.Host = "writable"
	}
	out = append(out, wt)

	for _, n := range needs {
		switch n.Kind {
		case NeedWrite:
			out = append(out, diagnoseWrite(env, n.Target, p))
		case NeedNet:
			out = append(out, diagnoseNet(ctx, env, n.Target, p))
		case NeedPort:
			out = append(out, diagnosePort(ctx, env, n.Target, p))
		case NeedCmd:
			out = append(out, diagnoseCmd(env, n.Target, p))
		}
	}
	return out
}

func diagnoseWrite(env DoctorEnv, target string, p Probes) Diagnosis {
	d := Diagnosis{Kind: NeedWrite, Target: target}
	path := target
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		home, err := p.Home()
		if err != nil {
			d.Category, d.Host = DiagUnknown, "cannot find the home folder: "+errText(err)
			return d
		}
		path = filepath.Join(home, rest)
	}
	path = filepath.Clean(path)
	// 없으면 가장 가까운 상위 폴더에 만들 수 있는지 본다(캐시 폴더는 처음 실행 때 만들어짐).
	probe := path
	note := "writable"
	for {
		info, err := p.Stat(probe)
		if err == nil {
			// --write는 폴더다. 대상이나 그 상위 구간이 파일이면 그 아래에 만들 수 없다.
			if info != nil && !info.IsDir() {
				d.Category, d.Worker = DiagSetup, "-"
				d.Host = "not a folder: " + probe
				d.Next = "check the path; a file is in the way"
				return d
			}
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			d.Category, d.Host = DiagUnknown, "cannot check: "+errText(err)
			return d
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
		note = "missing; can be created under " + probe
	}
	if err := p.Writable(probe); err != nil {
		d.Category, d.Host = DiagSetup, "not writable by this user: "+errText(err)
		d.Worker = "-"
		d.Next = "fix the permissions of " + probe + " (steward does not change them)"
		return d
	}
	d.Host = note
	// 실제 경로로 비교한다. 아직 없는 부분은 실재하는 상위 폴더(probe)를 풀고 나머지를 붙인다
	// (worktree·쓰기 허용 경로가 심볼릭 링크를 거칠 때 허용 범위 안을 밖으로 잘못 보지 않게).
	real := realOr(probe)
	if rest, err := filepath.Rel(probe, path); err == nil && rest != "." {
		real = filepath.Join(real, rest)
	}
	inside := under(realOr(env.Worktree), real)
	for _, w := range env.WritableDirs {
		inside = inside || under(realOr(w), real)
	}
	switch env.CLI {
	case config.CLIClaude:
		d.Category, d.Worker = DiagOK, "claude has no file sandbox here (Bash/Edit tools decide)"
	case config.CLICodex:
		if inside {
			d.Category, d.Worker = DiagOK, "allowed (worktree or --add-dir)"
		} else {
			d.Category, d.Worker = DiagPolicy, "blocked: codex workspace-write sandbox only writes the worktree and --add-dir paths"
			d.Next = "add the folder to config workerWritableDirs (worker start passes it with --add-dir), or do this step in the manager session"
		}
	case config.CLICursor:
		if inside {
			d.Category, d.Worker = DiagOK, "allowed (inside the worktree)"
		} else {
			d.Category, d.Worker = DiagPolicy, "blocked: cursor sandbox writes only the worktree (steward adds no extra write paths for cursor)"
			d.Next = "use a cache inside the worktree, or do this step in the manager session"
		}
	default:
		d.Category, d.Worker = DiagUnverified, "steward does not know this CLI's file sandbox"
		d.Next = "try it in a short worker run before relying on it"
	}
	return d
}

func diagnoseNet(ctx context.Context, env DoctorEnv, target string, p Probes) Diagnosis {
	d := Diagnosis{Kind: NeedNet, Target: target}
	host, _, _ := net.SplitHostPort(target)
	transient := false
	if net.ParseIP(host) == nil {
		_, err := lookup(ctx, p, host)
		if err != nil {
			time.Sleep(p.RetryDelay)
			if _, err2 := lookup(ctx, p, host); err2 != nil {
				d.Category, d.Host, d.Worker = DiagNetwork, "DNS lookup failed twice: "+errText(err2), "-"
				d.Next = "check DNS/VPN/proxy on this machine; the worker cannot reach it either"
				return d
			}
			transient = true
		}
	}
	conn, err := dial(ctx, p, "tcp", target)
	if err != nil && !isRefused(err) {
		time.Sleep(p.RetryDelay)
		conn, err = dial(ctx, p, "tcp", target)
		if err == nil {
			transient = true
		}
	}
	switch {
	case err == nil:
		_ = conn.Close()
		d.Host = "connected"
	case isRefused(err):
		d.Category, d.Host, d.Worker = DiagRefused, "connection refused", "-"
		d.Next = "the service is not accepting connections on that port"
		return d
	case isTimeout(err):
		d.Category, d.Host, d.Worker = DiagNetwork, "connection timed out twice", "-"
		d.Next = "check firewall/VPN/proxy on this machine"
		return d
	default:
		d.Category, d.Host, d.Worker = DiagUnknown, "connection failed: "+errText(err), "-"
		return d
	}
	if transient {
		d.Host += " (failed once, succeeded on retry)"
	}
	d.Category, d.Worker, d.Next = networkPolicy(env.CLI)
	if transient && d.Category == DiagOK {
		d.Category = DiagTransient
		d.Next = "a temporary failure happened; retry the worker step before treating it as a permission problem"
	}
	return d
}

// networkPolicy는 워커 CLI의 실행 설정으로 본 네트워크 접근이다. codex workspace-write의 네트워크 허용은
// 사용자의 codex 설정에 달려 있고 steward는 그 설정을 읽지 않으므로 unverified로 둔다.
func networkPolicy(cli string) (string, string, string) {
	switch cli {
	case config.CLIClaude:
		return DiagOK, "claude has no network sandbox here (the Bash/WebFetch tool must be allowed)", ""
	case config.CLICodex:
		return DiagUnverified, "codex workspace-write sandbox disables network unless enabled in the codex config (steward does not read it)",
			"if the worker fails here, enable network for workspace-write in the codex config, or do this step in the manager session"
	case config.CLICursor:
		return DiagUnverified, "steward does not know whether the cursor sandbox allows network", "try it in a short worker run before relying on it"
	}
	return DiagUnverified, "steward does not know this CLI's network sandbox", "try it in a short worker run before relying on it"
}

func diagnosePort(ctx context.Context, env DoctorEnv, target string, p Probes) Diagnosis {
	d := Diagnosis{Kind: NeedPort, Target: target}
	conn, err := dial(ctx, p, "tcp", net.JoinHostPort("127.0.0.1", target))
	switch {
	case err == nil:
		_ = conn.Close()
		d.Host = "something is listening on 127.0.0.1:" + target
	case isRefused(err):
		d.Category, d.Host, d.Worker = DiagRefused, "nothing listening on 127.0.0.1:"+target, "-"
		d.Next = "start the local service first (or check the port number)"
		return d
	default:
		d.Category, d.Host, d.Worker = DiagUnknown, "cannot connect: "+errText(err), "-"
		return d
	}
	d.Category, d.Worker, d.Next = networkPolicy(env.CLI)
	return d
}

func diagnoseCmd(env DoctorEnv, target string, p Probes) Diagnosis {
	d := Diagnosis{Kind: NeedCmd, Target: target}
	name := strings.Fields(target)[0]
	if strings.Contains(name, "/") {
		full := name
		if !filepath.IsAbs(name) {
			full = filepath.Join(env.Worktree, name)
		}
		info, err := p.Stat(full)
		if err != nil {
			d.Category, d.Host, d.Worker = DiagSetup, "not found: "+name, "-"
			d.Next = "check the path (relative paths are from the worktree)"
			return d
		}
		if (info != nil && info.IsDir()) || p.Executable(full) != nil {
			d.Category, d.Host, d.Worker = DiagSetup, "not executable: "+name, "-"
			d.Next = "make it an executable file (e.g. chmod +x) or call it through its interpreter"
			return d
		}
		d.Host = "found " + name
	} else if path, err := p.LookPath(name); err != nil {
		d.Category, d.Host, d.Worker = DiagSetup, "not on PATH: "+name, "-"
		d.Next = "install it or fix PATH for the account that runs the worker"
		return d
	} else {
		d.Host = "found " + path
	}
	switch env.CLI {
	case config.CLIClaude:
		if commandMayBeAllowed(target, env.Tools) {
			d.Category, d.Worker = DiagOK, "allowed by --allowedTools"
		} else {
			d.Category, d.Worker = DiagPolicy, "not in --allowedTools; claude -p would stop for approval"
			d.Next = "add Bash(" + target + ") to config workerAllowedTools.claude (or a repo rule), then check with worker start --dry-run"
		}
	case config.CLICodex, config.CLICursor:
		d.Category, d.Worker = DiagOK, "runs inside the sandbox (its write/network limits still apply)"
	default:
		d.Category, d.Worker = DiagUnverified, "steward does not know this CLI's command policy"
	}
	return d
}

func lookup(ctx context.Context, p Probes, host string) ([]string, error) {
	c, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	return p.LookupHost(c, host)
}

func dial(ctx context.Context, p Probes, network, addr string) (net.Conn, error) {
	c, cancel := context.WithTimeout(ctx, p.Timeout)
	defer cancel()
	return p.Dial(c, network, addr)
}

func isRefused(err error) bool { return errors.Is(err, syscall.ECONNREFUSED) }

func isTimeout(err error) bool {
	var ne net.Error
	return errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout())
}

// errText는 오류를 한 줄로 줄인다(경로·주소 외의 민감한 값은 들어가지 않음).
func errText(err error) string {
	s := strings.Join(strings.Fields(err.Error()), " ")
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}
