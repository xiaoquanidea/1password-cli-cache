#!/usr/bin/env python3
"""Antigravity PreToolUse guard enforcing AGENTS.md GitHub workflow rules.

Blocks:
  1. Editing or writing repository files while checked out on main/master.
  2. Running `git commit` while checked out on main/master (unless creating/switching to a branch first).
  3. Running `git push` targeting main/master (while still allowing release tags like `v0.9.15`).
  4. Running `gh pr merge` without an up-to-date `Review Verdict: APPROVED` review on the current HEAD commit,
     or using `--admin` on non-Cask PRs.

Contract (strict camelCase protojson):
  - Allow: `{}` (exit 0)
  - Deny:  `{"decision": "deny", "reason": "..."}` (exit 0)
"""

from __future__ import annotations

import json
import os
import re
import shlex
import subprocess
import sys
from pathlib import Path
from typing import Any


def allow() -> None:
    print("{}")
    sys.exit(0)


def deny(reason: str) -> None:
    print(json.dumps({"decision": "deny", "reason": reason}, ensure_ascii=False))
    sys.exit(0)


def get_repo_root() -> Path:
    override = os.environ.get("OP_WORKFLOW_GUARD_REPO_ROOT", "").strip()
    if override:
        return Path(override).resolve()
    # This script lives at <repo>/.agents/hooks/guard-workflow.sh
    return Path(__file__).resolve().parent.parent.parent


def get_current_branch(repo_root: Path) -> str:
    try:
        res = subprocess.run(
            ["git", "-C", str(repo_root), "symbolic-ref", "--quiet", "--short", "HEAD"],
            capture_output=True,
            text=True,
            timeout=5,
        )
        if res.returncode == 0:
            return res.stdout.strip()
    except Exception:
        pass
    return ""


def is_protected_branch(branch: str) -> bool:
    return branch in ("main", "master")


def is_inside_repo(target_path: str, cwd: str, repo_root: Path) -> bool:
    if not target_path:
        return False
    p = Path(target_path)
    if not p.is_absolute():
        base = Path(cwd) if cwd else repo_root
        p = base / p
    try:
        resolved = p.resolve()
        resolved.relative_to(repo_root)
        # Never block internal .git metadata writes if any tool ever touches them
        rel_parts = resolved.relative_to(repo_root).parts
        if rel_parts and rel_parts[0] == ".git":
            return False
        return True
    except Exception:
        return False


def split_shell_segments(cmdline: str) -> list[str]:
    """Split a shell command string into rough top-level command segments."""
    # Split on &&, ||, ;, or newlines outside single/double quotes.
    segments: list[str] = []
    buf: list[str] = []
    in_single = False
    in_double = False
    escaped = False
    i = 0
    n = len(cmdline)
    while i < n:
        ch = cmdline[i]
        if escaped:
            buf.append(ch)
            escaped = False
            i += 1
            continue
        if ch == "\\" and not in_single:
            buf.append(ch)
            escaped = True
            i += 1
            continue
        if ch == "'" and not in_double:
            in_single = not in_single
            buf.append(ch)
            i += 1
            continue
        if ch == '"' and not in_single:
            in_double = not in_double
            buf.append(ch)
            i += 1
            continue
        if not in_single and not in_double:
            if ch in (";", "\n"):
                seg = "".join(buf).strip()
                if seg:
                    segments.append(seg)
                buf = []
                i += 1
                continue
            if cmdline[i : i + 2] in ("&&", "||"):
                seg = "".join(buf).strip()
                if seg:
                    segments.append(seg)
                buf = []
                i += 2
                continue
        buf.append(ch)
        i += 1
    tail = "".join(buf).strip()
    if tail:
        segments.append(tail)
    return segments


def strip_env_prefix(tokens: list[str]) -> list[str]:
    idx = 0
    while idx < len(tokens):
        tok = tokens[idx]
        if tok == "env":
            idx += 1
            continue
        if re.match(r"^[A-Za-z_][A-Za-z0-9_]*=", tok):
            idx += 1
            continue
        break
    return tokens[idx:]


def parse_git_invocation(tokens: list[str], cwd: str, repo_root: Path) -> tuple[bool, str, list[str]]:
    """Return (targets_this_repo, subcommand, sub_args) for a `git ...` segment."""
    if not tokens or os.path.basename(tokens[0]) != "git":
        return False, "", []
    i = 1
    git_dir_override: str | None = None
    while i < len(tokens):
        tok = tokens[i]
        if tok == "-C" and i + 1 < len(tokens):
            git_dir_override = tokens[i + 1]
            i += 2
            continue
        if tok.startswith("-C") and len(tok) > 2:
            git_dir_override = tok[2:]
            i += 1
            continue
        if tok in ("-c", "--git-dir", "--work-tree", "--namespace") and i + 1 < len(tokens):
            i += 2
            continue
        if tok.startswith("-"):
            i += 1
            continue
        break
    if i >= len(tokens):
        return False, "", []

    # Check whether this git invocation targets our repo.
    effective_dir = Path(cwd) if cwd else repo_root
    if git_dir_override:
        cand = Path(git_dir_override)
        effective_dir = cand if cand.is_absolute() else (effective_dir / cand)
    try:
        eff_resolved = effective_dir.resolve()
        if eff_resolved != repo_root and repo_root not in eff_resolved.parents:
            return False, "", []
    except Exception:
        return False, "", []

    return True, tokens[i], tokens[i + 1 :]


def check_git_push_targets_main(sub_args: list[str], effective_branch: str) -> str | None:
    """Return error reason if `git push` targets main/master, else None."""
    # Extract non-flag positional arguments (skipping option values).
    value_flags = {"--repo", "--receive-pack", "--exec", "-o", "--push-option"}
    positionals: list[str] = []
    i = 0
    pushing_tags_only = False
    while i < len(sub_args):
        tok = sub_args[i]
        if tok == "--":
            positionals.extend(sub_args[i + 1 :])
            break
        if tok == "--tags":
            pushing_tags_only = True
            i += 1
            continue
        if tok in value_flags and i + 1 < len(sub_args):
            i += 2
            continue
        if tok.startswith("-"):
            i += 1
            continue
        positionals.append(tok)
        i += 1

    # positionals[0] is typically remote (e.g. origin); positionals[1:] are refspecs.
    refspecs = positionals[1:] if len(positionals) >= 2 else []

    if not refspecs:
        if pushing_tags_only:
            return None
        if is_protected_branch(effective_branch):
            return (
                f"禁止直接向 `{effective_branch}` 推送代码。"
                "请遵循 AGENTS.md：先建 Issue 与方案选型评论，在独立分支开发并通过 PR 合并。"
            )
        return None

    for ref in refspecs:
        clean = ref.lstrip("+")
        if ":" in clean:
            src, dst = clean.split(":", 1)
            dst_norm = dst.strip()
            if dst_norm in ("main", "master", "refs/heads/main", "refs/heads/master"):
                return (
                    f"禁止直接向受保护主分支推送（refspec: `{ref}`）。"
                    "请推送功能分支并通过 PR 合并。"
                )
            if dst_norm == "" and src in ("main", "master", "refs/heads/main", "refs/heads/master"):
                return f"禁止删除远程受保护主分支（refspec: `{ref}`）。"
        else:
            # Explicit tag push like `v0.9.15` or `refs/tags/v0.9.15` is allowed for on-demand releases.
            if clean.startswith("refs/tags/") or re.match(r"^v\d+\.\d+", clean):
                continue
            if clean in ("main", "master", "refs/heads/main", "refs/heads/master"):
                return (
                    f"禁止直接向受保护主分支推送（refspec: `{ref}`）。"
                    "请推送功能分支并通过 PR 合并。"
                )
            if clean == "HEAD" and is_protected_branch(effective_branch):
                return (
                    f"当前位于 `{effective_branch}` 分支，禁止推送 `HEAD` 到主分支。"
                    "请切出独立分支并通过 PR 合并。"
                )
    return None


def fetch_pr_info(repo_root: Path, pr_ref: str | None) -> dict[str, Any] | None:
    mock_json = os.environ.get("OP_WORKFLOW_GUARD_PR_JSON", "").strip()
    if mock_json:
        try:
            return json.loads(mock_json)
        except Exception:
            return None

    cmd = ["gh", "pr", "view"]
    if pr_ref:
        cmd.append(pr_ref)
    cmd.extend(["--json", "number,headRefName,headRefOid,reviews"])
    try:
        res = subprocess.run(
            cmd,
            cwd=str(repo_root),
            capture_output=True,
            text=True,
            timeout=10,
        )
        if res.returncode == 0 and res.stdout.strip():
            return json.loads(res.stdout)
    except Exception:
        pass
    return None


def check_gh_pr_merge(tokens: list[str], repo_root: Path) -> str | None:
    """Enforce independent Agent Review record on current HEAD commit before `gh pr merge`."""
    # tokens starts with ["gh", "pr", "merge", ...]
    sub_args = tokens[3:]
    has_admin = "--admin" in sub_args
    value_flags = {"-b", "--body", "-F", "--body-file", "-t", "--subject", "--match-head-commit", "-R", "--repo"}
    pr_ref: str | None = None
    i = 0
    while i < len(sub_args):
        tok = sub_args[i]
        if tok in value_flags and i + 1 < len(sub_args):
            i += 2
            continue
        if tok.startswith("-"):
            i += 1
            continue
        if pr_ref is None:
            pr_ref = tok
        i += 1

    info = fetch_pr_info(repo_root, pr_ref)
    if not info:
        return (
            "无法校验该 PR 的独立审查记录（`gh pr view` 获取失败）。"
            "请确认 PR 已创建并由独立 Reviewer Subagent 对最新提交留痕后再合并。"
        )

    head_branch = str(info.get("headRefName") or "")
    head_oid = str(info.get("headRefOid") or "")
    is_cask_pr = head_branch.startswith("chore/homebrew-cask-")

    if has_admin and not is_cask_pr:
        return (
            f"普通开发 PR（分支 `{head_branch}`）禁止使用 `--admin` 绕过 GitHub Ruleset 检查。"
            "请等待 CI 全绿且审查通过后正常合并。"
        )

    if is_cask_pr:
        return None

    reviews = info.get("reviews") or []
    # Walk reviews chronologically; require latest verdict on current head_oid to be APPROVED.
    latest_verdict_for_head: str | None = None
    for rev in reviews:
        rev_commit = str((rev.get("commit") or {}).get("oid") or "")
        body = str(rev.get("body") or "")
        body_lower = body.lower()
        matches_head = (rev_commit == head_oid) or (
            len(head_oid) >= 7 and head_oid[:7].lower() in body_lower
        )
        if not matches_head:
            continue
        if "review verdict: changes_requested" in body_lower:
            latest_verdict_for_head = "CHANGES_REQUESTED"
        elif "review verdict: approved" in body_lower:
            latest_verdict_for_head = "APPROVED"

    short_sha = head_oid[:7] if head_oid else "unknown"
    if latest_verdict_for_head == "CHANGES_REQUESTED":
        return (
            f"PR #{info.get('number')} 当前提交 `{short_sha}` 的最新审查结论为 CHANGES_REQUESTED，"
            "禁止合并。请修复阻塞项并由独立 Reviewer Subagent 复审通过后再合并。"
        )
    if latest_verdict_for_head != "APPROVED":
        return (
            f"PR #{info.get('number')} 当前最新提交 `{short_sha}` 缺少独立 Agent Review 通过记录"
            "（需包含 `Review Verdict: APPROVED` 且对应最新 commit SHA）。"
            "请先拉起独立 Reviewer Subagent 审查并通过 `gh pr review --comment` 留痕后再合并。"
        )
    return None


def handle_run_command(cmdline: str, cwd: str, repo_root: Path) -> None:
    if not cmdline.strip():
        allow()

    effective_branch = get_current_branch(repo_root)
    segments = split_shell_segments(cmdline)

    for seg in segments:
        try:
            tokens = strip_env_prefix(shlex.split(seg))
        except ValueError:
            # Fallback simple whitespace split when shell syntax has unclosed quotes/heredoc lines
            tokens = strip_env_prefix(seg.split())
        if not tokens:
            continue

        targets_repo, git_sub, git_args = parse_git_invocation(tokens, cwd, repo_root)
        if targets_repo:
            # Track branch switches inside chained commands (e.g. `git checkout -b fix/1-x && git commit`)
            if git_sub == "checkout":
                for idx, a in enumerate(git_args):
                    if a in ("-b", "-B") and idx + 1 < len(git_args):
                        effective_branch = git_args[idx + 1]
                        break
                    if not a.startswith("-") and a in ("main", "master"):
                        effective_branch = a
                        break
            elif git_sub == "switch":
                for idx, a in enumerate(git_args):
                    if a in ("-c", "-C") and idx + 1 < len(git_args):
                        effective_branch = git_args[idx + 1]
                        break
                    if not a.startswith("-") and a in ("main", "master"):
                        effective_branch = a
                        break
            elif git_sub == "commit":
                if is_protected_branch(effective_branch):
                    deny(
                        f"当前位于 `{effective_branch}` 分支，禁止直接 `git commit`。"
                        "请先按 AGENTS.md 流程：创建 Issue → 记录方案选型 → 切出独立分支后再提交。"
                    )
            elif git_sub == "push":
                err = check_git_push_targets_main(git_args, effective_branch)
                if err:
                    deny(err)

        if len(tokens) >= 3 and os.path.basename(tokens[0]) == "gh" and tokens[1] == "pr" and tokens[2] == "merge":
            err = check_gh_pr_merge(tokens, repo_root)
            if err:
                deny(err)

    allow()


def main() -> None:
    raw = sys.stdin.read()
    if not raw.strip():
        allow()
    try:
        payload = json.loads(raw)
    except Exception:
        allow()

    repo_root = get_repo_root()
    cwd = str(payload.get("cwd") or "")
    tool_call = payload.get("toolCall") or {}
    tool_name = str(tool_call.get("name") or "")
    args = tool_call.get("args") or {}

    if tool_name in ("edit_file", "write_file"):
        target = str(args.get("Path") or "")
        if is_inside_repo(target, cwd, repo_root):
            branch = get_current_branch(repo_root)
            if is_protected_branch(branch):
                deny(
                    f"当前位于 `{branch}` 分支，禁止直接修改仓库文件（{os.path.basename(target)}）。"
                    "请先按 AGENTS.md 流程：创建 Issue、在 Issue 下留痕方案选型，并切出独立开发分支后再修改代码。"
                )
        allow()

    if tool_name == "run_command":
        cmdline = str(args.get("CommandLine") or "")
        handle_run_command(cmdline, cwd, repo_root)

    allow()


if __name__ == "__main__":
    main()
