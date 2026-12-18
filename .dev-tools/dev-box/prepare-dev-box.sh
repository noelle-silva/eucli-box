#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
if [[ ! -f "$REPO_ROOT/go.mod" ]]; then
  echo "Cannot locate the repository root." >&2
  exit 1
fi

copy_required_file() {
  local source_path="$1"
  local target_path="$2"
  if [[ ! -f "$source_path" ]]; then
    echo "Required staging file not found: $source_path" >&2
    exit 1
  fi
  mkdir -p "$(dirname "$target_path")"
  cp -f "$source_path" "$target_path"
}

BOX_ROOT="$REPO_ROOT/.dev-workspace/.dev-runtime/eucli-box"
BOX_BIN="$BOX_ROOT/eucli-box"

# 开发装配直接从当前源码编译本体成品，并按散装形态把程序、清单与图标落到实例根；
# 只建立实例根本身，运行期已有的 data/ 与 programs/ 原样保留，宿主可直接以该可执行文件注册。
echo "Staging current source eucli-box -> $BOX_ROOT"
mkdir -p "$BOX_ROOT"

(
  cd "$REPO_ROOT"
  CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$BOX_BIN" ./cmd/eucli-box
)

if [[ ! -f "$BOX_BIN" ]]; then
  echo "eucli-box not found after build: $BOX_BIN" >&2
  exit 1
fi
chmod +x "$BOX_BIN"

copy_required_file "$REPO_ROOT/fw-app.json" "$BOX_ROOT/fw-app.json"
copy_required_file "$REPO_ROOT/assets/icon.svg" "$BOX_ROOT/assets/icon.svg"

# 启动配置只进开发运行目录：有 launch/launch.local.json 就复制到程序旁边，没有则清掉旧副本。
LAUNCH_SRC="$REPO_ROOT/launch/launch.local.json"
LAUNCH_DEST="$BOX_ROOT/launch.local.json"
if [[ -f "$LAUNCH_SRC" ]]; then
  cp -f "$LAUNCH_SRC" "$LAUNCH_DEST"
elif [[ -f "$LAUNCH_DEST" ]]; then
  rm -f "$LAUNCH_DEST"
fi

echo "Stage finished: $BOX_BIN"
