#!/usr/bin/env bash
set -euo pipefail
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../../.." && pwd)"
exec go -C "$REPO_ROOT/.dev-tools" run ./general-verification-tools/verify-isolation -root "$REPO_ROOT" "$@"
