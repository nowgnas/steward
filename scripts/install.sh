#!/bin/sh
# steward를 로컬에서 빌드해 설치한다(macOS·Linux).
# 설치 위치: ${STEWARD_INSTALL_DIR:-$HOME/.local/bin}/steward
set -eu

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

if ! command -v go >/dev/null 2>&1; then
  echo "steward 설치: Go가 설치되어 있지 않습니다." >&2
  echo "  macOS: brew install go" >&2
  echo "  Linux: https://go.dev/doc/install 안내를 따라 설치한 뒤 PATH에 추가하세요." >&2
  exit 1
fi

root=$(cd "$(dirname "$0")/.." && pwd)
install_dir=${STEWARD_INSTALL_DIR:-"$HOME/.local/bin"}
version=$(git -C "$root" describe --tags --always --dirty 2>/dev/null || echo dev)

echo "steward 빌드: $os/$arch ($version)"
mkdir -p "$install_dir"
tmp=$(mktemp "$install_dir/.steward.XXXXXX")
trap 'rm -f "$tmp"' EXIT INT TERM

(cd "$root" && GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$tmp" ./cmd/steward)
chmod 0755 "$tmp"
mv -f "$tmp" "$install_dir/steward"
trap - EXIT INT TERM

echo "설치했습니다: $install_dir/steward"
"$install_dir/steward" version

case ":$PATH:" in
  *":$install_dir:"*) ;;
  *)
    echo ""
    echo "$install_dir 가 PATH에 없습니다. 셸 설정 파일(~/.zshrc, ~/.bashrc 등)에 아래 줄을 추가하세요:"
    echo "  export PATH=\"$install_dir:\$PATH\""
    ;;
esac
