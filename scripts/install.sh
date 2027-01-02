#!/bin/sh
# steward를 로컬에서 빌드해 설치한다(macOS·Linux). 터미널 실행 도우미 steward-open(zsh)과 Claude Code 스킬 cos도 함께 설치한다.
# 설치 위치: ${STEWARD_INSTALL_DIR:-$HOME/.local/bin}/steward, .../steward-open
#            ${STEWARD_SKILL_DIR:-$HOME/.claude/skills/cos}/ 아래 skills/cos의 모든 파일 (내용이 다른 기존 파일은 <파일>.bak.<시각>[.<번호>]로 백업 후 덮어씀)
#            — 본문 SKILL.md와 본문이 가리키는 상황별 절차 파일(handoff.md, failure-recovery.md, worktree-cleanup.md,
#              worker-launch.md, multi-repo.md, concurrent-workers.md, token-usage.md). 관리 세션이 필요한 시점에 같은 폴더에서 읽는다.
#              파일 이름을 나열하지 않고 skills/cos/* 를 모두 설치하므로 절차 파일을 새로 나눠도 이 스크립트는 바꾸지 않는다.
#            설치 대상이 디렉터리·디렉터리 링크 등 일반 파일이 아니면 아무것도 바꾸지 않고 멈춘다.
#            설정 폴더(STEWARD_CONFIG의 폴더 → $XDG_CONFIG_HOME/steward → ~/.config/steward)에 cos.local.md가 있으면
#            설치하는 SKILL.md 끝에 덧붙인다(사용자별 규칙. 저장소의 스킬 원본은 바꾸지 않음).
# 사용법: install.sh [--dry-run]   --dry-run이면 아무것도 빌드·쓰지 않고 설치 대상 경로만 출력한다.
set -eu

dry_run=0
for arg in "$@"; do
  case "$arg" in
    --dry-run | -n) dry_run=1 ;;
    -h | --help)
      echo "사용법: $0 [--dry-run]"
      exit 0
      ;;
    *) echo "steward 설치: 알 수 없는 인자입니다: $arg (사용법: $0 [--dry-run])" >&2; exit 2 ;;
  esac
done

case "$(uname -s)" in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "steward 설치: 지원하지 않는 OS입니다: $(uname -s) (macOS·Linux만 지원)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) echo "steward 설치: 지원하지 않는 아키텍처입니다: $(uname -m) (amd64·arm64만 지원)" >&2; exit 1 ;;
esac

root=$(cd "$(dirname "$0")/.." && pwd)
install_dir=${STEWARD_INSTALL_DIR:-"$HOME/.local/bin"}
skill_src="$root/skills/cos"
skill_dir=${STEWARD_SKILL_DIR:-"$HOME/.claude/skills/cos"}

# 사용자별 규칙 파일. steward 설정 파일과 같은 폴더를 쓴다(steward의 설정 경로 규칙과 같음).
if [ -n "${STEWARD_CONFIG:-}" ]; then
  config_dir=$(dirname "$STEWARD_CONFIG")
else
  case "${XDG_CONFIG_HOME:-}" in
    /*) config_dir="$XDG_CONFIG_HOME/steward" ;;
    *) config_dir="$HOME/.config/steward" ;;
  esac
fi
local_rules="$config_dir/cos.local.md"
if [ -e "$local_rules" ] && [ ! -f "$local_rules" ]; then
  echo "steward 설치: 로컬 규칙이 일반 파일이 아닙니다: $local_rules" >&2
  exit 1
fi

# skill_content는 설치할 스킬 파일 내용을 출력한다. SKILL.md면 로컬 규칙(cos.local.md)이 있을 때 끝에 덧붙인다.
# 상황별 절차 파일에는 덧붙이지 않는다(로컬 규칙은 본문과 함께 매번 읽혀야 하므로).
skill_content() {
  cat "$1"
  if [ "$(basename "$1")" = SKILL.md ] && [ -f "$local_rules" ]; then
    printf '\n## 로컬 규칙\n\n<!-- 설정 폴더의 cos.local.md를 install.sh가 덧붙였습니다. 고치려면 그 파일을 고친 뒤 다시 설치하세요. -->\n\n'
    cat "$local_rules"
  fi
}

# check_target은 설치 대상이 일반 파일(또는 일반 파일을 가리키는 링크)이거나 없을 때만 통과시킨다.
# 디렉터리·디렉터리를 가리키는 링크면 mv가 그 안으로 옮기고 성공으로 보고하므로 바꾸기 전에 멈춘다.
check_target() {
  if [ -f "$1" ]; then
    return 0
  fi
  if [ ! -e "$1" ] && [ ! -L "$1" ]; then
    return 0
  fi
  if [ -d "$1" ]; then
    echo "steward 설치: 설치 대상이 디렉터리(또는 디렉터리를 가리키는 링크)입니다: $1 (옮기거나 지운 뒤 다시 실행하세요)" >&2
  else
    echo "steward 설치: 설치 대상이 일반 파일이 아닙니다: $1 (옮기거나 지운 뒤 다시 실행하세요)" >&2
  fi
  exit 1
}

# 바꾸기 전에 모든 설치 대상을 검사한다(일부만 설치된 채 멈추지 않게).
check_target "$install_dir/steward"
check_target "$install_dir/steward-open"
for f in "$skill_src"/*; do
  [ -f "$f" ] || continue
  check_target "$skill_dir/$(basename "$f")"
done

# backup_file은 $1을 `<파일>.bak.<시각>`으로 복사한다. 그 이름이 이미 있으면 `.1`, `.2`…를 붙인다.
# 이름은 noclobber(set -C) 리다이렉션으로 원자적으로 만들어 기존 백업을 절대 덮어쓰지 않는다. 만든 이름을 출력한다.
backup_file() {
  base="$1.bak.$(date +%Y%m%d%H%M%S)"
  bak=$base
  n=0
  until (set -C; : >"$bak") 2>/dev/null; do
    n=$((n + 1))
    if [ "$n" -gt 1000 ]; then
      echo "steward 설치: 백업 이름을 만들 수 없습니다: $base" >&2
      exit 1
    fi
    bak="$base.$n"
  done
  cp -p "$1" "$bak"
  printf '%s\n' "$bak"
}

if [ "$dry_run" -eq 1 ]; then
  echo "steward 설치(dry-run): 아무것도 쓰지 않습니다. 설치 대상:"
  echo "  $install_dir/steward"
  echo "  $install_dir/steward-open"
  for f in "$skill_src"/*; do
    [ -f "$f" ] || continue
    dst="$skill_dir/$(basename "$f")"
    if [ -f "$dst" ] && ! skill_content "$f" | cmp -s - "$dst"; then
      echo "  $dst (기존 파일 백업 후 덮어씀)"
    else
      echo "  $dst"
    fi
  done
  if [ -f "$local_rules" ]; then
    echo "  로컬 규칙 $local_rules 을(를) SKILL.md 끝에 덧붙임"
  fi
  exit 0
fi

if ! command -v go >/dev/null 2>&1; then
  echo "steward 설치: Go가 설치되어 있지 않습니다." >&2
  echo "  macOS: brew install go" >&2
  echo "  Linux: https://go.dev/doc/install 안내를 따라 설치한 뒤 PATH에 추가하세요." >&2
  exit 1
fi

version=$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo dev)

echo "steward 빌드: $os/$arch ($version)"
mkdir -p "$install_dir"
tmp=$(mktemp "$install_dir/.steward.XXXXXX")
tmp_open=$(mktemp "$install_dir/.steward-open.XXXXXX")
trap 'rm -f "$tmp" "$tmp_open"' EXIT INT TERM

(cd "$root" && GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$tmp" ./cmd/steward)
chmod 0755 "$tmp"
cp "$root/scripts/steward-open" "$tmp_open"
chmod 0755 "$tmp_open"
# 빌드하는 동안 바뀌었을 수 있으므로 옮기기 직전에 다시 검사한다.
check_target "$install_dir/steward"
check_target "$install_dir/steward-open"
mv -f "$tmp" "$install_dir/steward"
mv -f "$tmp_open" "$install_dir/steward-open"
trap - EXIT INT TERM

echo "설치했습니다: $install_dir/steward"
echo "설치했습니다: $install_dir/steward-open"

# 스킬 설치(SKILL.md와 상황별 절차 파일 모두): 백업 파일은 SKILL.md가 아닌 이름으로 같은 폴더에 두어 스킬로 다시 읽히지 않게 한다.
mkdir -p "$skill_dir"
for f in "$skill_src"/*; do
  [ -f "$f" ] || continue
  dst="$skill_dir/$(basename "$f")"
  check_target "$dst"
  if [ -f "$dst" ]; then
    if skill_content "$f" | cmp -s - "$dst"; then
      echo "변경 없음: $dst"
      continue
    fi
    bak=$(backup_file "$dst")
    echo "백업했습니다: $bak"
  fi
  tmp_skill=$(mktemp "$skill_dir/.skill.XXXXXX")
  skill_content "$f" >"$tmp_skill"
  chmod 0644 "$tmp_skill"
  mv -f "$tmp_skill" "$dst"
  echo "설치했습니다: $dst"
done
if [ -f "$local_rules" ]; then
  echo "로컬 규칙을 덧붙였습니다: $local_rules"
fi

"$install_dir/steward" version
if ! command -v zsh >/dev/null 2>&1; then
  echo "참고: steward-open은 zsh 스크립트입니다. zsh가 없으면 실행되지 않습니다(steward 본체는 상관없음)." >&2
fi

case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo ""
    echo "$install_dir 가 PATH에 없습니다. 셸 설정 파일(~/.zshrc, ~/.bashrc 등)에 아래 줄을 추가하세요:"
    echo "  export PATH=\"$install_dir:\$PATH\""
    ;;
esac
