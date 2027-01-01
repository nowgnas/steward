package hook

import "strings"

// denialKinds는 Bash 차단 이벤트의 Kind에 그대로 남겨도 되는 명령 이름이다. 차단 기록에는 명령 원문·인자·경로를
// 남기지 않으므로, 어떤 종류의 명령이 막혔는지(예: 관리 세션이 테스트를 직접 돌리려 함)만 알 수 있게 흔한 개발
// 명령 이름만 고정 목록으로 받고 나머지는 "other"로 적는다(#101).
var denialKinds = map[string]bool{
	"go": true, "gofmt": true, "make": true, "npm": true, "npx": true, "node": true, "pnpm": true, "yarn": true,
	"python": true, "python3": true, "pip": true, "pip3": true, "pytest": true, "cargo": true, "rustc": true,
	"java": true, "mvn": true, "gradle": true, "dotnet": true,
	"rm": true, "mv": true, "cp": true, "mkdir": true, "touch": true, "chmod": true, "ln": true, "tee": true,
	"sed": true, "awk": true, "sort": true, "uniq": true, "diff": true, "jq": true, "tar": true,
	"find": true, "rg": true, "fd": true, "cd": true, "export": true, "env": true, "test": true, "sleep": true, "kill": true,
	"curl": true, "wget": true, "ssh": true, "scp": true,
	"git": true, "gh": true, "steward": true, "claude": true, "codex": true, "forge": true, "open": true, "code": true,
}

// denialKind는 막힌 Bash 명령의 종류를 고정된 값 하나로 돌려준다. 명령 원문은 돌려주지 않는다.
//   - 치환·여러 줄 등으로 조각을 나누기 전에 막히면 "syntax"
//   - 막힌 조각의 명령이 셸·간접 실행 명령이면 "indirect", 경로로 부르면 "path"
//   - denialKinds에 있는 이름이면 그 이름, 아니면 "other"
//
// 조각 앞의 환경 변수 대입(`CI=1 go test`)은 건너뛰고 그 뒤 명령으로 분류한다(값은 남기지 않음). `cd <폴더> && go test`·
// `export X=1 && go test`처럼 앞 조각이 cd·export·대입뿐이면 뒤에 막힌 조각의 종류를 쓰고, 그런 조각이 없을 때만
// cd·export(대입만 있으면 "assign")를 남긴다. 모든 조각이 허용되면(판정 밖에서 막힌 경우) 빈 문자열이다.
func (p bashPolicy) denialKind(command string) string {
	if strings.TrimSpace(command) == "" || strings.ContainsAny(command, "\n\r\x00`") ||
		strings.Contains(command, "$(") || strings.Contains(command, "<(") || strings.Contains(command, ">(") {
		return "syntax"
	}
	segments, err := splitCommand(command)
	if err != nil {
		return "syntax"
	}
	fallback := ""
	for _, words := range segments {
		if p.allowSegment(words) {
			continue
		}
		kind := segmentKind(words)
		if kind == "cd" || kind == "export" || kind == "assign" {
			if fallback == "" {
				fallback = kind
			}
			continue
		}
		return kind
	}
	return fallback
}

// segmentKind는 막힌 조각 하나의 종류다. 앞의 환경 변수 대입은 건너뛴다.
func segmentKind(words []string) string {
	i := 0
	for i < len(words) && isAssignment(words[i]) {
		i++
	}
	if len(words) == 0 {
		return "syntax"
	}
	if i == len(words) {
		return "assign"
	}
	cmd := words[i]
	switch {
	case indirectCommands[cmd]:
		return "indirect"
	case strings.ContainsAny(cmd, "/\\"):
		return "path"
	case denialKinds[cmd]:
		return cmd
	default:
		return "other"
	}
}

// isAssignment는 w가 셸 변수 대입(NAME=값) 모양인지 본다.
func isAssignment(w string) bool {
	name, _, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return false
	}
	for i, c := range name {
		if c != '_' && (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (i == 0 || c < '0' || c > '9') {
			return false
		}
	}
	return true
}
