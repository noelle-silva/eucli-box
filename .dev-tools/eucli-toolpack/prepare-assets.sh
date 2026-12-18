#!/usr/bin/env bash
set -euo pipefail

# 准备一个工具发布所需的外部随包资产（prepare-assets.cmd 的 1:1 Linux 版本）。
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RUNTIME="$REPO_ROOT/.dev-workspace/.dev-tools-runtime/eucli-toolpack"
export TMPDIR="$RUNTIME/temp"
export TEMP="$TMPDIR"
export TMP="$TMPDIR"
export GOTMPDIR="$RUNTIME/temp/go"
ASSET_ROOT="$REPO_ROOT/.dev-workspace/.release/verification/cache/assets"

if [[ $# -lt 1 || -z "${1:-}" ]]; then
  echo "[FAIL] prepare-assets 需要工具标识" >&2
  exit 1
fi

mkdir -p "$TMPDIR" "$GOTMPDIR" "$RUNTIME/work"
cd "$RUNTIME/work"
exec go run devtools/eucli-release-assets \
  -target "tool:$1" \
  -root "$REPO_ROOT" \
  -output "$ASSET_ROOT/prepared" \
  -cache "$ASSET_ROOT/cache" \
  -temp "$ASSET_ROOT/temp"
