#!/usr/bin/env bash
# Exercise the shared trash tree in the frontend embedded by Desktop.
set -euo pipefail
DESKTOP_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$DESKTOP_ROOT"
bash build-frontend.sh
GEMSNOTE_DESKTOP=1 GEMSNOTE_FRONTEND_ROOT="$DESKTOP_ROOT/frontend" \
  node ../frontend/tests/notebook-trash.mjs
