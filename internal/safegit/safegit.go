// Package safegit은 저장소 설정이 정한 외부 프로그램을 실행하지 않도록 옵션을 고정해 git 조회를 실행한다.
//
// 워커는 worktree·공통 git 디렉터리의 설정(.git/config, config.worktree, info/attributes)을 바꿀 수 있다.
// 평범한 `git status`·`git diff`·`git log`도 그 설정에 따라 core.fsmonitor, diff.external, textconv·
// clean/smudge/process filter, merge 드라이버(remerge diff), gpg.program, pager, man viewer(--help), 훅,
// 부분 클론의 지연 가져오기(원격 helper)를 실행할 수 있으므로, 관리 세션은 이 패키지가 조립한 명령으로만 git을 조회한다.
//
// 막는 방법은 세 가지다.
//   - 명령줄 -c(저장소 설정보다 우선)로 프로그램 설정을 끈다. 이름이 정해진 설정은 고정 값으로,
//     이름을 워커가 정하는 드라이버(filter.<이름>.*, diff.<이름>.*, merge.<이름>.*)는 실행 직전에 설정을 읽어 빈 값으로 덮는다.
//   - 하위 명령 바로 뒤에 --no-ext-diff·--no-textconv·--no-show-signature 등을 붙이고, 이를 되돌리는
//     사용자 옵션과 프로그램을 부르는 옵션(--help, --remerge-diff 등)은 거부한다.
//   - 환경 변수로 pager·외부 diff·원격 전송(지연 가져오기 포함)을 끈다.
package safegit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// ErrUsage는 받지 않는 인자다(사용법 오류). errors.Is로 구분한다.
var ErrUsage = errors.New("사용법 오류")

type usageError struct{ msg string }

func (e usageError) Error() string        { return e.msg }
func (e usageError) Is(target error) bool { return target == ErrUsage }

// Subcommands는 받는 git 하위 명령이다. 모두 읽기 전용 조회다.
var Subcommands = []string{"status", "diff", "log", "show", "ls-files", "rev-parse"}

func supported(sub string) bool {
	for _, s := range Subcommands {
		if s == sub {
			return true
		}
	}
	return false
}

// Request는 해석한 `steward git` 인자다.
type Request struct {
	Dirs []string // -C 값(순서대로, git처럼 앞 값 기준으로 이어 붙음)
	Sub  string
	Args []string // 하위 명령 뒤 인자(검사를 통과한 것)
}

// Parse는 `[-C <dir>]... <하위 명령> [인자...]`를 해석하고 검사한다.
// 전역 옵션은 -C만 받는다(-c, --git-dir, --work-tree, --exec-path 등은 저장소·설정을 바꿀 수 있음).
func Parse(args []string) (Request, error) {
	var r Request
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		a := args[i]
		switch {
		case a == "-C":
			if i+1 >= len(args) || args[i+1] == "" {
				return Request{}, usageErr("-C에 폴더가 필요합니다")
			}
			r.Dirs = append(r.Dirs, args[i+1])
			i += 2
		default:
			return Request{}, usageErr("하위 명령 앞에는 -C <폴더>만 받습니다: %s", a)
		}
	}
	if i >= len(args) {
		return Request{}, usageErr("하위 명령이 필요합니다(%s)", strings.Join(Subcommands, ", "))
	}
	r.Sub, r.Args = args[i], args[i+1:]
	if !supported(r.Sub) {
		return Request{}, usageErr("받지 않는 하위 명령입니다: %s (받는 것: %s)", r.Sub, strings.Join(Subcommands, ", "))
	}
	if err := checkArgs(r.Sub, r.Args); err != nil {
		return Request{}, err
	}
	return r, nil
}

func usageErr(format string, args ...any) error {
	return usageError{"git: " + fmt.Sprintf(format, args...)}
}

// abbrevOf는 옵션 이름 name이 full을 min 이상 길이로 줄여 쓴 것(또는 full 자체)인지 본다.
// 지금 git은 diff·log 옵션의 약어를 받지 않지만, 받는 버전이 나와도 되돌리기 옵션이 새지 않게 막는다.
func abbrevOf(name, full, min string) bool {
	return strings.HasPrefix(name, min) && strings.HasPrefix(full, name)
}

// checkArgs는 하위 명령 인자를 검사한다. `--` 뒤는 경로라 보지 않는다.
func checkArgs(sub string, args []string) error {
	for _, a := range args {
		if a == "--" {
			return nil
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name, value, hasValue := strings.Cut(a, "=")
		switch {
		case a == "--end-of-options":
			return usageErr("--end-of-options는 받지 않습니다. 경로는 -- 뒤에 쓰세요")
		case abbrevOf(name, "--output", "--ou"):
			return usageErr("파일에 쓰는 %s는 받지 않습니다", name)
		case abbrevOf(name, "--ext-diff", "--ext"):
			return usageErr("외부 diff 프로그램을 실행하는 %s는 받지 않습니다", name)
		case abbrevOf(name, "--textconv", "--textc"):
			return usageErr("textconv 프로그램을 실행하는 %s는 받지 않습니다", name)
		case abbrevOf(name, "--show-signature", "--show-s"):
			return usageErr("서명 확인 프로그램(gpg.program)을 실행하는 %s는 받지 않습니다", name)
		case abbrevOf(name, "--submodule", "--sub"), abbrevOf(name, "--ignore-submodules", "--ignore-su"),
			abbrevOf(name, "--recurse-submodules", "--rec"):
			return usageErr("서브모듈 안의 설정으로 프로그램을 실행할 수 있는 %s는 받지 않습니다", name)
		case a == "-h", abbrevOf(name, "--help", "--he"), abbrevOf(name, "--help-all", "--help"):
			// 하위 명령 바로 뒤의 --help는 git help가 되어 저장소 설정의 help.format·man.<도구>.cmd·path를 실행한다.
			return usageErr("도움말(%s)은 저장소 설정의 man·웹 브라우저 프로그램을 실행할 수 있어 받지 않습니다", name)
		case abbrevOf(name, "--remerge-diff", "--remer"):
			return usageErr("merge 드라이버 프로그램을 실행하는 %s는 받지 않습니다", name)
		case abbrevOf(name, "--diff-merges", "--diff-m"):
			if !hasValue {
				return usageErr("--diff-merges는 --diff-merges=<형식>으로 쓰세요")
			}
			if !safeDiffMerges[value] {
				return usageErr("--diff-merges는 %s만 받습니다(remerge는 merge 드라이버 프로그램을 실행): %s",
					strings.Join(safeDiffMergesNames, ", "), value)
			}
		}
		switch sub {
		case "status":
			// status -v는 textconv를 실행하는데 status에는 --no-textconv가 없다.
			if abbrevOf(name, "--verbose", "--v") || (!strings.HasPrefix(a, "--") && strings.ContainsRune(a, 'v')) {
				return usageErr("status -v는 textconv 프로그램을 실행할 수 있어 받지 않습니다. 내용은 steward git diff로 보세요")
			}
		case "log", "show":
			if name == "--format" || name == "--pretty" {
				if name == "--format" && !hasValue {
					return usageErr("--format은 --format=<형식>으로 쓰세요")
				}
				if hasValue {
					if err := checkFormat(value); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// safeDiffMergesNames는 받는 --diff-merges 값이다. remerge(r)는 merge를 다시 해 저장소 설정의 merge 드라이버를
// 실행한다. on(m)은 log.diffMerges를 따르는데 fixedConfig가 separate로 고정한다. 새 값은 확인 전까지 받지 않는다.
var safeDiffMergesNames = []string{"off", "none", "on", "m", "first-parent", "1", "separate", "combined", "c", "dense-combined", "cc"}

var safeDiffMerges = func() map[string]bool {
	m := map[string]bool{}
	for _, v := range safeDiffMergesNames {
		m[v] = true
	}
	return m
}()

// builtinFormats는 git 기본 형식 이름이다. 그 밖의 %가 없는 이름은 저장소 설정의 pretty.<이름> 별칭으로
// 읽혀 서명 자리표시자(%G)를 숨길 수 있다. 기본 이름과 같은 별칭은 git이 무시한다.
var builtinFormats = map[string]bool{
	"oneline": true, "short": true, "medium": true, "full": true, "fuller": true,
	"reference": true, "email": true, "raw": true, "mboxrd": true,
}

func checkFormat(v string) error {
	if FormatHasSignature(v) {
		return usageErr("서명 정보(%%G…)를 읽는 형식은 gpg.program을 실행하므로 받지 않습니다: %s", v)
	}
	if v == "" || builtinFormats[v] || strings.HasPrefix(v, "format:") || strings.HasPrefix(v, "tformat:") ||
		strings.ContainsRune(v, '%') {
		return nil
	}
	return usageErr("기본 형식 이름(oneline, short, medium, full, fuller, reference, email, raw, mboxrd)이나 %%가 든 형식만 받습니다: %s", v)
}

// FormatHasSignature는 형식 문자열에 서명 자리표시자(%G…)가 있는지 본다. git은 % 바로 뒤의
// 수식자 '+', '-', ' '를 건너뛰고 자리표시자를 읽는다(%+G?, %-GG, '% GS'). %%는 글자 %다.
func FormatHasSignature(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '%' {
			continue
		}
		j := i + 1
		if j < len(s) && s[j] == '%' {
			i = j
			continue
		}
		if j < len(s) && strings.IndexByte("+- ", s[j]) >= 0 {
			j++
		}
		if j < len(s) && s[j] == 'G' {
			return true
		}
	}
	return false
}

// fixedConfig는 이름이 정해진 프로그램 설정을 끄는 명령줄 설정이다. 명령줄 -c는 저장소·전역 설정보다 우선한다.
// 빈 프로그램 값은 git이 실행하려다 오류로 멈추므로(실행되는 프로그램 없음) 실수로 쓰이더라도 실패로 끝난다.
var fixedConfig = []string{
	"core.fsmonitor=false",
	"core.hooksPath=/dev/null",
	"diff.external=",
	"log.showSignature=false",
	"format.pretty=medium",    // 설정의 기본 형식이 %G나 별칭이면 서명 확인이 실행된다
	"log.diffMerges=separate", // remerge면 -m·--diff-merges=on이 merge 드라이버를 실행한다
	"gpg.program=",
	"gpg.openpgp.program=",
	"gpg.x509.program=",
	"gpg.ssh.program=",
	"status.submoduleSummary=false",
	"diff.submodule=short",
	"submodule.recurse=false",
}

// forcedArgs는 하위 명령 바로 뒤에 붙이는 옵션이다. 사용자 인자가 뒤에 오므로 이를 되돌리는 옵션은 checkArgs가 거부한다.
func forcedArgs(sub string) []string {
	switch sub {
	case "status":
		return []string{"--ignore-submodules=all"}
	case "diff":
		return []string{"--no-ext-diff", "--no-textconv", "--ignore-submodules=all"}
	case "log", "show":
		return []string{"--no-ext-diff", "--no-textconv", "--no-show-signature"}
	}
	return nil
}

// driverKeys는 이름을 저장소 설정이 정하는 드라이버 설정 중 프로그램을 가리키는 것이다.
var driverKeys = map[string][]string{
	"filter": {"clean", "smudge", "process"},
	"diff":   {"textconv", "command"},
	"merge":  {"driver"},
}

// DriverOverrides는 dirs(-C 순서)에서 git이 읽는 설정의 filter·diff·merge 드라이버를 찾아 프로그램 값을 비우는
// `-c` 인자를 돌려준다. 설정 읽기는 프로그램을 실행하지 않는다(include는 파일만 읽음).
// 드라이버 이름에 = 나 줄바꿈이 있으면 -c로 덮을 수 없어 오류로 멈춘다.
func DriverOverrides(ctx context.Context, gitExe string, dirs []string, env []string) ([]string, error) {
	args := dirArgs(dirs)
	args = append(args, "--no-pager", "config", "-z", "--get-regexp", `^(filter|diff|merge)\.`)
	cmd := exec.CommandContext(ctx, gitExe, args...)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		// 맞는 설정이 없으면 종료 코드 1이다.
		if !(errors.As(err, &exit) && exit.ExitCode() == 1 && stdout.Len() == 0) {
			msg := strings.TrimSpace(stderr.String())
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("git 설정을 읽지 못해 실행하지 않았습니다: %s", msg)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, entry := range strings.Split(stdout.String(), "\x00") {
		if entry == "" {
			continue
		}
		key, _, _ := strings.Cut(entry, "\n")
		section, rest, ok := strings.Cut(key, ".")
		if !ok {
			continue
		}
		dot := strings.LastIndexByte(rest, '.')
		if dot < 0 {
			continue // filter.x처럼 하위 섹션이 없는 키는 드라이버가 아니다
		}
		name, variable := rest[:dot], rest[dot+1:]
		keys, ok := driverKeys[section]
		if !ok || !contains(keys, variable) {
			continue
		}
		if strings.ContainsAny(name, "=\n\x00") {
			return nil, fmt.Errorf("git 설정의 %s 드라이버 이름(%q)을 덮을 수 없어 실행하지 않았습니다", section, name)
		}
		for _, v := range keys {
			k := section + "." + name + "." + v + "="
			if !seen[k] {
				seen[k] = true
				out = append(out, "-c", k)
			}
		}
	}
	return out, nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func dirArgs(dirs []string) []string {
	var out []string
	for _, d := range dirs {
		out = append(out, "-C", d)
	}
	return out
}

// GlobalArgs는 하위 명령 앞에 붙일 전역 옵션(고정 -c, 드라이버 덮기)이다. -C는 넣지 않는다.
func GlobalArgs(ctx context.Context, gitExe string, dirs []string, env []string) ([]string, error) {
	drivers, err := DriverOverrides(ctx, gitExe, dirs, env)
	if err != nil {
		return nil, err
	}
	out := []string{"--no-pager", "--no-optional-locks"}
	for _, c := range fixedConfig {
		out = append(out, "-c", c)
	}
	return append(out, drivers...), nil
}

// removedEnv는 부모 환경에서 빼는 변수다. 저장소를 바꾸거나(GIT_DIR 등) 프로그램을 실행하는 것들이다.
var removedEnv = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_INDEX_FILE": true, "GIT_COMMON_DIR": true,
	"GIT_OBJECT_DIRECTORY": true, "GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_NAMESPACE": true,
	"GIT_EXTERNAL_DIFF": true, "GIT_PAGER": true, "PAGER": true, "GIT_SSH": true, "GIT_SSH_COMMAND": true,
	"GIT_PROXY_COMMAND": true, "GIT_ASKPASS": true, "SSH_ASKPASS": true,
	"GIT_NO_LAZY_FETCH": true, "GIT_ALLOW_PROTOCOL": true, "GIT_OPTIONAL_LOCKS": true,
}

// Env는 base(보통 os.Environ())에서 위험한 변수를 빼고 원격 전송·지연 가져오기를 끈 환경이다.
// GIT_ALLOW_PROTOCOL을 빈 값으로 두면 git은 모든 전송을 거부한다(저장소 설정의 protocol.*.allow보다 우선).
// GIT_NO_LAZY_FETCH는 git 2.44부터 읽고, 그 전 버전도 전송 자체가 막혀 원격 helper를 실행하지 않는다.
func Env(base []string) []string {
	var env []string
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if removedEnv[key] {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
}

// remoteKeptEnv는 RemoteEnv가 남기는 부모 환경 변수다. 원격 전송의 인증(ssh·askpass)은 사용자 자신의
// 환경이라 워커가 바꿀 수 없으므로 그대로 둔다.
var remoteKeptEnv = map[string]bool{
	"GIT_SSH": true, "GIT_SSH_COMMAND": true, "GIT_ASKPASS": true, "SSH_ASKPASS": true, "GIT_PROXY_COMMAND": true,
}

// RemoteEnv는 원격 전송이 필요한 git(fetch·push·ls-remote)을 위한 환경이다. Env처럼 저장소를 바꾸거나 프로그램을
// 실행하는 변수를 빼되, 전송은 https·http·ssh만 허용한다(GIT_ALLOW_PROTOCOL은 저장소 설정의 protocol.*.allow보다
// 우선하므로 insteadOf로 ext::·file:// 같은 전송으로 바꾸는 우회를 막는다).
func RemoteEnv(base []string) []string {
	var env []string
	for _, kv := range base {
		key, _, _ := strings.Cut(kv, "=")
		if removedEnv[key] && !remoteKeptEnv[key] {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_ALLOW_PROTOCOL=https:http:ssh", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0")
}

// Argv는 실행할 전체 인자(gitExe 제외)다: -C… 전역 옵션 하위 명령 고정 옵션 사용자 인자.
func Argv(ctx context.Context, gitExe string, r Request, env []string) ([]string, error) {
	global, err := GlobalArgs(ctx, gitExe, r.Dirs, env)
	if err != nil {
		return nil, err
	}
	argv := dirArgs(r.Dirs)
	argv = append(argv, global...)
	argv = append(argv, r.Sub)
	argv = append(argv, forcedArgs(r.Sub)...)
	return append(argv, r.Args...), nil
}

// Run은 r을 실행하고 git의 종료 코드를 돌려준다. stdin은 넘기지 않는다.
// 실행 전 오류(설정 읽기 실패 등)는 err로 돌려준다.
func Run(ctx context.Context, gitExe string, r Request, stdout, stderr io.Writer) (int, error) {
	env := Env(os.Environ())
	argv, err := Argv(ctx, gitExe, r, env)
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, gitExe, argv...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return 0, fmt.Errorf("git 실행 실패: %w", err)
	}
	return 0, nil
}
