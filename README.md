<div align="center">

<img src="docs/assets/icon.png" width="88" height="88" alt="1Password CLI Cache Icon" />

# 1password-cli-cache

**Pure in-memory AES-256-GCM read-through cache for 1Password CLI (`op`) + Native macOS Dashboard & Menu Bar App**

[![Release](https://img.shields.io/github/v/release/xiaoquanidea/1password-cli-cache?style=flat-square&logo=github)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![Build](https://img.shields.io/github/actions/workflow/status/xiaoquanidea/1password-cli-cache/release.yml?branch=main&style=flat-square&label=build)](https://github.com/xiaoquanidea/1password-cli-cache/actions/workflows/release.yml)
[![Platform](https://img.shields.io/badge/platform-macOS%2013%2B%20(Universal)-000000?style=flat-square&logo=apple)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![License](https://img.shields.io/github/license/xiaoquanidea/1password-cli-cache?style=flat-square)](LICENSE)

**English** · [简体中文](README.zh-CN.md)

</div>

---

Eliminate repetitive Touch ID prompts when terminals, scripts, and AI coding agents invoke `op` across fresh subshells—without splitting your `Private` vault or maintaining per-project `.env` files.

## Quick Start (Homebrew)

Every push to `main` automatically builds Universal macOS binaries, publishes a GitHub Release, and updates the Homebrew Formula & Cask in this repository.

```bash
# 1. Tap this repository (if prompted by Homebrew trust policy, run: brew trust xiaoquanidea/1password-cli-cache)
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache

# 2. Install CLI + optional macOS Dashboard & Menu Bar App
brew install --formula xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache

# 3. Install the transparent ~/.local/bin/op shim (does not overwrite official /opt/homebrew/bin/op)
onepassword-cli-cache shim install

# 4. Ensure ~/.local/bin precedes Homebrew in PATH (~/.zshrc)
export PATH="$HOME/.local/bin:$PATH"

# 5. Verify & open the App
onepassword-cli-cache doctor
open -a "1Password CLI Cache"
```

> **macOS Gatekeeper Note**: `1Password CLI Cache.app` is ad-hoc signed. Installing with `--no-quarantine` prevents first-launch Gatekeeper blocks. If already installed without that flag, run:
> ```bash
> xattr -dr com.apple.quarantine "/Applications/1Password CLI Cache.app"
> ```

### Upgrade & Uninstall

```bash
# Upgrade to the latest release
brew update
brew upgrade --formula xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew upgrade --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache
onepassword-cli-cache restart

# Uninstall completely
onepassword-cli-cache shim uninstall
brew uninstall --cask onepassword-cli-cache
brew uninstall onepassword-cli-cache
brew untap xiaoquanidea/1password-cli-cache
```

## Highlights

- **100% Transparent to Terminals, Scripts & AI Agents**: Installs a lightweight shim at `~/.local/bin/op` ahead of `/opt/homebrew/bin/op` in `PATH`. All existing tools keep calling `op` with zero configuration changes.
- **One-Click Pre-Authorization (Unattended Mode)**: Authenticate with Touch ID **once** before stepping away from your Mac. Fetches your chosen scope (`work` / `dev` / `all`) in parallel over a single shared PTY into an encrypted in-memory index—automatically skipping financial/identity items and stripping live OTP codes.
- **Native macOS Dashboard & Menu Bar App**:
  - Live KPI overview & 12-hour Swift Charts hit/miss trend.
  - Full caller attribution (resolves invoking Agent / script filename + real 1Password item title, never logging plaintext secrets).
  - Inspect every cached item (both pre-auth index & on-demand entries) and surgically evict any single item.
  - Synchronous `<1ms` RAM shredding on macOS screen lock, sleep, screensaver, and fast user switching (with optional unattended keep-on-lock retention for pre-auth index while still shredding on-demand entries).
  - Official `op` version drift alert and 15-minute pre-auth expiry notification.
- **Strict Security & Official CLI Compatibility**:
  - **Pure RAM only**: `RLIMIT_CORE=0`, separate `Mlock`-backed 32-byte AES-256-GCM keys for on-demand entries & pre-auth snapshot, explicit zeroing on clear/expiry/stop, `0700` dir + `0600` socket + `LOCAL_PEERCRED` same-UID auth.
  - **Never caches sensitive categories or live 2FA**: `Credit Card`, `Bank Account`, `Passport`, `Driver License`, `Social Security Number`, `Identity`, and all OTP/TOTP queries always fall through to official `op` (both in pre-auth and on-demand paths).
  - **Dual-whitelist forward compatibility**: Only known read-only commands and safe flags are cached. Any unknown future `op` command/flag, `op run`, `op inject`, `op document get`, `op plugin run`, `-o/--out-file`, or `--otp` transparently executes official `op`. Mutating commands automatically invalidate the cache.

## Security Model & Trade-offs

Like `ssh-agent` or `sudo` timestamp caching, any **non-sandboxed local process running under your same macOS user UID** can invoke `op` and read secrets that are currently unlocked in RAM during their TTL. Cross-user processes, App Store sandboxed apps, and remote hosts cannot access the socket. To minimize blast radius:

- Financial cards, identity documents, and live OTP codes are strictly excluded from RAM cache.
- Nothing is ever written to disk (zero plaintext or ciphertext cache files).
- Every access is recorded in the audit timeline with caller process/script name and item title.
- Keep default on-demand caching for everyday desk work, and use one-click pre-auth (`dev` scope recommended) only when running unattended tasks.

## Management Commands

```bash
onepassword-cli-cache preauth [--scope=work|dev|all] [--ttl=8h] [--keep-on-lock=true]
onepassword-cli-cache status [--json] [--fast]   # Show daemon status, snapshot, stats, and audit log
onepassword-cli-cache delete-index <item-id>     # Evict a single item from the pre-auth encrypted index
onepassword-cli-cache delete <entry-id>          # Evict a single on-demand cached entry
onepassword-cli-cache clear                      # Shred RAM keys and wipe all cached secrets immediately
onepassword-cli-cache shim install|uninstall|status
onepassword-cli-cache doctor                     # Diagnose PATH, official op, daemon, and App status
onepassword-cli-cache config show|set|reset|ack-op-version
onepassword-cli-cache start|stop|restart         # Manage background daemon
onepassword-cli-cache real                       # Print resolved official op binary path
onepassword-cli-cache version                    # Print version
```

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `OP_CACHE_TTL` | config (`4h`) | Override on-demand cache lifetime (`2h`, `30m`, or seconds) |
| `OP_CACHE_CONFIG` | `~/.config/onepassword-cli-cache/config.json` | Override config file path |
| `OP_NO_CACHE=1` | unset | Bypass cache for a single command |
| `OP_CACHE_DISABLE=1` | unset | Alias for `OP_NO_CACHE=1` |
| `OP_CACHE_DEBUG=1` | unset | Print cache hit/miss/action diagnostics to stderr |
| `OP_REAL_BIN` | auto-detected | Explicit path to the official `op` binary |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | Override Unix domain socket path |

## Build from Source

Requires macOS 13+, Go 1.25+, and Xcode Command Line Tools.

```bash
make verify-all      # Run Go -race tests, isolated E2E suite, and Swift contract tests
make install-all     # Install ~/.local/bin/onepassword-cli-cache, ~/.local/bin/op, and /Applications/1Password CLI Cache.app
open -a "1Password CLI Cache"
```

## License

[MIT](LICENSE)
