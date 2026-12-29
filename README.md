<div align="center">

<img src="docs/assets/app-icon.png" width="88" height="88" alt="1Password CLI Cache Icon" />

# 1password-cli-cache

**Pure in-memory AES-256-GCM cache for 1Password CLI (`op`) & SSH Agent + Native macOS Tahoe Liquid Glass App**

[![Release](https://img.shields.io/github/v/release/xiaoquanidea/1password-cli-cache?style=flat-square&logo=github)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![CI](https://img.shields.io/github/actions/workflow/status/xiaoquanidea/1password-cli-cache/ci.yml?style=flat-square&label=CI)](https://github.com/xiaoquanidea/1password-cli-cache/actions/workflows/ci.yml)
[![Platform](https://img.shields.io/badge/platform-macOS%2013%2B%20(Universal)-000000?style=flat-square&logo=apple)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![License](https://img.shields.io/github/license/xiaoquanidea/1password-cli-cache?style=flat-square)](LICENSE)

**English** · [简体中文](README.zh-CN.md)

</div>

---

Eliminate repetitive Touch ID prompts when terminals, scripts, `ssh`/`git`, and AI coding agents invoke `op` or 1Password SSH keys across fresh subshells—without splitting your `Personal`/`Private` vault or maintaining per-project `.env` files.

## Screenshots

<p align="center">
  <img src="docs/assets/screenshot-dashboard-en.png" width="760" alt="Dashboard Overview (Light Mode)" />
</p>

<table align="center">
  <tr>
    <td align="center" width="66%">
      <img src="docs/assets/screenshot-settings-dark-en.png" alt="Settings — Dark Mode & Language Switcher" />
      <br /><sub><b>Dark Mode & Settings</b> — Light / Dark / Auto theme, English / 中文 switcher, SSH Agent proxy</sub>
    </td>
    <td align="center" width="34%">
      <img src="docs/assets/screenshot-popover-en.png" width="275" alt="Menu Bar Quick Control Popover" />
      <br /><sub><b>Menu Bar Popover</b> — One-click Pre-Auth, live countdown & 4h–7d TTL</sub>
    </td>
  </tr>
</table>

## Quick Start (Homebrew)

Pull requests run automated CI tests, and each tagged or manual release (`release.yml`) builds Universal macOS binaries (both CLI & App), publishes a GitHub Release, and opens a PR to update the Homebrew Cask in this repository.

```bash
# One-command install & auto-setup (trusts ONLY this cask; installs CLI + macOS App + dedicated op shim + PATH + Gatekeeper)
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache && (brew trust --cask xiaoquanidea/1password-cli-cache/1password-cli-cache 2>/dev/null || true) && brew install --cask xiaoquanidea/1password-cli-cache/1password-cli-cache
```

Open a new terminal (or run `exec $SHELL`), then launch the App:

```bash
open -a "1Password CLI Cache"
1password-cli-cache doctor
```

> **Optional — Zero-Popup SSH / Git Agent**: Disabled by default so `~/.ssh/config` is never touched without your opt-in. Enable it in **Settings → Prompt-Free SSH / Git Agent** (or run `1password-cli-cache ssh-agent enable`), then click **Pre-Authorize** once. Requires 1Password Desktop's built-in SSH Agent to be enabled.
> - **Default (`match`)**: Uses OpenSSH `Match exec` for 0ms automatic fallback on stop/crash (requires OpenSSH).
> - **Compatible (`direct`)**: If your `PATH` `ssh` is a non-OpenSSH client such as [`trzsz-ssh` (`tssh`)](https://github.com/trzsz/trzsz-ssh) that skips `Match exec`, switch to **Direct (tssh)** in App Settings or run `1password-cli-cache ssh-agent enable --mode=direct`.

### Upgrade & Uninstall

```bash
# One-command upgrade (automatically refreshes shim & restarts daemon)
brew upgrade --cask 1password-cli-cache

# One-command uninstall (automatically stops daemon, restores ~/.ssh/config, removes shim & PATH block, quits App)
brew uninstall --cask 1password-cli-cache
```

## Highlights

- **100% Transparent to Terminals, Scripts & AI Agents**: Installs a dedicated `op`-only shim at `~/.local/share/1password-cli-cache/bin/op` (prepended at the end of `~/.zshenv`, `~/.zprofile`, and `~/.zshrc` so interactive terminals, non-interactive `zsh -c`, `zsh -lc`, and AI agents all hit the cache with zero side effects on other binaries).
- **Integrated In-Memory SSH Agent Cache Proxy (Zero-Popup `ssh` / `git`)**:
  - Signs Ed25519, RSA, and ECDSA SSH requests directly from encrypted RAM using your pre-authorized 1Password SSH keys (zero private keys ever touch disk, zero extra Go dependencies), and automatically falls back to cached RAM public keys when 1Password Desktop locks under keep-on-lock mode.
  - Supports two lossless `~/.ssh/config` routing modes **without touching your original 1Password `IdentityAgent` line**:
    - **`match` (default, OpenSSH)**: Native OpenSSH `Match exec`—automatically falls back to 1Password whenever the App is stopped, quits, or crashes.
    - **`direct` (opt-in, `tssh` / non-OpenSSH)**: Plain `Host *` rule compatible with clients like `trzsz-ssh` (`tssh`) that skip `Match exec`; clean stop restores `~/.ssh/config` and installs a failover symlink to 1Password.
- **One-Click Pre-Authorization & Smart Incremental Sync (Unattended Mode)**: Authenticate with Touch ID **once** before stepping away from your Mac. Fetches your chosen scope (`work` / `dev` / `all`) via concurrent batched streaming (`op item get -`) into an encrypted in-memory index—resolving `op read`, `op item get`, `op item list` (including `--categories`, `--vault`, `--tags`, `--favorite`, `OP_VAULT`), `op vault list`, `op account list`, and `op whoami` directly from RAM with TTLs up to **7 days** (`4h` / `8h` / `12h` / `24h` / `3d` / `7d`), automatic zero-leak incremental renewal (~1s when re-clicked), automatic skipping of financial/identity items, and live OTP stripping.
- **Native macOS Tahoe Liquid Glass Dashboard & Menu Bar App (Bilingual EN / 中文 · Light & Dark Themes)**:
  - Automatically follows macOS system language and appearance, or lets you manually switch **Auto / 中文 / English** and **Auto / Light / Dark** anytime in **Settings → General**.
  - Live KPI overview, interactive 12-hour Swift Charts hit/miss trend (hover/click any hour to drill down), `⌘1`–`⌘5` tab shortcuts, and click-to-inspect detail sheets.
  - Full caller attribution (resolves invoking Agent / script filename / `ssh` + real 1Password item title, never logging plaintext secrets).
  - Inspect every cached item (both pre-auth index & on-demand entries) and surgically evict any single item.
  - Synchronous `<1ms` RAM shredding on macOS screen lock, sleep, screensaver, and fast user switching (with optional unattended keep-on-lock retention for pre-auth index while still shredding on-demand entries).
  - Official `op` version drift alert and 15-minute pre-auth expiry notification.
- **Strict Security & Official CLI Compatibility**:
  - **Pure RAM only**: `RLIMIT_CORE=0`, separate `Mlock`-backed 32-byte AES-256-GCM keys for on-demand entries & pre-auth snapshot, explicit zeroing on clear/expiry/stop, `0700` dir + `0600` socket + `LOCAL_PEERCRED` same-UID auth.
  - **Never caches sensitive categories or live 2FA**: `Credit Card`, `Bank Account`, `Passport`, `Driver License`, `Social Security Number`, `Identity`, and all OTP/TOTP queries always fall through to official `op` (both in pre-auth and on-demand paths).
  - **Dual-whitelist forward compatibility & surgical invalidation**: Only known read-only commands and safe flags are cached. Any unknown future `op` command/flag, `op run`, `op inject`, `op document get`, `op plugin run`, `-o/--out-file`, or `--otp` transparently executes official `op`. Item edits/deletes surgically evict only the affected item, `op item create` / remote changes self-heal automatically on the next `op item list` (still excluding financial/identity categories), and vault-level mutations clear the cache safely.

## Security Model & Trade-offs

Like `ssh-agent` or `sudo` timestamp caching, any **non-sandboxed local process running under your same macOS user UID** can invoke `op` and read secrets that are currently unlocked in RAM during their TTL. Cross-user processes, App Store sandboxed apps, and remote hosts cannot access the socket. To minimize blast radius:

- Financial cards, identity documents, and live OTP codes are strictly excluded from RAM cache.
- Cached secrets and SSH private keys never touch disk (zero plaintext or ciphertext cache files). Non-sensitive usage counts & sanitized audit telemetry are persisted locally in SQLite (`~/.local/share/1password-cli-cache/analytics.db`, `0600`) for multi-day analytics—configurable, redactable (`--analytics-record-target-hint=false`), or disableable (`--analytics=false`).
- Every access is recorded in the audit timeline with caller process/script name and item title.
- Keep default on-demand caching for everyday desk work, and use one-click pre-auth (`dev` scope recommended) only when running unattended tasks.

## Management Commands

```bash
1password-cli-cache preauth [--scope=work|dev|all] [--ttl=8h] [--vault=...] [--tags=...] [--keep-on-lock=true]
1password-cli-cache status [--json] [--fast]   # Show daemon status, snapshot, stats, and audit log
1password-cli-cache stats [--days=30] [--json] # Show persistent multi-day SQLite analytics (subcommands: export, path, reset)
1password-cli-cache delete-index <item-id>     # Evict a single item from the pre-auth encrypted index
1password-cli-cache delete <entry-id>          # Evict a single on-demand cached entry
1password-cli-cache clear                      # Shred RAM keys and wipe all cached secrets immediately
1password-cli-cache shim install|uninstall|status  # Manage dedicated ~/.local/share/1password-cli-cache/bin/op shim & shell PATH
1password-cli-cache ssh-agent [enable [--mode=match|direct]|disable|mode <match|direct>|restore|status]  # Manage SSH Agent cache proxy & ~/.ssh/config
1password-cli-cache doctor                     # Diagnose PATH, official op, daemon, SSH Agent, and App status
1password-cli-cache config show|set|reset|ack-op-version
1password-cli-cache start|stop|restart         # Manage background daemon
1password-cli-cache real                       # Print resolved official op binary path
1password-cli-cache version                    # Print version
```

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `OP_CACHE_TTL` | config (`4h`) | Override on-demand cache lifetime (`2h`, `30m`, or seconds) |
| `OP_CACHE_CONFIG` | `~/.config/1password-cli-cache/config.json` | Override config file path |
| `OP_NO_CACHE=1` | unset | Bypass cache for a single command (single-item reads evict only that item's secret without clearing list cache) |
| `OP_CACHE_DISABLE=1` | unset | Alias for `OP_NO_CACHE=1` |
| `OP_CACHE_DEBUG=1` | unset | Print cache hit/miss/action diagnostics to stderr |
| `OP_REAL_BIN` | auto-detected | Explicit path to the official `op` binary |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | Override Unix domain socket path |
| `OP_CACHE_SSH_CONFIG` | `~/.ssh/config` | Override SSH config path (set `none` to skip editing `~/.ssh/config`) |
| `OP_CACHE_ANALYTICS_DB` | `~/.local/share/1password-cli-cache/analytics.db` | Override SQLite analytics DB path (set `none` or `off` to disable persistence) |

## Build from Source

- **CLI & test suite (`make install`, `make verify-all`)**: Requires macOS 13+, Go 1.25+, and Xcode Command Line Tools.
- **macOS SwiftUI App (`make build-app`, `make install-all`)**: Requires **full Xcode** (the macOS 27+ SDK / Swift 6.4+ requires `libSwiftUIMacros.dylib`, which is not included in standalone Command Line Tools). Users without full Xcode can install the prebuilt Universal App + CLI via Homebrew Cask above, or run `make install` for CLI-only.

```bash
make verify-all      # Run Go -race tests, isolated E2E suite, and Swift contract tests
make install         # Install CLI & shims only (works with Command Line Tools)
make install-all     # Install CLI + /Applications/1Password CLI Cache.app (requires full Xcode)
open -a "1Password CLI Cache"
```

## License

[MIT](LICENSE)
