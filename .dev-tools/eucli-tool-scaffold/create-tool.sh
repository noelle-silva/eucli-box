#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RUNTIME="$REPO_ROOT/.dev-workspace/.dev-tools-runtime/eucli-tool-scaffold"
export TMPDIR="$RUNTIME/temp"
export TEMP="$TMPDIR"
export TMP="$TMPDIR"
export GOTMPDIR="$RUNTIME/temp/go"

mkdir -p "$TMPDIR" "$GOTMPDIR" "$RUNTIME/work"
cd "$REPO_ROOT"
exec go run devtools/eucli-tool-scaffold "$@"
