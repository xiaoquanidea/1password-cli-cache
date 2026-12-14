#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
GUARD="$REPO_ROOT/.agents/hooks/guard-workflow.sh"
PRE_COMMIT="$REPO_ROOT/.githooks/pre-commit"
PRE_PUSH="$REPO_ROOT/.githooks/pre-push"

TMP_ROOT="$(mktemp -d /tmp/op-hooks-test-XXXXXX)"
trap 'rm -rf "$TMP_ROOT"' EXIT

REMOTE_BARE="$TMP_ROOT/remote.git"
WORK_REPO="$TMP_ROOT/work"
OTHER_REPO="$TMP_ROOT/other"
OUTSIDE_DIR="$TMP_ROOT/outside"
mkdir -p "$OUTSIDE_DIR"

git init --bare -q "$REMOTE_BARE"
git init -q -b main "$WORK_REPO"
git -C "$WORK_REPO" config user.name "Test User"
git -C "$WORK_REPO" config user.email "test@example.com"
git -C "$WORK_REPO" remote add origin "$REMOTE_BARE"
echo "hello" > "$WORK_REPO/README.md"
git -C "$WORK_REPO" add README.md
git -C "$WORK_REPO" commit -q -m "init"
git -C "$WORK_REPO" push -q -u origin main

git init -q -b main "$OTHER_REPO"

# Install repo git hooks into the isolated test repo.
mkdir -p "$WORK_REPO/.githooks"
cp "$PRE_COMMIT" "$WORK_REPO/.githooks/pre-commit"
cp "$PRE_PUSH" "$WORK_REPO/.githooks/pre-push"
chmod +x "$WORK_REPO/.githooks/pre-commit" "$WORK_REPO/.githooks/pre-push"
git -C "$WORK_REPO" config core.hooksPath .githooks

PASS=0
FAIL=0

assert_decision() {
  local label="$1"
  local want="$2" # allow | deny
  local payload="$3"
  local mock_pr="${4:-}"

  local out
  # Invoke "$GUARD" directly (not `python3 "$GUARD"`) to verify +x bit & shebang too.
  if [ -n "$mock_pr" ]; then
    out=$(OP_WORKFLOW_GUARD_REPO_ROOT="$WORK_REPO" OP_WORKFLOW_GUARD_PR_JSON="$mock_pr" "$GUARD" <<<"$payload")
  else
    out=$(OP_WORKFLOW_GUARD_REPO_ROOT="$WORK_REPO" "$GUARD" <<<"$payload")
  fi

  local got
  got=$(python3 -c 'import json,sys; d=json.loads(sys.argv[1]); print(d.get("decision","allow"))' "$out")
  if [ "$got" = "$want" ]; then
    echo "  [PASS] $label (decision=$got)"
    PASS=$((PASS + 1))
  else
    echo "  [FAIL] $label: got=$got want=$want raw=$out" >&2
    FAIL=$((FAIL + 1))
  fi
}

echo "=== Workflow Guard Hook Tests ==="

# --- On main branch ---
assert_decision "edit_file inside repo on main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"edit_file\",\"args\":{\"Path\":\"$WORK_REPO/README.md\"}}}"

assert_decision "write_file outside repo while on main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"write_file\",\"args\":{\"Path\":\"$OUTSIDE_DIR/artifact.md\"}}}"

assert_decision "write_file tilde path outside repo while on main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"write_file\",\"args\":{\"Path\":\"~/definitely-outside-repo.txt\"}}}"

assert_decision "git commit on main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git commit -m 'direct'\"}}}"

assert_decision "git commit --help on main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git commit --help\"}}}"

assert_decision "git push --help on main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push --help\"}}}"

assert_decision "subshell (git commit -m x) on main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"(git commit -m 'subshell')\"}}}"

assert_decision "git checkout -b + commit from main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git checkout -b fix/1-demo && git commit -m 'branch'\"}}}"

assert_decision "git checkout existing-branch + commit from main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git checkout feat/existing && git commit -m 'branch'\"}}}"

assert_decision "git switch existing-branch + commit from main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git switch feat/existing && git commit -m 'branch'\"}}}"

assert_decision "cd outside repo && git commit -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"cd $OTHER_REPO && git commit -m 'other repo'\"}}}"

assert_decision "git push (implicit main) on main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin\"}}}"

assert_decision "git push origin @ on main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin @\"}}}"

assert_decision "git push release tag v0.9.15 on main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin v0.9.15\"}}}"

# --- On feature branch ---
git -C "$WORK_REPO" checkout -q -b feat/1-test

assert_decision "edit_file inside repo on feature branch -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"edit_file\",\"args\":{\"Path\":\"$WORK_REPO/README.md\"}}}"

assert_decision "git commit on feature branch -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git commit -m 'feat'\"}}}"

assert_decision "git commit message containing quoted && git push origin main -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git commit -m \\\"docs: block && git push origin main\\\"\"}}}"

assert_decision "git push feature branch -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push -u origin feat/1-test\"}}}"

assert_decision "git push origin main from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin main\"}}}"

assert_decision "git push origin HEAD:main from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin HEAD:main\"}}}"

assert_decision "git push origin @:main from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push origin @:main\"}}}"

assert_decision "git push --force origin +feat/1-test:refs/heads/main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push --force origin +feat/1-test:refs/heads/main\"}}}"

assert_decision "git push --all origin from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push --all origin\"}}}"

assert_decision "git push --mirror origin from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push --mirror origin\"}}}"

assert_decision "git push --repo origin main from feature branch -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"git push --repo origin main\"}}}"

assert_decision "piped true | git push origin main -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"true | git push origin main\"}}}"

# --- gh pr merge review checks ---
assert_decision "gh pr merge --help -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge --help\"}}}"

PR_NO_REVIEW='{"number":2,"headRefName":"feat/1-test","headRefOid":"aaaaaaa1111111","files":[{"path":"README.md"}],"reviews":[]}'
assert_decision "gh pr merge without review -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --delete-branch\"}}}" \
  "$PR_NO_REVIEW"

assert_decision "piped echo y | gh pr merge without review -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"echo y | gh pr merge 2 --squash\"}}}" \
  "$PR_NO_REVIEW"

PR_EMPTY_OID='{"number":2,"headRefName":"feat/1-test","headRefOid":"","files":[{"path":"README.md"}],"reviews":[{"commit":{"oid":""},"body":"Review Verdict: APPROVED"}]}'
assert_decision "gh pr merge with empty headRefOid -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash\"}}}" \
  "$PR_EMPTY_OID"

PR_STALE_REVIEW='{"number":2,"headRefName":"feat/1-test","headRefOid":"bbbbbbb2222222","files":[{"path":"README.md"}],"reviews":[{"commit":{"oid":"aaaaaaa1111111"},"body":"Review Verdict: APPROVED (commit aaaaaaa)"}]}'
assert_decision "gh pr merge with stale review SHA -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --delete-branch\"}}}" \
  "$PR_STALE_REVIEW"

PR_FALSE_BODY_APPROVE='{"number":2,"headRefName":"feat/1-test","headRefOid":"bbbbbbb2222222","files":[{"path":"README.md"}],"reviews":[{"commit":{"oid":"bbbbbbb2222222"},"body":"Notes:\nDo not emit Review Verdict: APPROVED until fixed."}]}'
assert_decision "gh pr merge with mid-body APPROVED mention -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash\"}}}" \
  "$PR_FALSE_BODY_APPROVE"

PR_CHANGES_REQ='{"number":2,"headRefName":"feat/1-test","headRefOid":"bbbbbbb2222222","files":[{"path":"README.md"}],"reviews":[{"commit":{"oid":"bbbbbbb2222222"},"body":"Review Verdict: APPROVED (commit bbbbbbb)"},{"commit":{"oid":"bbbbbbb2222222"},"body":"Review Verdict: CHANGES_REQUESTED (commit bbbbbbb)"}]}'
assert_decision "gh pr merge when latest review is CHANGES_REQUESTED -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --delete-branch\"}}}" \
  "$PR_CHANGES_REQ"

PR_APPROVED_MENTIONS_PREV_CR='{"number":2,"headRefName":"feat/1-test","headRefOid":"bbbbbbb2222222","files":[{"path":"README.md"}],"reviews":[{"commit":{"oid":"aaaaaaa1111111"},"body":"Review Verdict: CHANGES_REQUESTED (commit aaaaaaa)"},{"commit":{"oid":"bbbbbbb2222222"},"body":"Review Verdict: APPROVED (commit bbbbbbb)\n\nResolved previous Review Verdict: CHANGES_REQUESTED blockers."}]}'
assert_decision "gh pr merge when first-line APPROVED mentions prior CHANGES_REQUESTED -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --delete-branch\"}}}" \
  "$PR_APPROVED_MENTIONS_PREV_CR"

assert_decision "gh pr merge with --admin on normal PR -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --admin\"}}}" \
  "$PR_APPROVED_MENTIONS_PREV_CR"

assert_decision "gh pr merge with --admin=true on normal PR -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 2 --squash --admin=true\"}}}" \
  "$PR_APPROVED_MENTIONS_PREV_CR"

PR_FAKE_CASK='{"number":9,"headRefName":"chore/homebrew-cask-v0.9.15","headRefOid":"ccccccc3333333","files":[{"path":"Casks/1password-cli-cache.rb"},{"path":"internal/cache/daemon.go"}],"reviews":[]}'
assert_decision "gh pr merge --admin on spoofed Cask branch touching Go code -> deny" "deny" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 9 --squash --admin\"}}}" \
  "$PR_FAKE_CASK"

PR_REAL_CASK='{"number":9,"headRefName":"chore/homebrew-cask-v0.9.15","headRefOid":"ccccccc3333333","files":[{"path":"Casks/1password-cli-cache.rb"}],"reviews":[]}'
assert_decision "gh pr merge --admin on strict Cask-only PR -> allow" "allow" \
  "{\"cwd\":\"$WORK_REPO\",\"toolCall\":{\"name\":\"run_command\",\"args\":{\"CommandLine\":\"gh pr merge 9 --squash --delete-branch --admin\"}}}" \
  "$PR_REAL_CASK"

echo "=== Git Hook Tests (.githooks/pre-commit & pre-push) ==="

# 1. Commit on feature branch succeeds
echo "feature change" >> "$WORK_REPO/README.md"
git -C "$WORK_REPO" add README.md
if git -C "$WORK_REPO" commit -q -m "feat commit"; then
  echo "  [PASS] git pre-commit allows feature branch commit"
  PASS=$((PASS + 1))
else
  echo "  [FAIL] git pre-commit unexpectedly blocked feature branch commit" >&2
  FAIL=$((FAIL + 1))
fi

# 2. Push feature branch succeeds
if git -C "$WORK_REPO" push -q -u origin feat/1-test; then
  echo "  [PASS] git pre-push allows feature branch push"
  PASS=$((PASS + 1))
else
  echo "  [FAIL] git pre-push unexpectedly blocked feature branch push" >&2
  FAIL=$((FAIL + 1))
fi

# 3. Push HEAD:main from feature branch is blocked
if git -C "$WORK_REPO" push -q origin HEAD:main 2>/dev/null; then
  echo "  [FAIL] git pre-push allowed push to refs/heads/main" >&2
  FAIL=$((FAIL + 1))
else
  echo "  [PASS] git pre-push blocks push to refs/heads/main"
  PASS=$((PASS + 1))
fi

# 4. Commit directly on main is blocked
git -C "$WORK_REPO" checkout -q main
echo "direct main edit" >> "$WORK_REPO/README.md"
git -C "$WORK_REPO" add README.md
if git -C "$WORK_REPO" commit -q -m "bad main commit" 2>/dev/null; then
  echo "  [FAIL] git pre-commit allowed direct commit on main" >&2
  FAIL=$((FAIL + 1))
else
  echo "  [PASS] git pre-commit blocks direct commit on main"
  PASS=$((PASS + 1))
fi

# 5. Tag push from main succeeds
git -C "$WORK_REPO" checkout -q -- README.md
git -C "$WORK_REPO" tag v0.9.99
if git -C "$WORK_REPO" push -q origin v0.9.99; then
  echo "  [PASS] git pre-push allows release tag push"
  PASS=$((PASS + 1))
else
  echo "  [FAIL] git pre-push unexpectedly blocked release tag push" >&2
  FAIL=$((FAIL + 1))
fi

echo ""
echo "Workflow Hooks Summary: ${PASS} passed, ${FAIL} failed"
[ "$FAIL" -eq 0 ]
