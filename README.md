# onepassword-cli-cache

<p align="center">
  <strong><a href="#english">English</a></strong> · <strong><a href="#中文">中文</a></strong>
</p>

---

<a id="english"></a>

## English

A transparent, pure in-memory **AES-256-GCM** encrypted read-through cache wrapper and background daemon for the official 1Password CLI (`op`), paired with a native macOS SwiftUI Dashboard & Menu Bar App (`1Password CLI Cache.app`).

Designed for macOS development machines where multiple terminals, scripts, and AI coding agents repeatedly invoke `op` across fresh subshells—eliminating repetitive Touch ID prompts without splitting your `Private` vault or maintaining per-project `.env` files.

### Highlights

- **100% Transparent to Terminals, Scripts & AI Agents**: Installs a lightweight shim at `~/.local/bin/op` ahead of `/opt/homebrew/bin/op` in `PATH`. All existing tools keep calling `op` with zero config changes.
- **One-Click Pre-Authorization (Unattended Mode)**: Authenticate with Touch ID **once** before stepping away from your Mac. Fetches your chosen scope (`work` / `dev` / `all`) in parallel over a single shared PTY into an encrypted in-memory index—automatically skipping financial/identity items and stripping live OTP codes.
- **Native macOS Dashboard & Menu Bar App**:
  - Live KPI overview & 12-hour Swift Charts hit/miss trend.
  - Full caller attribution (resolves invoking Agent / script filename + real 1Password item title, never logging plaintext secrets).
  - Inspect every cached item (both pre-auth index & on-demand entries) and surgically evict any single item.
  - Synchronous `<1ms` RAM shredding on macOS screen lock, sleep, screensaver, and fast user switching (with optional unattended keep-on-lock retention for pre-auth index while still shredding on-demand entries).
  - Official `op` version drift alert and 15-minute pre-auth expiry notification.
- **Strict Security & Official CLI Compatibility**:
  - **Pure RAM only** (`RLIMIT_CORE=0`, separate `Mlock`-backed 32-byte AES-256-GCM keys for on-demand entries & pre-auth snapshot, explicit zeroing on clear/expiry/stop, `0700` dir + `0600` socket + `LOCAL_PEERCRED` same-UID auth).
  - **Never caches sensitive categories or live 2FA**: `Credit Card`, `Bank Account`, `Passport`, `Driver License`, `Social Security Number`, `Identity`, and all OTP/TOTP queries always fall through to official `op` (both in pre-auth and on-demand paths).
  - **Dual-whitelist forward compatibility**: Only known read-only commands and safe flags are cached. Any unknown future `op` command/flag, `op run`, `op inject`, `op document get`, `op plugin run`, `-o/--out-file`, or `--otp` transparently executes official `op`. Mutating commands automatically invalidate the cache.

### Security Model & Trade-offs

Like `ssh-agent` or `sudo` timestamp caching, any **non-sandboxed local process running under your same macOS user UID** can invoke `op` and read secrets that are currently unlocked in RAM during their TTL. Cross-user processes, App Store sandboxed apps, and remote hosts cannot access the socket. To minimize blast radius:
- Financial cards, identity documents, and live OTP codes are strictly excluded from RAM cache.
- Nothing is ever written to disk (zero plaintext or ciphertext cache files).
- Every access is recorded in the audit timeline with caller process/script name and item title.
- Keep default on-demand caching for everyday desk work, and use one-click pre-auth (`dev` scope recommended) only when running unattended tasks.

### Install via Homebrew (Recommended)

Every push to `main` automatically builds Universal macOS binaries, publishes a GitHub Release, and updates the Homebrew Formula & Cask in this repository.

```bash
# 1. Tap this repository
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache

# 2. Install the CLI (and optionally the macOS Dashboard & Menu Bar App)
brew install xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache

# 3. Install the transparent ~/.local/bin/op shim (does not overwrite official /opt/homebrew/bin/op)
onepassword-cli-cache shim install

# 4. Ensure ~/.local/bin precedes Homebrew in your PATH (~/.zshrc)
export PATH="$HOME/.local/bin:$PATH"

# 5. Verify & launch the App
onepassword-cli-cache doctor
open -a "1Password CLI Cache"
```

> **Note on Gatekeeper**: `1Password CLI Cache.app` is ad-hoc signed (no paid Apple Developer ID certificate). Installing with `--no-quarantine` avoids macOS Gatekeeper blocking first launch. If already installed without that flag, run:
> ```bash
> xattr -dr com.apple.quarantine "/Applications/1Password CLI Cache.app"
> ```

#### Upgrade via Homebrew

```bash
brew update
brew upgrade xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew upgrade --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache
onepassword-cli-cache restart
```

#### Uninstall (Homebrew)

```bash
onepassword-cli-cache shim uninstall
brew uninstall --cask onepassword-cli-cache
brew uninstall onepassword-cli-cache
brew untap xiaoquanidea/1password-cli-cache
```

### Build & Install from Source

Requires Go 1.25+ and Xcode Command Line Tools on macOS 13+.

```bash
make verify-all      # Run Go -race tests, isolated E2E suite, and Swift contract tests
make install-all     # Install ~/.local/bin/onepassword-cli-cache, ~/.local/bin/op, and /Applications/1Password CLI Cache.app
open -a "1Password CLI Cache"
```

### Management Commands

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

### Environment Variables

| Variable | Default | Description |
|---|---|---|
| `OP_CACHE_TTL` | config (`4h`) | Override on-demand cache lifetime (`2h`, `30m`, or seconds) |
| `OP_CACHE_CONFIG` | `~/.config/onepassword-cli-cache/config.json` | Override config file path |
| `OP_NO_CACHE=1` | unset | Bypass cache for a single command |
| `OP_CACHE_DISABLE=1` | unset | Alias for `OP_NO_CACHE=1` |
| `OP_CACHE_DEBUG=1` | unset | Print cache hit/miss/action diagnostics to stderr |
| `OP_REAL_BIN` | auto-detected | Explicit path to the official `op` binary |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | Override Unix domain socket path |

---

<a id="中文"></a>

## 中文

`onepassword-cli-cache` 是一个面向 macOS 开发机的 **纯内存 AES-256-GCM 加密** 1Password CLI（`op`）透明缓存包装层与后台守护进程（Go 零外部依赖），并配套原生 SwiftUI 独立主窗口与菜单栏应用（`1Password CLI Cache.app`）。

专为多终端、自动化脚本及 AI Coding Agent 频繁在新子 Shell 中调用 `op` 导致反复弹出 Touch ID 指纹框的场景设计——无需拆分现有 `Private` 保险库，也无需给每个新项目维护 `.env` 引用文件。

### 核心特性

- **对所有终端、脚本与 AI 工具 100% 透明**：在 `~/.local/bin/op` 建立软链接（`PATH` 优先级高于 `/opt/homebrew/bin/op`），无需修改任何现有脚本或 Agent 提示词。
- **一键预授权（离开电脑安心挂机）**：离开电脑前只需按 **1 次指纹**，在单个共享 PTY 会话中并发拉取所选范围（`work` / `dev` / `all`）并加密装入内存索引；自动跳过银行卡、信用卡、证件等高危资产并剥离实时 OTP。
- **原生 macOS 独立主窗口 + 菜单栏 App**：
  - 实时运行概览（今日免弹窗次数、命中率、内存占用、12 小时原生 Swift Charts 趋势图）。
  - 全链路调用溯源（识别真实调用的 Agent / 脚本文件名 + 1Password 条目标题，绝不记录任何明文密码）。
  - 透明查看内存中所有预授权索引与按需单条缓存，支持逐条精准移出。
  - macOS 锁屏、休眠、屏保与切换用户时同步直连 Unix Socket `<1ms` 擦除密钥（挂机模式下可保留预授权索引，同时仍立即清空按需临时缓存）。
  - 官方 `op` 版本变更自动提醒 + 预授权到期前 15 分钟系统通知。
- **严格安全边界与官方 CLI 全功能兼容**：
  - **绝不落盘**：禁用 core dump（`RLIMIT_CORE=0`），按需缓存与预授权索引使用独立 32 字节 `Mlock` 随机密钥，到期/清空/停止时立即碎纸清零；目录 `0700` + Socket `0600` + 内核 `LOCAL_PEERCRED` 同 UID 校验。
  - **高危资产与实时 2FA 绝不进缓存**：信用卡、银行卡、护照、驾照、SSN、身份证明及所有 OTP/TOTP 查询（无论预授权还是按需查询）均强制直通官方 `op`。
  - **双白名单向前兼容**：仅白名单内的只读命令与已知安全参数才走缓存；任何官方未来新增命令/参数，以及 `op run`、`op inject`、`op document get`、`op plugin run`、`-o/--out-file`、`--otp` 一律原样透传；写操作自动清空缓存。

### 安全模型与权衡说明

与 `ssh-agent`、`sudo` 免密缓存同理：在缓存有效期内，**运行在你当前 macOS 用户（同 UID）下的非沙盒本地进程**可以通过 `op` 获取当前已解锁且在缓存范围内的明文凭据（跨用户进程、App Store 沙盒应用和外部网络无法访问 Socket）。为把风险半径降到最低：
- 银行卡、信用卡、证件与实时验证码强制不进缓存，访问即触发官方 Touch ID；
- 纯内存运行、绝不落盘，且每次调用都会记下调用方脚本/Agent 与条目标题，异常一眼可见；
- 建议日常使用默认按需缓存，仅在离开电脑挂机跑长任务时启用一键预授权（优先选「纯开发运维」范围）。

### 通过 Homebrew 安装（推荐）

本仓库配置了 GitHub Actions：每次推送到 `main` 分支都会自动跑全量测试、编译 macOS Universal 二进制、发布 GitHub Release 并自动更新仓库内的 Homebrew Formula 与 Cask，支持直接用 `brew` 一键安装和升级。

```bash
# 1. 添加本仓库为 Homebrew Tap
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache

# 2. 安装 CLI（以及可选的 macOS 独立主窗口 & 菜单栏 App）
brew install xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew install --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache

# 3. 安装透明包装软链接 ~/.local/bin/op（不覆盖官方 /opt/homebrew/bin/op）
onepassword-cli-cache shim install

# 4. 确保 ~/.local/bin 在 PATH 中位于 Homebrew 之前（写入 ~/.zshrc）
export PATH="$HOME/.local/bin:$PATH"

# 5. 自检并打开 App
onepassword-cli-cache doctor
open -a "1Password CLI Cache"
```

> **关于 macOS Gatekeeper 提示**：由于应用采用自签名（ad-hoc signing，无付费 Apple Developer 证书），建议安装 Cask 时加上 `--no-quarantine`。如首次打开被系统拦截，可执行：
> ```bash
> xattr -dr com.apple.quarantine "/Applications/1Password CLI Cache.app"
> ```

#### 通过 Homebrew 更新升级

```bash
brew update
brew upgrade xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew upgrade --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache
onepassword-cli-cache restart
```

#### 卸载（Homebrew）

```bash
onepassword-cli-cache shim uninstall
brew uninstall --cask onepassword-cli-cache
brew uninstall onepassword-cli-cache
brew untap xiaoquanidea/1password-cli-cache
```

### 从源码编译安装

需要 macOS 13+、Go 1.25+ 与 Xcode Command Line Tools。

```bash
make verify-all      # 运行 Go -race 测试、隔离 E2E 套件与 Swift 契约解码测试
make install-all     # 安装 ~/.local/bin/onepassword-cli-cache、~/.local/bin/op 与 /Applications/1Password CLI Cache.app
open -a "1Password CLI Cache"
```

### 常用管理命令

```bash
onepassword-cli-cache preauth [--scope=work|dev|all] [--ttl=8h] [--keep-on-lock=true]
onepassword-cli-cache status [--json] [--fast]   # 查看状态、预授权索引、统计与近期审计
onepassword-cli-cache delete-index <item-id>     # 从预授权索引中移出单条凭据
onepassword-cli-cache delete <entry-id>          # 移出单条按需缓存
onepassword-cli-cache clear                      # 立即碎纸清空全部缓存并轮换内存密钥
onepassword-cli-cache shim install|uninstall|status  # 安装/卸载透明 ~/.local/bin/op 软链接
onepassword-cli-cache doctor                     # 一键自检 PATH、官方 op、守护进程与 App 状态
onepassword-cli-cache config show|set|reset|ack-op-version
onepassword-cli-cache start|stop|restart         # 管理后台守护进程
onepassword-cli-cache real                       # 输出底层官方 op 真实路径
onepassword-cli-cache version                    # 输出版本号
```

### 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `OP_CACHE_TTL` | 取配置文件（默认 `4h`） | 覆盖按需缓存时长（支持 `2h`、`30m` 或秒数） |
| `OP_CACHE_CONFIG` | `~/.config/onepassword-cli-cache/config.json` | 覆盖配置文件路径 |
| `OP_NO_CACHE=1` | 未设置 | 单次命令绕过缓存 |
| `OP_CACHE_DISABLE=1` | 未设置 | `OP_NO_CACHE=1` 的别名 |
| `OP_CACHE_DEBUG=1` | 未设置 | 向 `stderr` 输出命中/未命中/透传诊断信息 |
| `OP_REAL_BIN` | 自动探测 | 指定底层官方 `op` 路径 |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | 覆盖 Unix Socket 路径 |

## License

[MIT](LICENSE)
