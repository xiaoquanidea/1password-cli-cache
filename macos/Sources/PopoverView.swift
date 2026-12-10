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

            if let st = service.status, st.opVersionChanged {
                opVersionBanner(from: st.knownOpVersion, to: st.realOpVersion)
            }

            // 2-Column Control Center Interactive Liquid Glass Tiles
            controlCenterTiles

            // Single Unified Glass Telemetry + Countdown Module
            unifiedStatsAndProgressModule

            // Quick TTL Selector
            quickTTLSection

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
                            notice: newVal ? "已启用内存缓存" : "已暂停缓存并清空内存"
                        )
                    }
                }
            ))
            .labelsHidden()
            .toggleStyle(.switch)
            .controlSize(.small)
            .help("开启/暂停内存缓存；关闭后会立即清空全部已缓存密码")
        }
        .padding(.horizontal, 2)
    }

    // MARK: - Control Center Liquid Glass Tiles

    private var controlCenterTiles: some View {
        let preauthSubtitle: String = {
            if service.isPreauthRunning { return "正在装载…" }
            if let snap = service.status?.snapshot, snap.active {
                return "\(snap.itemCount) 条 · \(formatShortDuration(snap.remainingSeconds))"
            }
            return "默认 \(CacheService.formatShortTTL(service.config.preauthTTLSeconds))"
        }()

        let clearSubtitle: String = {
            if service.totalCachedCount > 0 {
                return "\(formatBytes(Int(service.status?.totalBytes ?? 0))) 内存"
            }
            return "当前无缓存"
        }()

        return HStack(spacing: 9) {
            ControlCenterGlassTile(
                icon: "touchid",
                title: service.isPreauthRunning ? "授权中…" : "一键提前授权",
                subtitle: preauthSubtitle,
                isAccent: service.config.enabled,
                isLoading: service.isPreauthRunning,
                isDisabled: service.isPreauthRunning || service.isBusy || !service.config.enabled
            ) {
                Task { await service.runPreauthWithSavedDefaults() }
            }

            ControlCenterGlassTile(
                icon: "trash",
                title: "清空缓存",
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
                    Text("今日免弹窗")
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                    Text("\(service.status?.todayHits ?? 0) 次")
                        .font(.system(size: 16, weight: .semibold))
                        .monospacedDigit()
                }

                Spacer()

                VStack(alignment: .trailing, spacing: 1.5) {
                    Text("免弹窗比例")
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
                        Text(prog.total > 0 ? "正在装载（\(prog.loaded)/\(prog.total)）" : "等待指纹确认…")
                            .font(.system(size: 11, weight: .medium))
                        Spacer()
                        Button {
                            Task { await service.cancelPreauth() }
                        } label: {
                            Text("取消")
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
                        Text(snap.keepOnLock ? "提前授权 · 锁屏后继续生效" : "提前授权倒计时")
                            .font(.system(size: 11, weight: .medium))
                            .foregroundStyle(.secondary)
                        Spacer()
                        Text("剩余 \(formatShortDuration(snap.remainingSeconds))")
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
                            Text("检测到 \(snap.newItemsDetected) 条新条目 · 点上方按钮可 1 秒同步")
                                .font(.system(size: 10.5))
                                .foregroundStyle(Color.accentColor)
                        }
                        .padding(.top, 2)
                    }
                }
            }

            if service.config.sshAgentEnabled {
                Divider().opacity(0.28)
                HStack(spacing: 6) {
                    Image(systemName: "terminal")
                        .font(.system(size: 10.5, weight: .medium))
                        .foregroundStyle(service.status?.sshAgentActive == true ? Color.accentColor : .secondary)
                    Text("SSH / Git 代理")
                        .font(.system(size: 11, weight: .medium))
                        .foregroundStyle(.secondary)
                    Spacer()
                    let k = service.status?.sshAgentKeys ?? 0
                    Text(
                        service.status?.sshAgentActive == true
                            ? (k > 0 ? "免弹窗 · \(k) 把密钥" : "就绪（待授权）")
                            : "待启动"
                    )
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(service.status?.sshAgentActive == true && k > 0 ? .primary : .secondary)
                }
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

    // MARK: - Quick Preauth Duration Selector

    private var quickTTLSection: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("提前授权有效时长")
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                Text(formatShortDuration(service.config.preauthTTLSeconds))
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }
            .padding(.horizontal, 2)
            .help("设置点击「一键提前授权」后的有效时长；修改后从下次授权起生效")

            TahoeSegmentedControl(
                selection: Binding(
                    get: { service.config.preauthTTLSeconds },
                    set: { secs in
                        let label = Self.preauthPresetLabel(for: secs)
                        let hasActive = service.status?.snapshot?.active == true
                        let notice = hasActive
                            ? "提前授权时长已设为 \(label)（下次授权生效）"
                            : "提前授权时长已设为 \(label)"
                        Task { await service.updateConfig(preauthTTL: "\(secs)", notice: notice) }
                    }
                ),
                options: [
                    (Int64(14400), "4h"),
                    (Int64(28800), "8h"),
                    (Int64(43200), "12h"),
                    (Int64(86400), "24h"),
                    (Int64(259200), "3天"),
                    (Int64(604800), "7天"),
                ],
                height: 27,
                fontSize: 11
            )
            .frame(maxWidth: .infinity)
        }
    }

    // MARK: - Notices & Footer

    private func opVersionBanner(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 8) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 11))
                .foregroundStyle(.orange)
            Text("op 已更新：\(oldVer) → \(newVer)")
                .font(.system(size: 11.5))
                .lineLimit(1)
            Spacer()
            Button {
                Task { await service.acknowledgeOpVersion() }
            } label: {
                Text("知道了")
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
        let isNeutralInfo = !isError && msg.contains("已取消")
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
                    Text("打开主窗口")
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

            Menu("退出") {
                Button("仅退出菜单栏（后台缓存继续）") {
                    service.keepDaemonOnTerminate = true
                    NSApplication.shared.terminate(nil)
                }
                Button("退出并停止服务（恢复默认 SSH 配置）") {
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
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var statusSubtitle: String {
        if !service.config.enabled { return "缓存已暂停" }
        if let prog = service.status?.preauthProgress, prog.running {
            if prog.total > 0 {
                return "正在载入缓存 \(prog.loaded)/\(prog.total)…"
            }
            return prog.phase == "waiting_auth" ? "等待指纹确认…" : "读取条目清单…"
        }
        if let snap = service.status?.snapshot, snap.active {
            return "提前授权生效中 · \(snap.itemCount) 条"
        }
        if service.status?.running == true {
            return service.config.clearOnScreenLock ? "运行中 · 锁屏立即清空" : "运行中"
        }
        return "待机中 · 调用 op 时自动启动"
    }

    private var todayHitRateText: String {
        let h = service.status?.todayHits ?? 0
        let m = service.status?.todayMisses ?? 0
        let total = h + m
        guard total > 0 else { return "--" }
        return String(format: "%.0f%%", Double(h) / Double(total) * 100.0)
    }

    private static func preauthPresetLabel(for secs: Int64) -> String {
        switch secs {
        case 14400: return "4h"
        case 28800: return "8h"
        case 43200: return "12h"
        case 86400: return "24h"
        case 259200: return "3 天"
        case 604800: return "7 天"
        default: return "\(secs)s"
        }
    }

    private func formatShortDuration(_ secs: Int64) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs >= 86400 {
            let d = secs / 86400
            let remH = (secs % 86400) / 3600
            return remH == 0 ? "\(d) 天" : "\(d)天\(remH)h"
        }
        if secs % 3600 == 0 { return "\(secs / 3600)h" }
        if secs < 3600 { return "\(secs / 60)m" }
        let h = secs / 3600
        let m = (secs % 3600) / 60
        return m == 0 ? "\(h)h" : "\(h)h\(m)m"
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
