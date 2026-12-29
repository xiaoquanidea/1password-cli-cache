<div align="center">

<img src="docs/assets/app-icon.png" width="88" height="88" alt="1Password CLI Cache Icon" />

# 1password-cli-cache

**纯内存 AES-256-GCM 加密的 1Password CLI (`op`) & SSH Agent 缓存层 + 原生 macOS 液态玻璃 App**

[![Release](https://img.shields.io/github/v/release/xiaoquanidea/1password-cli-cache?style=flat-square&logo=github)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![CI](https://img.shields.io/github/actions/workflow/status/xiaoquanidea/1password-cli-cache/ci.yml?style=flat-square&label=CI)](https://github.com/xiaoquanidea/1password-cli-cache/actions/workflows/ci.yml)
[![Platform](https://img.shields.io/badge/platform-macOS%2013%2B%20(Universal)-000000?style=flat-square&logo=apple)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![License](https://img.shields.io/github/license/xiaoquanidea/1password-cli-cache?style=flat-square)](LICENSE)

[English](README.md) · **简体中文**

</div>

---

专为多终端、`ssh` / `git`、自动化脚本及 AI Coding Agent 频繁在新子 Shell 中调用 `op` 或 1Password SSH 密钥导致反复弹出 Touch ID 指纹框的场景设计——无需拆分现有 `Personal` / `Private` 保险库，也无需给每个新项目维护 `.env` 引用文件。

## 界面预览

<p align="center">
  <img src="docs/assets/screenshot-dashboard-zh.png" width="760" alt="主窗口运行概览（浅色模式）" />
</p>

<table align="center">
  <tr>
    <td align="center" width="66%">
      <img src="docs/assets/screenshot-settings-dark-zh.png" alt="深色模式设置页与中英双语切换" />
      <br /><sub><b>深色模式与设置</b> — 外观主题（自动/浅色/深色）、中英双语切换、SSH / Git 免弹窗代理</sub>
    </td>
    <td align="center" width="34%">
      <img src="docs/assets/screenshot-popover-zh.png" width="275" alt="菜单栏快捷控制弹窗" />
      <br /><sub><b>菜单栏快捷面板</b> — 一键提前授权、倒计时进度与 4h–7天 快捷时长</sub>
    </td>
  </tr>
</table>

## 快速开始（Homebrew，推荐）

本仓库已配置 GitHub Actions：所有 PR 自动运行全量 CI 校验，按需通过 tag 或手动触发发版流水线（`release.yml`）即可自动完成测试、编译 macOS Universal 安装包（同时包含 CLI 与 App）、发布 GitHub Release 并发起 PR 更新仓库内的 Homebrew Cask，安装、配置、升级与卸载均可一键自动完成。

```bash
# 一键安装并自动完成全部配置（仅信任这单个 cask；安装 CLI + macOS App + 专用 op shim + PATH + 解除自签名隔离）
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache && (brew trust --cask xiaoquanidea/1password-cli-cache/1password-cli-cache 2>/dev/null || true) && brew install --cask xiaoquanidea/1password-cli-cache/1password-cli-cache
```

重开一个终端（或执行 `exec $SHELL`）后打开 App：

```bash
open -a "1Password CLI Cache"
1password-cli-cache doctor
```

> **可选 · 开启 SSH / Git 免弹窗代理**：默认关闭（未授权前不改动 `~/.ssh/config`）。在 App 的 **「设置 → 免弹窗代理 SSH / Git 密钥」** 打开开关（或运行 `1password-cli-cache ssh-agent enable`），再点一次 **「一键提前授权」** 即可生效（需先开启 1Password Desktop 自带的 SSH Agent）。
> - **默认模式（`match`）**：使用 OpenSSH `Match exec` 动态路由，停止或崩溃 0ms 自动回退 1Password（仅限 OpenSSH）。
> - **兼容模式（`direct`）**：如果 `PATH` 里的 `ssh` 是 [`trzsz-ssh` (`tssh`)](https://github.com/trzsz/trzsz-ssh) 等不支持 `Match exec` 的客户端，请在 App 设置里切为 **「兼容 (tssh)」**，或运行 `1password-cli-cache ssh-agent enable --mode=direct`。

### 更新与卸载

```bash
# 一键更新升级（自动更新软链接并重启守护进程）
brew upgrade --cask 1password-cli-cache

# 一键完全卸载（自动停止守护进程、还原 ~/.ssh/config、清理软链接与 PATH 标记、退出 App）
brew uninstall --cask 1password-cli-cache
```

## 核心特性

- **对所有终端、脚本与 AI 工具 100% 透明**：在专用目录 `~/.local/share/1password-cli-cache/bin/op` 建立软链接（仅含 `op` 零副作用，并写入 `~/.zshenv`、`~/.zprofile` 与 `~/.zshrc` 末尾，确保交互终端、`zsh -c`、`zsh -lc` 与 AI Agent 均优先命中缓存）。
- **内置纯内存 SSH Agent 缓存代理（`ssh` / `git` 免弹指纹）**：
  - 直接复用内存加密缓存中的 1Password SSH Key（支持 Ed25519 / RSA / ECDSA，私钥绝不落盘、签名后立即内存清零、零第三方 Go 依赖）；开启锁屏保留时，即使 1Password Desktop 已锁定，列举公钥也会自动回退到内存缓存公钥，保障无人值守 `ssh` / `git` 持续畅通。
  - 提供两种无损 `~/.ssh/config` 路由模式，**完全不动你原本的 1Password `IdentityAgent` 配置**：
    - **`match`（默认，OpenSSH 动态）**：使用 OpenSSH 原生 `Match exec`，应用未启动、退出或崩溃时 0ms 自动回退 1Password。
    - **`direct`（可选，兼容 `tssh`）**：使用标准 `Host *`，兼容 `trzsz-ssh` (`tssh`) 等不支持 `Match exec` 的客户端；停服务时自动还原配置并挂 failover 软链接回退 1Password。
- **一键提前授权 & 智能增量续期（离开电脑安心挂机）**：离开电脑前只需按 **1 次指纹**，通过多并发分批流式管道（`op item get -`）将所选范围（`work` / `dev` / `all`）加密装入内存索引——直接从内存响应 `op read`、`op item get`、`op item list`（含 `--categories` / `--vault` / `--tags` / `--favorite` / `OP_VAULT`）、`op vault list`、`op account list` 与 `op whoami`；最长支持 **7 天**有效期（`4h` / `8h` / `12h` / `24h` / `3天` / `7天`），已生效时再点自动仅同步新增/变更条目并续期（约 1 秒完成）；自动跳过银行卡、信用卡、证件等高危资产并剥离实时 OTP。
- **原生 macOS Tahoe 液态玻璃主窗口 + 菜单栏 App（中英双语 · 浅色/深色主题）**：
  - 自动跟随 macOS 系统语言与外观主题，也可在 **「设置 → 通用」** 中随时手动切换 **跟随系统 / 中文 / English** 与 **跟随系统 / 浅色 / 深色**。
  - 实时运行概览、可交互的 12 小时原生 Swift Charts 趋势图（悬停/点击下钻时段明细）、`⌘1`–`⌘5` 快捷键与弹窗详情页。
  - 全链路调用溯源（识别真实调用的 Agent / 脚本文件名 / `ssh` + 1Password 条目标题，绝不记录任何明文密码）。
  - 透明查看内存中所有提前授权缓存与按需单条缓存，支持逐条精准移出。
  - macOS 锁屏、休眠、屏保与切换用户时同步直连 Unix Socket `<1ms` 擦除密钥（若开启「锁屏后继续生效」，可保留提前授权缓存，同时仍立即清空按需临时缓存）。
  - 官方 `op` 版本变更自动提醒 + 提前授权到期前 15 分钟系统通知。
- **严格安全边界与官方 CLI 全功能兼容**：
  - **绝不落盘**：禁用 core dump（`RLIMIT_CORE=0`），按需缓存与提前授权使用独立 32 字节 `Mlock` 随机密钥，到期/清空/停止时立即碎纸清零；目录 `0700` + Socket `0600` + 内核 `LOCAL_PEERCRED` 同 UID 校验。
  - **高危资产与实时 2FA 绝不进缓存**：信用卡、银行卡、护照、驾照、SSN、身份证明及所有 OTP/TOTP 查询（无论提前授权还是按需查询）均强制直通官方 `op`。
  - **双白名单向前兼容与精准失效**：仅白名单内的只读命令与已知安全参数才走缓存；任何官方未来新增命令/参数，以及 `op run`、`op inject`、`op document get`、`op plugin run`、`-o/--out-file`、`--otp` 一律原样透传；条目级编辑/删除仅精准驱逐受影响条目，`op item create` 或远端变更会在下次 `op item list` 自动完成列表自愈（仍严格排除银行卡/证件等敏感类别），Vault 级结构变更则安全清空缓存。

## 安全模型与权衡说明

与 `ssh-agent`、`sudo` 免密缓存同理：在缓存有效期内，**运行在你当前 macOS 用户（同 UID）下的非沙盒本地进程**可以通过 `op` 获取当前已解锁且在缓存范围内的明文凭据（跨用户进程、App Store 沙盒应用和外部网络无法访问 Socket）。为把风险半径降到最低：

- 银行卡、信用卡、证件与实时验证码强制不进缓存，访问即触发官方 Touch ID；
- 凭据明文、密文与 SSH 私钥 100% 纯内存运行、绝不落盘；仅脱敏的调用统计与审计元数据持久化到本地 SQLite（`~/.local/share/1password-cli-cache/analytics.db`，`0600` 权限，跨天与重启不丢失），支持按需关闭（`config set --analytics=false`）、隐藏条目名（`--analytics-record-target-hint=false`）或一键清空（`stats reset`）；
- 建议日常使用默认按需缓存，仅在离开电脑挂机跑长任务时启用一键提前授权（优先选「仅开发运维」范围）。

## 常用管理命令

```bash
1password-cli-cache preauth [--scope=work|dev|all] [--ttl=8h] [--vault=...] [--tags=...] [--keep-on-lock=true]
1password-cli-cache status [--json] [--fast]   # 查看状态、提前授权缓存、统计与近期调用记录
1password-cli-cache stats [--days=30] [--json] # 查看跨天/重启持久化的 SQLite 调用分析（子命令：export / path / reset）
1password-cli-cache delete-index <item-id>     # 从提前授权缓存中移出单条凭据
1password-cli-cache delete <entry-id>          # 移出单条按需缓存
1password-cli-cache clear                      # 立即碎纸清空全部缓存并轮换内存密钥
1password-cli-cache shim install|uninstall|status  # 管理专用 ~/.local/share/1password-cli-cache/bin/op 软链接与 Shell PATH
1password-cli-cache ssh-agent [enable [--mode=match|direct]|disable|mode <match|direct>|restore|status]  # 管理内置 SSH Agent 缓存代理与 ~/.ssh/config
1password-cli-cache doctor                     # 一键自检 PATH、官方 op、守护进程、SSH 代理与 App 状态
1password-cli-cache config show|set|reset|ack-op-version
1password-cli-cache start|stop|restart         # 管理后台守护进程
1password-cli-cache real                       # 输出底层官方 op 真实路径
1password-cli-cache version                    # 输出版本号
```

## 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `OP_CACHE_TTL` | 取配置文件（默认 `4h`） | 覆盖按需缓存时长（支持 `2h`、`30m` 或秒数） |
| `OP_CACHE_CONFIG` | `~/.config/1password-cli-cache/config.json` | 覆盖配置文件路径 |
| `OP_NO_CACHE=1` | 未设置 | 单次命令绕过缓存（单条读取时仅驱逐该条密文，不破坏列表缓存） |
| `OP_CACHE_DISABLE=1` | 未设置 | `OP_NO_CACHE=1` 的别名 |
| `OP_CACHE_DEBUG=1` | 未设置 | 向 `stderr` 输出命中/未命中/透传诊断信息 |
| `OP_REAL_BIN` | 自动探测 | 指定底层官方 `op` 路径 |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | 覆盖 Unix Socket 路径 |
| `OP_CACHE_SSH_CONFIG` | `~/.ssh/config` | 覆盖 SSH 配置文件路径（设为 `none` 可跳过修改） |
| `OP_CACHE_ANALYTICS_DB` | `~/.local/share/1password-cli-cache/analytics.db` | 覆盖 SQLite 调用统计数据库路径（设为 `none` 或 `off` 可禁用落盘） |

## 从源码编译安装

- **仅编译 CLI 与运行测试（`make install`、`make verify-all`）**：需要 macOS 13+、Go 1.25+ 与 Xcode Command Line Tools。
- **从源码编译 macOS SwiftUI App（`make build-app`、`make install-all`）**：需要安装**完整版 Xcode**（macOS 27+ SDK / Swift 6.4+ 依赖 `libSwiftUIMacros.dylib` 宏插件，Command Line Tools 未包含）。没有安装完整 Xcode 的用户可直接用上方 Homebrew Cask 安装预编译 Universal 安装包，或仅执行 `make install` 安装 CLI。

```bash
make verify-all      # 运行 Go -race 测试、隔离 E2E 套件与 Swift 契约解码测试
make install         # 仅编译安装 CLI 与透明 shim（CLT 即可）
make install-all     # 同时编译安装 CLI 与 /Applications/1Password CLI Cache.app（需要完整 Xcode）
open -a "1Password CLI Cache"
```

## License

[MIT](LICENSE)
