package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nowgnas/steward/internal/config"
	"github.com/nowgnas/steward/internal/state"
)

// ErrTaskResource는 작업별 리소스가 승인 범위 밖이거나 쓸 수 없는 경로라는 뜻이다.
var ErrTaskResource = errors.New("작업 리소스를 받을 수 없습니다")

// SupportsTaskResources는 cli 워커에 작업별 리소스를 붙일 수 있는지다. claude는 읽기(--allowedTools의 Read 규칙)와
// 쓰기(--add-dir), codex는 쓰기(--add-dir)를 붙인다(codex 샌드박스는 읽기를 막지 않는 것으로 보고 따로 열지 않음).
// cursor·agy는 범위를 좁혀 열 방법을 확인하지 못해 받지 않는다.
func SupportsTaskResources(cli string) bool {
	return cli == config.CLIClaude || cli == config.CLICodex
}

// ResolveTaskResource는 작업 하나에 줄 worktree 밖 경로를 확인해 기록할 값으로 돌려준다.
//   - 읽기: 등록된 프로젝트 루트 아래의 있는 파일·폴더
//   - 쓰기: 등록된 프로젝트의 taskWritePaths 아래의 있는 폴더
//
// 경로는 절대 경로나 ~/ 경로만 받고(.. 없음), 심볼릭 링크를 푼 실제 경로로 판단한다. 이 작업의 worktree 안이거나,
// 쓰기가 이 작업 저장소(repoRoot) 안이면 받지 않는다(그 저장소 변경은 worktree에서 함).
// claude 규칙에 그대로 넣으므로 공백·쉼표·괄호가 든 경로는 받지 않는다.
func ResolveTaskResource(cfg config.Config, access, p, worktree, repoRoot string) (state.TaskResource, error) {
	bad := func(format string, args ...any) (state.TaskResource, error) {
		return state.TaskResource{}, fmt.Errorf("%w(%s %s): %s", ErrTaskResource, access, p, fmt.Sprintf(format, args...))
	}
	if access != AccessRead && access != AccessWrite {
		return bad("접근 종류는 read 또는 write입니다")
	}
	if p == "" || hasDotDot(p) {
		return bad("빈 경로나 ..가 든 경로는 받지 않습니다")
	}
	abs, err := config.ExpandHome(p)
	if err != nil {
		return bad("%v", err)
	}
	if !filepath.IsAbs(abs) {
		return bad("절대 경로나 ~/로 시작하는 경로여야 합니다")
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return bad("있는 경로여야 합니다: %v", err)
	}
	// claude 권한 규칙에 그대로 들어가므로 구분자(공백·쉼표·괄호)와 glob·이스케이프 문자는 받지 않는다
	// (규칙의 이스케이프 방법을 확인하지 못함. *·?·[ 등은 규칙을 넓힐 수 있음).
	if strings.ContainsAny(abs+resolved, " \t\n\r,()*?[]{}\\\x00") {
		return bad("공백·쉼표·괄호·glob 문자(*?[]{})·역슬래시가 든 경로는 받지 않습니다(CLI 허용 규칙에 그대로 들어감)")
	}
	if worktree != "" && within(resolve(worktree), resolved) {
		return bad("이미 이 작업의 worktree 안입니다")
	}
	st, err := os.Stat(resolved)
	if err != nil {
		return bad("%v", err)
	}
	for _, proj := range cfg.Projects {
		root := resolve(proj.Path)
		if !within(root, resolved) {
			continue
		}
		if access == AccessRead {
			return state.TaskResource{Access: access, Path: resolved, Project: proj.ID}, nil
		}
		if !st.IsDir() {
			return bad("쓰기는 폴더만 받습니다")
		}
		if repoRoot != "" && within(resolve(repoRoot), resolved) {
			return bad("이 작업의 저장소 안입니다. 저장소 변경은 worktree에서 하세요")
		}
		linked := false
		for _, rel := range proj.TaskWritePaths {
			// 승인 폴더는 링크를 풀지 않은 "루트+상대 경로" 그대로여야 한다. 그 경로 안에 링크가 있으면
			// (예: generated → .git) 푼 경로가 승인하지 않은 곳이 되므로 받지 않는다.
			want := filepath.Join(root, filepath.FromSlash(rel))
			if real := resolve(want); real != want {
				// 요청 경로가 이 링크 승인 폴더(또는 그 대상)에 걸릴 때만 링크를 사유로 든다.
				if within(want, resolved) || within(real, resolved) {
					linked = true
				}
				continue
			}
			if within(want, resolved) {
				return state.TaskResource{Access: access, Path: resolved, Project: proj.ID}, nil
			}
		}
		if linked {
			return bad("프로젝트 %s의 taskWritePaths 폴더가 심볼릭 링크를 거쳐 승인한 경로와 다른 곳을 가리킵니다", proj.ID)
		}
		return bad("프로젝트 %s의 taskWritePaths 밖입니다(사용자가 설정에 쓰기 범위를 적어야 함)", proj.ID)
	}
	return bad("등록된 프로젝트(설정 projects) 밖입니다")
}

// TaskResourceArgs는 워커 기록의 리소스를 지금 설정으로 다시 확인해 CLI에 붙일 값으로 나눈다.
// readRules는 claude --allowedTools에 더할 Read 규칙, writeDirs는 --add-dir로 붙일 폴더다. 지금 승인 범위 밖이거나
// 이 CLI가 지원하지 않는 항목은 붙이지 않고 경고로 돌려준다(권한을 넓히는 쪽으로 실패하지 않음).
func TaskResourceArgs(cfg config.Config, cli string, w state.Worker) (readRules, writeDirs, warnings []string) {
	for _, r := range w.Resources {
		if !SupportsTaskResources(cli) {
			warnings = append(warnings, fmt.Sprintf("%s 워커에는 작업 리소스를 붙이지 않습니다: %s %s", cli, r.Access, r.Path))
			continue
		}
		got, err := ResolveTaskResource(cfg, r.Access, r.Path, w.Worktree, w.RepoRoot)
		if err != nil {
			warnings = append(warnings, err.Error()+" (이번 실행에서 뺌)")
			continue
		}
		switch {
		case got.Access == AccessWrite:
			writeDirs = append(writeDirs, got.Path)
		case cli == config.CLIClaude:
			readRules = append(readRules, ReadRule(got.Path))
		}
	}
	return readRules, writeDirs, warnings
}

// ReadRule은 claude 권한 규칙으로 쓴 읽기 허용이다. 절대 경로는 //로 시작하고, 폴더면 아래 전체(/**)다.
func ReadRule(p string) string {
	rule := "/" + filepath.ToSlash(p)
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		rule = strings.TrimSuffix(rule, "/") + "/**"
	}
	return "Read(" + rule + ")"
}

// ProjectForRepo는 저장소 루트와 같은 경로로 등록된 프로젝트 id를 돌려준다(없으면 빈 값).
func ProjectForRepo(cfg config.Config, repoRoot string) string {
	r := resolve(repoRoot)
	for _, p := range cfg.Projects {
		if resolve(p.Path) == r {
			return p.ID
		}
	}
	return ""
}
