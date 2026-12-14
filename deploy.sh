#!/usr/bin/env bash
# Deploy llm-bridge-devin: build it from this clone's default branch and
# install it to ~/bin, where llm-bridge-server finds it on PATH.
#
# No restart. The server spawns this binary per session and per one-shot
# call, so the next of either runs the new one. A devin session already
# running keeps the binary it started with until it is respawned.
#
# ~/bin/deploy-gate refuses a side branch, a dirty tree or a commit that is
# not on origin, and records the deploy in repo-store's ledger.
set -euo pipefail

REPO_DIR="$(cd "$(dirname "$0")" && pwd)"
BIN_NAME="llm-bridge-devin"
USER_BIN="$HOME/bin/$BIN_NAME"
cd "$REPO_DIR"
export PATH="$HOME/.local/share/mise/shims:$PATH"

"$HOME/bin/deploy-gate" check

echo "==> Testing..."
go test ./...

echo "==> Building..."
BUILD_DIR="$(mktemp -d)"
trap 'rm -rf "$BUILD_DIR"' EXIT
go build -o "$BUILD_DIR/$BIN_NAME" .

# Read the revision from the binary just built, before anything is stopped or
# installed: a binary with no vcs.revision cannot be traced to a commit, and
# deploy-gate record writes this revision to the ledger.
echo "==> Checking provenance..."
buildinfo="$(go version -m "$BUILD_DIR/$BIN_NAME")"
vcs_revision="$(printf '%s\n' "$buildinfo" | awk -F= '$1 ~ /[[:space:]]vcs\.revision$/ {print $2}')"
vcs_modified="$(printf '%s\n' "$buildinfo" | awk -F= '$1 ~ /[[:space:]]vcs\.modified$/ {print $2}')"
if [ -z "$vcs_revision" ]; then
  echo "    REFUSING TO INSTALL: this binary carries no vcs.revision, so nothing can tie" >&2
  echo "    it back to a commit. 'go build' writes no VCS stamp when it finds no .git" >&2
  echo "    directory; the usual cause is building from a git worktree. Build from the main clone." >&2
  exit 1
fi
echo "    vcs.revision=$vcs_revision"
if [ "$vcs_modified" = "true" ]; then
  echo "    WARNING: built from a dirty tree (vcs.modified=true); $vcs_revision names the" >&2
  echo "    commit this binary was built near, not the source it was built from." >&2
fi

echo "==> Installing to $USER_BIN..."
if [ -e "$USER_BIN" ]; then
  cp -p "$USER_BIN" "$USER_BIN.backup-$(date -u +%Y%m%dT%H%M%S)"
fi
# install writes a new file rather than rewriting the old one in place, so a
# running process keeps the binary it loaded.
install -m 0755 "$BUILD_DIR/$BIN_NAME" "$USER_BIN"

echo "==> Smoke-checking the installed binary..."
# An empty prompt must be refused in the one-shot contract's own error shape:
# proves the installed binary has -oneshot and answers on stdout, without a
# model call.
SMOKE="$(echo '{"prompt":""}' | "$USER_BIN" -oneshot || true)"
if [ "$SMOKE" != '{"error":"prompt required"}' ]; then
  echo "ERROR: $USER_BIN -oneshot answered an empty prompt with: $SMOKE" >&2
  exit 1
fi
echo "    -oneshot answers in its contract"

# Runner machines download this wrapper from the bridge too; the shared script
# in llm-bridge-runner cross-builds and publishes it (todo 919fa8b7).
( cd "$REPO_DIR" && "$REPO_DIR/../llm-bridge-server/runner/scripts/publish-harness-wrapper.sh" "$BIN_NAME" )

DEPLOY_GATE_BUILT_REVISION="$vcs_revision" DEPLOY_GATE_BUILT_MODIFIED="$vcs_modified" "$HOME/bin/deploy-gate" record
echo "==> Done. Rollback: the newest $USER_BIN.backup-* next to it."
