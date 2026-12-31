#!/usr/bin/env python3
"""
Comprehensive isolated End-to-End verification suite for 1password-cli-cache.
Tests the REAL compiled binary + REAL daemon + REAL Unix socket + REAL PTY
using an isolated temp socket, temp config, and stateful fake `op` binary
(zero impact on the user's live daemon/cache and zero real Touch ID popups).
"""

import json
import os
import shutil
import socket
import stat
import subprocess
import sys
import tempfile
import textwrap
import time
from pathlib import Path

BIN_PATH = Path(os.environ.get("OP_CACHE_BIN", str(Path.home() / ".local/bin/1password-cli-cache")))

FAKE_OP_SCRIPT = r'''#!/usr/bin/env python3
import json, os, sys, time

log_path = "__LOG_PATH__"
opts_path = "__OPTS_PATH__"
with open(log_path, "a", encoding="utf-8") as f:
    f.write(json.dumps(sys.argv[1:]) + "\n")

opts = {}
if os.path.exists(opts_path):
    try:
        with open(opts_path, "r", encoding="utf-8") as f:
            opts = json.load(f)
    except Exception:
        pass

args = sys.argv[1:]
if "--version" in args or "-v" in args:
    print("2.43.0")
    sys.exit(0)

if opts.get("sleep_vault") and len(args) >= 2 and args[0] == "vault" and args[1] == "list":
    time.sleep(float(opts["sleep_vault"]))

if opts.get("interactive_prompt_stderr") and len(args) >= 2 and args[0] == "vault" and args[1] == "list":
    sys.stderr.write("No accounts configured for use with 1Password CLI.\nDo you want to add an account manually now? [Y/n] ")
    sys.stderr.flush()
    time.sleep(30)
    sys.exit(1)

if opts.get("interactive_prompt_tty") and len(args) >= 2 and args[0] == "vault" and args[1] == "list":
    with open("/dev/tty", "w", encoding="utf-8") as tty:
        tty.write("Enter the password for alice@example.com at my.1password.com: ")
        tty.flush()
    time.sleep(30)
    sys.exit(1)

delay = float(opts.get("delay", 0))
if delay > 0:
    time.sleep(delay)

def want_json():
    if "--format" in args:
        idx = args.index("--format")
        if idx + 1 < len(args) and args[idx + 1] == "json":
            return True
    for a in args:
        if a == "--format=json":
            return True
    return os.environ.get("OP_FORMAT", "").lower() == "json"

if args[:2] == ["whoami", "--format"] or args == ["whoami"]:
    data = {"url": "https://my.1password.com", "email": "dev@example.com", "user_uuid": "u-1", "account_uuid": "a-1"}
    if want_json():
        print(json.dumps(data))
    else:
        print("URL: https://my.1password.com\nEmail: dev@example.com")
    sys.exit(0)

if args[:2] == ["account", "list"]:
    data = [{"url": "https://my.1password.com", "email": "dev@example.com", "user_uuid": "u-1", "account_uuid": "a-1"}]
    if want_json():
        print(json.dumps(data))
    else:
        print("URL EMAIL USER ID\nhttps://my.1password.com dev@example.com u-1")
    sys.exit(0)

if args[:2] == ["vault", "list"]:
    data = [{"id": "v1", "name": "Personal"}]
    if opts.get("include_broken_vault"):
        data.append({"id": "v-broken", "name": "BrokenShared"})
    if want_json():
        print(json.dumps(data))
    else:
        print("ID NAME\nv1 Personal")
    sys.exit(0)

if args[:2] == ["vault", "get"]:
    print(json.dumps({"id": "v1", "name": "Personal", "description": "Primary vault", "items": 5, "type": "USER_CREATED"}))
    sys.exit(0)

if args[:3] == ["vault", "user", "list"]:
    print("ID NAME ROLE\nu-1 Alice ADMIN")
    sys.exit(0)

ALL_ITEMS = [
    {
        "id": "item1111111111111111111111",
        "title": "GitLab",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "LOGIN",
        "version": 2 if opts.get("bump_gitlab") else 1,
        "updated_at": "2026-12-10T12:00:00Z" if opts.get("bump_gitlab") else "2026-12-10T10:00:00Z",
        "tags": ["dev/ci", "infra"],
        "favorite": True,
        "fields": [
            {"id": "username", "type": "STRING", "purpose": "USERNAME", "label": "username", "value": "alice", "reference": "op://Personal/GitLab/username"},
            {"id": "password", "type": "CONCEALED", "purpose": "PASSWORD", "label": "password", "value": "s3cr3t-v2!" if opts.get("bump_gitlab") else "s3cr3t-pass!", "reference": "op://Personal/GitLab/password"},
            {"id": "otp1", "type": "OTP", "label": "one-time password", "value": "otpauth://totp/GitLab?secret=ABCDEF", "totp": "654321"},
            {"id": "tok1", "type": "CONCEALED", "label": "token", "section": {"id": "s1", "label": "API"}, "value": "glpat-xyz", "reference": "op://Personal/GitLab/API/token"},
        ],
    },
    {
        "id": "db222222222222222222222222",
        "title": "Prod DB",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "DATABASE",
        "version": 1,
        "updated_at": "2026-12-10T10:00:00Z",
        "tags": ["ops"],
        "favorite": False,
        "fields": [
            {"id": "host", "type": "STRING", "label": "hostname", "value": "db.internal"},
            {"id": "password", "type": "CONCEALED", "label": "password", "value": "db-pass-99"},
        ],
    },
    {
        "id": "ssh55555555555555555555555",
        "title": "Prod SSH Key",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "SSH_KEY",
        "version": 1,
        "updated_at": "2026-12-10T10:00:00Z",
        "tags": ["ops"],
        "favorite": False,
        "fields": [
            {"id": "public_key", "type": "STRING", "label": "public key", "value": "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5"},
            {"id": "private_key", "type": "SSHKEY", "label": "private key", "value": "-----BEGIN OPENSSH PRIVATE KEY-----\nsecret-key-body\n-----END OPENSSH PRIVATE KEY-----"},
        ],
    },
    {
        "id": "cc333333333333333333333333",
        "title": "Visa Card",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "CREDIT_CARD",
        "version": 1,
        "updated_at": "2026-12-10T10:00:00Z",
        "tags": ["finance"],
        "favorite": False,
        "fields": [
            {"id": "ccnum", "type": "CONCEALED", "label": "number", "value": "4111-1111-1111-1111"},
        ],
    },
    {
        "id": "bk444444444444444444444444",
        "title": "ICBC Bank",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "BANK_ACCOUNT",
        "version": 1,
        "updated_at": "2026-12-10T10:00:00Z",
        "tags": ["finance"],
        "favorite": False,
        "fields": [
            {"id": "acct", "type": "CONCEALED", "label": "accountNumber", "value": "6222-0000"},
        ],
    },
]
if opts.get("drop_db"):
    ALL_ITEMS = [it for it in ALL_ITEMS if it["id"] != "db222222222222222222222222"]
if opts.get("add_new_item"):
    ALL_ITEMS.append({
        "id": "new77777777777777777777777",
        "title": "New API Key",
        "vault": {"id": "v1", "name": "Personal"},
        "category": "API_CREDENTIAL",
        "version": 1,
        "updated_at": "2026-12-10T12:05:00Z",
        "tags": ["dev"],
        "favorite": False,
        "fields": [
            {"id": "cred", "type": "CONCEALED", "label": "credential", "value": "ak-fresh-777"},
        ],
    })

if args[:2] == ["item", "list"]:
    vault_arg = ""
    for i, a in enumerate(args):
        if a == "--vault" and i + 1 < len(args):
            vault_arg = args[i + 1]
        elif a.startswith("--vault="):
            vault_arg = a.split("=", 1)[1]
    if opts.get("fail_all_vaults_list") and not vault_arg:
        print('[ERROR] failed to get all items from all vaults: Get "/api/v1/vault/v-broken/items": EOF', file=sys.stderr)
        sys.exit(1)
    if vault_arg == "v-broken":
        print('[ERROR] vault v-broken unavailable', file=sys.stderr)
        sys.exit(1)
    # Intentionally return ALL items (including Credit Card & Bank Account) to prove
    # our Go vaultindex strictly filters them out even if upstream returns them!
    summaries = []
    for it in ALL_ITEMS:
        s = {k: v for k, v in it.items() if k != "fields"}
        summaries.append(s)
    if "--include-archive" in args or os.environ.get("OP_INCLUDE_ARCHIVE", "").lower() in ("1", "true"):
        summaries.append({
            "id": "ar666666666666666666666666",
            "title": "Archived Secret",
            "vault": {"id": "v1", "name": "Personal"},
            "category": "LOGIN",
            "state": "ARCHIVED",
        })
    if want_json():
        print(json.dumps(summaries))
    else:
        for s in summaries:
            print(f"{s['id']} {s['title']} {s['category']}")
    sys.exit(0)

if args[:2] == ["item", "get"]:
    if "--otp" in args:
        print("654321")
        sys.exit(0)
    target = args[2] if len(args) >= 3 else ""
    if target == "-":
        raw_in = sys.stdin.read().strip()
        wanted = []
        if raw_in.startswith("["):
            for obj in json.loads(raw_in):
                if isinstance(obj, dict) and obj.get("id"):
                    wanted.append(obj["id"])
        else:
            for line in raw_in.splitlines():
                if line.strip():
                    wanted.append(line.strip())
        found_any = False
        for wid in wanted:
            for it in ALL_ITEMS:
                if it["id"] == wid or it["title"].lower() == wid.lower():
                    print(json.dumps(it), flush=True)
                    found_any = True
                    break
        sys.exit(0 if found_any else 1)
    for it in ALL_ITEMS:
        if it["id"] == target or it["title"].lower() == target.lower():
            if want_json():
                print(json.dumps(it))
            else:
                print(f"ID:          {it['id']}")
                print(f"Title:       {it['title']}")
                print(f"Vault:       {it['vault']['name']} ({it['vault']['id']})")
                print(f"Category:    {it['category']}")
                for f in it.get("fields", []):
                    print(f"  {f['label']}:    {f['value']}")
            sys.exit(0)
    print("item not found", file=sys.stderr)
    sys.exit(1)

if args[:1] == ["read"]:
    ref = args[-1]
    if "one-time" in ref or "attribute=otp" in ref:
        print("654321")
        sys.exit(0)
    if ref == "op://Personal/GitLab/password":
        print("s3cr3t-pass!")
        sys.exit(0)
    if ref == "op://Personal/Prod DB/password":
        print("db-pass-99")
        sys.exit(0)
    print("read-fallback:" + ref)
    sys.exit(0)

if args[:2] == ["item", "edit"]:
    print("edited")
    sys.exit(0)

print("passthrough:" + " ".join(args))
'''


class Runner:
    def __init__(self):
        self.passed = 0
        self.failed = 0
        self.results = []
        self.tmpdir = Path(tempfile.mkdtemp(prefix="opv-", dir="/tmp"))
        self.sock_dir = self.tmpdir / "s"
        self.sock_path = self.sock_dir / "d.sock"
        self.cfg_path = self.tmpdir / "cfg" / "config.json"
        self.analytics_db = self.tmpdir / "analytics.db"
        self.fake_op = self.tmpdir / "fake-op"
        self.fake_log = self.tmpdir / "fake-op.log"
        self.fake_opts = self.tmpdir / "fake-op-opts.json"
        self.op_symlink = self.tmpdir / "bin" / "op"
        self.cli_copy = self.tmpdir / "bin" / "1password-cli-cache"
        self.export_dir = Path(os.environ.get("OP_VERIFY_EXPORT_DIR", "")) if os.environ.get("OP_VERIFY_EXPORT_DIR") else None

    def set_fake_opts(self, **kwargs):
        self.fake_opts.write_text(json.dumps(kwargs), encoding="utf-8")

    def setup(self):
        (self.tmpdir / "bin").mkdir(parents=True, exist_ok=True)
        shutil.copy2(BIN_PATH, self.cli_copy)
        os.chmod(self.cli_copy, 0o755)
        self.op_symlink.symlink_to(self.cli_copy)

        script = (
            FAKE_OP_SCRIPT
            .replace("__LOG_PATH__", str(self.fake_log))
            .replace("__OPTS_PATH__", str(self.fake_opts))
        )
        self.fake_op.write_text(script, encoding="utf-8")
        os.chmod(self.fake_op, 0o755)
        self.fake_log.write_text("", encoding="utf-8")
        self.set_fake_opts()

    def cleanup(self):
        try:
            self.cli(["stop"])
        except Exception:
            pass
        shutil.rmtree(self.tmpdir, ignore_errors=True)

    def env(self, extra=None):
        e = os.environ.copy()
        e["OP_CACHE_SOCK"] = str(self.sock_path)
        e["OP_CACHE_CONFIG"] = str(self.cfg_path)
        e["OP_CACHE_ANALYTICS_DB"] = str(self.analytics_db)
        e["OP_REAL_BIN"] = str(self.fake_op)
        e["FAKE_OP_LOG"] = str(self.fake_log)
        e["PATH"] = f"{self.tmpdir / 'bin'}:{e.get('PATH', '/usr/bin:/bin')}"
        e.pop("OP_CACHE_ACTIVE", None)
        e.pop("OP_NO_CACHE", None)
        if extra:
            e.update(extra)
        return e

    def cli(self, args, extra_env=None, timeout=15):
        return subprocess.run(
            [str(self.cli_copy)] + args,
            env=self.env(extra_env),
            capture_output=True,
            text=True,
            timeout=timeout,
        )

    def op(self, args, extra_env=None, timeout=15):
        return subprocess.run(
            [str(self.op_symlink)] + args,
            env=self.env(extra_env),
            capture_output=True,
            text=True,
            timeout=timeout,
        )

    def fake_calls(self):
        lines = [l for l in self.fake_log.read_text(encoding="utf-8").splitlines() if l.strip()]
        return [json.loads(l) for l in lines]

    def reset_fake_log(self):
        self.fake_log.write_text("", encoding="utf-8")

    def status_json(self, fast=True):
        args = ["status", "--json"] + (["--fast"] if fast else [])
        p = self.cli(args)
        assert p.returncode == 0, f"status failed: {p.stderr}"
        return json.loads(p.stdout), p.stdout

    def send_raw_socket(self, obj):
        s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        s.settimeout(2.0)
        s.connect(str(self.sock_path))
        t0 = time.perf_counter()
        s.sendall((json.dumps(obj) + "\n").encode("utf-8"))
        data = b""
        while not data.endswith(b"\n"):
            chunk = s.recv(4096)
            if not chunk:
                break
            data += chunk
        dt_ms = (time.perf_counter() - t0) * 1000
        s.close()
        return json.loads(data.decode("utf-8")), dt_ms

    def check(self, name, fn):
        try:
            detail = fn()
            self.passed += 1
            self.results.append((True, name, detail or ""))
            print(f"  [PASS] {name}" + (f" ({detail})" if detail else ""))
        except Exception as exc:
            self.failed += 1
            self.results.append((False, name, str(exc)))
            print(f"  [FAIL] {name}: {exc}")

    def export_payload(self, name, raw_json):
        if self.export_dir:
            self.export_dir.mkdir(parents=True, exist_ok=True)
            (self.export_dir / f"{name}.json").write_text(raw_json, encoding="utf-8")

    def run_all(self):
        print(f"=== Isolated E2E Suite ({BIN_PATH}) ===")
        self.setup()
        try:
            # 0. Stopped state JSON export
            def t_stopped():
                st, raw = self.status_json(fast=True)
                assert st["running"] is False
                self.export_payload("01_stopped", raw)
                return f"v{st['version']}"
            self.check("Daemon stopped status --json", t_stopped)

            # 1. Start daemon + socket permissions
            def t_start_perms():
                p = self.cli(["start"])
                assert p.returncode == 0, p.stderr
                dir_mode = stat.S_IMODE(os.lstat(self.sock_dir).st_mode)
                sock_mode = stat.S_IMODE(os.lstat(self.sock_path).st_mode)
                assert dir_mode == 0o700, f"dir mode {oct(dir_mode)}"
                assert sock_mode == 0o600, f"sock mode {oct(sock_mode)}"
                assert (self.sock_dir / "daemon.lock").exists()
                st, raw = self.status_json(fast=True)
                assert st["running"] is True
                self.export_payload("02_running_empty", raw)
                return f"pid={st['pid']} dir=0700 sock=0600"
            self.check("Daemon start + 0700/0600 socket & flock security", t_start_perms)

            # 2. Config persistence & preauth defaults
            def t_config():
                p = self.cli([
                    "config", "set",
                    "--ttl=6h", "--list-ttl=90s", "--inflight=200s",
                    "--max-entries=256", "--clear-on-lock=true",
                    "--preauth-scope=work", "--preauth-ttl=8h", "--preauth-keep-on-lock=true",
                ])
                assert p.returncode == 0, p.stderr
                cfg_mode = stat.S_IMODE(os.lstat(self.cfg_path).st_mode)
                assert cfg_mode == 0o600, f"config mode {oct(cfg_mode)}"
                st, _ = self.status_json(fast=True)
                c = st["config"]
                assert c["ttl_seconds"] == 21600
                assert c["list_ttl_seconds"] == 90
                assert c["inflight_timeout_seconds"] == 200
                assert c["max_entries"] == 256
                assert c["preauth_scope"] == "work"
                assert c["preauth_ttl_seconds"] == 28800
                assert c["preauth_keep_on_lock"] is True
                return "config 0600 + all preauth fields persisted"
            self.check("Config set/reload/persistence (0600)", t_config)

            # 3. Detached preauth via daemon RPC + live progress + exclusion + OTP strip
            def t_preauth_detach():
                self.reset_fake_log()
                self.set_fake_opts(delay=0.15)
                p = self.cli(["preauth", "--detach", "--scope=work", "--ttl=8h", "--keep-on-lock=true"])
                assert p.returncode == 0, p.stderr

                saw_running = False
                deadline = time.time() + 15
                while time.time() < deadline:
                    st, raw = self.status_json(fast=True)
                    prog = st.get("preauth_progress") or {}
                    if prog.get("running"):
                        saw_running = True
                        self.export_payload("03_preauth_running", raw)
                    if not prog.get("running") and (st.get("snapshot") or {}).get("active"):
                        break
                    time.sleep(0.08)
                self.set_fake_opts()

                st, raw = self.status_json(fast=True)
                snap = st["snapshot"]
                assert snap["active"] is True, f"snapshot not active: {st}"
                assert snap["item_count"] == 3, f"expected 3 non-financial items (GitLab + Prod DB + Prod SSH Key), got {snap['item_count']}"
                titles = [it["title"] for it in snap.get("items", [])]
                assert "GitLab" in titles and "Prod DB" in titles and "Prod SSH Key" in titles, f"unexpected titles: {titles}"
                assert "Visa Card" not in titles and "ICBC Bank" not in titles, f"financial items leaked: {titles}"
                assert snap["keep_on_lock"] is True
                # Verify caller attribution is NOT 'op' or '.loc'
                pre_evs = [e for e in st["recent_events"] if e["outcome"] == "preauth"]
                assert pre_evs and pre_evs[0]["caller"] == "本应用 · 预授权", f"bad preauth caller: {pre_evs}"
                # Verify batched streaming (`op item get - --format json`) was used instead of N per-item spawns
                calls = self.fake_calls()
                batch_gets = [c for c in calls if c[:3] == ["item", "get", "-"]]
                single_gets = [c for c in calls if c[:2] == ["item", "get"] and len(c) >= 3 and c[2] != "-"]
                assert len(batch_gets) == 1, f"expected 1 batched `item get -` call, got {batch_gets} (all={calls})"
                assert len(single_gets) == 0, f"expected 0 single-item fallback calls, got {single_gets}"
                self.export_payload("04_preauth_active", raw)
                return f"items={snap['item_count']} batch_calls={len(batch_gets)} excluded_bank_card=OK saw_progress={saw_running}"
            self.check("Detached preauth (daemon RPC + PTY + batched streaming + exclude bank/card + progress)", t_preauth_detach)

            # 4. Full query hit matrix: 0 upstream fake-op calls!
            def t_hit_matrix():
                self.reset_fake_log()
                queries = [
                    (["whoami"], None, lambda o: "dev@example.com" in o),
                    (["whoami", "--format", "json"], None, lambda o: '"account_uuid":"a-1"' in o or '"account_uuid": "a-1"' in o),
                    (["account", "list"], None, lambda o: "dev@example.com" in o),
                    (["account", "list", "--format", "json"], None, lambda o: "dev@example.com" in o),
                    (["vault", "list"], None, lambda o: "Personal" in o),
                    (["vault", "list", "--format", "json"], None, lambda o: '"Personal"' in o),
                    (["item", "list"], None, lambda o: "GitLab" in o and "Visa" not in o),
                    (["item", "list", "--tags", "dev", "--format", "json"], None, lambda o: "GitLab" in o and "Prod DB" not in o),
                    (["item", "list", "--categories", "Database", "--format", "json"], None, lambda o: "Prod DB" in o and "GitLab" not in o),
                    (["item", "get", "GitLab"], None, lambda o: "alice" in o and "s3cr3t-pass!" not in o and "otpauth://" not in o and "654321" not in o),
                    (["item", "get", "GitLab", "--reveal"], None, lambda o: "s3cr3t-pass!" in o and "654321" not in o),
                    (["item", "get", "GitLab"], {"OP_FORMAT": "json"}, lambda o: '"s3cr3t-pass!"' in o and '"title"' in o),
                    (["item", "get", "item1111111111111111111111", "--format", "json"], None, lambda o: "s3cr3t-pass!" in o and "otpauth://" not in o and "654321" not in o),
                    (["item", "get", "GitLab", "--fields", "label=password"], None, lambda o: "s3cr3t-pass!" not in o and "--reveal" in o),
                    (["item", "get", "GitLab", "--fields", "label=password", "--reveal"], None, lambda o: o == "s3cr3t-pass!\n"),
                    (["item", "get", "GitLab", "--fields", "username,password", "--reveal"], None, lambda o: o == "alice,s3cr3t-pass!\n"),
                    (["item", "get", "GitLab", "--fields", "username", "--fields", "password", "--reveal"], None, lambda o: o == "alice,s3cr3t-pass!\n"),
                    (["item", "get", "GitLab", "--fields", "label=password", "--format", "json"], None, lambda o: '"s3cr3t-pass!"' in o),
                    (["item", "get", "Prod SSH Key"], None, lambda o: "ssh-ed25519" in o and "secret-key-body" not in o),
                    (["item", "get", "Prod SSH Key", "--reveal"], None, lambda o: "secret-key-body" in o),
                    (["read", "op://Personal/GitLab/password"], None, lambda o: o == "s3cr3t-pass!\n"),
                    (["read", "-n", "op://Personal/GitLab/API/token"], None, lambda o: o == "glpat-xyz"),
                ]
                for args, extra_env, pred in queries:
                    p = self.op(args, extra_env=extra_env)
                    assert p.returncode == 0, f"op {args} failed rc={p.returncode} err={p.stderr}"
                    assert pred(p.stdout), f"op {args} unexpected stdout={p.stdout!r}"
                calls = self.fake_calls()
                assert len(calls) == 0, f"expected 0 upstream op calls, got {calls}"
                # Verify vault get preserves full official schema via on-demand cache (1 upstream call, then cached)
                pv1 = self.op(["vault", "get", "Personal", "--format", "json"])
                assert pv1.returncode == 0 and '"Primary vault"' in pv1.stdout
                pv2 = self.op(["vault", "get", "Personal", "--format", "json"])
                assert pv2.returncode == 0 and '"Primary vault"' in pv2.stdout
                assert len(self.fake_calls()) == 1, f"vault get should hit on-demand cache on 2nd call: {self.fake_calls()}"
                # Verify UUID query logged real title 'GitLab (Personal)' in audit!
                st, _ = self.status_json(fast=True)
                hints = [e["target_hint"] for e in st["recent_events"]]
                assert "GitLab (Personal)" in hints, f"UUID not resolved to title in audit: {hints}"
                assert "item1111111111111111111111" not in hints, f"raw UUID leaked into audit: {hints}"
                return f"{len(queries)}/{len(queries)} RAM hits + OP_FORMAT + SSHKEY mask + repeated --fields + vault get schema"
            self.check("Full 22-command hit matrix (0 upstream + SSHKEY mask + OP_FORMAT + repeated --fields)", t_hit_matrix)

            # 5. Security & Compatibility fallbacks (MUST hit real op & NEVER cache sensitive categories!)
            def t_fallbacks():
                self.reset_fake_log()
                # Under default `agents` miss policy, non-TTY blind probes for items outside snapshot
                # fast-fail locally without touching real op; explicit OP_CACHE_ALLOW_MISS_FALLBACK=1
                # still reaches real op and MUST NEVER cache sensitive categories on-demand!
                p_shielded = self.op(["item", "get", "Visa Card", "--format", "json"])
                assert p_shielded.returncode != 0 and len(self.fake_calls()) == 0, (
                    f"expected default agents policy to shield non-TTY miss: rc={p_shielded.returncode} calls={self.fake_calls()}"
                )
                # Excluded Credit Card (JSON & human-readable) with fallback enabled -> MUST hit real op EVERY time (never cached on-demand!)
                for _ in range(2):
                    p1 = self.op(["item", "get", "Visa Card", "--format", "json"], extra_env={"OP_CACHE_ALLOW_MISS_FALLBACK": "1"})
                    assert p1.returncode == 0 and "4111-1111" in p1.stdout
                    p1h = self.op(["item", "get", "Visa Card"], extra_env={"OP_CACHE_ALLOW_MISS_FALLBACK": "1"})
                    assert p1h.returncode == 0 and "CREDIT_CARD" in p1h.stdout
                # Excluded category list -> MUST hit real op EVERY time (never cached on-demand!)
                for _ in range(2):
                    p2 = self.op(["item", "list", "--categories", "Credit Card", "--format", "json"])
                    assert p2.returncode == 0 and "Visa Card" in p2.stdout
                # Live OTP -> MUST passthrough to real op (and never cache!)
                p3 = self.op(["item", "get", "GitLab", "--otp"])
                assert p3.returncode == 0 and "654321" in p3.stdout
                p4 = self.op(["read", "op://Personal/GitLab/one-time password"])
                assert p4.returncode == 0 and "654321" in p4.stdout
                p5 = self.op(["read", "op://Personal/GitLab/password?attribute=otp"])
                assert p5.returncode == 0 and "654321" in p5.stdout
                # Unknown future flag -> MUST passthrough
                p6 = self.op(["item", "get", "GitLab", "--future-flag"])
                assert p6.returncode == 0
                # OP_NO_CACHE=1 -> MUST passthrough
                p7 = self.op(["item", "get", "GitLab", "--format", "json"], extra_env={"OP_NO_CACHE": "1"})
                assert p7.returncode == 0
                # OP_INCLUDE_ARCHIVE=true -> MUST bypass snapshot & hit real op
                p8 = self.op(["item", "list", "--format", "json"], extra_env={"OP_INCLUDE_ARCHIVE": "true"})
                assert p8.returncode == 0 and "Archived Secret" in p8.stdout
                # 3-word read-only command (`vault user list`) -> MUST passthrough WITHOUT wiping snapshot!
                p9 = self.op(["vault", "user", "list", "Personal"])
                assert p9.returncode == 0 and "Alice" in p9.stdout
                calls = self.fake_calls()
                assert len(calls) == 13, f"expected 13 upstream fallback calls, got {len(calls)}: {calls}"
                # Verify Visa Card / Credit Card were NEVER stored in on-demand cache, and snapshot is STILL active!
                st, _ = self.status_json(fast=True)
                assert st["snapshot"]["active"] is True, "3-word read-only command unexpectedly wiped snapshot!"
                cached_hints = [it["target_hint"] + " " + it["summary"] for it in st.get("items", [])]
                assert all("Visa Card" not in h and "Credit Card" not in h for h in cached_hints), f"sensitive card cached on-demand: {cached_hints}"
                return "13/13 fallbacks hit real op; 0 bank/card cached on-demand; 3-word list preserved snapshot"
            self.check("Excluded bank/card never cached + OTP + OP_INCLUDE_ARCHIVE + 3-word passthrough", t_fallbacks)

            # 6. Caller script name attribution (never '.loc')
            def t_caller_script():
                script = self.tmpdir / "my_deploy_helper.py"
                script.write_text(
                    "import subprocess, sys\n"
                    "subprocess.check_call([sys.argv[1], 'read', 'op://Personal/GitLab/password'], stdout=subprocess.DEVNULL)\n",
                    encoding="utf-8",
                )
                subprocess.check_call([sys.executable, str(script), str(self.op_symlink)], env=self.env())
                st, _ = self.status_json(fast=True)
                top = st["recent_events"][0]
                assert "my_deploy_helper.py" in top["caller"], f"expected script name in caller, got {top}"
                assert ".loc" not in top["caller"], f"truncated .loc bug still present: {top}"
                return f"caller={top['caller']!r}"
            self.check("Caller attribution resolves Python script name (no .loc truncation)", t_caller_script)

            # 7. Single-item removal from encrypted index (`delete-index` + Incomplete list fallback)
            def t_delete_index():
                # Ensure a fresh 3-item snapshot (Test 5's OP_NO_CACHE=1 bypass read intentionally evicted GitLab).
                p_pre = self.cli(["preauth", "--scope=work", "--ttl=4h", "--keep-on-lock=true"])
                assert p_pre.returncode == 0, p_pre.stderr
                self.reset_fake_log()
                p = self.cli(["delete-index", "item1111111111111111111111"])
                assert p.returncode == 0, p.stderr
                st, _ = self.status_json(fast=True)
                assert st["snapshot"]["item_count"] == 2
                # Prod DB must STILL hit RAM (0 upstream calls)
                p_db = self.op(["item", "get", "Prod DB", "--format", "json"])
                assert p_db.returncode == 0 and "db-pass-99" in p_db.stdout
                assert len(self.fake_calls()) == 0
                # Removed GitLab must now miss index and call real op!
                p_gl = self.op(["read", "op://Personal/GitLab/password"])
                assert p_gl.returncode == 0 and "s3cr3t-pass!" in p_gl.stdout
                assert len(self.fake_calls()) == 1
                # Because snapshot is now Incomplete, `op item list` MUST bypass snapshot & hit real op!
                p_ls = self.op(["item", "list", "--format", "json"])
                assert p_ls.returncode == 0 and "GitLab" in p_ls.stdout
                assert len(self.fake_calls()) == 2, f"incomplete snapshot should bypass item list: {self.fake_calls()}"
                return "GitLab removed, Prod DB hits RAM, incomplete item list falls back to real op"
            self.check("Single-item surgical removal + incomplete snapshot item-list fallback", t_delete_index)

            # 8. On-demand entry cache (aligned to active snapshot expiry) + single-entry delete
            def t_ondemand_delete():
                st, raw = self.status_json(fast=True)
                assert len(st["items"]) >= 1, f"expected on-demand item from previous read: {st['items']}"
                read_items = [it for it in st["items"] if it["summary"] == "op read"]
                assert read_items, f"expected op read on-demand entry: {st['items']}"
                assert read_items[0]["expires_at"] == st["snapshot"]["expires_at"], (
                    f"on-demand read should align with snapshot expiry: {read_items[0]['expires_at']} != {st['snapshot']['expires_at']}"
                )
                self.export_payload("05_with_ondemand_and_index", raw)
                entry_id = st["items"][0]["id"]
                p = self.cli(["delete", entry_id])
                assert p.returncode == 0
                st2, _ = self.status_json(fast=True)
                assert all(it["id"] != entry_id for it in st2["items"])
                return f"aligned expiry + deleted {entry_id}"
            self.check("On-demand entry expiry alignment + single delete", t_ondemand_delete)

            # 9. Screen-lock: keep-on-lock shreds on-demand entries while preserving snapshot; clear_on_lock=false respected
            def t_lock_policy():
                # Ensure we have at least one on-demand entry alongside keep_on_lock=True snapshot
                p_od = self.op(["vault", "get", "Personal", "--format", "json"])
                assert p_od.returncode == 0
                st_pre, _ = self.status_json(fast=True)
                assert st_pre["entries"] >= 1 and st_pre["snapshot"]["active"] is True

                # Screen-lock with keep_on_lock=True: MUST shred on-demand entries while keeping snapshot!
                resp, _ = self.send_raw_socket({"op": "clear", "reason": "锁屏/休眠自动清空", "source": "screen_lock"})
                assert resp["status"] == "ok" and resp.get("cleared", 0) >= 1, f"expected on-demand shredded: {resp}"
                st, _ = self.status_json(fast=True)
                assert st["snapshot"]["active"] is True, "unattended keep_on_lock snapshot was cleared!"
                assert st["entries"] == 0, f"on-demand entries leaked across screen_lock: {st['entries']}"
                assert st["recent_events"][0]["outcome"] == "keep"

                # Deleting remaining snapshot items auto-retires snapshot cleanly
                for it in st["snapshot"]["items"]:
                    pr = self.cli(["delete-index", it["id"]])
                    assert pr.returncode == 0, pr.stderr
                st_retired, _ = self.status_json(fast=True)
                assert st_retired["snapshot"]["active"] is False, "deleting last index item did not retire snapshot"

                # Now re-preauth with keep_on_lock=False, test clear_on_lock=false respected by daemon
                p = self.cli(["preauth", "--scope=work", "--ttl=4h", "--keep-on-lock=false"])
                assert p.returncode == 0, p.stderr
                self.cli(["config", "set", "--clear-on-lock=false"])
                resp_skip, _ = self.send_raw_socket({"op": "clear", "reason": "锁屏/休眠自动清空", "source": "screen_lock"})
                assert resp_skip["status"] == "ok" and resp_skip.get("cleared", 0) == 0
                assert self.status_json(fast=True)[0]["snapshot"]["active"] is True, "clear_on_lock=false was ignored!"

                # Re-enable clear_on_lock=true -> screen_lock clears everything <1ms
                self.cli(["config", "set", "--clear-on-lock=true"])
                resp2, dt_ms2 = self.send_raw_socket({"op": "clear", "reason": "锁屏/休眠自动清空", "source": "screen_lock"})
                assert resp2["status"] == "ok" and resp2.get("cleared", 0) >= 1
                st2, _ = self.status_json(fast=True)
                assert st2["snapshot"]["active"] is False and st2["entries"] == 0

                # Screen-lock while ALREADY empty must NOT append noisy audit log!
                ev_before = len(st2["recent_events"])
                resp3, _ = self.send_raw_socket({"op": "clear", "reason": "锁屏/休眠自动清空", "source": "screen_lock"})
                assert resp3["status"] == "ok" and resp3.get("cleared", 0) == 0
                st3, _ = self.status_json(fast=True)
                assert len(st3["recent_events"]) == ev_before, "empty screen-lock polluted audit log!"
                return f"on_demand_shredded=OK auto_retire=OK clear_on_lock_off=OK normal_clear={dt_ms2:.2f}ms"
            self.check("Screen-lock (keep-on-lock shreds on-demand + auto-retire + clear_on_lock=false)", t_lock_policy)

            # 10. Surgical mutation invalidation + OP_NO_CACHE=1 bypass eviction + global mutate full clear + zero-spam
            def t_mutate():
                p = self.cli(["preauth", "--scope=work", "--ttl=4h", "--keep-on-lock=true"])
                assert p.returncode == 0
                assert self.status_json(fast=True)[0]["snapshot"]["item_count"] == 3

                # 10a. op item create (including stdin `-`) and op item share preserve all 3 cached items!
                pc = self.op(["item", "create", "--category=login", "--title=Temp"])
                assert pc.returncode == 0
                pc_stdin = self.op(["item", "create", "--vault", "Personal", "-"])
                assert pc_stdin.returncode == 0
                ps_share = self.op(["item", "share", "GitLab", "--expires-in", "1h"])
                assert ps_share.returncode == 0
                st_c, _ = self.status_json(fast=True)
                assert st_c["snapshot"]["active"] is True and st_c["snapshot"]["item_count"] == 3, f"item create/share wiped snapshot: {st_c['snapshot']}"

                # 10b. OP_NO_CACHE=1 op item edit GitLab --reveal section.field[delete] evicts ONLY GitLab (2 items remain; Prod DB still hits RAM!)
                pe = self.op(["item", "edit", "GitLab", "--reveal", "section2.field5[delete]"], extra_env={"OP_NO_CACHE": "1"})
                assert pe.returncode == 0
                st_e, _ = self.status_json(fast=True)
                assert st_e["snapshot"]["active"] is True and st_e["snapshot"]["item_count"] == 2, f"item edit should evict only GitLab: {st_e['snapshot']}"
                before_calls = len(self.fake_calls())
                pr = self.op(["item", "get", "Prod DB", "--format", "json"])
                assert pr.returncode == 0 and "db-pass-99" in pr.stdout
                assert len(self.fake_calls()) == before_calls, "Prod DB should still hit RAM after editing GitLab"

                # 10c. Unchanged OP_NO_CACHE=1 full-JSON get preserves snapshot item (incl. SSH keys),
                #      while non-JSON bypass read (`op read`) still evicts only Prod DB and a subsequent
                #      normal full-JSON get self-heals Prod DB back into the active snapshot!
                pb_same = self.op(["item", "get", "Prod SSH Key", "--format", "json"], extra_env={"OP_NO_CACHE": "1"})
                assert pb_same.returncode == 0
                st_same, _ = self.status_json(fast=True)
                assert st_same["snapshot"]["active"] is True and st_same["snapshot"]["item_count"] == 2, f"unchanged bypass read must preserve Prod SSH Key: {st_same['snapshot']}"

                pb = self.op(["read", "op://Personal/Prod DB/password"], extra_env={"OP_NO_CACHE": "1"})
                assert pb.returncode == 0 and "db-pass-99" in pb.stdout
                st_b, _ = self.status_json(fast=True)
                assert st_b["snapshot"]["active"] is True and st_b["snapshot"]["item_count"] == 1, f"non-JSON bypass read should evict Prod DB: {st_b['snapshot']}"

                ph = self.op(["item", "get", "Prod DB", "--format", "json"])
                assert ph.returncode == 0 and "db-pass-99" in ph.stdout
                st_h, _ = self.status_json(fast=True)
                assert st_h["snapshot"]["active"] is True and st_h["snapshot"]["item_count"] == 2 and st_h["entries"] == 0, f"normal get should self-heal Prod DB into snapshot: {st_h}"

                # 10d. Global mutation (vault delete) still wipes entire remaining snapshot + entries and records last_snapshot_end!
                pg = self.op(["vault", "delete", "Work"], extra_env={"OP_NO_CACHE": "1"})
                assert pg.returncode == 0
                st_g, _ = self.status_json(fast=True)
                assert st_g["snapshot"]["active"] is False and st_g["entries"] == 0, f"global mutate must clear all: {st_g}"
                lse = st_g.get("last_snapshot_end") or {}
                assert lse.get("kind") == "mutation" and "vault delete" in lse.get("reason", ""), f"expected last_snapshot_end mutation: {lse}"

                # 10e. Zero-spam: mutating on empty cache does not append noisy 0-item clear events
                ev_before = len(st_g.get("recent_events") or [])
                pd = self.op(["item", "delete", "Ghost"])
                assert pd.returncode == 0
                st_d, _ = self.status_json(fast=True)
                assert len(st_d.get("recent_events") or []) == ev_before, "empty mutate polluted audit log"
                return "item create kept 3/3 + edit evicted 1/3 (Prod DB hit RAM) + bypass evicted 1 + vault delete cleared all + 0-spam"
            self.check("Surgical mutation invalidation, bypass eviction & zero-spam", t_mutate)

            # 11. Bare `preauth --detach` respects persisted config defaults + cancel-then-immediate-restart race
            def t_cancel_and_defaults():
                # Persist custom preauth defaults and verify bare `preauth --detach` honors them
                p_cfg = self.cli(["config", "set", "--preauth-scope=dev", "--preauth-ttl=4h", "--preauth-keep-on-lock=false"])
                assert p_cfg.returncode == 0, p_cfg.stderr
                p_bare = self.cli(["preauth", "--detach"])
                assert p_bare.returncode == 0, p_bare.stderr
                deadline = time.time() + 10
                while time.time() < deadline:
                    st, _ = self.status_json(fast=True)
                    if not (st.get("preauth_progress") or {}).get("running") and (st.get("snapshot") or {}).get("active"):
                        break
                    time.sleep(0.05)
                st_bare, _ = self.status_json(fast=True)
                snap_bare = st_bare["snapshot"]
                assert snap_bare["active"] is True
                assert snap_bare["scope"] == "dev", f"bare preauth ignored saved scope: {snap_bare}"
                assert snap_bare["ttl_seconds"] == 14400, f"bare preauth ignored saved ttl: {snap_bare}"
                assert snap_bare["keep_on_lock"] is False, f"bare preauth ignored saved keep_on_lock: {snap_bare}"
                self.cli(["clear"])

                # Cancel slow preauth then IMMEDIATELY restart fast preauth (generation guard test)
                self.set_fake_opts(sleep_vault=20)
                p = self.cli(["preauth", "--detach", "--scope=work", "--ttl=4h"])
                assert p.returncode == 0
                time.sleep(0.4)
                st_run, _ = self.status_json(fast=True)
                assert st_run["preauth_progress"]["running"] is True
                pc = self.cli(["preauth", "cancel"])
                assert pc.returncode == 0
                self.set_fake_opts()
                # Immediately start Run 2 without sleeping!
                p_fast = self.cli(["preauth", "--detach", "--scope=work", "--ttl=4h", "--keep-on-lock=true"])
                assert p_fast.returncode == 0, p_fast.stderr
                deadline = time.time() + 10
                while time.time() < deadline:
                    st2, raw2 = self.status_json(fast=True)
                    if not (st2.get("preauth_progress") or {}).get("running") and (st2.get("snapshot") or {}).get("active"):
                        break
                    time.sleep(0.05)
                st_after, raw_err = self.status_json(fast=True)
                assert st_after["preauth_progress"]["running"] is False
                assert st_after["preauth_progress"].get("last_error", "") == "", f"stale error from canceled Run 1: {st_after['preauth_progress']}"
                assert st_after["snapshot"]["active"] is True, "Run 2 clobbered by canceled Run 1!"
                self.export_payload("06_after_cancel_or_error", raw_err)
                # Ensure no lingering fake-op process referencing our temp dir!
                ps_out = subprocess.check_output(["ps", "-eo", "args="], text=True)
                lingering = [l for l in ps_out.splitlines() if str(self.fake_op) in l]
                assert len(lingering) == 0, f"lingering fake-op after cancel: {lingering}"
                return "bare defaults=OK cancel->immediate-restart=OK 0 zombies"
            self.check("Bare preauth config defaults + cancel-then-immediate-restart race (0 zombies)", t_cancel_and_defaults)

            # 12. Incremental sync (reuse unchanged, fetch only added/edited, prune deleted) + 7d TTL + resilient per-vault list fallback
            def t_incremental_and_resilient():
                self.set_fake_opts()
                self.cli(["clear"])
                p0 = self.cli(["preauth", "--scope=work", "--ttl=7d", "--keep-on-lock=true"])
                assert p0.returncode == 0, p0.stderr
                st0, _ = self.status_json(fast=True)
                assert st0["snapshot"]["active"] is True
                assert st0["snapshot"]["ttl_seconds"] == 604800, f"expected 7d TTL (604800), got {st0['snapshot']}"
                assert st0["snapshot"]["item_count"] == 3

                # Re-sync with zero changes -> MUST make 0 `item get` calls!
                self.reset_fake_log()
                p_noop = self.cli(["preauth", "--scope=work", "--ttl=7d", "--keep-on-lock=true"])
                assert p_noop.returncode == 0, p_noop.stderr
                noop_gets = [c for c in self.fake_calls() if c[:2] == ["item", "get"]]
                assert len(noop_gets) == 0, f"expected 0 `item get` calls when nothing changed, got {noop_gets}"

                # Simulate 1Password changes: +1 new item, 1 edited item (GitLab v2), -1 deleted item (Prod DB)
                self.set_fake_opts(add_new_item=True, bump_gitlab=True, drop_db=True)
                # Under default `agents` policy, non-TTY read of unsynced item is fast-failed with 0 upstream calls
                self.reset_fake_log()
                p_blocked_new = self.op(["item", "get", "New API Key", "--format", "json"])
                assert p_blocked_new.returncode != 0 and len(self.fake_calls()) == 0
                # With explicit miss fallback, reading an uncached new item flags new_items_detected=1!
                p_miss_new = self.op(
                    ["item", "get", "New API Key", "--format", "json"],
                    extra_env={"OP_CACHE_ALLOW_MISS_FALLBACK": "1"},
                )
                assert p_miss_new.returncode == 0 and "ak-fresh-777" in p_miss_new.stdout
                st_det, _ = self.status_json(fast=True)
                assert st_det["snapshot"].get("new_items_detected", 0) == 1, f"expected new_items_detected=1, got {st_det['snapshot']}"

                self.reset_fake_log()
                p_inc = self.cli(["preauth", "--scope=work", "--ttl=3d", "--keep-on-lock=true"])
                assert p_inc.returncode == 0, p_inc.stderr
                inc_gets = [c for c in self.fake_calls() if c[:2] == ["item", "get"]]
                assert len(inc_gets) == 1 and inc_gets[0][:3] == ["item", "get", "-"], f"expected 1 batch get for 2 changed items, got {inc_gets}"
                st1, _ = self.status_json(fast=True)
                assert st1["snapshot"]["ttl_seconds"] == 259200
                assert st1["snapshot"].get("new_items_detected", 0) == 0, f"expected new_items_detected reset to 0 after sync: {st1['snapshot']}"
                titles1 = sorted(it["title"] for it in st1["snapshot"]["items"])
                assert titles1 == ["GitLab", "New API Key", "Prod SSH Key"], f"unexpected incremental titles: {titles1}"

                # Verify updated secret, newly added secret, AND reused SSH key all hit RAM with 0 upstream calls!
                self.reset_fake_log()
                pg = self.op(["read", "op://Personal/GitLab/password"])
                assert pg.returncode == 0 and pg.stdout == "s3cr3t-v2!\n", f"expected updated password, got {pg.stdout!r}"
                pn = self.op(["read", "op://Personal/New API Key/credential"])
                assert pn.returncode == 0 and pn.stdout == "ak-fresh-777\n", f"expected new item secret, got {pn.stdout!r}"
                ps = self.op(["item", "get", "Prod SSH Key", "--reveal"])
                assert ps.returncode == 0 and "secret-key-body" in ps.stdout
                assert len(self.fake_calls()) == 0, f"expected 0 upstream calls after incremental sync, got {self.fake_calls()}"

                # Resilient per-vault item list fallback when all-vaults `item list` fails!
                self.set_fake_opts(include_broken_vault=True, fail_all_vaults_list=True)
                self.cli(["clear"])
                p_res = self.cli(["preauth", "--scope=work", "--ttl=4h", "--full"])
                assert p_res.returncode == 0, f"per-vault fallback should succeed: {p_res.stderr}"
                st_res, _ = self.status_json(fast=True)
                assert st_res["snapshot"]["active"] is True and st_res["snapshot"]["item_count"] == 3
                self.set_fake_opts()
                return "0-change=0 gets, +1/~1/-1 incremental=OK, 7d/3d TTL=OK, per-vault list fallback=OK"
            self.check("Incremental sync + 7d/3d TTL + resilient per-vault item list fallback", t_incremental_and_resilient)

            # 13. Pause toggle clears memory and bypasses cache
            def t_pause():
                self.set_fake_opts()
                self.cli(["preauth", "--scope=work", "--ttl=4h"])
                assert self.status_json(fast=True)[0]["snapshot"]["active"] is True
                self.cli(["config", "set", "--enabled=false"])
                st, _ = self.status_json(fast=True)
                assert st["config"]["enabled"] is False and st["snapshot"]["active"] is False
                self.reset_fake_log()
                self.op(["read", "op://Personal/GitLab/password"])
                assert len(self.fake_calls()) == 1
                self.cli(["config", "set", "--enabled=true"])
                return "disable cleared RAM & bypassed cache"
            self.check("Pause toggle clears RAM and restores cleanly", t_pause)

            # 14. 1Password readiness reporting + interactive-prompt stall guard (stderr & /dev/tty)
            def t_readiness_and_prompt_guard():
                st, _ = self.status_json(fast=True)
                rd = st.get("op_readiness") or {}
                assert rd.get("ready") is True and rd.get("code") == "ready", f"unexpected op_readiness: {rd}"

                # Missing `op` binary must fail fast with actionable guidance (never spin or fall back to host op)
                env_no_op = self.env()
                env_no_op["OP_REAL_BIN"] = str(self.tmpdir / "nonexistent-op-bin")
                t0 = time.time()
                p_no_op = subprocess.run(
                    [str(self.cli_copy), "preauth", "--scope=work", "--ttl=4h"],
                    env=env_no_op,
                    text=True,
                    capture_output=True,
                    timeout=10,
                )
                assert p_no_op.returncode != 0, "expected preauth without op to fail"
                assert "1Password CLI" in p_no_op.stderr, f"expected CLI guidance in stderr, got: {p_no_op.stderr!r}"
                assert (time.time() - t0) < 3.0, "missing op preflight took too long"

                # Interactive prompt on stderr must abort in <3s instead of hanging 30s/120s
                self.set_fake_opts(interactive_prompt_stderr=True)
                t1 = time.time()
                p_stderr = self.cli(["preauth", "--scope=work", "--ttl=4h"], timeout=15)
                dt_stderr = time.time() - t1
                assert p_stderr.returncode != 0, "expected interactive stderr prompt to fail"
                assert "CLI 集成" in p_stderr.stderr, f"expected CLI integration guidance, got: {p_stderr.stderr!r}"
                assert dt_stderr < 3.0, f"stderr prompt guard took too long: {dt_stderr:.2f}s"

                # Detached daemon preauth with interactive prompt must also finish fast and report last_error
                t1d = time.time()
                p_det = self.cli(["preauth", "--detach", "--scope=work", "--ttl=4h"], timeout=10)
                assert p_det.returncode == 0, p_det.stderr
                deadline = time.time() + 5
                st_det = None
                while time.time() < deadline:
                    st_det, _ = self.status_json(fast=True)
                    prog = st_det.get("preauth_progress") or {}
                    if not prog.get("running") and prog.get("last_error"):
                        break
                    time.sleep(0.05)
                dt_det = time.time() - t1d
                prog = (st_det or {}).get("preauth_progress") or {}
                assert prog.get("running") is False, f"detached preauth still running: {prog}"
                assert "CLI 集成" in prog.get("last_error", ""), f"expected CLI guidance in last_error: {prog}"
                assert dt_det < 4.0, f"detached prompt guard took too long: {dt_det:.2f}s"

                # Interactive prompt written directly to /dev/tty must also abort in <3s
                self.set_fake_opts(interactive_prompt_tty=True)
                t2 = time.time()
                p_tty = self.cli(["preauth", "--scope=work", "--ttl=4h"], timeout=15)
                dt_tty = time.time() - t2
                assert p_tty.returncode != 0, "expected interactive /dev/tty prompt to fail"
                assert "CLI 集成" in p_tty.stderr, f"expected CLI integration guidance on tty abort, got: {p_tty.stderr!r}"
                assert dt_tty < 3.0, f"tty prompt guard took too long: {dt_tty:.2f}s"

                self.set_fake_opts()
                return f"op_readiness=OK missing-op=fast stderr={dt_stderr:.2f}s detach={dt_det:.2f}s tty={dt_tty:.2f}s"
            self.check("1Password readiness preflight & interactive-prompt stall guard (stderr + /dev/tty)", t_readiness_and_prompt_guard)

            # 14b. Snapshot Miss Shield E2E (unknown_vault, fuzzy item_not_found, field_not_found, policy switching)
            def t_snapshot_miss_shield():
                self.set_fake_opts()
                p_pre = self.cli(["preauth", "--scope=work", "--ttl=4h", "--keep-on-lock=true"])
                assert p_pre.returncode == 0, p_pre.stderr
                st0, _ = self.status_json(fast=True)
                assert st0["config"].get("snapshot_miss_policy") == "agents", f"bad default policy: {st0['config']}"
                misses0 = st0["misses"]
                self.reset_fake_log()

                # 1) Blind vault guess -> 0 real op calls + available vaults hint
                pv = self.op(["item", "list", "--vault", "BlueIce-Dev"])
                assert pv.returncode == 1, f"expected exit 1, got {pv.returncode}"
                assert "Personal" in pv.stderr and "OP_NO_CACHE=1" in pv.stderr, f"unexpected stderr: {pv.stderr!r}"

                # 2) Fuzzy typo item title -> 0 real op calls + similar title hint without secret value
                pt = self.op(["read", "op://Personal/Prod-DB/password"])
                assert pt.returncode == 1, f"expected exit 1, got {pt.returncode}"
                assert "Prod DB" in pt.stderr and "db-pass-99" not in pt.stderr, f"unexpected stderr: {pt.stderr!r}"

                # 3) Missing field on cached item -> 0 real op calls
                pf = self.op(["read", "op://Personal/GitLab/nonexistent_field"])
                assert pf.returncode == 1, f"expected exit 1, got {pf.returncode}"
                assert "s3cr3t-pass!" not in pf.stderr, f"secret leaked in stderr: {pf.stderr!r}"
                assert len(self.fake_calls()) == 0, f"real op should not be called when shielded: {self.fake_calls()}"

                st1, _ = self.status_json(fast=True)
                assert st1["misses"] == misses0, f"blocked events must not inflate misses: {misses0} -> {st1['misses']}"
                blocked_evs = [e for e in st1["recent_events"] if e["outcome"] == "blocked"]
                assert len(blocked_evs) >= 3, f"expected >=3 blocked events: {st1['recent_events'][:6]}"

                # 4) Switching to passthrough allows non-TTY fallback; restoring agents persists cleanly
                pc1 = self.cli(["config", "set", "--snapshot-miss-policy=passthrough"])
                assert pc1.returncode == 0, pc1.stderr
                p_pass = self.op(["item", "list", "--vault", "BlueIce-Dev"])
                assert len(self.fake_calls()) >= 1, f"passthrough policy should call real op, rc={p_pass.returncode}"
                pc2 = self.cli(["config", "set", "--snapshot-miss-policy=agents"])
                assert pc2.returncode == 0, pc2.stderr
                return f"3/3 blind misses blocked (0 upstream, misses unchanged={misses0}) + policy toggle OK"
            self.check("Snapshot Miss Shield E2E (unknown_vault + fuzzy title + field_not_found + policy toggle)", t_snapshot_miss_shield)

            # 15. Persistent SQLite analytics report + cross-restart hydration
            def t_analytics_and_restart_stop():
                p_stats = self.cli(["stats", "--days=30", "--json"])
                assert p_stats.returncode == 0, p_stats.stderr
                rep = json.loads(p_stats.stdout)
                assert rep["summary"]["hits"] > 0, f"expected persisted hits > 0: {rep}"
                assert len(rep["daily"]) >= 1, f"expected daily rows: {rep}"
                assert rep["event_count"] > 0, f"expected event_count > 0: {rep}"
                self.export_payload("analytics_01_report", p_stats.stdout)

                st_before = self.status_json(fast=True)[0]
                pid1 = st_before["pid"]
                hits_before = st_before["hits"]
                p = self.cli(["restart"])
                assert p.returncode == 0, p.stderr
                st_after = self.status_json(fast=True)[0]
                pid2 = st_after["pid"]
                assert pid2 != pid1 and pid2 > 0
                assert st_after["hits"] >= hits_before and st_after["hits"] > 0, (
                    f"expected hydrated hits >= {hits_before} after restart, got {st_after['hits']}"
                )
                p2 = self.cli(["stop"])
                assert p2.returncode == 0
                assert not self.sock_path.exists()
                # Verify stopped CLI can still read persisted analytics directly from SQLite.
                p_stopped = self.cli(["stats", "--days=30", "--json"])
                assert p_stopped.returncode == 0, p_stopped.stderr
                rep_stopped = json.loads(p_stopped.stdout)
                assert rep_stopped["lifetime"]["hits"] >= hits_before
                return f"restarted {pid1}->{pid2}, hydrated hits={st_after['hits']}, stopped-read OK"
            self.check("SQLite analytics persistence, restart hydration & stop cleanup", t_analytics_and_restart_stop)

        finally:
            self.cleanup()

        print(f"\nE2E Summary: {self.passed} passed, {self.failed} failed")
        return 0 if self.failed == 0 else 1


if __name__ == "__main__":
    sys.exit(Runner().run_all())
