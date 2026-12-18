#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RUNTIME="$REPO_ROOT/.dev-workspace/.dev-tools-runtime/eucli-toolpack"
export TMPDIR="$RUNTIME/temp"
export TEMP="$TMPDIR"
export TMP="$TMPDIR"
export GOTMPDIR="$RUNTIME/temp/go"
ASSET_ROOT="$REPO_ROOT/.dev-workspace/.release/verification/cache/assets"

mkdir -p "$TMPDIR" "$GOTMPDIR" "$RUNTIME/work"

TOOL_PARAM=""
ARGS=("$@")
for ((i=0; i<${#ARGS[@]}; i++)); do
  if [[ "${ARGS[$i],,}" == "-tool" && $((i + 1)) -lt ${#ARGS[@]} ]]; then
    TOOL_PARAM="${ARGS[$((i + 1))]}"
    break
  fi
done

if [[ -n "$TOOL_PARAM" ]]; then
  if ! "$SCRIPT_DIR/prepare-assets.sh" "$TOOL_PARAM"; then
    echo "[FAIL] prepare assets for tool:$TOOL_PARAM" >&2
    exit 1
  fi
fi

cd "$RUNTIME/work"
if [[ -n "$TOOL_PARAM" ]]; then
  exec go run devtools/eucli-toolpack "$@" -asset-root-dir "$ASSET_ROOT/prepared"
else
  exec go run devtools/eucli-toolpack "$@"
fi
