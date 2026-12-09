<div align="center">

<img src="docs/assets/icon.png" width="88" height="88" alt="1Password CLI Cache Icon" />

# 1password-cli-cache

**纯内存 AES-256-GCM 加密的 1Password CLI (`op`) 透明缓存层 + 原生 macOS 独立主窗口与菜单栏 App**

[![Release](https://img.shields.io/github/v/release/xiaoquanidea/1password-cli-cache?style=flat-square&logo=github)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![Build](https://img.shields.io/github/actions/workflow/status/xiaoquanidea/1password-cli-cache/release.yml?branch=main&style=flat-square&label=build)](https://github.com/xiaoquanidea/1password-cli-cache/actions/workflows/release.yml)
[![Platform](https://img.shields.io/badge/platform-macOS%2013%2B%20(Universal)-000000?style=flat-square&logo=apple)](https://github.com/xiaoquanidea/1password-cli-cache/releases)
[![License](https://img.shields.io/github/license/xiaoquanidea/1password-cli-cache?style=flat-square)](LICENSE)

[English](README.md) · **简体中文**

</div>

---

专为多终端、自动化脚本及 AI Coding Agent 频繁在新子 Shell 中调用 `op` 导致反复弹出 Touch ID 指纹框的场景设计——无需拆分现有 `Private` 保险库，也无需给每个新项目维护 `.env` 引用文件。

## 快速开始（Homebrew，推荐）

本仓库已配置 GitHub Actions：每次推送代码到 `main` 分支都会自动跑全量测试、编译 macOS Universal 二进制、发布 GitHub Release 并自动更新仓库内的 Homebrew Formula 与 Cask，支持直接用 `brew` 一键安装和升级。

```bash
# 1. 添加本仓库为 Homebrew Tap（如提示信任 Tap，按提示执行 brew trust xiaoquanidea/1password-cli-cache）
brew tap xiaoquanidea/1password-cli-cache https://github.com/xiaoquanidea/1password-cli-cache

# 2. 安装 CLI（以及可选的 macOS 独立主窗口 & 菜单栏 App）
brew install --formula xiaoquanidea/1password-cli-cache/onepassword-cli-cache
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

### 更新与卸载

```bash
# 一键更新升级到最新版
brew update
brew upgrade --formula xiaoquanidea/1password-cli-cache/onepassword-cli-cache
brew upgrade --cask --no-quarantine xiaoquanidea/1password-cli-cache/onepassword-cli-cache
onepassword-cli-cache restart

# 完全卸载
onepassword-cli-cache shim uninstall
brew uninstall --cask onepassword-cli-cache
brew uninstall onepassword-cli-cache
brew untap xiaoquanidea/1password-cli-cache
```

## 核心特性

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

## 安全模型与权衡说明

与 `ssh-agent`、`sudo` 免密缓存同理：在缓存有效期内，**运行在你当前 macOS 用户（同 UID）下的非沙盒本地进程**可以通过 `op` 获取当前已解锁且在缓存范围内的明文凭据（跨用户进程、App Store 沙盒应用和外部网络无法访问 Socket）。为把风险半径降到最低：

- 银行卡、信用卡、证件与实时验证码强制不进缓存，访问即触发官方 Touch ID；
- 纯内存运行、绝不落盘，且每次调用都会记下调用方脚本/Agent 与条目标题，异常一眼可见；
- 建议日常使用默认按需缓存，仅在离开电脑挂机跑长任务时启用一键预授权（优先选「纯开发运维」范围）。

## 常用管理命令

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

## 环境变量

| 变量 | 默认值 | 说明 |
|---|---|---|
| `OP_CACHE_TTL` | 取配置文件（默认 `4h`） | 覆盖按需缓存时长（支持 `2h`、`30m` 或秒数） |
| `OP_CACHE_CONFIG` | `~/.config/onepassword-cli-cache/config.json` | 覆盖配置文件路径 |
| `OP_NO_CACHE=1` | 未设置 | 单次命令绕过缓存 |
| `OP_CACHE_DISABLE=1` | 未设置 | `OP_NO_CACHE=1` 的别名 |
| `OP_CACHE_DEBUG=1` | 未设置 | 向 `stderr` 输出命中/未命中/透传诊断信息 |
| `OP_REAL_BIN` | 自动探测 | 指定底层官方 `op` 路径 |
| `OP_CACHE_SOCK` | `~/Library/Caches/op-cache/d.sock` | 覆盖 Unix Socket 路径 |

## 从源码编译安装

需要 macOS 13+、Go 1.25+ 与 Xcode Command Line Tools。

```bash
make verify-all      # 运行 Go -race 测试、隔离 E2E 套件与 Swift 契约解码测试
make install-all     # 安装 ~/.local/bin/onepassword-cli-cache、~/.local/bin/op 与 /Applications/1Password CLI Cache.app
open -a "1Password CLI Cache"
```

## License

[MIT](LICENSE)
