// Package worktree는 steward 워커용 git worktree의 생성·조회·정리를 맡는다.
// 정리는 삭제하지 않는 쪽으로 판단하며 `git worktree remove`(--force 없음)와
// `git branch -d`(-D 아님)만 쓴다.
package worktree

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/nowgnas/steward/internal/safegit"
	"github.com/nowgnas/steward/internal/state"
)

// ErrNotRepo는 경로가 git 저장소 밖인 경우다.
var ErrNotRepo = errors.New("git 저장소가 아닙니다")

// BranchPrefix는 steward가 만드는 브랜치의 접두어다.
const BranchPrefix = "steward/"

// ErrInvalidSlug는 slug 규칙 위반이다(사용법 오류).
var ErrInvalidSlug = errors.New("slug는 소문자·숫자·하이픈만, 하이픈으로 시작하지 않고 63자 이하여야 합니다")

var slugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ValidSlug는 slug 규칙을 확인한다.
func ValidSlug(slug string) bool { return slugPattern.MatchString(slug) }

// Options는 모든 wt 명령의 공통 입력이다.
type Options struct {
	Repo        string // 저장소 안의 아무 경로. 비면 현재 디렉토리
	BaseFrom    string // remote(기본) 또는 local
	Base        string // 기본 브랜치. 비면 자동 판별
	WorktreeDir string // worktree 상위 폴더. 비면 ../<repo>-wt
	StateDir    string
	// Disposable은 wt clean이 다시 만들 수 있는 ignored 항목으로 볼 이름 패턴이다(설정 wtCleanDisposable, 기본 목록에 더함).
	Disposable []string
	// Project는 만든 worktree 기록에 남길 설정 projects id다(비면 남기지 않음).
	Project string
	Now     func() time.Time
}

// Manager는 한 저장소의 worktree를 다룬다.
type Manager struct {
	mainRoot string // 메인 worktree 경로(심볼릭 링크 해제)
	base     string
	baseFrom string
	baseRefs []string // 머지 판단에 쓰는 ref: <base>, origin/<base>(있으면)
	wtDir    string
	store    *state.Store
	stateDir string
	// disposable은 설정으로 더한 다시 만들 수 있는 ignored 항목 이름 패턴이다.
	disposable []string
	project    string
	now        func() time.Time
}

// Open은 저장소를 찾고 기본 브랜치를 판별한다.
func Open(ctx context.Context, opts Options) (*Manager, error) {
	repo := opts.Repo
	if repo == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		repo = wd
	}
	mainRoot, err := mainWorktreeRoot(ctx, repo)
	if err != nil {
		return nil, err
	}
	if opts.BaseFrom == "" {
		opts.BaseFrom = "remote"
	}
	if opts.BaseFrom != "remote" && opts.BaseFrom != "local" {
		return nil, fmt.Errorf("base-from은 remote 또는 local이어야 합니다: %q", opts.BaseFrom)
	}
	m := &Manager{mainRoot: mainRoot, now: opts.Now, baseFrom: opts.BaseFrom}
	if m.now == nil {
		m.now = time.Now
	}
	if opts.StateDir != "" {
		m.store = state.Open(opts.StateDir)
		m.stateDir = opts.StateDir
	}
	m.disposable = opts.Disposable
	m.project = opts.Project
	m.wtDir = opts.WorktreeDir
	if m.wtDir == "" {
		m.wtDir = filepath.Join(filepath.Dir(mainRoot), filepath.Base(mainRoot)+"-wt")
	}

	base, err := m.detectBase(ctx, opts.Base)
	if err != nil {
		return nil, err
	}
	m.base = base
	for _, ref := range []string{"refs/heads/" + base, "refs/remotes/origin/" + base} {
		if m.refExists(ctx, ref) {
			m.baseRefs = append(m.baseRefs, ref)
		}
	}
	return m, nil
}

// MainRoot는 메인 worktree 경로다.
func (m *Manager) MainRoot() string { return m.mainRoot }

// SetProject는 Create가 worktree 기록에 남길 설정 projects id를 정한다(Open 뒤 저장소 루트로 찾은 값).
func (m *Manager) SetProject(id string) { m.project = id }

// Base는 판별된 기본 브랜치 이름이다.
func (m *Manager) Base() string { return m.base }

// BaseFrom은 worktree 생성 기준 모드다.
func (m *Manager) BaseFrom() string { return m.baseFrom }

// mainWorktreeRoot는 `git rev-parse --git-common-dir`로 메인 저장소를 찾는다.
// 다른 worktree 안에서 실행해도 같은 메인 저장소를 가리킨다.
func mainWorktreeRoot(ctx context.Context, repo string) (string, error) {
	out, err := git(ctx, repo, "rev-parse", "--git-common-dir")
	if err != nil {
		// 저장소 밖일 때만 ErrNotRepo다. git 미설치·권한·safe.directory 같은 오류는 그대로 돌려준다
		// (상태 뷰가 "저장소 밖"으로 숨기지 않게). git은 LC_ALL=C로 실행하므로 영문 메시지로 가린다.
		if strings.Contains(err.Error(), "not a git repository") {
			return "", fmt.Errorf("%w(%s): %v", ErrNotRepo, repo, err)
		}
		return "", fmt.Errorf("could not inspect git repo (%s): %w", repo, err)
	}
	common := out
	if !filepath.IsAbs(common) {
		common = filepath.Join(repo, common)
	}
	common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return "", err
	}
	if filepath.Base(common) != ".git" {
		return "", fmt.Errorf("bare repos and separate git dirs are not supported: %s", common)
	}
	return filepath.Dir(common), nil
}

// detectBase는 --base → origin/HEAD → main → master 순서로 기본 브랜치를 정한다.
func (m *Manager) detectBase(ctx context.Context, explicit string) (string, error) {
	if explicit != "" {
		if !m.branchExists(ctx, explicit) {
			return "", fmt.Errorf("base branch %q not found (neither local nor origin)", explicit)
		}
		return explicit, nil
	}
	if out, err := git(ctx, m.mainRoot, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if b, ok := strings.CutPrefix(out, "origin/"); ok && b != "" && m.branchExists(ctx, b) {
			return b, nil
		}
	}
	for _, b := range []string{"main", "master"} {
		if m.branchExists(ctx, b) {
			return b, nil
		}
	}
	return "", errors.New("could not find the base branch; pass --base")
}

func (m *Manager) branchExists(ctx context.Context, b string) bool {
	return m.refExists(ctx, "refs/heads/"+b) || m.refExists(ctx, "refs/remotes/origin/"+b)
}

func (m *Manager) refExists(ctx context.Context, ref string) bool {
	_, err := git(ctx, m.mainRoot, "show-ref", "--verify", "--quiet", ref)
	return err == nil
}

func (m *Manager) resolveCommit(ctx context.Context, ref string) (string, error) {
	return git(ctx, m.mainRoot, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
}

// CreateResult는 `wt create` 결과다.
type CreateResult struct {
	BaseRef    string   `json:"baseRef"`
	Fetched    bool     `json:"fetched"`
	Slug       string   `json:"slug"`
	Branch     string   `json:"branch"`
	Path       string   `json:"path"`
	Base       string   `json:"base"`
	BaseCommit string   `json:"baseCommit"`
	Warnings   []string `json:"warnings,omitempty"`
}

// ErrInvalidBranch는 브랜치 이름이 git 규칙에 맞지 않는 경우다(사용법 오류).
var ErrInvalidBranch = errors.New("올바른 브랜치 이름이 아닙니다")

// DefaultBranch는 slug의 기본 브랜치 이름(`steward/<slug>`)이다.
func DefaultBranch(slug string) string { return BranchPrefix + slug }

// Create는 `<wtDir>/<slug>`에 branch 브랜치로 worktree를 만들고 base 커밋을 기록한다.
// branch가 빈 문자열이면 `steward/<slug>`를 쓴다.
func (m *Manager) Create(ctx context.Context, slug, branch string) (CreateResult, error) {
	if !ValidSlug(slug) {
		return CreateResult{}, fmt.Errorf("%w: %q", ErrInvalidSlug, slug)
	}
	explicit := branch != ""
	if !explicit {
		branch = DefaultBranch(slug)
	} else if err := checkBranchName(ctx, m.mainRoot, branch); err != nil {
		return CreateResult{}, err
	}
	if m.refExists(ctx, "refs/heads/"+branch) {
		return CreateResult{}, fmt.Errorf("브랜치 %s가 이미 있습니다", branch)
	}
	// 직접 준 이름(기본값과 같은 이름이라도)이 origin에만 있으면 base 커밋에서 같은 이름의 브랜치를 새로 만들어
	// 원격과 갈라진다. 이어서 작업하려던 것인지 알 수 없으므로 만들지 않는다. 원격 추적 ref가 낡았을 수 있어
	// 있는 경우만 잡는다. branch를 비워 기본 이름을 쓰는 호출은 기존 동작을 그대로 둔다.
	if explicit && m.refExists(ctx, "refs/remotes/origin/"+branch) {
		return CreateResult{}, fmt.Errorf("브랜치 %s가 origin에 이미 있습니다. 새 브랜치로 만들면 원격과 갈라지므로 다른 이름을 주세요", branch)
	}
	path := filepath.Join(m.wtDir, slug)
	if _, err := os.Lstat(path); err == nil {
		return CreateResult{}, fmt.Errorf("worktree 위치가 이미 있습니다: %s", path)
	}

	// 상태 파일을 쓸 수 없으면 git worktree를 만들기 전에 멈춘다. 그렇지 않으면 기록 없는
	// worktree·브랜치가 남고 같은 slug로 다시 만들 수도 없다. 손상된 파일은 여기서 옮겨지므로
	// 같은 명령을 다시 실행하면 빈 기록에서 시작한다.
	if m.store != nil {
		if err := m.store.CheckWorktrees(); err != nil {
			return CreateResult{}, fmt.Errorf("상태 파일을 확인할 수 없어 worktree를 만들지 않았습니다: %w", err)
		}
	}

	baseRef, fetched, warnings := m.creationBase(ctx)
	baseCommit, err := m.resolveCommit(ctx, baseRef)
	if err != nil {
		return CreateResult{}, fmt.Errorf("기본 브랜치 커밋을 찾을 수 없습니다(%s): %w", baseRef, err)
	}
	if err := os.MkdirAll(m.wtDir, 0o755); err != nil {
		return CreateResult{}, err
	}
	// 시작점을 SHA로 주어 기록한 base 커밋과 실제 분기점이 항상 같게 한다.
	if _, err := git(ctx, m.mainRoot, "worktree", "add", path, "-b", branch, baseCommit); err != nil {
		return CreateResult{}, fmt.Errorf("worktree 생성 실패: %w", err)
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	res := CreateResult{Slug: slug, Branch: branch, Path: path, Base: m.base, BaseRef: displayRef(baseRef), BaseCommit: baseCommit, Fetched: fetched, Warnings: warnings}
	if m.baseFrom == "local" {
		if w := m.staleBaseWarning(ctx, baseRef, baseCommit); w != "" {
			res.Warnings = append(res.Warnings, w)
		}
	}
	if m.store != nil {
		err := m.store.PutWorktree(state.Worktree{
			Slug: slug, Branch: branch, Path: path, RepoRoot: m.mainRoot,
			Base: m.base, BaseRef: res.BaseRef, BaseCommit: baseCommit, CreatedAt: m.now().UTC(), Project: m.project,
		})
		if err != nil {
			return res, fmt.Errorf("worktree는 만들었지만 상태 기록에 실패했습니다: %w", err)
		}
		if err := m.store.TouchRepo(m.mainRoot, m.now().UTC()); err != nil {
			res.Warnings = append(res.Warnings, "최근 저장소 기록에 실패했습니다(steward repos 후보에서 빠질 수 있음): "+err.Error())
		}
	}
	return res, nil
}

// checkBranchName은 사용자가 준 브랜치 이름을 `git check-ref-format --branch`로 확인한다.
// 옵션으로 읽히지 않게 하이픈으로 시작하거나 앞뒤 공백이 있는 이름은 먼저 거부한다.
// `@{-1}` 같은 확장 문법은 git이 다른 브랜치 이름으로 바꾸므로, 만들 브랜치와 기록할 이름이 어긋나지 않게
// `@{`가 들어간 이름과 check-ref-format 결과가 입력과 다른 이름은 모두 거부한다.
// git은 받아 주지만 헷갈리는 이름도 거부한다: `@`는 rev 해석에서 HEAD와 겹치고, `refs/`로 시작하면
// `refs/heads/refs/...` 브랜치가 생겨 전체 ref 이름과 혼동된다.
func checkBranchName(ctx context.Context, dir, branch string) error {
	if strings.HasPrefix(branch, "-") || strings.TrimSpace(branch) != branch || strings.Contains(branch, "@{") ||
		branch == "@" || strings.HasPrefix(branch, "refs/") {
		return fmt.Errorf("%w: %q", ErrInvalidBranch, branch)
	}
	out, err := git(ctx, dir, "check-ref-format", "--branch", branch)
	if err != nil || out != branch {
		return fmt.Errorf("%w: %q", ErrInvalidBranch, branch)
	}
	return nil
}

// creationBase는 메인 저장소에서만 fetch하고 실패하면 마지막 원격 ref 또는 로컬을 쓴다.
func (m *Manager) creationBase(ctx context.Context) (string, bool, []string) {
	local := m.baseRefs[0]
	remote := "refs/remotes/origin/" + m.base
	if m.baseFrom == "local" {
		return m.baseRefs[0], false, nil
	}
	remotes, err := git(ctx, m.mainRoot, "remote")
	if err != nil {
		return m.baseRefs[0], false, []string{"origin 확인 실패: " + err.Error()}
	}
	hasOrigin := false
	for _, name := range strings.Fields(remotes) {
		if name == "origin" {
			hasOrigin = true
		}
	}
	if !hasOrigin {
		return local, false, nil
	}

	fetchCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err = git(fetchCtx, m.mainRoot, "fetch", "--no-tags", "--no-recurse-submodules", "origin", "+refs/heads/"+m.base+":"+remote)
	if err == nil {
		return remote, true, nil
	}
	reason := err.Error()
	if fetchCtx.Err() != nil {
		reason = fetchCtx.Err().Error() + ": " + reason
	}
	fallback := local
	if m.refExists(ctx, remote) {
		fallback = remote
	}
	return fallback, false, []string{fmt.Sprintf("origin/%s fetch 실패: %s; %s 기준을 사용합니다", m.base, reason, displayRef(fallback))}
}

func displayRef(ref string) string {
	return strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/")
}

// staleBaseWarning은 로컬 기본 브랜치가 마지막으로 받은 origin보다 뒤처졌으면 경고 문장을 돌려준다.
// 자동 fetch·갱신은 하지 않는다(사람이 판단).
func (m *Manager) staleBaseWarning(ctx context.Context, baseRef, baseCommit string) string {
	originRef := "refs/remotes/origin/" + m.base
	if baseRef == originRef || !m.refExists(ctx, originRef) {
		return ""
	}
	origin, err := m.resolveCommit(ctx, originRef)
	if err != nil || origin == baseCommit {
		return ""
	}
	n, err := git(ctx, m.mainRoot, "rev-list", "--count", baseCommit+".."+origin)
	if err != nil || n == "0" {
		return ""
	}
	return fmt.Sprintf("로컬 %s가 origin/%s보다 %s커밋 뒤처진 기준에서 만들었습니다(자동 fetch 없음). 최신 기준이 필요하면 기본 브랜치를 갱신한 뒤 다시 만드세요", m.base, m.base, n)
}

// Info는 worktree 하나의 상태다.
type Info struct {
	Path       string   `json:"path"`
	Branch     string   `json:"branch,omitempty"`
	Head       string   `json:"head,omitempty"`
	Main       bool     `json:"main"`
	Detached   bool     `json:"detached,omitempty"`
	Steward    bool     `json:"steward"`
	Merged     bool     `json:"merged"`
	MergedInto []string `json:"mergedInto,omitempty"`
	Fresh      bool     `json:"fresh"` // 생성 후 커밋이 없는 새 worktree(머지된 것처럼 보이지만 정리 대상 아님)
	Dirty      bool     `json:"dirty"`
	Ignored    int      `json:"ignored"` // .gitignore 대상 항목 수(폴더 전체가 ignored면 하나로, -1: 확인 실패). git worktree remove는 이 파일도 지운다
	// IgnoredEntries는 ignored 항목과 분류(disposable·artifact·sensitive)다. 파일 내용은 읽지 않는다.
	IgnoredEntries []IgnoredEntry `json:"ignoredEntries,omitempty"`
	Locked         bool           `json:"locked"`
	LockReason     string         `json:"lockReason,omitempty"`
	Prunable       bool           `json:"prunable"`
	Missing        bool           `json:"missing"`
	Orphan         bool           `json:"orphan"`
	// Submodule은 체크아웃된 서브모듈 등 steward가 안전하게 확인하지 못한 서브모듈 상태다(있으면 Dirty로 본다).
	Submodule string `json:"submodule,omitempty"`
	Error     string `json:"error,omitempty"`

	scan    ignoredScan
	scanErr error
}

// ListResult는 `wt list` 결과다.
type ListResult struct {
	Repo      string `json:"repo"`
	Base      string `json:"base"`
	Worktrees []Info `json:"worktrees"`
}

// List는 `git worktree list --porcelain`과 각 worktree의 상태를 모은다.
// 머지 판단에 원격을 새로 받지 않는다(자동 fetch 없음).
func (m *Manager) List(ctx context.Context) (ListResult, error) {
	out, err := git(ctx, m.mainRoot, "worktree", "list", "--porcelain")
	if err != nil {
		return ListResult{}, err
	}
	infos := parsePorcelain(out)
	for i := range infos {
		m.inspect(ctx, &infos[i], i == 0)
	}
	return ListResult{Repo: m.mainRoot, Base: m.base, Worktrees: infos}, nil
}

func parsePorcelain(out string) []Info {
	var infos []Info
	var cur *Info
	for _, line := range strings.Split(out, "\n") {
		key, val, _ := strings.Cut(line, " ")
		switch key {
		case "worktree":
			infos = append(infos, Info{Path: val})
			cur = &infos[len(infos)-1]
		case "HEAD":
			if cur != nil {
				cur.Head = val
			}
		case "branch":
			if cur != nil {
				cur.Branch = strings.TrimPrefix(val, "refs/heads/")
			}
		case "detached":
			if cur != nil {
				cur.Detached = true
			}
		case "locked":
			if cur != nil {
				cur.Locked = true
				cur.LockReason = val
			}
		case "prunable":
			if cur != nil {
				cur.Prunable = true
			}
		}
	}
	return infos
}

func (m *Manager) inspect(ctx context.Context, w *Info, first bool) {
	if real, err := filepath.EvalSymlinks(w.Path); err == nil {
		w.Path = real
	}
	w.Main = first || w.Path == m.mainRoot
	w.Steward = strings.HasPrefix(w.Branch, BranchPrefix)
	if _, err := os.Stat(w.Path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.Missing = true
		} else {
			w.Error = "path check failed: " + err.Error()
		}
	}
	w.Orphan = w.Prunable || w.Missing

	if !w.Orphan {
		out, err := gitStatus(ctx, w.Path, "--porcelain", "--untracked-files=all")
		if err != nil {
			// 상태를 알 수 없으면 변경이 있는 것으로 보고 지우지 않는다.
			w.Dirty = true
			w.Error = "change check failed: " + err.Error()
		} else {
			w.Dirty = out != ""
		}
		if w.Error == "" {
			// gitStatus는 서브모듈을 보지 않으므로 자식 git 없이 따로 판단한다.
			if note, err := submoduleState(ctx, w.Path); err != nil {
				w.Dirty = true
				w.Error = "submodule check failed: " + err.Error()
			} else if note != "" {
				w.Dirty = true
				w.Submodule = note
			}
		}
	}
	defer func() {
		if w.Orphan || w.Dirty || w.Error != "" {
			return
		}
		// 산출물 폴더를 훑는 것(이름·크기)은 정리 후보(머지된 steward/ worktree)만 한다. status가 자주 부르므로.
		w.scan, w.scanErr = m.scanIgnored(ctx, w.Path, w.Merged && w.Steward && !w.Main)
		w.Ignored = len(w.scan.entries)
		w.IgnoredEntries = w.scan.entries
		if w.scanErr != nil {
			w.Ignored = -1
		}
	}()
	if w.Main || w.Head == "" {
		return
	}
	for _, ref := range m.baseRefs {
		if m.isAncestor(ctx, w.Head, ref) {
			w.MergedInto = append(w.MergedInto, strings.TrimPrefix(strings.TrimPrefix(ref, "refs/heads/"), "refs/remotes/"))
		}
	}
	w.Merged = len(w.MergedInto) > 0
	if w.Merged && !w.Orphan {
		w.Fresh, _, _ = m.isFresh(ctx, *w)
	}
}

func (m *Manager) isAncestor(ctx context.Context, commit, ref string) bool {
	_, err := git(ctx, m.mainRoot, "merge-base", "--is-ancestor", commit, ref)
	return err == nil
}

// 정리 동작.
const (
	ActionRemove = "remove"
	ActionPrune  = "prune"
	ActionSkip   = "skip"
)

// CleanItem은 worktree 하나의 정리 판단이다.
type CleanItem struct {
	ReasonCode string `json:"-"`
	EventDone  bool   `json:"-"`
	Path       string `json:"path"`
	Branch     string `json:"branch,omitempty"`
	Head       string `json:"head,omitempty"`
	Action     string `json:"action"`
	Reason     string `json:"reason"`
	Done       bool   `json:"done"`
	Error      string `json:"error,omitempty"`
	// Ignored는 이 worktree의 ignored 항목과 분류다(삭제·보존·비밀 후보를 사람이 검토하도록 보인다).
	Ignored []IgnoredEntry `json:"ignored,omitempty"`
	// Kept는 --keep-artifacts로 산출물을 복사해 둔 폴더다(복사했을 때만).
	Kept string `json:"kept,omitempty"`
}

// CleanReport는 `wt clean` 결과다.
type CleanReport struct {
	Repo   string      `json:"repo"`
	Base   string      `json:"base"`
	Apply  bool        `json:"apply"`
	Items  []CleanItem `json:"items"`
	Failed int         `json:"failed"`
}

// CleanOptions는 `wt clean`의 선택 사항이다.
type CleanOptions struct {
	Apply bool
	// IncludeFresh면 커밋 없이 끝난 새 worktree(리포트만 만든 작업 등)도 정리한다.
	// 완료가 아닌 워커 기록에 묶인 worktree와 판단이 불확실한 경우는 그래도 건너뛴다.
	IncludeFresh bool
	// KeepArtifacts면 보존이 필요할 수 있는 ignored 산출물(보고서·로그 등)을 상태 폴더 artifacts/<slug>/<시각>/에
	// 복사한 뒤 지운다. 비밀 후보는 복사하지 않으므로 DiscardIgnored 없이는 그 worktree를 건너뛴다.
	KeepArtifacts bool
	// DiscardIgnored면 산출물·비밀 후보를 포함한 ignored 항목을 복사 없이 지운다(이전 동작).
	DiscardIgnored bool
}

// Clean은 정리 대상을 판단하고, apply가 참이면 실제로 지운다.
func (m *Manager) Clean(ctx context.Context, apply bool) (CleanReport, error) {
	return m.CleanWith(ctx, CleanOptions{Apply: apply})
}

// CleanWith는 Clean에 선택 사항을 더한 것이다.
func (m *Manager) CleanWith(ctx context.Context, opts CleanOptions) (CleanReport, error) {
	apply := opts.Apply
	list, err := m.List(ctx)
	if err != nil {
		return CleanReport{}, err
	}
	rep := CleanReport{Repo: m.mainRoot, Base: m.base, Apply: apply}
	foreignPrunable := false
	for _, w := range list.Worktrees {
		if w.Main {
			continue
		}
		if w.Prunable && !w.Steward && !w.Locked {
			foreignPrunable = true
		}
		item := CleanItem{Path: w.Path, Branch: w.Branch, Head: w.Head, Ignored: w.IgnoredEntries}
		item.Action, item.Reason, item.ReasonCode = m.decideReason(ctx, w, opts)
		rep.Items = append(rep.Items, item)
	}
	// git worktree prune은 저장소의 prunable 항목을 모두 정리한다. steward/가 아닌 고아가
	// 함께 지워지지 않도록, 그런 항목이 있으면 steward 고아의 prune도 하지 않는다.
	if foreignPrunable {
		for i := range rep.Items {
			if rep.Items[i].Action == ActionPrune {
				rep.Items[i].Action = ActionSkip
				rep.Items[i].Reason = "skipped: git worktree prune would also remove a non-steward orphan (clean that one manually, then rerun)"
			}
		}
	}
	if !apply {
		return rep, nil
	}

	pruned := false
	for i := range rep.Items {
		it := &rep.Items[i]
		switch it.Action {
		case ActionRemove:
			if err := m.remove(ctx, it, opts); err != nil {
				it.Error = err.Error()
				rep.Failed++
				continue
			}
			it.Done = true
			it.EventDone = true
		case ActionPrune:
			if !pruned {
				if _, err := git(ctx, m.mainRoot, "worktree", "prune"); err != nil {
					it.Error = err.Error()
					rep.Failed++
					continue
				}
				pruned = true
			}
		}
	}
	if pruned {
		// prune이 실제로 등록을 지웠는지 다시 확인한다.
		after, err := git(ctx, m.mainRoot, "worktree", "list", "--porcelain")
		remaining := map[string]bool{}
		if err == nil {
			for _, w := range parsePorcelain(after) {
				remaining[w.Path] = true
			}
		}
		for i := range rep.Items {
			it := &rep.Items[i]
			if it.Action != ActionPrune || it.Error != "" {
				continue
			}
			if err != nil || remaining[it.Path] {
				it.Error = "git worktree prune 후에도 등록이 남아 있음"
				rep.Failed++
				continue
			}
			it.Done = true
			it.EventDone = true
		}
	}
	return rep, nil
}

// decide는 삭제 조건을 하나라도 만족하지 못하면 skip과 사유를 돌려준다.
func (m *Manager) decide(ctx context.Context, w Info, includeFresh bool) (string, string) {
	action, reason, _ := m.decideReason(ctx, w, CleanOptions{IncludeFresh: includeFresh})
	return action, reason
}
func (m *Manager) decideReason(ctx context.Context, w Info, opts CleanOptions) (string, string, string) {
	includeFresh := opts.IncludeFresh
	if !w.Steward {
		if w.Orphan {
			return ActionSkip, "orphan worktree not on a steward/ branch (check and clean manually)", ""
		}
		return ActionSkip, "not a steward/ branch", ""
	}
	if w.Orphan {
		switch {
		case w.Locked:
			return ActionSkip, "orphan worktree is locked (git worktree unlock, then prune)", ""
		case !w.Prunable:
			return ActionSkip, "folder missing but git does not mark it prunable (check manually)", ""
		}
		return ActionPrune, "orphan worktree (folder missing or prunable): will git worktree prune", "prune"
	}
	switch {
	case w.Locked:
		return ActionSkip, "locked worktree", ""
	case w.Error != "":
		return ActionSkip, w.Error, ""
	case w.Submodule != "":
		return ActionSkip, "skipped: submodule changes are not checked (running git inside a submodule could execute its " +
			"filters): " + w.Submodule + " — check and remove manually", ""
	case w.Dirty:
		return ActionSkip, "uncommitted changes (including untracked files)", ""
	case !w.Merged:
		return ActionSkip, fmt.Sprintf("not merged into %s", m.base), ""
	}
	// 머지된 worktree라도 워커가 아직 쓰고 있으면 지우지 않는다(세션 cwd·브랜치 삭제 방지).
	if busy := m.activeWorker(w); busy != "" {
		return ActionSkip, busy, ""
	}
	freshReason := ""
	if fresh, why, certain := m.isFresh(ctx, w); fresh {
		if !includeFresh || !certain {
			return ActionSkip, why, ""
		}
		freshReason = why + " — cleaned via --include-fresh"
	}
	// git branch -d는 메인 worktree의 HEAD 기준으로 머지 여부를 본다. dry-run과 apply의
	// 결과가 같도록 판단 단계에서 같은 조건을 확인한다.
	if !m.isAncestor(ctx, w.Head, "HEAD") {
		return ActionSkip, "merged on origin but not in the main worktree HEAD, so git branch -d would refuse (update the local base branch, then rerun)", ""
	}
	reason := fmt.Sprintf("merged into %s (%s)", m.base, strings.Join(w.MergedInto, ", "))
	if freshReason != "" {
		reason = freshReason
	}
	// git worktree remove는 ignored 파일도 지운다. 보존이 필요할 수 있는 산출물·비밀 후보가 있으면 사람이
	// --keep-artifacts·--discard-ignored로 정할 때까지 지우지 않는다.
	note, skip := m.ignoredGate(strings.TrimPrefix(w.Branch, BranchPrefix), w.scan, w.scanErr, opts)
	if skip != "" {
		return ActionSkip, skip, ""
	}
	reason += note
	code := "merged"
	if freshReason != "" {
		code = "fresh"
	}
	return ActionRemove, reason, code
}

// activeWorker는 이 worktree를 쓰는 완료가 아닌 워커 기록이 있으면 그 설명을 돌려준다.
// 기록을 읽지 못하면 쓰는 중으로 본다(지우지 않는 쪽).
func (m *Manager) activeWorker(w Info) string {
	if m.store == nil {
		return ""
	}
	workers, err := m.store.ListWorkers()
	if err != nil {
		return "skipped: cannot read worker records: " + err.Error()
	}
	path := w.Path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	for _, rec := range workers {
		if rec.Status == "done" {
			continue
		}
		recPath := rec.Worktree
		if real, err := filepath.EvalSymlinks(recPath); err == nil {
			recPath = real
		}
		if (recPath != "" && recPath == path) || (rec.RepoRoot == m.mainRoot && rec.Branch == w.Branch) {
			// 머지 뒤 워커 기록을 done으로 바꾸지 않으면 계속 건너뛰므로 다음 행동을 함께 알린다.
			return fmt.Sprintf("skipped: worker %s is %s — if it has finished, mark it done with 'steward worker update %s --status done'",
				rec.Slug, rec.Status, rec.Slug)
		}
	}
	return ""
}

// isFresh는 아직 커밋이 하나도 없는 새 worktree인지 본다. 이런 브랜치는
// 기본 브랜치의 조상이라 머지된 것처럼 보이므로 기본으로는 지우지 않는다.
// certain은 생성 기록으로 확인했는지다(추정·판단 보류면 false: --include-fresh로도 지우지 않음).
func (m *Manager) isFresh(ctx context.Context, w Info) (fresh bool, why string, certain bool) {
	if m.store != nil {
		rec, ok, err := m.store.GetWorktree(m.mainRoot, w.Branch)
		if err != nil {
			return true, "undecided: cannot read state file: " + err.Error(), false
		}
		if ok {
			if rec.BaseCommit == w.Head {
				return true, "fresh worktree (no commits since creation)", true
			}
			return false, "", true
		}
	}
	// 기록이 없으면 언제 만든 worktree인지 모른다. HEAD가 기본 브랜치의 first-parent 직계
	// 커밋이면 오래된 base에서 만든 뒤 아직 커밋하지 않은 worktree일 수 있으므로 건너뛴다.
	// (머지 커밋을 거쳐 들어간 작업 브랜치 커밋은 first-parent 경로에 없다.)
	for _, ref := range m.baseRefs {
		onFirstParent, err := m.onFirstParent(ctx, w.Head, ref)
		if err != nil {
			return true, "undecided: cannot read base branch history: " + err.Error(), false
		}
		if onFirstParent {
			return true, "likely fresh worktree (no creation record; branch HEAD is on the base branch first-parent line)", false
		}
	}
	return false, "", true
}

func (m *Manager) onFirstParent(ctx context.Context, commit, ref string) (bool, error) {
	out, err := git(ctx, m.mainRoot, "rev-list", "--first-parent", ref)
	if err != nil {
		return false, err
	}
	for _, line := range strings.Split(out, "\n") {
		if line == commit {
			return true, nil
		}
	}
	return false, nil
}

func (m *Manager) remove(ctx context.Context, it *CleanItem, opts CleanOptions) error {
	// git branch -d는 메인 worktree의 HEAD 기준으로 머지 여부를 본다. 거부될 브랜치의
	// worktree만 먼저 지워지는 일이 없도록 삭제 전에 같은 조건을 확인한다.
	if !m.isAncestor(ctx, it.Head, "HEAD") {
		return errors.New("메인 worktree의 HEAD에 머지되지 않아 git branch -d가 거부합니다(로컬 기본 브랜치를 최신으로 맞춘 뒤 다시 실행)")
	}
	if err := recheckUnchanged(ctx, it); err != nil {
		return err
	}
	// 판단과 삭제 사이에 워커가 이 worktree를 쓰기 시작했을 수 있다.
	if busy := m.activeWorker(Info{Path: it.Path, Branch: it.Branch}); busy != "" {
		return errors.New(busy)
	}
	// 판단 이후 ignored 항목이 바뀌었을 수 있으므로 삭제 직전에 다시 보고 같은 기준으로 판단한다.
	slug := strings.TrimPrefix(it.Branch, BranchPrefix)
	scan, scanErr := m.scanIgnored(ctx, it.Path, true)
	if _, skip := m.ignoredGate(slug, scan, scanErr, opts); skip != "" {
		return errors.New("삭제 직전 다시 확인한 ignored 항목 때문에 지우지 않았습니다: " + skip)
	}
	it.Ignored = scan.entries
	if opts.KeepArtifacts && scanErr == nil && scan.count(IgnoredArtifact) > 0 {
		kept, err := m.keepArtifacts(it.Path, slug, scan)
		if err != nil {
			return err
		}
		if afterKeepHook != nil {
			afterKeepHook(it.Path)
		}
		// 복사하는 동안 산출물이 바뀌었으면(새 보고서 등) 복사본에 없는 파일이 지워질 수 있으므로 멈춘다.
		after, afterErr := m.scanIgnored(ctx, it.Path, true)
		if afterErr != nil || !sameScan(scan, after) {
			_ = os.RemoveAll(kept)
			return errors.New("산출물을 복사하는 동안 ignored 항목이 바뀌어 지우지 않았습니다(복사본도 지움, 다시 실행하세요)")
		}
		it.Kept = kept
	}
	// git worktree remove는 깨끗한지 보려고 worktree에서 `git status`를 띄운다. 명령줄 -c는 자식에게도
	// 전해지므로(GIT_CONFIG_PARAMETERS) 같은 safegit 설정으로 그 status의 filter·fsmonitor를 끈다.
	if _, err := safeGitAt(ctx, m.mainRoot, it.Path, "worktree", "remove", it.Path); err != nil {
		return fmt.Errorf("worktree 삭제 실패: %w", err)
	}
	it.EventDone = true // The worktree is gone even if branch/state cleanup fails.
	if _, err := git(ctx, m.mainRoot, "branch", "-d", it.Branch); err != nil {
		return fmt.Errorf("worktree는 지웠지만 브랜치 삭제 실패: %w", err)
	}
	if m.store != nil {
		if err := m.store.DeleteWorktree(m.mainRoot, it.Branch); err != nil {
			return fmt.Errorf("삭제했지만 상태 기록 정리 실패: %w", err)
		}
	}
	return nil
}

// recheckUnchanged는 판단 이후 worktree가 바뀌었는지(브랜치 전환, 새 커밋, 새 변경)
// 삭제 직전에 다시 확인한다. 판단과 삭제 사이에 워커가 작업한 내용을 지우지 않기 위해서다.
func recheckUnchanged(ctx context.Context, it *CleanItem) error {
	branch, err := git(ctx, it.Path, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return fmt.Errorf("삭제 직전 브랜치 확인 실패: %w", err)
	}
	if branch != it.Branch {
		return fmt.Errorf("판단 이후 브랜치가 바뀌어 삭제하지 않았습니다(%s → %s)", it.Branch, branch)
	}
	head, err := git(ctx, it.Path, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("삭제 직전 HEAD 확인 실패: %w", err)
	}
	if head != it.Head {
		return fmt.Errorf("판단 이후 새 커밋이 생겨 삭제하지 않았습니다(%s → %s)", it.Head, head)
	}
	status, err := gitStatus(ctx, it.Path, "--porcelain", "--untracked-files=all")
	if err != nil {
		return fmt.Errorf("삭제 직전 변경 사항 확인 실패: %w", err)
	}
	if status != "" {
		return errors.New("판단 이후 커밋하지 않은 변경이 생겨 삭제하지 않았습니다")
	}
	note, err := submoduleState(ctx, it.Path)
	if err != nil {
		return fmt.Errorf("삭제 직전 서브모듈 확인 실패: %w", err)
	}
	if note != "" {
		return fmt.Errorf("판단 이후 서브모듈 상태가 바뀌어 삭제하지 않았습니다(%s)", note)
	}
	return nil
}

// isolatedEnv는 부모 프로세스의 GIT_DIR 등이 -C 대상 저장소를 덮어쓰지 않도록 뺀 환경이다.
func isolatedEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch key {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "LC_ALL=C")
}

// git은 dir에서 git을 실행하고 앞뒤 공백을 뺀 stdout을 돌려준다.
func git(ctx context.Context, dir string, args ...string) (string, error) {
	return runGit(ctx, dir, isolatedEnv(), args...)
}

// gitStatus는 워커가 설정을 바꿀 수 있는 worktree에서 `git status`를 실행한다. steward 명령은 관리 세션에서도
// 실행되므로, 저장소 설정이 정한 외부 프로그램(core.fsmonitor, clean/process filter, 훅, 원격 helper 등)을
// steward git과 같은 방법(safegit)으로 끈다.
//
// 서브모듈은 보지 않는다(--ignore-submodules=all). 서브모듈을 보면 git이 서브모듈마다 자식 `git status`를
// 띄우는데, 그 자식은 서브모듈 자신의 설정·.gitattributes를 읽으므로 상위 저장소 설정만 덮는 safegit으로는
// 서브모듈의 filter를 막지 못한다. 서브모듈 상태는 submoduleState가 자식 git 없이 따로 판단한다.
//
// git은 열 수 없는 폴더(권한 없음 등)를 만나면 경고만 남기고 그 폴더를 결과에서 빼고 성공(0)으로 끝난다.
// 그러면 그 안의 변경·ignored 항목이 없는 것처럼 보이므로 이 경고는 UnreadableDirsError로 돌려준다.
func gitStatus(ctx context.Context, dir string, args ...string) (string, error) {
	out, stderr, err := safeGitAtCapture(ctx, dir, dir, append([]string{"status", "--ignore-submodules=all"}, args...)...)
	if err != nil {
		return "", err
	}
	if dirs := unreadableDirs(stderr); len(dirs) > 0 {
		return "", &UnreadableDirsError{Dirs: dirs}
	}
	return out, nil
}

// UnreadableDirsError는 git status가 열지 못해 건너뛴 폴더들이다(worktree 기준 상대 경로).
type UnreadableDirsError struct {
	Dirs []string
}

func (e *UnreadableDirsError) Error() string {
	// 폴더가 읽기만 되고(0400) 들어갈 수 없으면 git은 그 폴더가 아니라 자식 폴더를 지목하므로 상위 폴더도 보게 한다.
	return "cannot open directories " + listNames(e.Dirs) +
		" — check read and execute permission (chmod u+rx) on these paths and their parent folders, then rerun"
}

// unreadableDirs는 git status stderr에서 "warning: could not open directory '<경로>': <이유>" 줄의 경로를 모은다
// (isolatedEnv가 LC_ALL=C라 문구가 고정됨).
func unreadableDirs(stderr string) []string {
	const prefix = "warning: could not open directory '"
	var dirs []string
	for _, line := range strings.Split(stderr, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), prefix)
		if !ok {
			continue
		}
		if i := strings.LastIndex(rest, "': "); i >= 0 {
			rest = rest[:i]
		} else {
			rest = strings.TrimSuffix(rest, "'")
		}
		dirs = append(dirs, rest)
	}
	return dirs
}

// safeGitAt은 dir에서 safegit 환경·설정으로 git을 실행한다. 덮을 filter·diff 드라이버는 cfgDir에서 git이
// 읽는 설정(worktree별 설정 포함)에서 찾는다.
func safeGitAt(ctx context.Context, dir, cfgDir string, args ...string) (string, error) {
	out, _, err := safeGitAtCapture(ctx, dir, cfgDir, args...)
	return out, err
}

// safeGitAtCapture는 safeGitAt과 같되 성공했을 때의 stderr(경고)도 돌려준다.
func safeGitAtCapture(ctx context.Context, dir, cfgDir string, args ...string) (string, string, error) {
	env := safegit.Env(isolatedEnv())
	global, err := safegit.GlobalArgs(ctx, "git", []string{cfgDir}, env)
	if err != nil {
		return "", "", err
	}
	return runGitCapture(ctx, dir, env, append(global, args...)...)
}

// submoduleState는 worktree의 서브모듈(HEAD와 index의 gitlink 합집합)을 자식 git 없이 살펴, steward가 깨끗하다고 확인할 수
// 없는 서브모듈이 있으면 그 설명을 돌려준다(없으면 빈 문자열).
//
// 체크아웃된 서브모듈의 작업 트리가 깨끗한지는 서브모듈 안에서 git을 실행해야 정확히 알 수 있고, 그러면 워커가
// 둔 서브모듈 filter가 관리 쪽에서 실행될 수 있다. 그래서 체크아웃된 서브모듈은 HEAD가 기록과 같아도 확인할 수
// 없는 것으로 본다(보수적 판단). git worktree remove도 체크아웃된 서브모듈이 있으면 --force 없이는 거부한다.
// 체크아웃되지 않은 서브모듈(빈 폴더나 폴더 없음)은 지울 내용이 없으므로 기록된 커밋이 HEAD와 같으면 넘어간다.
func submoduleState(ctx context.Context, dir string) (string, error) {
	out, err := safeGitAt(ctx, dir, dir, "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	links := gitlinks(out)
	// HEAD의 gitlink도 함께 본다. `git rm --cached sub`처럼 index에서 지운 gitlink는 index만 보면 보이지 않고,
	// --ignore-submodules=all인 gitStatus도 그 삭제를 숨긴다.
	committed := map[string]string{}
	if _, err := safeGitAt(ctx, dir, dir, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); err == nil {
		tree, err := safeGitAt(ctx, dir, dir, "ls-tree", "-r", "-z", "--full-tree", "HEAD")
		if err != nil {
			return "", err
		}
		// ls-tree 형식: <mode> SP <type> SP <object> TAB <path>
		for _, entry := range strings.Split(tree, "\x00") {
			meta, path, ok := strings.Cut(entry, "\t")
			fields := strings.Fields(meta)
			if ok && len(fields) == 3 && fields[0] == "160000" {
				committed[path] = fields[2]
			}
		}
	} // HEAD가 없으면(unborn) 커밋된 gitlink도 없다.
	var notes []string
	staged := map[string]bool{}
	for _, l := range links {
		if staged[l.path] {
			continue // 충돌 중인 경로는 stage마다 나오므로 한 번만 적는다.
		}
		staged[l.path] = true
		if note := submoduleNote(filepath.Join(dir, filepath.FromSlash(l.path)), l, committed[l.path]); note != "" {
			notes = append(notes, note)
		}
	}
	for path := range committed {
		if !staged[path] {
			notes = append(notes, path+": submodule removed from the index (staged deletion or type change)")
		}
	}
	sort.Strings(notes)
	return strings.Join(notes, "; "), nil
}

type gitlink struct{ path, commit, stage string }

// gitlinks는 `git ls-files --stage -z` 출력에서 gitlink(모드 160000)만 고른다.
// 형식: <mode> SP <object> SP <stage> TAB <path>
func gitlinks(out string) []gitlink {
	var links []gitlink
	for _, entry := range strings.Split(out, "\x00") {
		meta, path, ok := strings.Cut(entry, "\t")
		fields := strings.Fields(meta)
		if ok && len(fields) == 3 && fields[0] == "160000" {
			links = append(links, gitlink{path: path, commit: fields[1], stage: fields[2]})
		}
	}
	return links
}

// submoduleNote는 서브모듈 하나를 파일만 읽어 판단한다. committed는 HEAD 커밋에 기록된 gitlink다(없으면 빈 값).
func submoduleNote(abs string, l gitlink, committed string) string {
	switch {
	case l.stage != "0":
		return l.path + ": unmerged submodule"
	case committed == "":
		return l.path + ": submodule added to the index (not in HEAD)"
	case l.commit != committed:
		return l.path + ": staged submodule commit differs from HEAD"
	}
	fi, err := os.Lstat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		return l.path + ": cannot read submodule folder: " + err.Error()
	}
	if !fi.IsDir() {
		return l.path + ": submodule path is not a folder"
	}
	empty, err := emptyDir(abs)
	if err != nil {
		return l.path + ": cannot read submodule folder: " + err.Error()
	}
	if empty {
		return "" // 체크아웃되지 않은 서브모듈
	}
	gitDir, err := submoduleGitDir(abs)
	if err != nil {
		return l.path + ": folder has files but no readable submodule git directory (" + err.Error() + ")"
	}
	head, err := readHead(gitDir)
	switch {
	case err != nil:
		return l.path + ": checked-out submodule; cannot read its HEAD (" + err.Error() + ")"
	case head != l.commit:
		return fmt.Sprintf("%s: checked-out submodule HEAD %s differs from recorded commit %s", l.path, short(head), short(l.commit))
	}
	return l.path + ": checked-out submodule (its working tree may have uncommitted changes)"
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

// submoduleGitDir은 서브모듈의 .git(폴더 또는 "gitdir: <경로>" 파일)이 가리키는 git 디렉터리를 찾는다.
func submoduleGitDir(abs string) (string, error) {
	dotGit := filepath.Join(abs, ".git")
	fi, err := os.Lstat(dotGit)
	if err != nil {
		return "", err
	}
	if fi.IsDir() {
		return dotGit, nil
	}
	if !fi.Mode().IsRegular() {
		return "", errors.New(".git is neither a folder nor a file")
	}
	data, err := readSmall(dotGit)
	if err != nil {
		return "", err
	}
	target, ok := strings.CutPrefix(strings.TrimSpace(data), "gitdir:")
	if !ok {
		return "", errors.New(".git file has no gitdir line")
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(abs, target)
	}
	return target, nil
}

// readHead는 git 디렉터리의 HEAD를 커밋 id로 푼다(분리된 HEAD, loose ref, packed-refs; commondir 포함).
func readHead(gitDir string) (string, error) {
	data, err := readSmall(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", err
	}
	head := strings.TrimSpace(data)
	ref, isRef := strings.CutPrefix(head, "ref:")
	if !isRef {
		if !isObjectID(head) {
			return "", errors.New("HEAD is not a commit id")
		}
		return head, nil
	}
	ref = strings.TrimSpace(ref)
	if !strings.HasPrefix(ref, "refs/") || strings.Contains(ref, "..") {
		return "", fmt.Errorf("unexpected HEAD ref %q", ref)
	}
	dirs := []string{gitDir}
	if common, err := readSmall(filepath.Join(gitDir, "commondir")); err == nil {
		c := strings.TrimSpace(common)
		if !filepath.IsAbs(c) {
			c = filepath.Join(gitDir, c)
		}
		dirs = append(dirs, c)
	}
	for _, d := range dirs {
		if data, err := readSmall(filepath.Join(d, filepath.FromSlash(ref))); err == nil {
			if id := strings.TrimSpace(data); isObjectID(id) {
				return id, nil
			}
		}
	}
	for _, d := range dirs {
		packed, err := readLimited(filepath.Join(d, "packed-refs"), 64<<20)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(packed, "\n") {
			if id, name, ok := strings.Cut(line, " "); ok && name == ref && isObjectID(id) {
				return id, nil
			}
		}
	}
	return "", fmt.Errorf("cannot resolve %s (unborn branch or unsupported ref storage)", ref)
}

func isObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// readSmall은 작은 메타데이터 파일(HEAD, ref, .git 파일)을 읽는다.
func readSmall(path string) (string, error) { return readLimited(path, 4<<10) }

// readLimited는 일반 파일만 limit 바이트까지 읽고, 더 길면 오류로 본다(잘린 내용으로 판단하지 않는다). 워커가
// FIFO·장치 파일이나 큰 파일을 두어도 멈추거나 메모리를 많이 쓰지 않는다. 연 뒤에도 f.Stat()으로 다시 확인해
// 확인과 열기 사이에 파일이 바뀌어도 일반 파일이 아니면 읽지 않는다.
func readLimited(path string, limit int64) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return "", err
	} else if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return "", fmt.Errorf("%s is larger than %d bytes", filepath.Base(path), limit)
	}
	return string(data), nil
}

// emptyDir는 폴더가 비었는지 첫 항목 하나만 읽어 확인한다(항목이 많은 폴더도 전부 읽지 않는다).
func emptyDir(path string) (bool, error) {
	// O_DIRECTORY·O_NONBLOCK: Lstat 이후 FIFO 등으로 바뀌어도 열기에서 멈추지 않는다.
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	if _, err := f.ReadDir(1); errors.Is(err, io.EOF) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	return false, nil
}

func runGit(ctx context.Context, dir string, env []string, args ...string) (string, error) {
	out, _, err := runGitCapture(ctx, dir, env, args...)
	return out, err
}

// runGitCapture는 runGit과 같되 성공했을 때의 stderr(경고)도 돌려준다.
func runGitCapture(ctx context.Context, dir string, env []string, args ...string) (string, string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// 자식이 출력 파이프를 잡고 있어도 종료 후 무한히 기다리지 않는다.
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return "", "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return "", "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return strings.TrimSpace(stdout.String()), stderr.String(), nil
}
