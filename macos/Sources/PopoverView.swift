import AppKit
import SwiftUI

struct PopoverView: View {
    @Environment(\.colorScheme) private var colorScheme
    @ObservedObject var service: CacheService
    let onOpenDashboard: () -> Void

    var body: some View {
        popoverBody
            .padding(13)
            .frame(width: 316)
            .overlay(alignment: .bottom) {
                if let msg = service.feedbackMessage {
                    floatingPopoverToast(msg, isError: service.feedbackIsError)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 44)
                        .transition(.move(edge: .bottom).combined(with: .opacity))
                        .allowsHitTesting(false)
                }
            }
            .animation(.spring(response: 0.26, dampingFraction: 0.86), value: service.feedbackMessage)
            .onAppear {
                service.applyAppearance()
            }
            .task {
                await service.refresh()
                while !Task.isCancelled {
                    let fastPoll = service.isPreauthRunning
                    let ns: UInt64 = fastPoll ? 1_000_000_000 : 2_000_000_000
                    try? await Task.sleep(nanoseconds: ns)
                    guard !Task.isCancelled else { break }
                    await service.refresh()
                }
            }
    }

    @ViewBuilder
    private var popoverBody: some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            GlassEffectContainer(spacing: 10) {
                popoverContentStack
            }
        } else {
            popoverContentStack
        }
        #else
        popoverContentStack
        #endif
    }

    private var popoverContentStack: some View {
        VStack(alignment: .leading, spacing: 10) {
            headerSection

            if let issue = service.opSetupIssue {
                opSetupPopoverBanner(issue)
            }

            if let st = service.status, st.opVersionChanged {
                opVersionBanner(from: st.knownOpVersion, to: st.realOpVersion)
            }

            // 2-Column Control Center Interactive Liquid Glass Tiles
            controlCenterTiles

            // Single Unified Glass Telemetry + Countdown Module
            unifiedStatsAndProgressModule

            footerSection
        }
    }

    // MARK: - Header

    private var headerSection: some View {
        HStack(alignment: .center, spacing: 9) {
            LiveStatusDot(color: statusColor, size: 8)

            VStack(alignment: .leading, spacing: 1.5) {
                Text("1Password CLI Cache")
                    .font(.system(size: 13, weight: .semibold))
                Text(statusSubtitle)
                    .font(.system(size: 11))
                    .monospacedDigit()
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            Spacer(minLength: 6)

            Toggle("", isOn: Binding(
                get: { service.config.enabled },
                set: { newVal in
                    Task {
                        await service.updateConfig(
                            enabled: newVal,
                            notice: newVal ? service.t("已启用内存缓存", "Memory cache enabled") : service.t("已暂停缓存并清空内存", "Cache paused & RAM cleared")
                        )
                    }
                }
            ))
            .labelsHidden()
            .toggleStyle(.switch)
            .controlSize(.small)
            .help(service.t("开启/暂停内存缓存；关闭后会立即清空全部已缓存密码", "Enable or pause RAM cache; disabling immediately shreds all cached secrets"))
        }
        .padding(.horizontal, 2)
    }

    // MARK: - Control Center Liquid Glass Tiles

    private var controlCenterTiles: some View {
        let preauthSubtitle: String = {
            if service.isPreauthRunning { return service.t("正在载入…", "Loading…") }
            if service.hasOpSetupIssue { return service.t("需先配置 1Password", "Setup required") }
            if let snap = service.status?.snapshot, snap.active {
                let dur = formatShortDuration(snap.remainingSeconds)
                return service.t("\(snap.itemCount) 条 · \(dur)", "\(snap.itemCount) items · \(dur)")
            }
            if let end = service.snapshotUnexpectedEnd {
                return end.kind == "expired"
                    ? service.t("已到期 · 点此续期", "Expired · Renew")
                    : service.t("已失效 · 点此重授权", "Cleared · Renew")
            }
            if service.sshNeedsPreauth {
                return service.t("载入 SSH 密钥免弹窗", "Load SSH keys")
            }
            let defDur = formatShortDuration(service.config.preauthTTLSeconds)
            return service.t("默认 \(defDur)", "Default \(defDur)")
        }()

        let clearSubtitle: String = {
            if service.totalCachedCount > 0 {
                let bytes = formatBytes(Int(service.status?.totalBytes ?? 0))
                return service.t("\(bytes) 内存", "\(bytes) RAM")
            }
            return service.t("当前无缓存", "Empty")
        }()

        return HStack(spacing: 9) {
            ControlCenterGlassTile(
                icon: service.hasOpSetupIssue ? "wrench.and.screwdriver" : "touchid",
                title: service.isPreauthRunning
                    ? service.t("授权中…", "Authorizing…")
                    : (service.hasOpSetupIssue ? service.t("配置 1Password", "Set Up 1Password") : service.t("一键提前授权", "Pre-Authorize")),
                subtitle: preauthSubtitle,
                isAccent: service.config.enabled,
                isLoading: service.isPreauthRunning,
                isDisabled: service.isPreauthRunning || service.isBusy || !service.config.enabled
            ) {
                Task {
                    if service.hasOpSetupIssue {
                        await service.refresh(checkOpVersion: true)
                        if service.hasOpSetupIssue {
                            service.showOpSetupGuide = true
                            onOpenDashboard()
                            return
                        }
                    }
                    await service.runPreauthWithSavedDefaults()
                    if service.showOpSetupGuide {
                        onOpenDashboard()
                    }
                }
            }

            ControlCenterGlassTile(
                icon: "trash",
                title: service.t("清空缓存", "Clear Cache"),
                subtitle: clearSubtitle,
                isAccent: false,
                isLoading: false,
                isDisabled: service.isBusy || service.totalCachedCount == 0
            ) {
                Task { await service.clearCache() }
            }
        }
    }

    // MARK: - Unified Telemetry & Countdown Glass Module

    private var unifiedStatsAndProgressModule: some View {
        VStack(alignment: .leading, spacing: 9) {
            HStack {
                VStack(alignment: .leading, spacing: 1.5) {
                    Text(service.t("今日免弹窗", "Saved Today"))
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                    let hits = service.status?.todayHits ?? 0
                    Text(service.t("\(hits) 次", "\(hits)"))
                        .font(.system(size: 16, weight: .semibold))
                        .monospacedDigit()
                }

                Spacer()

                VStack(alignment: .trailing, spacing: 1.5) {
                    Text(service.t("免弹窗比例", "Hit Rate"))
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                    Text(todayHitRateText)
                        .font(.system(size: 16, weight: .semibold))
                        .monospacedDigit()
                }
            }

            if let prog = service.status?.preauthProgress, prog.running {
                Divider().opacity(0.28)
                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 6) {
                        ProgressView().controlSize(.mini)
                        Text(prog.total > 0
                            ? service.t("正在装载（\(prog.loaded)/\(prog.total)）", "Loading (\(prog.loaded)/\(prog.total))")
                            : service.t("等待指纹确认…", "Waiting for Touch ID…"))
                            .font(.system(size: 11, weight: .medium))
                        Spacer()
                        Button {
                            Task { await service.cancelPreauth() }
                        } label: {
                            Text(service.t("取消", "Cancel"))
                                .font(.system(size: 12, weight: .medium))
                                .padding(.horizontal, 4)
                        }
                        .modifier(TahoeRegularButtonModifier())
                        .controlSize(.regular)
                        .disabled(service.isBusy)
                    }
                    if prog.total > 0 {
                        let ratio = min(Double(prog.loaded) / Double(max(prog.total, 1)), 1.0)
                        thinGlassProgressBar(ratio: ratio, tint: .accentColor)
                    }
                }
            } else if let snap = service.status?.snapshot, snap.active {
                let total = max(Double(snap.ttlSeconds), 1.0)
                let ratio = min(max(Double(snap.remainingSeconds) / total, 0.0), 1.0)
                Divider().opacity(0.28)
                VStack(alignment: .leading, spacing: 5) {
                    HStack {
                        Text(service.snapshotSurvivesLock(snap)
                            ? service.t("提前授权 · 锁屏后继续生效", "Pre-Auth · Kept when locked")
                            : service.t("提前授权倒计时", "Pre-Auth Countdown"))
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(.secondary)
                        Spacer()
                        let rem = formatShortDuration(snap.remainingSeconds)
                        Text(service.t("剩余 \(rem)", "\(rem) left"))
                            .font(.system(size: 11, weight: .medium))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                    }
                    thinGlassProgressBar(ratio: ratio, tint: snap.remainingSeconds <= 900 ? .orange : .accentColor)
                    if snap.newItemsDetected > 0 {
                        HStack(spacing: 5) {
                            Image(systemName: "sparkles")
                                .font(.system(size: 10, weight: .medium))
                                .foregroundStyle(Color.accentColor)
                            Text(service.t(
                                "检测到 \(snap.newItemsDetected) 条新条目 · 点上方按钮可 1 秒同步",
                                "\(snap.newItemsDetected) new item(s) detected · Click above to sync"
                            ))
                                .font(.system(size: 10.5))
                                .foregroundStyle(Color.accentColor)
                        }
                        .padding(.top, 2)
                    }
                }
            } else if let end = service.snapshotUnexpectedEnd {
                Divider().opacity(0.28)
                let endTime = CacheService.shortClockTime(end.endedAt)
                let reasonText = service.localizeDaemonText(end.reason)
                let summaryText: String = {
                    if end.kind == "expired" {
                        return endTime.isEmpty
                            ? service.t("上次提前授权已到期，当前会重新弹指纹", "Previous Pre-Auth expired; Touch ID resumed")
                            : service.t("上次提前授权于 \(endTime) 到期，当前会弹指纹", "Pre-Auth expired at \(endTime); Touch ID resumed")
                    }
                    return endTime.isEmpty
                        ? service.t("提前授权已失效（\(reasonText)）", "Pre-Auth cleared (\(reasonText))")
                        : service.t("提前授权于 \(endTime) 失效（\(reasonText)）", "Pre-Auth cleared at \(endTime) (\(reasonText))")
                }()
                HStack(spacing: 5) {
                    Image(systemName: "exclamationmark.triangle.fill")
                        .font(.system(size: 10, weight: .medium))
                        .foregroundStyle(.orange)
                    Text(summaryText)
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(.orange)
                        .lineLimit(2)
                }
                .help(service.t(
                    "原因：\(reasonText)。点上方「一键提前授权」可立即恢复免弹窗。",
                    "Reason: \(reasonText). Click Pre-Authorize above to restore prompt-free caching."
                ))
            }

            if service.config.sshAgentEnabled {
                Divider().opacity(0.28)
                let sshActive = service.status?.sshAgentActive == true
                let k = service.status?.sshAgentKeys ?? 0
                let sshUnloaded = sshActive && k == 0 && service.config.enabled
                HStack(spacing: 6) {
                    Image(systemName: sshUnloaded ? "exclamationmark.triangle.fill" : "terminal")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(sshUnloaded ? Color.orange : (sshActive ? Color.accentColor : .secondary))
                    Text(service.t("SSH / Git 代理", "SSH / Git Agent"))
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(.secondary)
                    Spacer()
                    Text(
                        sshActive
                            ? (k > 0
                                ? service.t("免弹窗 · \(k) 把密钥", "Active · \(k) key\(k == 1 ? "" : "s")")
                                : service.t("未载入（会弹指纹）", "0 keys (will prompt)"))
                            : service.t("待启动", "Standby")
                    )
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(sshUnloaded ? Color.orange : (sshActive && k > 0 ? .primary : .secondary))
                }
                .help(sshUnloaded
                    ? service.t(
                        "SSH 代理已接管配置，但当前内存中没有 SSH 密钥，每次 ssh / git 都会透传 1Password 弹指纹。点上方「一键提前授权」载入即可免弹窗。",
                        "SSH Agent proxy is active with 0 cached keys, so every ssh / git call still prompts 1Password. Click Pre-Authorize above to load your SSH keys."
                    )
                    : service.t(
                        "复用提前授权内存中的 SSH 密钥本地签名，免弹指纹。",
                        "Signs ssh / git requests in RAM using pre-authorized SSH keys without prompts."
                    ))
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 10)
        .modifier(TahoeFloatingGlassContainer(cornerRadius: 15))
    }

    private func thinGlassProgressBar(ratio: Double, tint: Color) -> some View {
        GeometryReader { geo in
            let clamped = min(max(ratio, 0), 1)
            ZStack(alignment: .leading) {
                Capsule().fill(Color.primary.opacity(colorScheme == .dark ? 0.14 : 0.09))
                Capsule()
                    .fill(
                        LinearGradient(
                            colors: [tint, tint.opacity(0.7)],
                            startPoint: .leading,
                            endPoint: .trailing
                        )
                    )
                    .frame(width: max(geo.size.width * clamped, clamped > 0 ? 4 : 0))
                    .shadow(color: tint.opacity(0.45), radius: 5, x: 0, y: 0)
            }
        }
        .frame(height: 4.5)
    }

    // MARK: - Notices & Footer

    private func opSetupPopoverBanner(_ issue: OpReadiness) -> some View {
        let title: String = {
            switch issue.code {
            case "op_missing":
                return issue.appInstalled
                    ? service.t("未安装官方 op CLI", "1Password CLI (op) missing")
                    : service.t("未安装 1Password 与 CLI", "1Password & CLI not installed")
            case "app_missing":
                return service.t("未安装 1Password 桌面端", "1Password Desktop missing")
            case "app_not_setup":
                return service.t("请先打开并登录 1Password", "Sign in to 1Password first")
            case "cli_integration_disabled":
                return service.t("尚未开启 1Password CLI 集成", "CLI integration is disabled")
            case "app_not_running":
                return service.t("1Password 桌面端未运行", "1Password Desktop not running")
            default:
                return service.t("1Password 环境未就绪", "1Password setup required")
            }
        }()
        let detail: String = {
            switch issue.code {
            case "op_missing":
                return service.t("安装后即可一键提前授权", "Install CLI to enable Pre-Auth")
            case "app_missing":
                return service.t("安装并开启 CLI 集成后即可免弹窗", "Install & enable CLI integration")
            case "app_not_setup":
                return service.t("登录后在「设置 → 开发者」开启 CLI 集成", "Sign in, then enable CLI integration")
            case "cli_integration_disabled":
                return service.t("1Password → 设置 → 开发者 → CLI 集成", "1Password → Settings → Developer")
            case "app_not_running":
                return service.t("启动并解锁 1Password 后即可授权", "Open & unlock 1Password to continue")
            default:
                return service.localizeDaemonText(issue.actionHint)
            }
        }()

        return VStack(alignment: .leading, spacing: 7) {
            HStack(alignment: .top, spacing: 7) {
                Image(systemName: "exclamationmark.triangle.fill")
                    .font(.system(size: 11.5))
                    .foregroundStyle(.orange)
                    .padding(.top, 1)
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                    Text(detail)
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                        .lineLimit(2)
                }
                Spacer(minLength: 4)
            }

            HStack(spacing: 6) {
                if issue.appInstalled && (issue.code == "app_not_setup" || issue.code == "cli_integration_disabled" || issue.code == "app_not_running") {
                    Button {
                        service.open1PasswordApp()
                    } label: {
                        Text(service.t("打开 1Password", "Open 1Password"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.small)
                } else if issue.code == "app_missing" {
                    Button {
                        service.open1PasswordDownloadPage(forCLI: false)
                    } label: {
                        Text(service.t("下载 1Password", "Download"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.small)
                } else if issue.code == "op_missing" {
                    Button {
                        let cmd = issue.appInstalled
                            ? "brew install --cask 1password-cli"
                            : "brew install --cask 1password 1password-cli"
                        service.copyInstallCommand(cmd)
                    } label: {
                        Text(service.t("复制安装命令", "Copy Install Cmd"))
                            .font(.system(size: 11, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.small)
                }

                Button {
                    service.showOpSetupGuide = true
                    onOpenDashboard()
                } label: {
                    Text(service.t("查看引导", "Setup Guide"))
                        .font(.system(size: 11, weight: .medium))
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.small)

                Spacer()
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .modifier(TahoeGlassPillSurface(cornerRadius: 12, tint: .orange))
    }

    private func opVersionBanner(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 11))
                .foregroundStyle(.orange)
            Text(service.t("op 已更新：\(oldVer) → \(newVer)", "op updated: \(oldVer) → \(newVer)"))
                .font(.system(size: 11.5))
                .lineLimit(1)
            Spacer()
            Button {
                Task { await service.acknowledgeOpVersion() }
            } label: {
                Text(service.t("知道了", "Got it"))
                    .font(.system(size: 12, weight: .medium))
                    .padding(.horizontal, 4)
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)
            .disabled(service.isBusy)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .modifier(TahoeGlassPillSurface(cornerRadius: 12, tint: .orange))
    }

    private func floatingPopoverToast(_ msg: String, isError: Bool) -> some View {
        let isNeutralInfo = !isError && (msg.contains("已取消") || msg.lowercased().contains("cancelled"))
        return HStack(spacing: 6) {
            Image(systemName: isError ? "exclamationmark.circle.fill" : (isNeutralInfo ? "info.circle.fill" : "checkmark.circle.fill"))
                .font(.system(size: 11.5))
                .foregroundStyle(isError ? Color.red : (isNeutralInfo ? Color.secondary : Color.accentColor))
            Text(msg)
                .font(.system(size: 11.5, weight: .medium))
                .foregroundStyle(isError ? Color.red : Color.primary)
                .lineLimit(2)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 7)
        .modifier(TahoeGlassPillSurface(cornerRadius: 12, tint: isError ? .red : nil))
        .shadow(color: Color.black.opacity(colorScheme == .dark ? 0.35 : 0.14), radius: 10, x: 0, y: 4)
    }

    private var footerSection: some View {
        HStack(spacing: 8) {
            Button {
                onOpenDashboard()
            } label: {
                HStack(spacing: 4) {
                    Text(service.t("打开主窗口", "Open Dashboard"))
                    Image(systemName: "arrow.up.right")
                        .font(.system(size: 10, weight: .semibold))
                }
                .font(.system(size: 12.5, weight: .medium))
                .padding(.horizontal, 4)
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)

            Spacer()

            if let opVer = service.status?.realOpVersion, !opVer.isEmpty {
                Text("op \(opVer)")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }

            Menu(service.t("退出", "Quit")) {
                Button(service.t("仅隐藏菜单栏（后台继续缓存）", "Hide Menu Bar Only (Keep Caching)")) {
                    service.keepDaemonOnTerminate = true
                    NSApplication.shared.terminate(nil)
                }
                Button(service.t("完全退出并停止缓存", "Quit & Stop Caching")) {
                    service.stopDaemonAndQuit()
                }
            }
            .menuStyle(.borderlessButton)
            .fixedSize()
            .font(.system(size: 12.5, weight: .medium))
            .foregroundStyle(.secondary)
        }
        .padding(.top, 2)
    }

    // MARK: - Formatting

    private var statusColor: Color {
        if !service.config.enabled { return .orange }
        if service.hasOpSetupIssue || service.snapshotUnexpectedEnd != nil || service.sshNeedsPreauth { return .orange }
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var statusSubtitle: String {
        if !service.config.enabled { return service.t("缓存已暂停", "Cache paused") }
        if let issue = service.opSetupIssue {
            switch issue.code {
            case "op_missing": return service.t("未安装 1Password CLI · 需配置", "op CLI missing · setup needed")
            case "app_missing": return service.t("未安装 1Password · 需配置", "1Password missing · setup needed")
            case "app_not_setup": return service.t("1Password 未登录 · 需配置", "1Password not signed in")
            case "cli_integration_disabled": return service.t("未开启 CLI 集成 · 需配置", "CLI integration disabled")
            case "app_not_running": return service.t("1Password 未运行 · 请先打开", "1Password not running")
            default: return service.t("1Password 需先配置", "1Password setup required")
            }
        }
        if let prog = service.status?.preauthProgress, prog.running {
            if prog.total > 0 {
                return service.t("正在载入缓存 \(prog.loaded)/\(prog.total)…", "Loading cache \(prog.loaded)/\(prog.total)…")
            }
            return prog.phase == "waiting_auth" ? service.t("等待指纹确认…", "Waiting for Touch ID…") : service.t("读取条目清单…", "Listing vault items…")
        }
        if let snap = service.status?.snapshot, snap.active {
            return service.t("提前授权生效中 · \(snap.itemCount) 条", "Pre-Auth active · \(snap.itemCount) items")
        }
        if let end = service.snapshotUnexpectedEnd {
            let t = CacheService.shortClockTime(end.endedAt)
            if end.kind == "expired" {
                return t.isEmpty
                    ? service.t("提前授权已到期 · 需重新授权", "Pre-Auth expired · renew needed")
                    : service.t("提前授权已于 \(t) 到期", "Pre-Auth expired at \(t)")
            }
            return t.isEmpty
                ? service.t("提前授权已失效 · 需重新授权", "Pre-Auth cleared · renew needed")
                : service.t("提前授权已于 \(t) 失效", "Pre-Auth cleared at \(t)")
        }
        if service.sshNeedsPreauth {
            return service.t("SSH 未载入密钥 · 需提前授权", "SSH 0 keys · Pre-Auth needed")
        }
        if service.status?.running == true {
            return service.onDemandSurvivesLock
                ? service.t("运行中 · 锁屏后继续生效", "Running · kept on lock")
                : service.t("运行中 · 锁屏立即清空", "Running · clears on lock")
        }
        return service.t("待机中 · 调用 op 时自动启动", "Standby · starts on demand")
    }

    private var todayHitRateText: String {
        let h = service.status?.todayHits ?? 0
        let m = service.status?.todayMisses ?? 0
        let total = h + m
        guard total > 0 else { return "--" }
        return String(format: "%.0f%%", Double(h) / Double(total) * 100.0)
    }

    private func formatShortDuration(_ secs: Int64) -> String {
        L10n.formatShortDuration(secs, en: service.isEnglish)
    }

    private func formatBytes(_ bytes: Int) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        if bytes < 1024 * 1024 {
            return String(format: "%.1f KB", Double(bytes) / 1024.0)
        }
        return String(format: "%.1f MB", Double(bytes) / (1024.0 * 1024.0))
    }
}

// MARK: - Control Center Pure Liquid Glass Interactive Tile

private struct ControlCenterGlassTile: View {
    @Environment(\.colorScheme) private var colorScheme
    let icon: String
    let title: String
    let subtitle: String
    let isAccent: Bool
    let isLoading: Bool
    let isDisabled: Bool
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            VStack(alignment: .leading, spacing: 9) {
                ZStack {
                    Circle()
                        .fill(isAccent ? Color.white.opacity(0.24) : Color.primary.opacity(colorScheme == .dark ? 0.14 : 0.08))
                        .frame(width: 28, height: 28)
                    if isLoading {
                        ProgressView()
                            .controlSize(.small)
                    } else {
                        Image(systemName: icon)
                            .font(.system(size: 13, weight: .medium))
                            .foregroundStyle(isAccent ? Color.white : (isDisabled ? Color.secondary.opacity(0.5) : Color.primary))
                    }
                }

                VStack(alignment: .leading, spacing: 1.5) {
                    Text(title)
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(isAccent ? Color.white : (isDisabled ? Color.secondary : Color.primary))
                        .lineLimit(1)
                    Text(subtitle)
                        .font(.system(size: 10.5))
                        .monospacedDigit()
                        .foregroundStyle(isAccent ? Color.white.opacity(0.84) : Color.secondary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                }
            }
            .padding(11)
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(RoundedRectangle(cornerRadius: 15, style: .continuous))
            .modifier(PureControlCenterGlassModifier(isAccent: isAccent))
        }
        .buttonStyle(.plain)
        .disabled(isDisabled)
        .opacity(isDisabled && !isAccent ? 0.6 : 1.0)
    }
}

private struct PureControlCenterGlassModifier: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    let isAccent: Bool

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: 15, style: .continuous)
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            if isAccent {
                content
                    .glassEffect(.regular.tint(Color.accentColor.opacity(0.88)).interactive(), in: shape)
            } else {
                content
                    .glassEffect(.regular.interactive(), in: shape)
            }
        } else {
            fallbackTile(content: content, shape: shape)
        }
        #else
        fallbackTile(content: content, shape: shape)
        #endif
    }

    private func fallbackTile(content: Content, shape: RoundedRectangle) -> some View {
        content
            .background(
                ZStack {
                    if isAccent {
                        shape.fill(Color.accentColor)
                    } else {
                        shape.fill(.ultraThinMaterial)
                    }
                    shape.strokeBorder(
                        Color.white.opacity(isAccent ? 0.35 : (colorScheme == .dark ? 0.2 : 0.8)),
                        lineWidth: 0.7
                    )
                }
            )
    }
}
