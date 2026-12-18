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
            ("获取条目清单失败：", "Failed to list items: "),
            ("写入加密内存索引失败：", "Failed to save encrypted index: "),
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
