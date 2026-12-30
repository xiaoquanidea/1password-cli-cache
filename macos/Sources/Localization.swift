import Foundation

enum AppLanguageMode: String, CaseIterable, Identifiable {
    case system
    case zhHans = "zh-Hans"
    case en

    var id: String { rawValue }

    var resolvedIsEnglish: Bool {
        switch self {
        case .en:
            return true
        case .zhHans:
            return false
        case .system:
            if let override = ProcessInfo.processInfo.environment["OP_APP_LANG"]?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
               !override.isEmpty {
                if override.hasPrefix("en") { return true }
                if override.hasPrefix("zh") { return false }
            }
            let preferred = Locale.preferredLanguages.first?.lowercased() ?? "en"
            return !preferred.hasPrefix("zh")
        }
    }
}

enum L10n {
    @inline(__always)
    static func t(_ zh: String, _ en: String, en isEnglish: Bool) -> String {
        isEnglish ? en : zh
    }

    static func scopeLabel(_ scope: String, en isEnglish: Bool) -> String {
        switch scope.lowercased().trimmingCharacters(in: .whitespacesAndNewlines) {
        case "dev":
            return t("纯开发运维（排除银行卡/证件）", "Dev & Ops Only (excl. cards/IDs)", en: isEnglish)
        case "all":
            return t("全量非金融条目（排除银行卡/证件）", "All Non-Financial (excl. cards/IDs)", en: isEnglish)
        default:
            return t("工作与开发全量（排除银行卡/证件）", "Work & Dev (excl. cards/IDs)", en: isEnglish)
        }
    }

    static func formatShortDuration(_ secs: Int64, en isEnglish: Bool) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs >= 86400 {
            let d = secs / 86400
            let remH = (secs % 86400) / 3600
            if isEnglish {
                return remH == 0 ? "\(d)d" : "\(d)d \(remH)h"
            }
            return remH == 0 ? "\(d) 天" : "\(d)天\(remH)h"
        }
        if secs % 3600 == 0 { return "\(secs / 3600)h" }
        if secs < 3600 { return "\(secs / 60)m" }
        let h = secs / 3600
        let m = (secs % 3600) / 60
        return m == 0 ? "\(h)h" : "\(h)h\(m)m"
    }

    static func formatDuration(_ secs: Int64, en isEnglish: Bool) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs >= 86400 {
            let d = secs / 86400
            let remH = (secs % 86400) / 3600
            if isEnglish {
                return remH == 0 ? "\(d)d" : "\(d)d \(remH)h"
            }
            return remH == 0 ? "\(d) 天" : "\(d) 天 \(remH)h"
        }
        let mins = secs / 60
        if mins < 60 { return "\(mins)m" }
        let hrs = mins / 60
        let remMins = mins % 60
        return remMins == 0 ? "\(hrs)h" : "\(hrs)h\(remMins)m"
    }

    /// Translates known Chinese display strings emitted by the Go daemon when the App is in English mode.
    static func localizeDaemonText(_ raw: String, en isEnglish: Bool) -> String {
        guard isEnglish, !raw.isEmpty else { return raw }
        var s = raw
        let exact: [String: String] = [
            "本应用 · 预授权": "This App · Pre-Auth",
            "本应用": "This App",
            "终端 · 预授权": "Terminal · Pre-Auth",
            "一键预授权": "Pre-Authorize",
            "增量同步": "Incremental Sync",
            "已取消指纹授权": "Fingerprint prompt cancelled",
            "预授权到期自动销毁": "Pre-auth expired & shredded",
            "提前授权条目已全部移出": "All pre-authorized items removed",
            "锁屏自动清空": "Cleared on screen lock",
            "锁屏/休眠自动清空": "Cleared on screen lock/sleep",
            "手动清空缓存": "Cleared cache manually",
            "暂停缓存自动清空": "Cleared on cache pause",
            "新增条目同步 (op item create)": "Synced new item (op item create)",
            "编辑条目同步 (op item edit)": "Synced edited item (op item edit)",
            "列表缓存已刷新，已有快照保留": "List cache refreshed; snapshot kept",
            "缓存已暂停": "Cache paused",
            "等待指纹授权超时，请重试": "Timed out waiting for Touch ID, please try again",
            "未连接到 1Password 桌面端，请确认 1Password 已打开并开启 CLI 集成": "Cannot connect to 1Password Desktop. Please open 1Password and enable CLI integration.",
            "请先在 1Password 桌面端解锁登录": "Please unlock and sign in to 1Password Desktop first",
            "未检测到官方 1Password CLI（op）": "Official 1Password CLI (op) not found",
            "未检测到 1Password 桌面端": "1Password Desktop app not found",
            "1Password 桌面端尚未完成登录初始化": "1Password Desktop has not been signed in yet",
            "尚未开启 1Password CLI 集成": "1Password CLI integration is disabled",
            "1Password 桌面端未运行": "1Password Desktop is not running",
            "未检测到 1Password 桌面端 CLI 集成或已登录账号，请先打开 1Password 登录并在「设置 → 开发者」中开启「与 1Password CLI 集成」": "1Password Desktop CLI integration or signed-in account not detected. Open 1Password, sign in, and enable \"Integrate with 1Password CLI\" in Settings → Developer.",
            "1Password CLI 正在等待终端输入主密码（未连接桌面端集成），请确认 1Password 桌面端已打开解锁并开启「与 1Password CLI 集成」": "1Password CLI fell back to a terminal password prompt instead of desktop integration. Open and unlock 1Password Desktop and enable \"Integrate with 1Password CLI\" in Settings → Developer.",
            "1Password CLI 需要交互选择账号，请先在 1Password 桌面端确认账号状态后重试": "1Password CLI requires interactive account selection. Check your account in 1Password Desktop and try again.",
            "工作与开发全量（排除银行卡/证件）": "Work & Dev (excl. cards/IDs)",
            "纯开发运维（排除银行卡/证件）": "Dev & Ops Only (excl. cards/IDs)",
            "全量非金融条目（排除银行卡/证件）": "All Non-Financial (excl. cards/IDs)",
        ]
        if let mapped = exact[s] {
            return mapped
        }
        let replacements: [(String, String)] = [
            ("工作与开发全量（排除银行卡/证件）", "Work & Dev (excl. cards/IDs)"),
            ("纯开发运维（排除银行卡/证件）", "Dev & Ops Only (excl. cards/IDs)"),
            ("全量非金融条目（排除银行卡/证件）", "All Non-Financial (excl. cards/IDs)"),
            ("（无变更 · 已续期）", " (no changes · renewed)"),
            ("（已写入快照）", " (written to snapshot)"),
            ("（已更新快照）", " (updated in snapshot)"),
            ("（更新 ", " (updated "),
            (" · 复用 ", " · reused "),
            (" · 库:", " · Vault: "),
            (" · 标签:", " · Tags: "),
            (" 条", " items"),
            ("本应用 · 预授权", "This App · Pre-Auth"),
            ("终端 · 预授权", "Terminal · Pre-Auth"),
            ("预授权未完成：", "Pre-auth failed: "),
            ("读取保险库列表失败：", "Failed to list vaults: "),
            ("获取条目清单失败：", "Failed to list items: "),
            ("写入加密内存索引失败：", "Failed to save encrypted index: "),
            ("未检测到 1Password 桌面端 CLI 集成或已登录账号，请先打开 1Password 登录并在「设置 → 开发者」中开启「与 1Password CLI 集成」", "1Password Desktop CLI integration or signed-in account not detected. Open 1Password, sign in, and enable \"Integrate with 1Password CLI\" in Settings → Developer."),
            ("1Password CLI 正在等待终端输入主密码（未连接桌面端集成），请确认 1Password 桌面端已打开解锁并开启「与 1Password CLI 集成」", "1Password CLI fell back to a terminal password prompt instead of desktop integration. Open and unlock 1Password Desktop and enable \"Integrate with 1Password CLI\" in Settings → Developer."),
            ("1Password CLI 需要交互选择账号，请先在 1Password 桌面端确认账号状态后重试", "1Password CLI requires interactive account selection. Check your account in 1Password Desktop and try again."),
            ("未检测到官方 1Password CLI（op）：", "Official 1Password CLI (op) not found: "),
            ("未检测到 1Password 桌面端：", "1Password Desktop app not found: "),
            ("1Password 桌面端尚未完成登录初始化：", "1Password Desktop not signed in yet: "),
            ("尚未开启 1Password CLI 集成：", "1Password CLI integration disabled: "),
            ("1Password 桌面端未运行：", "1Password Desktop is not running: "),
            ("请先安装 1Password 桌面端和官方 CLI（brew install --cask 1password 1password-cli），并在 1Password「设置 → 开发者」中开启 CLI 集成", "Install 1Password Desktop & CLI (brew install --cask 1password 1password-cli) and enable CLI integration in 1Password Settings → Developer"),
            ("请先安装官方 1Password CLI（brew install --cask 1password-cli）", "Install official 1Password CLI (brew install --cask 1password-cli)"),
            ("请先安装并登录 1Password 桌面端（brew install --cask 1password 或前往 1password.com 下载），再在「设置 → 开发者」中开启「与 1Password CLI 集成」", "Install and sign in to 1Password Desktop (brew install --cask 1password or 1password.com), then enable \"Integrate with 1Password CLI\" in Settings → Developer"),
            ("请先打开 1Password 登录账号，然后在「设置 → 开发者」中开启「与 1Password CLI 集成」", "Open 1Password, sign in, and enable \"Integrate with 1Password CLI\" in Settings → Developer"),
            ("请打开 1Password → 设置 → 开发者，开启「与 1Password CLI 集成（Integrate with 1Password CLI）」", "Open 1Password → Settings → Developer and enable \"Integrate with 1Password CLI\""),
            ("请先打开并解锁 1Password 桌面端，再重新点击一键提前授权", "Open and unlock 1Password Desktop, then try Pre-Authorize again"),
            ("已取消指纹授权", "Fingerprint prompt cancelled"),
            ("写操作自动失效", "Invalidated by write"),
            ("精准失效", "Invalidated"),
            ("列表同步", "List synced"),
            ("穿透读取刷新缓存", "Refreshed by bypass read"),
            ("远端变更自动失效", "Evicted after remote edit"),
            ("远端删除自动移出", "Removed after remote delete"),
            ("）", ")"),
            ("（", " ("),
        ]
        for (zh, en) in replacements {
            s = s.replacingOccurrences(of: zh, with: en)
        }
        return s
    }
}
