import AppKit
import Charts
import SwiftUI

enum DashboardTab: String, CaseIterable, Identifiable {
    case overview = "概览"
    case activity = "调用明细"
    case analytics = "统计分析"
    case cache = "已缓存条目"
    case settings = "设置"

    var id: String { rawValue }

    func title(en isEnglish: Bool) -> String {
        switch self {
        case .overview: return L10n.t("概览", "Overview", en: isEnglish)
        case .activity: return L10n.t("调用明细", "Activity Logs", en: isEnglish)
        case .analytics: return L10n.t("统计分析", "Analytics", en: isEnglish)
        case .cache: return L10n.t("已缓存条目", "Cached Items", en: isEnglish)
        case .settings: return L10n.t("设置", "Settings", en: isEnglish)
        }
    }

    var icon: String {
        switch self {
        case .overview: return "chart.bar"
        case .activity: return "clock"
        case .analytics: return "chart.pie"
        case .cache: return "memorychip"
        case .settings: return "gearshape"
        }
    }
}

enum UnifiedLockSelection: Hashable {
    case clearOnLock
    case stayActive
    case legacyMixed
}

enum InspectedCacheItem: Identifiable {
    case onDemand(CachedItemSummary)
    case snapshot(SnapshotItemView)

    var id: String {
        switch self {
        case .onDemand(let item): return "ondemand:\(item.id)"
        case .snapshot(let item): return "snap:\(item.id)"
        }
    }
}

private enum AnalyticsChartRange: Int, CaseIterable, Hashable {
    case hours12 = 0
    case days7 = 7
    case days30 = 30
}

private enum AnalyticsWindowRange: Int, CaseIterable, Hashable {
    case days7 = 7
    case days30 = 30
}

struct DashboardView: View {
    @Environment(\.colorScheme) private var colorScheme
    @ObservedObject var service: CacheService
    @State private var selectedTab: DashboardTab
    @State private var activityFilter: String = "all"
    @State private var activitySearch: String = ""
    @State private var activityHourFilter: String? = nil
    @State private var cacheSearch: String = ""
    @State private var cacheSearchFromJump: Bool = false

    // Interactive chart & detail sheet state
    @State private var chartRange: AnalyticsChartRange = .hours12
    @State private var selectedChartHour: String? = nil
    @State private var hoveredChartHour: String? = nil
    @State private var selectedChartDay: String? = nil
    @State private var hoveredChartDay: String? = nil
    @State private var analyticsWindow: AnalyticsWindowRange = .days7
    @State private var selectedAnalyticsDay: String? = nil
    @State private var hoveredAnalyticsDay: String? = nil
    @State private var inspectedEvent: ActivityEvent? = nil
    @State private var inspectedCacheItem: InspectedCacheItem? = nil

    // Optional narrowing inside Pre-auth page (collapsed by default)
    @State private var showScopeFilters: Bool = false
    @State private var preauthVaultFilter: String = ""
    @State private var preauthTagsFilter: String = ""

    // Scroll pagination state for Cached Items page (prevents jank with 500–5,000 items)
    private let cachePageSize: Int = 50
    @State private var visibleSnapCount: Int = 50
    @State private var visibleOnDemandCount: Int = 50

    // Advanced parameters disclosure in Settings (collapsed by default)
    @State private var showAdvancedSettings: Bool = false
    @State private var showCleanupConfirm: Bool = false
    @State private var showAnalyticsResetDialog: Bool = false

    @Namespace private var sidebarGlassNS

    private let onTitleChange: ((String) -> Void)?

    init(service: CacheService, initialTab: DashboardTab = .overview, onTitleChange: ((String) -> Void)? = nil) {
        self.service = service
        self.onTitleChange = onTitleChange
        _selectedTab = State(initialValue: initialTab)
    }

    var body: some View {
        ZStack {
            // Real high-translucency macOS HUD / Control Center behind-window optical blur
            TahoeWindowBackdrop()
                .ignoresSafeArea()

            HStack(spacing: 16) {
                floatingGlassSidebar
                    .frame(width: 204)
                    .padding(.leading, 12)
                    .padding(.top, 34)
                    .padding(.bottom, 12)

                VStack(spacing: 0) {
                    floatingTopBar
                        .padding(.top, 26)
                        .padding(.bottom, 12)
                        .padding(.trailing, 18)

                    noticeStack

                    Group {
                        switch selectedTab {
                        case .overview:
                            overviewPage
                        case .activity:
                            activityPage
                        case .analytics:
                            analyticsPage
                        case .cache:
                            cachePage
                        case .settings:
                            settingsPage
                        }
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                }
                .overlay(alignment: .bottom) {
                    if let msg = service.feedbackMessage {
                        floatingFeedbackToast(msg, isError: service.feedbackIsError)
                            .padding(.bottom, 18)
                            .transition(.move(edge: .bottom).combined(with: .opacity))
                            .allowsHitTesting(false)
                    }
                }
                .animation(.spring(response: 0.28, dampingFraction: 0.86), value: service.feedbackMessage)
            }
            .ignoresSafeArea(.container, edges: .top)
        }
        .frame(minWidth: 840, minHeight: 580)
        .background {
            // Native macOS Cmd+1..5 sidebar tab shortcuts
            Group {
                Button("") { selectedTab = .overview }.keyboardShortcut("1", modifiers: .command)
                Button("") { selectedTab = .activity }.keyboardShortcut("2", modifiers: .command)
                Button("") { selectedTab = .analytics }.keyboardShortcut("3", modifiers: .command)
                Button("") { selectedTab = .cache }.keyboardShortcut("4", modifiers: .command)
                Button("") { selectedTab = .settings }.keyboardShortcut("5", modifiers: .command)
            }
            .opacity(0)
            .allowsHitTesting(false)
        }
        .sheet(item: $inspectedEvent) { ev in
            eventDetailSheet(ev)
        }
        .sheet(item: $inspectedCacheItem) { item in
            cacheItemDetailSheet(item)
        }
        .sheet(isPresented: $service.showOpSetupGuide) {
            opSetupGuideSheet
        }
        .onAppear {
            service.applyAppearance()
            onTitleChange?(selectedTab.title(en: service.isEnglish))
            if selectedTab == .analytics {
                Task { await service.refreshAnalytics(days: analyticsWindow.rawValue, force: true) }
            } else if selectedTab == .overview && chartRange != .hours12 {
                Task { await service.refreshAnalytics(days: chartRange.rawValue) }
            }
        }
        .onChange(of: service.languageMode) { _ in
            onTitleChange?(selectedTab.title(en: service.isEnglish))
        }
        .onChange(of: chartRange) { newRange in
            hoveredChartHour = nil
            selectedChartHour = nil
            hoveredChartDay = nil
            selectedChartDay = nil
            if newRange != .hours12 {
                Task { await service.refreshAnalytics(days: newRange.rawValue, force: true) }
            }
        }
        .onChange(of: analyticsWindow) { newWin in
            hoveredAnalyticsDay = nil
            selectedAnalyticsDay = nil
            Task { await service.refreshAnalytics(days: newWin.rawValue, force: true) }
        }
        .onChange(of: selectedTab) { newTab in
            if newTab != .activity {
                activityHourFilter = nil
            }
            if newTab != .analytics {
                hoveredAnalyticsDay = nil
                selectedAnalyticsDay = nil
            }
            if newTab != .overview {
                hoveredChartHour = nil
                selectedChartHour = nil
                hoveredChartDay = nil
                selectedChartDay = nil
            }
            if newTab != .cache && cacheSearchFromJump {
                cacheSearch = ""
                cacheSearchFromJump = false
            }
            onTitleChange?(newTab.title(en: service.isEnglish))
            Task {
                await service.refresh()
                switch newTab {
                case .analytics:
                    await service.refreshAnalytics(days: analyticsWindow.rawValue, force: true)
                case .overview where chartRange != .hours12:
                    await service.refreshAnalytics(days: chartRange.rawValue)
                case .settings:
                    await service.refreshAnalytics(days: analyticsWindow.rawValue)
                default:
                    break
                }
            }
        }
        .onChange(of: service.status?.hits) { _ in
            if selectedTab == .analytics {
                Task { await service.refreshAnalytics(days: analyticsWindow.rawValue) }
            } else if selectedTab == .overview && chartRange != .hours12 {
                Task { await service.refreshAnalytics(days: chartRange.rawValue) }
            } else if selectedTab == .settings {
                Task { await service.refreshAnalytics(days: analyticsWindow.rawValue) }
            }
        }
        .onChange(of: service.status?.misses) { _ in
            if selectedTab == .analytics {
                Task { await service.refreshAnalytics(days: analyticsWindow.rawValue) }
            } else if selectedTab == .overview && chartRange != .hours12 {
                Task { await service.refreshAnalytics(days: chartRange.rawValue) }
            } else if selectedTab == .settings {
                Task { await service.refreshAnalytics(days: analyticsWindow.rawValue) }
            }
        }
        .confirmationDialog(
            service.t("清空调用统计历史", "Clear Usage Analytics"),
            isPresented: $showAnalyticsResetDialog,
            titleVisibility: .visible
        ) {
            Button(service.t("仅清空调用明细（保留每日汇总）", "Clear Detailed Events Only (Keep Daily Summaries)"), role: .destructive) {
                Task { await service.resetAnalytics(eventsOnly: true) }
            }
            Button(service.t("全部清空（含每日汇总与累计计数）", "Clear All History & Daily Summaries"), role: .destructive) {
                Task { await service.resetAnalytics(eventsOnly: false) }
            }
            Button(service.t("取消", "Cancel"), role: .cancel) {}
        } message: {
            Text(service.t(
                "仅清理本地 SQLite 调用统计与审计历史，不会影响内存中的已缓存凭据或 1Password 数据。",
                "Only clears local SQLite usage statistics and audit history. Cached RAM secrets and 1Password items are untouched."
            ))
        }
        // Automatically keep status live: 1s while loading pre-auth, 2s while window is open.
        .task {
            await service.refresh()
            while !Task.isCancelled {
                let ns: UInt64 = service.isPreauthRunning ? 1_000_000_000 : 2_000_000_000
                try? await Task.sleep(nanoseconds: ns)
                guard !Task.isCancelled else { break }
                await service.refresh()
            }
        }
    }

    // MARK: - Floating Liquid Glass Sidebar Island

    private var floatingGlassSidebar: some View {
        sidebarIslandBody
            .frame(maxHeight: .infinity)
            .modifier(TahoeFloatingGlassContainer(cornerRadius: 18))
    }

    @ViewBuilder
    private var sidebarIslandBody: some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            GlassEffectContainer(spacing: 4) {
                sidebarIslandStack
            }
        } else {
            sidebarIslandStack
        }
        #else
        sidebarIslandStack
        #endif
    }

    private var sidebarIslandStack: some View {
        VStack(alignment: .leading, spacing: 0) {
            sidebarBrandHeader
                .padding(.horizontal, 12)
                .padding(.top, 12)
                .padding(.bottom, 10)

            Divider()
                .opacity(colorScheme == .dark ? 0.22 : 0.28)
                .padding(.horizontal, 12)

            VStack(alignment: .leading, spacing: 2) {
                sidebarGroupLabel(service.t("监控与审计", "MONITORING"))
                    .padding(.top, 10)
                    .padding(.bottom, 3)

                sidebarRowButton(.overview)
                sidebarRowButton(.activity)
                sidebarRowButton(.analytics)

                sidebarGroupLabel(service.t("内存凭据", "MEMORY"))
                    .padding(.top, 10)
                    .padding(.bottom, 3)

                sidebarRowButton(.cache)
            }
            .padding(.horizontal, 10)

            Spacer(minLength: 8)

            sidebarLiveGuardCard
                .padding(.horizontal, 10)

            Divider()
                .opacity(colorScheme == .dark ? 0.22 : 0.28)
                .padding(.horizontal, 12)
                .padding(.vertical, 8)

            sidebarRowButton(.settings)
                .padding(.horizontal, 10)
                .padding(.bottom, 10)
        }
    }

    private static let cachedAppBrandIcon: NSImage? = {
        Bundle.main.image(forResource: "AppIcon")
    }()

    private var sidebarBrandHeader: some View {
        HStack(spacing: 8) {
            if let appIcon = Self.cachedAppBrandIcon {
                Image(nsImage: appIcon)
                    .resizable()
                    .interpolation(.high)
                    .aspectRatio(contentMode: .fit)
                    .frame(width: 30, height: 30)
                    .shadow(color: Color.black.opacity(colorScheme == .dark ? 0.28 : 0.10), radius: 2.5, x: 0, y: 1)
            } else {
                ZStack {
                    RoundedRectangle(cornerRadius: 7.5, style: .continuous)
                        .fill(
                            LinearGradient(
                                colors: [Color(white: 0.96), Color(white: 0.86)],
                                startPoint: .top,
                                endPoint: .bottom
                            )
                        )
                    Circle()
                        .strokeBorder(Color.accentColor.opacity(0.30), lineWidth: 1.6)
                        .padding(4)
                    Circle()
                        .fill(
                            LinearGradient(
                                colors: [Color(red: 0.10, green: 0.45, blue: 0.96), Color(red: 0.04, green: 0.28, blue: 0.72)],
                                startPoint: .top,
                                endPoint: .bottom
                            )
                        )
                        .padding(6.5)
                    Image(systemName: "lock.fill")
                        .font(.system(size: 8, weight: .bold))
                        .foregroundStyle(.white)
                }
                .frame(width: 26, height: 26)
                .shadow(color: Color.black.opacity(0.12), radius: 2.5, x: 0, y: 1)
            }

            VStack(alignment: .leading, spacing: 1.5) {
                Text("1Password Cache")
                    .font(.system(size: 12.5, weight: .semibold))
                    .foregroundStyle(.primary)
                    .lineLimit(1)

                HStack(spacing: 5) {
                    LiveStatusDot(color: statusColor, size: 5.5)
                    Text(sidebarBrandSubtitle)
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }
            Spacer(minLength: 0)
        }
    }

    private var sidebarBrandSubtitle: String {
        let base = daemonBrandStatusText
        if let opVer = service.status?.realOpVersion, !opVer.isEmpty {
            return "\(base) · op \(opVer)"
        }
        return base
    }

    private var daemonBrandStatusText: String {
        if !service.config.enabled { return service.t("已暂停", "Paused") }
        if service.hasOpSetupIssue { return service.t("需配置 1Password", "Setup 1Password") }
        if service.status?.running == true { return service.t("运行中", "Running") }
        return service.t("待机", "Standby")
    }

    private func sidebarGroupLabel(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 10, weight: .semibold))
            .tracking(0.35)
            .foregroundStyle(.tertiary)
            .padding(.horizontal, 10)
    }

    private var sidebarLiveGuardCard: some View {
        let cardFill = colorScheme == .dark ? Color.white.opacity(0.055) : Color.primary.opacity(0.042)
        let cardStroke = colorScheme == .dark ? Color.white.opacity(0.09) : Color.primary.opacity(0.07)
        let snap = service.status?.snapshot
        let isSnapActive = snap?.active == true

        return VStack(alignment: .leading, spacing: 8) {
            if let prog = service.status?.preauthProgress, prog.running {
                HStack(spacing: 6) {
                    ProgressView()
                        .controlSize(.mini)
                    Text(service.t("正在提前授权…", "Authorizing…"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                    Spacer(minLength: 4)
                    if prog.total > 0 {
                        Text("\(prog.loaded)/\(prog.total)")
                            .font(.system(size: 10.5, weight: .medium))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                            .lineLimit(1)
                    }
                }

                let ratio = prog.total > 0 ? min(Double(prog.loaded) / Double(max(prog.total, 1)), 1.0) : 0.18
                luminousProgressBar(ratio: ratio, tint: .accentColor)
            } else if let snap, isSnapActive {
                let isExpiring = snap.remainingSeconds > 0 && snap.remainingSeconds <= 900
                let total = max(Double(snap.ttlSeconds), 1.0)
                let ratio = min(max(Double(snap.remainingSeconds) / total, 0.0), 1.0)
                let rem = formatShortDuration(snap.remainingSeconds)

                HStack(spacing: 6) {
                    LiveStatusDot(color: isExpiring ? .orange : .green, size: 7)
                    Text(service.t("提前授权中", "Pre-Auth"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                    Spacer(minLength: 4)
                    Text(service.t("剩 \(rem)", "\(rem) left"))
                        .font(.system(size: 10.5, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                }

                luminousProgressBar(ratio: ratio, tint: isExpiring ? .orange : .accentColor)
            } else {
                let isPaused = !service.config.enabled
                HStack(spacing: 6) {
                    LiveStatusDot(color: isPaused ? .orange : .orange.opacity(0.85), size: 7)
                    Text(isPaused ? service.t("缓存已暂停", "Cache Paused") : service.t("尚未预授权", "Not Pre-Authed"))
                        .font(.system(size: 11.5, weight: .semibold))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                    Spacer(minLength: 4)
                    Text(service.t("\(service.totalCachedCount) 条", "\(service.totalCachedCount)"))
                        .font(.system(size: 10.5, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                        .lineLimit(1)
                }

                Text(isPaused
                     ? service.t("暂停期间所有请求直连 1Password", "Requests pass directly to 1Password")
                     : service.t("在概览右上角按 1 次指纹载入凭据", "Use Pre-Authorize in Overview to load"))
                    .font(.system(size: 10.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                    .fixedSize(horizontal: false, vertical: true)
            }

            HStack(spacing: 6) {
                sidebarGuardMetricCell(
                    title: service.t("SSH 代理", "SSH Agent"),
                    value: sidebarSSHMetricValue
                )
                sidebarGuardMetricCell(
                    title: service.t("授权范围", "Scope"),
                    value: sidebarScopeMetricValue(snap: isSnapActive ? snap : nil)
                )
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 10)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(cardFill)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(cardStroke, lineWidth: 0.6)
        )
    }

    private func sidebarGuardMetricCell(title: String, value: String) -> some View {
        let cellFill = colorScheme == .dark ? Color.white.opacity(0.06) : Color.white.opacity(0.68)
        let cellStroke = colorScheme == .dark ? Color.white.opacity(0.08) : Color.primary.opacity(0.06)
        return VStack(alignment: .leading, spacing: 2) {
            Text(title)
                .font(.system(size: 9.5, weight: .medium))
                .foregroundStyle(.tertiary)
                .lineLimit(1)
            Text(value)
                .font(.system(size: 11, weight: .semibold))
                .monospacedDigit()
                .foregroundStyle(.primary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 7.5)
        .padding(.vertical, 5.5)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(cellFill)
        )
        .overlay(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .strokeBorder(cellStroke, lineWidth: 0.5)
        )
    }

    private var sidebarSSHMetricValue: String {
        guard service.config.sshAgentEnabled else {
            return service.t("未开启", "Off")
        }
        if service.status?.sshAgentActive == true {
            let k = service.status?.sshAgentKeys ?? 0
            return service.t("\(k) 把密钥", "\(k) key\(k == 1 ? "" : "s")")
        }
        return service.t("待机中", "Standby")
    }

    private func sidebarScopeMetricValue(snap: SnapshotSummary?) -> String {
        if let snap, !snap.scopeLabel.isEmpty {
            // Strip any appended " · 库:<vault>" / " · 标签:<tags>" suffixes before matching the base scope label
            // produced by Go vaultindex ("工作与开发全量…" / "纯开发运维…" / "全量非金融条目…").
            let base = (snap.scopeLabel.components(separatedBy: " · ").first ?? snap.scopeLabel).lowercased()
            if base.contains("工作") || base.contains("work") {
                return service.t("常用工作", "Work")
            }
            if base.contains("纯开发") || base.contains("仅开发") || base.contains("dev") {
                return service.t("仅开发", "Dev Only")
            }
            if base.contains("全量非金融") || base.contains("全部") || base.contains("all") {
                return service.t("全部非金融", "All Safe")
            }
        }
        switch service.config.preauthScope {
        case "dev": return service.t("仅开发", "Dev Only")
        case "all": return service.t("全部非金融", "All Safe")
        default: return service.t("常用工作", "Work")
        }
    }

    private func sidebarBadgeText(for tab: DashboardTab) -> String? {
        switch tab {
        case .cache:
            return service.totalCachedCount > 0 ? "\(service.totalCachedCount)" : nil
        case .overview, .activity, .analytics, .settings:
            return nil
        }
    }

    private func sidebarRowButton(_ tab: DashboardTab) -> some View {
        let isSelected = selectedTab == tab
        return Button {
            withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                selectedTab = tab
            }
        } label: {
            HStack(spacing: 9) {
                Image(systemName: tab.icon)
                    .font(.system(size: 13.5, weight: isSelected ? .semibold : .regular))
                    .foregroundStyle(isSelected ? Color.accentColor : .secondary)
                    .frame(width: 18)

                Text(tab.title(en: service.isEnglish))
                    .font(.system(size: 13, weight: isSelected ? .semibold : .medium))
                    .foregroundStyle(isSelected ? .primary : .secondary)
                    .lineLimit(1)

                Spacer(minLength: 4)

                if let badge = sidebarBadgeText(for: tab) {
                    Text(badge)
                        .font(.system(size: 11, weight: isSelected ? .semibold : .medium))
                        .monospacedDigit()
                        .foregroundStyle(isSelected ? Color.accentColor : .secondary)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
            .modifier(SidebarSelectionGlassModifier(isSelected: isSelected, namespace: sidebarGlassNS))
        }
        .buttonStyle(.plain)
    }

    // MARK: - Floating Liquid Glass Top Toolbar

    private var floatingTopBar: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 2.5) {
                Text(selectedTab.title(en: service.isEnglish))
                    .font(.system(size: 20, weight: .semibold))
                Text(currentNavigationSubtitle)
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
            }

            Spacer()

            toolbarActionPills
        }
        .padding(.leading, 4)
    }

    @ViewBuilder
    private var toolbarActionPills: some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            GlassEffectContainer(spacing: 8) {
                HStack(spacing: 8) {
                    if selectedTab == .overview {
                        if service.isPreauthRunning {
                            Button {} label: {
                                HStack(spacing: 6) {
                                    ProgressView().controlSize(.small)
                                    Text(service.t("授权中…", "Authorizing…"))
                                        .font(.system(size: 12.5, weight: .medium))
                                }
                            }
                            .buttonStyle(.glass)
                            .controlSize(.large)
                            .disabled(true)
                        } else {
                            Button {
                                Task { await service.runPreauthWithSavedDefaults() }
                            } label: {
                                Label(service.t("一键提前授权", "Pre-Authorize"), systemImage: "touchid")
                                    .font(.system(size: 12.5, weight: .semibold))
                            }
                            .buttonStyle(.glassProminent)
                            .controlSize(.large)
                            .disabled(service.isBusy || !service.config.enabled)
                            .help(service.t(
                                "按 1 次指纹载入常用密码（已生效时自动仅同步新增/改动条目并续期；当前默认：\(service.preauthQuickLabel)）",
                                "Authorize once with Touch ID to load common secrets into encrypted RAM (auto-syncs incrementally when active; default: \(service.preauthQuickLabel))"
                            ))
                        }

                        ToolbarGlassIconButton(
                            systemName: "trash",
                            helpText: service.t("立即清空内存中全部已缓存密码", "Clear all cached secrets from RAM immediately"),
                            isDisabled: service.isBusy || service.totalCachedCount == 0
                        ) {
                            Task { await service.clearCache() }
                        }
                        .padding(3)
                        .glassEffect(.regular, in: .circle)
                    } else if selectedTab == .analytics {
                        TahoeSegmentedControl(
                            selection: $analyticsWindow,
                            options: [
                                (AnalyticsWindowRange.days7, service.t("近 7 天", "7 Days")),
                                (AnalyticsWindowRange.days30, service.t("近 30 天", "30 Days")),
                            ]
                        )
                        .frame(width: 156)
                    } else if selectedTab == .cache {
                        Button {
                            Task { await service.clearCache() }
                        } label: {
                            Label(service.t("清空全部", "Clear All"), systemImage: "trash")
                                .font(.system(size: 12.5, weight: .medium))
                        }
                        .buttonStyle(.glass)
                        .controlSize(.large)
                        .disabled(service.isBusy || service.totalCachedCount == 0)
                        .help(service.t("立即清空内存中全部已缓存密码", "Clear all cached secrets from RAM immediately"))
                    }
                }
            }
        } else {
            toolbarActionPillsFallback
        }
        #else
        toolbarActionPillsFallback
        #endif
    }

    private var toolbarActionPillsFallback: some View {
        HStack(spacing: 8) {
            if selectedTab == .overview {
                Button {
                    Task { await service.runPreauthWithSavedDefaults() }
                } label: {
                    Label(service.isPreauthRunning ? service.t("授权中…", "Authorizing…") : service.t("一键提前授权", "Pre-Authorize"), systemImage: "touchid")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
            } else if selectedTab == .analytics {
                TahoeSegmentedControl(
                    selection: $analyticsWindow,
                    options: [
                        (AnalyticsWindowRange.days7, service.t("近 7 天", "7 Days")),
                        (AnalyticsWindowRange.days30, service.t("近 30 天", "30 Days")),
                    ]
                )
                .frame(width: 156)
            }
            if selectedTab == .overview || selectedTab == .cache {
                Button {
                    Task { await service.clearCache() }
                } label: {
                    if selectedTab == .cache {
                        Label(service.t("清空全部", "Clear All"), systemImage: "trash")
                    } else {
                        Image(systemName: "trash")
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.large)
                .disabled(service.isBusy || service.totalCachedCount == 0)
            }
        }
    }

    private var currentNavigationSubtitle: String {
        switch selectedTab {
        case .overview:
            if let st = service.status, st.running {
                let up = formatDuration(st.uptimeSeconds)
                return service.t("后台缓存服务运行中 · 已运行 \(up)", "Background cache daemon running · uptime \(up)")
            }
            return service.config.enabled
                ? service.t("待机中 · 调用 op 时自动启动", "Standby · starts automatically on op commands")
                : service.t("缓存已暂停", "Cache paused")
        case .activity:
            let count = service.status?.recentEvents.count ?? 0
            return count > 0
                ? service.t("最近 \(count) 条 · 只记谁查了哪条，绝不记密码内容", "Latest \(count) events · tracks callers & targets only, never secret values")
                : service.t("只记谁查了哪条，绝不记密码内容", "Tracks callers & targets only, never secret values")
        case .analytics:
            if let rep = service.analytics, rep.lifetime.hits > 0 {
                return service.t(
                    "历史累计免弹窗 \(rep.lifetime.hits) 次 · 活跃 \(rep.lifetime.activeDays) 天 · 仅本地汇总",
                    "\(rep.lifetime.hits) lifetime cached · \(rep.lifetime.activeDays) active day(s) · local only"
                )
            }
            return service.t("多日调用趋势、高频调用方与弹指纹原因分析", "Multi-day trends, top callers, and Touch ID prompt breakdown")
        case .cache:
            let count = service.totalCachedCount
            if count > 0 {
                let bytes = formatBytes(Int(service.status?.totalBytes ?? 0))
                return service.t("已缓存 \(count) 条 · 占用内存 \(bytes)", "\(count) items cached · \(bytes) in RAM")
            }
            return service.t("当前内存中没有缓存密码", "No secrets currently cached in RAM")
        case .settings:
            let opVer = service.status?.realOpVersion ?? ""
            let appVer = service.status?.version ?? ""
            if !opVer.isEmpty && !appVer.isEmpty {
                return "v\(appVer) · 1Password CLI \(opVer)"
            }
            return service.t("缓存时长与安全保护选项", "Cache duration and security preferences")
        }
    }

    // MARK: - Top Notice Stack

    @ViewBuilder
    private var noticeStack: some View {
        let opIssue = service.opSetupIssue
        let snap = service.status?.snapshot
        let isExpiring = snap?.active == true && (snap?.remainingSeconds ?? 0) > 0 && (snap?.remainingSeconds ?? 0) <= 900
        let hasNewItems = snap?.active == true && (snap?.newItemsDetected ?? 0) > 0
        let snapshotEnded = service.snapshotUnexpectedEnd
        let sshUnloaded = snapshotEnded == nil && service.sshNeedsPreauth
        let sshRuleMissing = service.config.sshAgentEnabled && service.status?.running == true && service.status?.sshConfigManaged == false
        let opConflict = !(service.status?.opPathConflict ?? "").isEmpty
        let hasNotice = opIssue != nil
            || service.status?.preauthProgress?.running == true
            || isExpiring
            || hasNewItems
            || snapshotEnded != nil
            || sshUnloaded
            || service.status?.opVersionChanged == true
            || sshRuleMissing
            || opConflict

        if hasNotice {
            VStack(spacing: 8) {
                if let issue = opIssue {
                    opSetupGuidanceStrip(issue)
                }
                if let prog = service.status?.preauthProgress, prog.running {
                    preauthProgressStrip(prog)
                } else if let snap, isExpiring {
                    expiringSoonStrip(snap)
                } else if let snap, hasNewItems {
                    newItemsDetectedStrip(snap)
                } else if let end = snapshotEnded {
                    snapshotEndedStrip(end)
                } else if sshUnloaded {
                    sshKeysUnloadedStrip
                }
                if sshRuleMissing {
                    sshConfigMissingStrip
                }
                if let conflict = service.status?.opPathConflict, !conflict.isEmpty {
                    opPathConflictStrip(conflict)
                }
                if let st = service.status, st.opVersionChanged {
                    opUpgradeStrip(from: st.knownOpVersion, to: st.realOpVersion)
                }
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 10)
        }
    }

    // MARK: - Page 1: Overview

    private var overviewPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                telemetryStrip

                // Activity Trend Card (12h / 7d / 30d)
                overviewTrendCard

                // Recent Activity List
                VStack(alignment: .leading, spacing: 7) {
                    HStack(alignment: .firstTextBaseline) {
                        sectionHeader(service.t("最近调用", "Recent Activity"))
                        Spacer()
                        Button {
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                selectedTab = .activity
                            }
                        } label: {
                            HStack(spacing: 3) {
                                Text(service.t("查看全部", "View All"))
                                Image(systemName: "chevron.right")
                                    .font(.system(size: 10, weight: .semibold))
                            }
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(.secondary)
                        }
                        .buttonStyle(.plain)
                    }

                    let events = Array((service.status?.recentEvents ?? []).prefix(6))
                    translucentGlassList {
                        if events.isEmpty {
                            Text(service.t("暂无近期调用记录", "No recent activity"))
                                .font(.system(size: 12.5))
                                .foregroundStyle(.secondary)
                                .frame(maxWidth: .infinity, alignment: .center)
                                .padding(.vertical, 22)
                        } else {
                            VStack(spacing: 0) {
                                ForEach(Array(events.enumerated()), id: \.element.id) { idx, ev in
                                    activityRow(ev)
                                    if idx < events.count - 1 {
                                        insetDivider
                                    }
                                }
                            }
                        }
                    }
                }
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 18)
        }
    }

    // MARK: - Overview Trend Card (12h / 7d / 30d) & Analytics Insights

    private var overviewTrendCard: some View {
        VStack(alignment: .leading, spacing: 7) {
            let hourly = service.status?.hourly ?? []
            let activeHour = selectedChartHour ?? hoveredChartHour
            let activeHourBucket = activeHour.flatMap { h in hourly.first(where: { $0.hour == h }) }

            let dailySeries = chartRange == .hours12 ? [] : dailyChartSeries(days: chartRange.rawValue)
            let activeDay = selectedChartDay ?? hoveredChartDay
            let activeDayBucket = activeDay.flatMap { d in dailySeries.first(where: { $0.day == d }) }

            HStack(alignment: .center, spacing: 8) {
                sectionHeader(trendSectionTitle)

                if chartRange == .hours12, let b = activeHourBucket {
                    let total = b.hits + b.misses
                    let rateText = total > 0 ? "\(Int((Double(b.hits) / Double(total) * 100.0).rounded()))%" : "--"
                    HStack(spacing: 6) {
                        Text(hourRangeLabel(b.hour))
                            .font(.system(size: 11, weight: .semibold, design: .monospaced))
                            .foregroundStyle(.primary)
                        Text(service.t("免弹窗 \(b.hits) · 弹指纹 \(b.misses) · \(rateText)", "Cached \(b.hits) · Touch ID \(b.misses) · \(rateText)"))
                            .font(.system(size: 11))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                        if selectedChartHour == b.hour {
                            Button {
                                activityHourFilter = b.hour
                                activityFilter = "all"
                                activitySearch = ""
                                withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                    selectedTab = .activity
                                }
                            } label: {
                                HStack(spacing: 2) {
                                    Text(service.t("看明细", "Inspect"))
                                    Image(systemName: "chevron.right")
                                        .font(.system(size: 9, weight: .semibold))
                                }
                                .font(.system(size: 11, weight: .medium))
                                .foregroundStyle(Color.accentColor)
                            }
                            .buttonStyle(.plain)

                            Button {
                                withAnimation(.easeOut(duration: 0.16)) {
                                    selectedChartHour = nil
                                }
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 11))
                                    .foregroundStyle(.tertiary)
                            }
                            .buttonStyle(.plain)
                            .help(service.t("取消选中时段", "Clear selected hour"))
                        }
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 3)
                    .background(
                        Capsule()
                            .fill(Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.055))
                    )
                    .transition(.opacity)
                } else if chartRange != .hours12, let d = activeDayBucket {
                    let total = d.hits + d.misses
                    let rateText = total > 0 ? "\(Int((Double(d.hits) / Double(total) * 100.0).rounded()))%" : "--"
                    HStack(spacing: 6) {
                        Text(shortDayLabel(d.day))
                            .font(.system(size: 11, weight: .semibold, design: .monospaced))
                            .foregroundStyle(.primary)
                        Text(service.t("免弹窗 \(d.hits) · 弹指纹 \(d.misses) · \(rateText)", "Cached \(d.hits) · Touch ID \(d.misses) · \(rateText)"))
                            .font(.system(size: 11))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                        if selectedChartDay == d.day {
                            Button {
                                withAnimation(.easeOut(duration: 0.16)) {
                                    selectedChartDay = nil
                                }
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 11))
                                    .foregroundStyle(.tertiary)
                            }
                            .buttonStyle(.plain)
                            .help(service.t("取消选中日期", "Clear selected day"))
                        }
                    }
                    .padding(.horizontal, 9)
                    .padding(.vertical, 3)
                    .background(
                        Capsule()
                            .fill(Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.055))
                    )
                    .transition(.opacity)
                }

                Spacer(minLength: 6)

                HStack(spacing: 10) {
                    if activeHourBucket == nil && activeDayBucket == nil {
                        HStack(spacing: 12) {
                            chartLegendItem(color: Color.accentColor, label: service.t("免弹窗命中", "Cache Hit"))
                            chartLegendItem(color: Color.primary.opacity(0.22), label: service.t("弹了指纹", "Touch ID"))
                        }
                    }
                    TahoeSegmentedControl(
                        selection: $chartRange,
                        options: [
                            (AnalyticsChartRange.hours12, service.t("12h", "12h")),
                            (AnalyticsChartRange.days7, service.t("7天", "7d")),
                            (AnalyticsChartRange.days30, service.t("30天", "30d")),
                        ]
                    )
                    .frame(width: 144)
                }
            }
            .frame(minHeight: 24)

            translucentGlassCard(padding: 15) {
                if chartRange == .hours12 {
                    hourlyTrendChart(hourly: hourly, activeHour: activeHour)
                } else {
                    dailyTrendChart(
                        days: chartRange.rawValue,
                        series: dailySeries,
                        selectedDay: $selectedChartDay,
                        hoveredDay: $hoveredChartDay
                    )
                }
            }
        }
    }

    private var trendSectionTitle: String {
        switch chartRange {
        case .hours12: return service.t("近 12 小时调用趋势", "12-Hour Activity Trend")
        case .days7: return service.t("近 7 天调用趋势", "7-Day Activity Trend")
        case .days30: return service.t("近 30 天调用趋势", "30-Day Activity Trend")
        }
    }

    @ViewBuilder
    private func hourlyTrendChart(hourly: [HourlyBucket], activeHour: String?) -> some View {
        if hourly.allSatisfy({ $0.hits == 0 && $0.misses == 0 }) {
            VStack(spacing: 6) {
                Image(systemName: "chart.bar")
                    .font(.system(size: 20, weight: .light))
                    .foregroundStyle(.tertiary)
                Text(service.t("近 12 小时暂无调用记录", "No activity in the last 12 hours"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity)
            .frame(height: 132)
        } else {
            Chart {
                ForEach(hourly) { bucket in
                    let isDimmed = activeHour != nil && activeHour != bucket.hour
                    BarMark(
                        x: .value("时段", bucket.hour),
                        y: .value("次数", Int(bucket.hits))
                    )
                    .foregroundStyle(
                        LinearGradient(
                            colors: [Color.accentColor.opacity(isDimmed ? 0.35 : 0.92), Color.accentColor.opacity(isDimmed ? 0.20 : 0.54)],
                            startPoint: .top,
                            endPoint: .bottom
                        )
                    )
                    .cornerRadius(4)
                    .position(by: .value("类型", "命中"))

                    BarMark(
                        x: .value("时段", bucket.hour),
                        y: .value("次数", Int(bucket.misses))
                    )
                    .foregroundStyle(Color.primary.opacity(isDimmed ? 0.08 : 0.24))
                    .cornerRadius(3)
                    .position(by: .value("类型", "授权"))
                }
            }
            .chartXScale(domain: hourly.map(\.hour))
            .chartLegend(.hidden)
            .chartYAxis {
                AxisMarks(position: .leading) { _ in
                    AxisGridLine(stroke: StrokeStyle(lineWidth: 0.5, dash: [2, 3]))
                        .foregroundStyle(Color.primary.opacity(0.1))
                    AxisValueLabel()
                        .font(.system(size: 10.5))
                        .foregroundStyle(Color.secondary.opacity(0.75))
                }
            }
            .chartXAxis {
                AxisMarks { _ in
                    AxisValueLabel()
                        .font(.system(size: 10.5))
                        .foregroundStyle(Color.secondary.opacity(0.75))
                }
            }
            .chartBackground { proxy in
                GeometryReader { geo in
                    let plotRect = chartPlotRect(proxy: proxy, geo: geo)
                    if let h = activeHour,
                       let posX = proxy.position(forX: h),
                       hourly.count > 0 {
                        let colW = max(24, min(40, plotRect.width / CGFloat(hourly.count) * 0.78))
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(
                                selectedChartHour == h
                                    ? Color.accentColor.opacity(colorScheme == .dark ? 0.16 : 0.10)
                                    : Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.045)
                            )
                            .frame(width: colW, height: max(0, plotRect.height + 4))
                            .position(x: plotRect.origin.x + posX, y: plotRect.midY)
                            .allowsHitTesting(false)
                    }
                }
            }
            .chartOverlay { proxy in
                GeometryReader { geo in
                    let plotRect = chartPlotRect(proxy: proxy, geo: geo)
                    Rectangle()
                        .fill(Color.clear)
                        .contentShape(Rectangle())
                        .onContinuousHover { phase in
                            switch phase {
                            case .active(let loc):
                                let relX = loc.x - plotRect.origin.x
                                if relX >= 0, relX <= plotRect.width,
                                   let h = proxy.value(atX: relX, as: String.self) {
                                    if hoveredChartHour != h {
                                        hoveredChartHour = h
                                    }
                                } else if hoveredChartHour != nil {
                                    hoveredChartHour = nil
                                }
                            case .ended:
                                if hoveredChartHour != nil {
                                    hoveredChartHour = nil
                                }
                            }
                        }
                        .gesture(
                            SpatialTapGesture()
                                .onEnded { value in
                                    let relX = value.location.x - plotRect.origin.x
                                    if relX >= 0, relX <= plotRect.width,
                                       let h = proxy.value(atX: relX, as: String.self) {
                                        selectedChartHour = (selectedChartHour == h) ? nil : h
                                    } else {
                                        selectedChartHour = nil
                                    }
                                }
                        )
                }
            }
            .frame(height: 150)
        }
    }

    @ViewBuilder
    private func dailyTrendChart(
        days: Int,
        series: [AnalyticsDailyStat],
        selectedDay: Binding<String?>,
        hoveredDay: Binding<String?>
    ) -> some View {
        let activeDay = selectedDay.wrappedValue ?? hoveredDay.wrappedValue
        let activeDayBucket = activeDay.flatMap { d in series.first(where: { $0.day == d }) }
        if series.allSatisfy({ $0.hits == 0 && $0.misses == 0 }) {
            VStack(spacing: 6) {
                Image(systemName: "chart.bar")
                    .font(.system(size: 20, weight: .light))
                    .foregroundStyle(.tertiary)
                Text(service.t("近 \(days) 天暂无持久化调用记录", "No persisted activity in the last \(days) days"))
                    .font(.system(size: 12.5))
                    .foregroundStyle(.secondary)
            }
            .frame(maxWidth: .infinity)
            .frame(height: 132)
        } else {
            let xLabels: [String] = {
                if series.count <= 10 {
                    return series.map(\.day)
                }
                let step = max(1, series.count / 6)
                var ticks: [String] = []
                for idx in stride(from: 0, to: series.count, by: step) {
                    ticks.append(series[idx].day)
                }
                if let last = series.last?.day, ticks.last != last {
                    ticks.append(last)
                }
                return ticks
            }()

            VStack(alignment: .leading, spacing: 10) {
                Chart {
                    ForEach(series) { bucket in
                        let isDimmed = activeDay != nil && activeDay != bucket.day
                        BarMark(
                            x: .value("日期", bucket.day),
                            y: .value("次数", Int(bucket.hits))
                        )
                        .foregroundStyle(
                            LinearGradient(
                                colors: [Color.accentColor.opacity(isDimmed ? 0.35 : 0.92), Color.accentColor.opacity(isDimmed ? 0.20 : 0.54)],
                                startPoint: .top,
                                endPoint: .bottom
                            )
                        )
                        .cornerRadius(3)
                        .position(by: .value("类型", "命中"))

                        BarMark(
                            x: .value("日期", bucket.day),
                            y: .value("次数", Int(bucket.misses))
                        )
                        .foregroundStyle(Color.primary.opacity(isDimmed ? 0.08 : 0.24))
                        .cornerRadius(2.5)
                        .position(by: .value("类型", "授权"))
                    }
                }
                .chartXScale(domain: series.map(\.day))
                .chartLegend(.hidden)
                .chartYAxis {
                    AxisMarks(position: .leading) { _ in
                        AxisGridLine(stroke: StrokeStyle(lineWidth: 0.5, dash: [2, 3]))
                            .foregroundStyle(Color.primary.opacity(0.1))
                        AxisValueLabel()
                            .font(.system(size: 10.5))
                            .foregroundStyle(Color.secondary.opacity(0.75))
                    }
                }
                .chartXAxis {
                    AxisMarks(values: xLabels) { value in
                        if let raw = value.as(String.self) {
                            AxisValueLabel {
                                Text(shortDayLabel(raw))
                                    .font(.system(size: 10.5))
                                    .foregroundStyle(Color.secondary.opacity(0.75))
                            }
                        }
                    }
                }
                .chartBackground { proxy in
                    GeometryReader { geo in
                        let plotRect = chartPlotRect(proxy: proxy, geo: geo)
                        if let d = activeDay,
                           let posX = proxy.position(forX: d),
                           series.count > 0 {
                            let colW = max(14, min(38, plotRect.width / CGFloat(series.count) * 0.82))
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(
                                    selectedDay.wrappedValue == d
                                        ? Color.accentColor.opacity(colorScheme == .dark ? 0.16 : 0.10)
                                        : Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.045)
                                )
                                .frame(width: colW, height: max(0, plotRect.height + 4))
                                .position(x: plotRect.origin.x + posX, y: plotRect.midY)
                                .allowsHitTesting(false)
                        }
                    }
                }
                .chartOverlay { proxy in
                    GeometryReader { geo in
                        let plotRect = chartPlotRect(proxy: proxy, geo: geo)
                        Rectangle()
                            .fill(Color.clear)
                            .contentShape(Rectangle())
                            .onContinuousHover { phase in
                                switch phase {
                                case .active(let loc):
                                    let relX = loc.x - plotRect.origin.x
                                    if relX >= 0, relX <= plotRect.width,
                                       let d = proxy.value(atX: relX, as: String.self) {
                                        if hoveredDay.wrappedValue != d {
                                            hoveredDay.wrappedValue = d
                                        }
                                    } else if hoveredDay.wrappedValue != nil {
                                        hoveredDay.wrappedValue = nil
                                    }
                                case .ended:
                                    if hoveredDay.wrappedValue != nil {
                                        hoveredDay.wrappedValue = nil
                                    }
                                }
                            }
                            .gesture(
                                SpatialTapGesture()
                                    .onEnded { value in
                                        let relX = value.location.x - plotRect.origin.x
                                        if relX >= 0, relX <= plotRect.width,
                                           let d = proxy.value(atX: relX, as: String.self) {
                                            selectedDay.wrappedValue = (selectedDay.wrappedValue == d) ? nil : d
                                        } else {
                                            selectedDay.wrappedValue = nil
                                        }
                                    }
                            )
                    }
                }
                .frame(height: 150)

                // Footer strip: either focused day source breakdown or window summary
                HStack(spacing: 12) {
                    if let d = activeDayBucket, d.hits + d.misses > 0 {
                        Text(service.t(
                            "\(d.day)：预授权命中 \(d.opSnapshotHits) · 按需命中 \(d.opOndemandHits) · SSH 命中 \(d.sshHits) · 弹指纹 \(d.misses)",
                            "\(d.day): Pre-Auth \(d.opSnapshotHits) · On-Demand \(d.opOndemandHits) · SSH \(d.sshHits) · Touch ID \(d.misses)"
                        ))
                        .font(.system(size: 11))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                    } else if let rep = service.analytics, rep.days == days {
                        let s = rep.summary
                        let rateStr = String(format: "%.1f%%", s.hitRate)
                        let savedStr = formatSavedDuration(s.estimatedSavedSeconds)
                        Text(service.t(
                            "近 \(days) 天免弹窗 \(s.hits) 次 · 命中率 \(rateStr) · 约节省 \(savedStr)",
                            "\(s.hits) cached in \(days)d · \(rateStr) hit rate · ~\(savedStr) saved"
                        ))
                        .font(.system(size: 11))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                    } else if service.isLoadingAnalytics {
                        Text(service.t("正在加载近 \(days) 天统计…", "Loading \(days)-day statistics…"))
                            .font(.system(size: 11))
                            .foregroundStyle(.tertiary)
                    }
                    Spacer()
                }
            }
        }
    }

    // MARK: - Activity Analytics Sub-View

    private var analyticsPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 14) {
                let days = analyticsWindow.rawValue
                let rep = service.analytics
                let summary = rep?.summary ?? .empty
                let lifetime = rep?.lifetime ?? .empty
                let totalOps = summary.hits + summary.misses
                let rateValue = totalOps > 0 ? String(format: "%.0f", summary.hitRate) : "--"

                // 4-Card Analytics Summary Strip (matching Overview KPI design language)
                HStack(spacing: 12) {
                    metricTile(
                        label: service.t("近 \(days) 天免弹窗", "Saved (\(days)d)"),
                        icon: "checkmark.shield",
                        value: "\(summary.hits)",
                        unit: service.isEnglish ? nil : "次",
                        detail: service.t("累计免指纹 \(lifetime.hits) 次", "\(lifetime.hits) saved lifetime")
                    )
                    metricTile(
                        label: service.t("免弹窗命中率", "Hit Rate"),
                        icon: "chart.pie",
                        value: rateValue,
                        unit: totalOps > 0 ? "%" : nil,
                        detail: service.t("区间弹指纹 \(summary.misses) 次", "\(summary.misses) Touch ID prompts")
                    )
                    metricTile(
                        label: service.t("预估节省时间", "Time Saved"),
                        icon: "clock.badge.checkmark",
                        value: formatSavedDuration(summary.estimatedSavedSeconds),
                        unit: nil,
                        detail: service.t("按每次指纹约 2 秒估算", "Estimated ~2s per Touch ID")
                    )
                    metricTile(
                        label: service.t("活跃天数", "Active Days"),
                        icon: "calendar",
                        value: "\(summary.activeDays)",
                        unit: service.isEnglish ? nil : "天",
                        detail: service.t("历史共活跃 \(lifetime.activeDays) 天", "\(lifetime.activeDays) day(s) total")
                    )
                }

                // Multi-day Trend Card
                VStack(alignment: .leading, spacing: 7) {
                    let dailySeries = dailyChartSeries(days: days)
                    let activeDay = selectedAnalyticsDay ?? hoveredAnalyticsDay
                    let activeDayBucket = activeDay.flatMap { d in dailySeries.first(where: { $0.day == d }) }

                    HStack(alignment: .center, spacing: 8) {
                        sectionHeader(service.t("近 \(days) 天调用趋势", "\(days)-Day Activity Trend"))
                        if let d = activeDayBucket {
                            let total = d.hits + d.misses
                            let rateText = total > 0 ? "\(Int((Double(d.hits) / Double(total) * 100.0).rounded()))%" : "--"
                            HStack(spacing: 6) {
                                Text(shortDayLabel(d.day))
                                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                                    .foregroundStyle(.primary)
                                Text(service.t("免弹窗 \(d.hits) · 弹指纹 \(d.misses) · \(rateText)", "Cached \(d.hits) · Touch ID \(d.misses) · \(rateText)"))
                                    .font(.system(size: 11))
                                    .monospacedDigit()
                                    .foregroundStyle(.secondary)
                                if selectedAnalyticsDay == d.day {
                                    Button {
                                        withAnimation(.easeOut(duration: 0.16)) {
                                            selectedAnalyticsDay = nil
                                        }
                                    } label: {
                                        Image(systemName: "xmark.circle.fill")
                                            .font(.system(size: 11))
                                            .foregroundStyle(.tertiary)
                                    }
                                    .buttonStyle(.plain)
                                    .help(service.t("取消选中日期", "Clear selected day"))
                                }
                            }
                            .padding(.horizontal, 9)
                            .padding(.vertical, 3)
                            .background(
                                Capsule()
                                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.055))
                            )
                        }
                        Spacer(minLength: 6)
                        if activeDayBucket == nil {
                            HStack(spacing: 12) {
                                chartLegendItem(color: Color.accentColor, label: service.t("免弹窗命中", "Cache Hit"))
                                chartLegendItem(color: Color.primary.opacity(0.22), label: service.t("弹了指纹", "Touch ID"))
                            }
                        }
                    }
                    .frame(minHeight: 24)

                    translucentGlassCard(padding: 15) {
                        dailyTrendChart(
                            days: days,
                            series: dailySeries,
                            selectedDay: $selectedAnalyticsDay,
                            hoveredDay: $hoveredAnalyticsDay
                        )
                    }
                }

                // Equal-height Source Breakdown & Miss Reasons
                if let rep {
                    analyticsInsightsSection(rep)
                } else if service.isLoadingAnalytics {
                    translucentGlassCard(padding: 20) {
                        HStack(spacing: 8) {
                            ProgressView().controlSize(.small)
                            Text(service.t("正在加载调用分析数据…", "Loading usage analytics…"))
                                .font(.system(size: 12.5))
                                .foregroundStyle(.secondary)
                        }
                        .frame(maxWidth: .infinity)
                    }
                }
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 18)
        }
    }

    @ViewBuilder
    private func analyticsInsightsSection(_ rep: AnalyticsReport) -> some View {
        let winDays = rep.days > 0 ? rep.days : analyticsWindow.rawValue
        let summary = rep.summary
        let callers = Array(rep.topCallers.prefix(6))
        let reasons = Array(rep.missReasons.prefix(6))

        VStack(alignment: .leading, spacing: 7) {
            HStack(alignment: .firstTextBaseline) {
                sectionHeader(service.t("调用构成与诊断（近 \(winDays) 天）", "Breakdown & Diagnostics (\(winDays)d)"))
                Spacer()
                Text(service.t(
                    "点击调用方可查看明细",
                    "Click a caller to inspect activity"
                ))
                .font(.system(size: 11))
                .foregroundStyle(.tertiary)
            }

            HStack(alignment: .top, spacing: 12) {
                // Left Card: Source Composition & Top Callers
                translucentGlassCard(padding: 15) {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            Text(service.t("来源构成与高频调用方", "Sources & Top Callers"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(.primary)
                            Spacer()
                            if summary.hits > 0 {
                                Text(service.t("共命中 \(summary.hits) 次", "\(summary.hits) hits"))
                                    .font(.system(size: 10.5, weight: .medium))
                                    .monospacedDigit()
                                    .foregroundStyle(.secondary)
                            }
                        }

                        sourceCompositionBar(summary)

                        if !callers.isEmpty {
                            Divider().opacity(colorScheme == .dark ? 0.2 : 0.35)
                            let maxTotal = max(UInt64(1), callers.map(\.total).max() ?? 1)
                            VStack(spacing: 6) {
                                ForEach(callers) { item in
                                    Button {
                                        activityHourFilter = nil
                                        activityFilter = "all"
                                        activitySearch = item.name
                                        withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                            selectedTab = .activity
                                        }
                                    } label: {
                                        HStack(spacing: 8) {
                                            Text(service.localizeDaemonText(item.name))
                                                .font(.system(size: 11.5, weight: .medium))
                                                .foregroundStyle(.primary)
                                                .lineLimit(1)
                                                .truncationMode(.middle)
                                                .frame(maxWidth: 136, alignment: .leading)

                                            GeometryReader { geo in
                                                let frac = CGFloat(item.total) / CGFloat(maxTotal)
                                                ZStack(alignment: .leading) {
                                                    Capsule()
                                                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.05))
                                                    Capsule()
                                                        .fill(Color.accentColor.opacity(0.78))
                                                        .frame(width: max(4, geo.size.width * frac))
                                                }
                                            }
                                            .frame(height: 5)

                                            Text(service.t("\(item.hits) 命中 / \(item.misses) 弹", "\(item.hits)h / \(item.misses)m"))
                                                .font(.system(size: 10.5))
                                                .monospacedDigit()
                                                .foregroundStyle(.secondary)
                                                .fixedSize()
                                        }
                                        .padding(.vertical, 2)
                                        .contentShape(Rectangle())
                                    }
                                    .buttonStyle(.plain)
                                }
                            }
                        } else {
                            Text(service.t("暂无调用方明细", "No caller breakdown yet"))
                                .font(.system(size: 11.5))
                                .foregroundStyle(.tertiary)
                                .padding(.vertical, 8)
                        }
                        Spacer(minLength: 0)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                }

                // Right Card: Miss Reasons Breakdown (equal height to Left Card)
                translucentGlassCard(padding: 15) {
                    VStack(alignment: .leading, spacing: 10) {
                        HStack {
                            Text(service.t("弹指纹原因分布", "Touch ID Prompt Reasons"))
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(.primary)
                            Spacer()
                            Text(service.t("共 \(summary.misses) 次", "\(summary.misses) total"))
                                .font(.system(size: 10.5, weight: .medium))
                                .monospacedDigit()
                                .foregroundStyle(.secondary)
                        }

                        if reasons.isEmpty {
                            HStack(spacing: 7) {
                                Image(systemName: "checkmark.seal.fill")
                                    .font(.system(size: 14))
                                    .foregroundStyle(.green)
                                Text(service.t("区间内暂无未命中弹指纹记录", "Zero Touch ID prompts in this window"))
                                    .font(.system(size: 11.5))
                                    .foregroundStyle(.secondary)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)
                            .padding(.vertical, 12)
                        } else {
                            let maxCnt = max(UInt64(1), reasons.map(\.count).max() ?? 1)
                            VStack(spacing: 9) {
                                ForEach(reasons) { item in
                                    VStack(alignment: .leading, spacing: 4) {
                                        HStack(alignment: .firstTextBaseline, spacing: 6) {
                                            Text(friendlyMissReason(item.reason))
                                                .font(.system(size: 11.5))
                                                .foregroundStyle(.primary)
                                                .lineLimit(1)
                                                .truncationMode(.tail)
                                            Spacer(minLength: 4)
                                            Text("\(item.count)")
                                                .font(.system(size: 11, weight: .semibold))
                                                .monospacedDigit()
                                                .foregroundStyle(.secondary)
                                        }
                                        GeometryReader { geo in
                                            let frac = CGFloat(item.count) / CGFloat(maxCnt)
                                            ZStack(alignment: .leading) {
                                                Capsule()
                                                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.08 : 0.05))
                                                Capsule()
                                                    .fill(Color.orange.opacity(0.68))
                                                    .frame(width: max(4, geo.size.width * frac))
                                            }
                                        }
                                        .frame(height: 5)
                                    }
                                }
                            }
                        }
                        Spacer(minLength: 0)
                    }
                    .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .topLeading)
                }
            }
            .fixedSize(horizontal: false, vertical: true)
        }
    }

    @ViewBuilder
    private func sourceCompositionBar(_ s: AnalyticsSummary) -> some View {
        let sshColor = Color.indigo.opacity(colorScheme == .dark ? 0.88 : 0.78)
        let onDemandColor = Color.teal.opacity(colorScheme == .dark ? 0.88 : 0.78)
        let segments: [(id: String, color: Color, count: UInt64)] = [
            ("snap", Color.accentColor, s.opSnapshotHits),
            ("ondemand", onDemandColor, s.opOndemandHits),
            ("ssh", sshColor, s.sshHits),
        ].filter { $0.count > 0 }
        let totalKnown = segments.reduce(UInt64(0)) { $0 + $1.count }

        VStack(alignment: .leading, spacing: 6) {
            GeometryReader { geo in
                let fullW = max(0, geo.size.width)
                if totalKnown == 0 || segments.isEmpty || fullW <= 0 {
                    Capsule()
                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.09 : 0.06))
                } else {
                    let spacing: CGFloat = segments.count > 1 ? 1.5 : 0
                    let availW = max(0, fullW - spacing * CGFloat(segments.count - 1))
                    let minSeg = min(3.0, availW / CGFloat(segments.count))
                    let flexW = max(0, availW - minSeg * CGFloat(segments.count))

                    HStack(spacing: spacing) {
                        ForEach(segments, id: \.id) { seg in
                            let w = minSeg + flexW * CGFloat(seg.count) / CGFloat(totalKnown)
                            Rectangle()
                                .fill(seg.color)
                                .frame(width: w)
                        }
                    }
                    .frame(width: fullW, alignment: .leading)
                    .clipShape(Capsule())
                }
            }
            .frame(height: 6)

            HStack(spacing: 12) {
                sourceLegendDot(color: Color.accentColor, label: service.t("预授权 \(s.opSnapshotHits)", "Pre-Auth \(s.opSnapshotHits)"))
                sourceLegendDot(color: onDemandColor, label: service.t("按需 \(s.opOndemandHits)", "On-Demand \(s.opOndemandHits)"))
                sourceLegendDot(color: sshColor, label: service.t("SSH \(s.sshHits)", "SSH \(s.sshHits)"))
            }
        }
    }

    private func sourceLegendDot(color: Color, label: String) -> some View {
        HStack(spacing: 4) {
            Circle()
                .fill(color)
                .frame(width: 6, height: 6)
            Text(label)
                .font(.system(size: 10.5))
                .monospacedDigit()
                .foregroundStyle(.secondary)
        }
    }

    private var analyticsStorageSubtitle: String {
        let rep = service.analytics
        let pathText: String
        if let p = rep?.dbPath, !p.isEmpty {
            let home = FileManager.default.homeDirectoryForCurrentUser.path
            pathText = p.hasPrefix(home) ? "~" + p.dropFirst(home.count) : p
        } else {
            pathText = "~/.local/share/1password-cli-cache/analytics.db"
        }
        if let rep, rep.lifetime.activeDays > 0 || rep.eventCount > 0 {
            return service.t(
                "\(pathText) · 已存 \(rep.eventCount) 条明细 · 累计 \(rep.lifetime.activeDays) 天",
                "\(pathText) · \(rep.eventCount) events · \(rep.lifetime.activeDays) day(s)"
            )
        }
        return pathText
    }

    private var analyticsRetentionSubtitle: String {
        let days = service.config.analyticsRetentionDays
        let presets: Set<Int> = [30, 90, 365, 0]
        if !presets.contains(days) {
            return service.t(
                "当前：\(days) 天（自定义）· 仅控制单次调用明细，每日汇总始终永久保留",
                "Current: \(days)d (Custom) · Controls event pruning only; daily summaries are kept forever"
            )
        }
        return service.t(
            "仅控制单次调用明细的自动清理周期，每日汇总数据始终永久保留",
            "Controls auto-pruning of individual events; daily summaries are always kept forever"
        )
    }

    private func dailyChartSeries(days: Int) -> [AnalyticsDailyStat] {
        guard days > 0 else { return [] }
        let byDay = Dictionary(
            (service.analytics?.daily ?? []).map { ($0.day, $0) },
            uniquingKeysWith: { _, latest in latest }
        )
        let cal = Calendar.current
        let today = cal.startOfDay(for: Date())

        var result: [AnalyticsDailyStat] = []
        result.reserveCapacity(days)
        for offset in stride(from: days - 1, through: 0, by: -1) {
            if let date = cal.date(byAdding: .day, value: -offset, to: today) {
                let comps = cal.dateComponents([.year, .month, .day], from: date)
                let key = String(format: "%04d-%02d-%02d", comps.year ?? 1970, comps.month ?? 1, comps.day ?? 1)
                result.append(byDay[key] ?? AnalyticsDailyStat(day: key))
            }
        }
        return result
    }

    private func shortDayLabel(_ yyyyMMdd: String) -> String {
        let parts = yyyyMMdd.split(separator: "-")
        if parts.count == 3 {
            return "\(parts[1])-\(parts[2])"
        }
        return yyyyMMdd
    }

    private func formatSavedDuration(_ seconds: Int64) -> String {
        if seconds <= 0 {
            return service.t("0 秒", "0s")
        }
        if seconds < 60 {
            return service.t("\(seconds) 秒", "\(seconds)s")
        }
        let mins = seconds / 60
        let secs = seconds % 60
        if mins < 60 {
            return secs > 0
                ? service.t("\(mins) 分 \(secs) 秒", "\(mins)m \(secs)s")
                : service.t("\(mins) 分钟", "\(mins)m")
        }
        let hrs = mins / 60
        let remMins = mins % 60
        return remMins > 0
            ? service.t("\(hrs) 小时 \(remMins) 分", "\(hrs)h \(remMins)m")
            : service.t("\(hrs) 小时", "\(hrs)h")
    }

    private var telemetryStrip: some View {
        HStack(spacing: 12) {
            metricTile(
                label: service.t("今日免弹窗", "Saved Today"),
                icon: "checkmark.shield",
                value: "\(service.status?.todayHits ?? 0)",
                unit: service.isEnglish ? nil : "次",
                detail: service.t("累计免指纹 \(service.status?.hits ?? 0) 次", "\(service.status?.hits ?? 0) prompts saved total")
            )
            metricTile(
                label: service.t("免弹窗比例", "Cache Hit Rate"),
                icon: "chart.pie",
                value: todayHitRateNumber,
                unit: todayHitRateHasData ? "%" : nil,
                detail: service.t("今日弹指纹 \(service.status?.todayMisses ?? 0) 次", "\(service.status?.todayMisses ?? 0) Touch ID prompts today")
            )
            metricTile(
                label: service.t("已缓存凭据", "Cached Secrets"),
                icon: "memorychip",
                value: "\(service.totalCachedCount)",
                unit: service.isEnglish ? nil : "条",
                detail: service.t("\(formatBytes(Int(service.status?.totalBytes ?? 0))) · 仅存内存", "\(formatBytes(Int(service.status?.totalBytes ?? 0))) · RAM only")
            )
            lockStatusTile
        }
    }

    private func metricTile(
        label: String,
        icon: String,
        value: String,
        unit: String? = nil,
        detail: String
    ) -> some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .center) {
                Text(label)
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
                Spacer()
                Image(systemName: icon)
                    .font(.system(size: 12))
                    .foregroundStyle(.tertiary)
            }

            Spacer(minLength: 8)

            HStack(alignment: .firstTextBaseline, spacing: 3) {
                Text(value)
                    .font(.system(size: 24, weight: .semibold))
                    .monospacedDigit()
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.8)
                if let unit {
                    Text(unit)
                        .font(.system(size: 12, weight: .regular))
                        .foregroundStyle(.secondary)
                }
            }

            Spacer(minLength: 6)

            Text(detail)
                .font(.system(size: 11))
                .foregroundStyle(.tertiary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 13)
        .frame(maxWidth: .infinity, minHeight: 92, alignment: .leading)
        .background(opticalGlassPlate(cornerRadius: 15, elevated: false))
    }

    private var lockStatusTile: some View {
        let keepsOnLock = effectiveKeepOnLock
        let dotColor: Color = keepsOnLock ? .accentColor : .green

        return VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .center) {
                Text(service.t("锁屏保护", "Lock Protection"))
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                Image(systemName: keepsOnLock ? "lock.open" : "lock.shield")
                    .font(.system(size: 12))
                    .foregroundStyle(.tertiary)
            }

            Spacer(minLength: 10)

            HStack(spacing: 7) {
                Circle()
                    .fill(dotColor)
                    .frame(width: 7.5, height: 7.5)
                Text(lockPolicyShortValue)
                    .font(.system(size: 17, weight: .semibold))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                    .minimumScaleFactor(0.85)
            }
            .frame(height: 28, alignment: .leading)

            Spacer(minLength: 6)

            Text(lockPolicySubtitle)
                .font(.system(size: 11))
                .foregroundStyle(.tertiary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 13)
        .frame(maxWidth: .infinity, minHeight: 92, alignment: .leading)
        .background(opticalGlassPlate(cornerRadius: 15, elevated: false))
    }

    // MARK: - Page 2: Recent Activity

    private var activityPage: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack(spacing: 10) {
                TahoeSegmentedControl(
                    selection: $activityFilter,
                    options: [
                        ("all", service.t("全部", "All")),
                        ("miss", service.t("弹指纹", "Touch ID")),
                        ("blocked", service.t("已拦截", "Blocked")),
                        ("hit", service.t("免弹窗", "Cached")),
                        ("clear", service.t("清空记录", "Cleared")),
                    ]
                )
                .frame(width: service.isEnglish ? 392 : 368)

                if let hour = activityHourFilter {
                    HStack(spacing: 5) {
                        Image(systemName: "clock")
                            .font(.system(size: 10.5))
                        Text(hourRangeLabel(hour))
                            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                        Button {
                            activityHourFilter = nil
                        } label: {
                            Image(systemName: "xmark.circle.fill")
                                .font(.system(size: 11.5))
                                .foregroundStyle(.secondary)
                        }
                        .buttonStyle(.plain)
                        .help(service.t("清除时段筛选", "Clear hour filter"))
                    }
                    .foregroundStyle(Color.accentColor)
                    .padding(.horizontal, 9)
                    .padding(.vertical, 4)
                    .background(
                        Capsule()
                            .fill(Color.accentColor.opacity(colorScheme == .dark ? 0.18 : 0.11))
                    )
                    .fixedSize()
                }

                Spacer(minLength: 8)

                TahoeSearchField(placeholder: service.t("搜索调用方或条目名称", "Search caller or item"), text: $activitySearch)
                    .frame(width: 256)
            }
            .frame(height: 32)

            let filtered = filteredEvents
            if filtered.isEmpty {
                emptyStateView(
                    icon: "clock",
                    title: service.t("暂无调用记录", "No Activity Yet"),
                    subtitle: {
                        if let hour = activityHourFilter {
                            return service.t("\(hourRangeLabel(hour)) 时段没有匹配的调用记录", "No matching events between \(hourRangeLabel(hour))")
                        }
                        return activitySearch.isEmpty
                            ? service.t("脚本或 AI 工具调用 op 后会显示在这里", "Calls from scripts or AI tools via op will appear here")
                            : service.t("没有找到包含「\(activitySearch)」的记录", "No events matching \"\(activitySearch)\"")
                    }()
                )
            } else {
                ScrollView {
                    translucentGlassList {
                        LazyVStack(spacing: 0) {
                            ForEach(Array(filtered.enumerated()), id: \.element.id) { idx, ev in
                                activityRow(ev)
                                if idx < filtered.count - 1 {
                                    insetDivider
                                }
                            }
                        }
                    }
                    .padding(.bottom, 18)
                }
            }
        }
        .padding(.leading, 4)
        .padding(.trailing, 18)
    }

    private var filteredEvents: [ActivityEvent] {
        let all = service.status?.recentEvents ?? []
        let q = activitySearch.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let hourPrefix: String? = {
            guard let h = activityHourFilter, h.count >= 2 else { return nil }
            return String(h.prefix(2)) + ":"
        }()
        return all.filter { ev in
            if let prefix = hourPrefix, !shortTime(ev.timestamp).hasPrefix(prefix) {
                return false
            }
            switch activityFilter {
            case "miss": if ev.outcome != "miss" && ev.outcome != "preauth" { return false }
            case "blocked": if ev.outcome != "blocked" { return false }
            case "hit": if ev.outcome != "hit" { return false }
            case "clear": if ev.outcome != "clear" && ev.outcome != "delete" && ev.outcome != "keep" { return false }
            default: break
            }
            if q.isEmpty { return true }
            return ev.caller.lowercased().contains(q)
                || ev.command.lowercased().contains(q)
                || friendlyCommandName(ev.command).lowercased().contains(q)
                || ev.targetHint.lowercased().contains(q)
                || ev.outcome.lowercased().contains(q)
                || outcomeMeta(ev.outcome).0.lowercased().contains(q)
                || ev.missReason.lowercased().contains(q)
                || friendlyMissReason(ev.missReason).lowercased().contains(q)
        }
    }

    private func activityRow(_ ev: ActivityEvent) -> some View {
        let (outcomeText, dotColor) = outcomeMeta(ev.outcome)
        return HoverRow {
            HStack(spacing: 12) {
                Text(shortTime(ev.timestamp))
                    .font(.system(size: 11.5, design: .monospaced))
                    .foregroundStyle(.tertiary)
                    .frame(width: 60, alignment: .leading)

                HStack(spacing: 6) {
                    Circle()
                        .fill(dotColor)
                        .frame(width: 6, height: 6)
                    Text(outcomeText)
                        .font(.system(size: 12))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                }
                .frame(width: service.isEnglish ? 84 : 76, alignment: .leading)

                Text(service.localizeDaemonText(ev.caller))
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.secondary)
                    .padding(.horizontal, 7)
                    .padding(.vertical, 2)
                    .background(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .fill(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.06))
                    )
                    .lineLimit(1)

                Text(friendlyCommandName(ev.command))
                    .font(.system(size: 12))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                    .help(ev.command)

                if !ev.targetHint.isEmpty {
                    let localizedHint = service.localizeDaemonText(ev.targetHint)
                    Text(localizedHint)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(localizedHint)
                }

                Spacer(minLength: 8)

                if ev.sizeBytes > 0 {
                    Text(formatBytes(ev.sizeBytes))
                        .font(.system(size: 11, design: .monospaced))
                        .foregroundStyle(.tertiary)
                }

                Image(systemName: "chevron.right")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(.tertiary)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9.5)
            .contentShape(Rectangle())
            .onTapGesture {
                inspectedEvent = ev
            }
        }
    }

    private func eventDetailSheet(_ ev: ActivityEvent) -> some View {
        let (outcomeText, dotColor) = outcomeMeta(ev.outcome)
        return VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .center, spacing: 10) {
                Circle()
                    .fill(dotColor)
                    .frame(width: 10, height: 10)
                VStack(alignment: .leading, spacing: 2) {
                    Text(service.t("调用详情 · \(outcomeText)", "Event Details · \(outcomeText)"))
                        .font(.system(size: 15.5, weight: .semibold))
                    Text(outcomeDetailDescription(ev.outcome))
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                }
                Spacer()
            }

            VStack(spacing: 0) {
                sheetKeyValueRow(label: service.t("完整时间", "Timestamp"), value: fullTimestamp(ev.timestamp), monospaced: true)
                insetDivider
                sheetKeyValueRow(label: service.t("调用来源", "Caller"), value: service.localizeDaemonText(ev.caller))
                insetDivider
                sheetKeyValueRow(label: service.t("原始命令", "Command"), value: service.localizeDaemonText(ev.command), monospaced: true)
                if !ev.targetHint.isEmpty {
                    insetDivider
                    sheetKeyValueRow(label: service.t("目标对象", "Target"), value: service.localizeDaemonText(ev.targetHint))
                }
                if (ev.outcome == "miss" || ev.outcome == "blocked") && !ev.missReason.isEmpty {
                    insetDivider
                    sheetKeyValueRow(
                        label: ev.outcome == "blocked"
                            ? service.t("拦截原因", "Block Reason")
                            : service.t("未命中原因", "Miss Reason"),
                        value: friendlyMissReason(ev.missReason)
                    )
                }
                if ev.sizeBytes > 0 {
                    insetDivider
                    sheetKeyValueRow(
                        label: service.t("数据体积", "Payload"),
                        value: service.t("\(formatBytes(ev.sizeBytes))（\(ev.sizeBytes) 字节）", "\(formatBytes(ev.sizeBytes)) (\(ev.sizeBytes) B)"),
                        monospaced: true
                    )
                }
                insetDivider
                sheetKeyValueRow(label: service.t("记录编号", "Event ID"), value: ev.id, monospaced: true)
            }
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.035))
                    .overlay(
                        RoundedRectangle(cornerRadius: 12, style: .continuous)
                            .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07), lineWidth: 0.75)
                    )
            )

            HStack(spacing: 10) {
                Button {
                    let summary = [
                        service.t("时间：\(fullTimestamp(ev.timestamp))", "Time: \(fullTimestamp(ev.timestamp))"),
                        service.t("结果：\(outcomeText)", "Outcome: \(outcomeText)"),
                        service.t("来源：\(service.localizeDaemonText(ev.caller))", "Caller: \(service.localizeDaemonText(ev.caller))"),
                        service.t("命令：\(service.localizeDaemonText(ev.command))", "Command: \(service.localizeDaemonText(ev.command))"),
                        ev.targetHint.isEmpty ? nil : service.t("目标：\(service.localizeDaemonText(ev.targetHint))", "Target: \(service.localizeDaemonText(ev.targetHint))"),
                        ev.sizeBytes > 0 ? service.t("体积：\(formatBytes(ev.sizeBytes))", "Size: \(formatBytes(ev.sizeBytes))") : nil
                    ].compactMap { $0 }.joined(separator: "\n")
                    copyToPasteboard(summary, feedback: service.t("已复制调用详情", "Copied event details"))
                } label: {
                    Label(service.t("复制详情", "Copy Details"), systemImage: "doc.on.doc")
                        .font(.system(size: 13, weight: .medium))
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.large)

                if let query = extractCacheQuery(from: ev) {
                    Button {
                        inspectedEvent = nil
                        cacheSearch = query
                        cacheSearchFromJump = true
                        withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                            selectedTab = .cache
                        }
                    } label: {
                        Label(service.t("在「已缓存条目」中查看", "Show in Cached Items"), systemImage: "magnifyingglass")
                            .font(.system(size: 13, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)
                }

                Spacer()

                Button {
                    inspectedEvent = nil
                } label: {
                    Text(service.t("关闭", "Close"))
                        .font(.system(size: 13, weight: .semibold))
                        .padding(.horizontal, 8)
                }
                .modifier(TahoeProminentButtonModifier())
                .controlSize(.large)
                .keyboardShortcut(.defaultAction)
            }
        }
        .padding(22)
        .frame(width: 500)
    }

    // MARK: - Pre-Auth Vault & Tag Linked Picker Helpers

    private var selectedTagList: [String] {
        var out: [String] = []
        var seen = Set<String>()
        for part in preauthTagsFilter.split(separator: ",") {
            let t = part.trimmingCharacters(in: .whitespacesAndNewlines)
            if !t.isEmpty && !seen.contains(t) {
                seen.insert(t)
                out.append(t)
            }
        }
        return out
    }

    private func togglePreauthTag(_ tag: String) {
        var tags = selectedTagList
        if let idx = tags.firstIndex(of: tag) {
            tags.remove(at: idx)
        } else {
            tags.append(tag)
        }
        preauthTagsFilter = tags.joined(separator: ",")
    }

    private var hasActiveScopeFilter: Bool {
        !preauthVaultFilter.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !selectedTagList.isEmpty
    }

    private var scopeFilterDisclosureTitle: String {
        let base = service.t("仅授权指定保险库或标签（可选）", "Filter by Vault or Tags (Optional)")
        let v = preauthVaultFilter.trimmingCharacters(in: .whitespacesAndNewlines)
        let tags = selectedTagList
        var parts: [String] = []
        if !v.isEmpty {
            parts.append(service.t("库：\(v)", "Vault: \(v)"))
        }
        if !tags.isEmpty {
            parts.append(service.t("\(tags.count) 个标签", "\(tags.count) tag\(tags.count == 1 ? "" : "s")"))
        }
        if parts.isEmpty {
            return base
        }
        return service.t(
            "仅授权指定保险库或标签（\(parts.joined(separator: " · "))）",
            "Filter by Vault or Tags (\(parts.joined(separator: " · ")))"
        )
    }

    @ViewBuilder
    private var preauthScopeFilterBody: some View {
        let vaults = service.availableVaults
        let tags = service.availableTags
        let hasCatalog = !vaults.isEmpty || !tags.isEmpty
        let trimmedVault = preauthVaultFilter.trimmingCharacters(in: .whitespacesAndNewlines)
        let activeTags = Set(selectedTagList)

        VStack(alignment: .leading, spacing: 12) {
            // Header strip: catalog status + explicit 1Password refresh button (never auto-pops Touch ID)
            HStack(alignment: .center, spacing: 10) {
                if hasCatalog {
                    Text(service.t(
                        "已关联 1Password：\(vaults.count) 个保险库 · \(tags.count) 个标签",
                        "Linked with 1Password: \(vaults.count) vault\(vaults.count == 1 ? "" : "s") · \(tags.count) tag\(tags.count == 1 ? "" : "s")"
                    ))
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                    .monospacedDigit()
                } else {
                    Text(service.t(
                        "点右侧按钮读取 1Password 保险库和标签列表，或直接手动输入",
                        "Load your 1Password vaults & tags to pick directly, or type manually"
                    ))
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
                }

                Spacer(minLength: 8)

                if hasActiveScopeFilter {
                    Button(service.t("重置筛选", "Clear Filters")) {
                        preauthVaultFilter = ""
                        preauthTagsFilter = ""
                    }
                    .buttonStyle(.link)
                    .font(.system(size: 11.5))
                }

                Button {
                    Task { await service.loadCatalog(refresh: true) }
                } label: {
                    if service.isLoadingCatalog {
                        HStack(spacing: 5) {
                            ProgressView().controlSize(.small)
                            Text(service.t("读取中…", "Loading…"))
                        }
                        .font(.system(size: 11.5, weight: .medium))
                    } else {
                        Label(
                            hasCatalog
                                ? service.t("刷新列表", "Refresh List")
                                : service.t("从 1Password 读取", "Load from 1Password"),
                            systemImage: "arrow.clockwise"
                        )
                        .font(.system(size: 11.5, weight: .medium))
                    }
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.small)
                .disabled(service.isLoadingCatalog)
                .help(service.t(
                    "读取 1Password 里的保险库名称与标签名称（绝不读取任何密码；未解锁时可能需要按 1 次指纹）",
                    "Fetches 1Password vault names and tag names only (never reads secrets; may prompt Touch ID once if locked)"
                ))
            }

            // Vault selector: native dropdown when catalog is available, text field fallback otherwise
            VStack(alignment: .leading, spacing: 5) {
                Text(service.t("保险库", "Vault"))
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)

                if !vaults.isEmpty {
                    HStack(spacing: 8) {
                        Picker("", selection: $preauthVaultFilter) {
                            Text(service.t("全部保险库", "All Vaults")).tag("")
                            Divider()
                            ForEach(vaults, id: \.self) { v in
                                Text(v).tag(v)
                            }
                            if !trimmedVault.isEmpty && !vaults.contains(trimmedVault) {
                                Divider()
                                Text(service.t("自定义：\(trimmedVault)", "Custom: \(trimmedVault)")).tag(preauthVaultFilter)
                            }
                        }
                        .labelsHidden()
                        .pickerStyle(.menu)
                        .id(service.isEnglish)
                        .frame(maxWidth: 280, alignment: .leading)

                        if !trimmedVault.isEmpty {
                            Button {
                                preauthVaultFilter = ""
                            } label: {
                                Image(systemName: "xmark.circle.fill")
                                    .font(.system(size: 13))
                                    .foregroundStyle(.secondary)
                            }
                            .buttonStyle(.plain)
                            .help(service.t("恢复为全部保险库", "Reset to all vaults"))
                        }
                        Spacer(minLength: 0)
                    }
                } else {
                    TextField(service.t("留空表示全部保险库", "Leave blank for all vaults"), text: $preauthVaultFilter)
                        .textFieldStyle(.roundedBorder)
                        .controlSize(.large)
                        .font(.system(size: 13))
                }
            }

            // Tags selector: interactive multi-select chips when tags are known + optional manual text field
            VStack(alignment: .leading, spacing: 6) {
                HStack(spacing: 6) {
                    Text(service.t("标签（可多选）", "Tags (Multi-Select)"))
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                    if !activeTags.isEmpty {
                        Text(service.t("已选 \(activeTags.count) 个", "\(activeTags.count) selected"))
                            .font(.system(size: 11))
                            .foregroundStyle(Color.accentColor)
                            .monospacedDigit()
                    }
                }

                if !tags.isEmpty {
                    TagFlowLayout(spacing: 6) {
                        ForEach(tags, id: \.self) { tag in
                            let selected = activeTags.contains(tag)
                            Button {
                                togglePreauthTag(tag)
                            } label: {
                                HStack(spacing: 4) {
                                    if selected {
                                        Image(systemName: "checkmark")
                                            .font(.system(size: 9.5, weight: .bold))
                                    }
                                    Text(tag)
                                        .font(.system(size: 11.5, weight: selected ? .semibold : .medium))
                                        .lineLimit(1)
                                }
                                .foregroundStyle(selected ? Color.white : Color.primary)
                                .padding(.horizontal, 9)
                                .padding(.vertical, 4.5)
                                .background(
                                    Capsule()
                                        .fill(
                                            selected
                                                ? Color.accentColor
                                                : Color.primary.opacity(colorScheme == .dark ? 0.11 : 0.065)
                                        )
                                        .overlay(
                                            Capsule()
                                                .strokeBorder(
                                                    selected
                                                        ? Color.accentColor.opacity(0.6)
                                                        : Color.primary.opacity(colorScheme == .dark ? 0.14 : 0.08),
                                                    lineWidth: 0.6
                                                )
                                        )
                                )
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

                TextField(
                    tags.isEmpty
                        ? service.t("例如 dev,ops（英文逗号分隔）", "e.g. dev,ops (comma-separated)")
                        : service.t("也可手动输入或调整（英文逗号分隔）", "Or type/edit tags manually (comma-separated)"),
                    text: $preauthTagsFilter
                )
                .textFieldStyle(.roundedBorder)
                .controlSize(.regular)
                .font(.system(size: 12.5))
            }

            HStack {
                Text(service.t(
                    "银行卡、证件和动态验证码永远不会进入缓存。",
                    "Cards, IDs, and live OTP codes are never cached."
                ))
                .font(.system(size: 11))
                .foregroundStyle(.tertiary)
                Spacer(minLength: 8)
                Button {
                    Task {
                        await service.runPreauthWithSavedDefaults(
                            vault: preauthVaultFilter,
                            tags: preauthTagsFilter
                        )
                    }
                } label: {
                    if service.isPreauthRunning {
                        HStack(spacing: 5) {
                            ProgressView().controlSize(.small)
                            Text(service.t("授权中…", "Authorizing…"))
                        }
                        .font(.system(size: 12, weight: .medium))
                    } else {
                        Label(
                            hasActiveScopeFilter
                                ? service.t("按当前筛选立即授权", "Pre-Authorize Filtered")
                                : service.t("按当前范围立即授权", "Pre-Authorize Now"),
                            systemImage: "touchid"
                        )
                        .font(.system(size: 12, weight: .medium))
                    }
                }
                .modifier(TahoeProminentButtonModifier())
                .controlSize(.small)
                .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
            }
        }
    }

    // MARK: - Page 4: Active Cache Entries

    private var cachePage: some View {
        let snap = service.status?.snapshot
        let snapItems = snap?.active == true ? (snap?.items ?? []) : []
        let onDemandItems = service.status?.items ?? []
        let q = cacheSearch.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()

        let filteredSnap = snapItems.filter { it in
            if q.isEmpty { return true }
            return it.title.lowercased().contains(q)
                || it.vaultName.lowercased().contains(q)
                || it.category.lowercased().contains(q)
                || friendlyCategoryName(it.category).lowercased().contains(q)
        }
        let filteredOnDemand = onDemandItems.filter { it in
            if q.isEmpty { return true }
            return it.targetHint.lowercased().contains(q)
                || it.summary.lowercased().contains(q)
                || friendlyCommandName(it.summary).lowercased().contains(q)
        }

        let visibleOnDemand = Array(filteredOnDemand.prefix(visibleOnDemandCount))
        let hasMoreOnDemand = visibleOnDemand.count < filteredOnDemand.count
        let visibleSnap = Array(filteredSnap.prefix(visibleSnapCount))
        let hasMoreSnap = visibleSnap.count < filteredSnap.count

        return VStack(alignment: .leading, spacing: 12) {
            if service.totalCachedCount > 0 {
                HStack(spacing: 12) {
                    TahoeSearchField(placeholder: service.t("搜索条目标题、保险库或类型", "Search title, vault, or category"), text: $cacheSearch)
                        .frame(width: 256)
                    Spacer()
                    if let snap, snap.active {
                        let rem = formatShortDuration(snap.remainingSeconds)
                        let bytes = formatBytes(Int(service.status?.totalBytes ?? 0))
                        Text(service.t("提前授权剩余 \(rem) · 占用 \(bytes)", "Pre-Auth \(rem) left · \(bytes) RAM"))
                            .font(.system(size: 11.5))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                    }
                }
                .frame(height: 32)
            }

            if service.totalCachedCount == 0 {
                VStack(spacing: 14) {
                    VStack(spacing: 8) {
                        Image(systemName: "lock.shield")
                            .font(.system(size: 28, weight: .light))
                            .foregroundStyle(.tertiary)
                        Text(service.t("当前没有缓存密码", "No Cached Secrets"))
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(.secondary)
                        Text(service.t("点下方按钮按 1 次指纹载入常用密码，或平时调用 op 时自动缓存", "Click below to pre-authorize with Touch ID, or call op to cache items on demand"))
                            .font(.system(size: 12))
                            .foregroundStyle(.tertiary)
                            .multilineTextAlignment(.center)
                    }
                    Button {
                        Task { await service.runPreauthWithSavedDefaults() }
                    } label: {
                        Label(service.isPreauthRunning ? service.t("授权中…", "Authorizing…") : service.t("一键提前授权", "Pre-Authorize"), systemImage: "touchid")
                            .font(.system(size: 13, weight: .semibold))
                            .padding(.horizontal, 6)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.large)
                    .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
                .padding(32)
            } else if filteredOnDemand.isEmpty && filteredSnap.isEmpty {
                emptyStateView(
                    icon: "magnifyingglass",
                    title: service.t("无匹配条目", "No Matching Items"),
                    subtitle: service.t("没有找到包含「\(cacheSearch)」的条目", "No items matching \"\(cacheSearch)\"")
                )
            } else {
                ScrollView {
                    VStack(alignment: .leading, spacing: 16) {
                        if !filteredOnDemand.isEmpty {
                            VStack(alignment: .leading, spacing: 7) {
                                sectionHeader(service.t("单条临时缓存（\(filteredOnDemand.count)）", "Single-Item Cache (\(filteredOnDemand.count))"))

                                translucentGlassList {
                                    LazyVStack(spacing: 0) {
                                        ForEach(visibleOnDemand) { item in
                                            onDemandRow(item)
                                            if item.id != visibleOnDemand.last?.id || hasMoreOnDemand {
                                                insetDivider
                                            }
                                        }
                                        if hasMoreOnDemand {
                                            loadMoreListFooter(
                                                shown: visibleOnDemand.count,
                                                total: filteredOnDemand.count
                                            ) {
                                                let next = min(visibleOnDemandCount + cachePageSize, filteredOnDemand.count)
                                                if next != visibleOnDemandCount {
                                                    visibleOnDemandCount = next
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                        }

                        if let snap, snap.active {
                            VStack(alignment: .leading, spacing: 7) {
                                HStack(spacing: 8) {
                                    sectionHeader(service.t("提前授权缓存（\(filteredSnap.count) / \(snap.itemCount)）", "Pre-Authorized Cache (\(filteredSnap.count) / \(snap.itemCount))"))
                                    if service.snapshotSurvivesLock(snap) {
                                        quietTag(service.t("锁屏后继续生效", "Kept on lock"))
                                    }
                                }

                                translucentGlassList {
                                    if filteredSnap.isEmpty {
                                        Text(service.t("没有找到包含「\(cacheSearch)」的条目", "No items matching \"\(cacheSearch)\""))
                                            .font(.system(size: 12.5))
                                            .foregroundStyle(.secondary)
                                            .frame(maxWidth: .infinity)
                                            .padding(.vertical, 20)
                                    } else {
                                        LazyVStack(spacing: 0) {
                                            ForEach(visibleSnap) { item in
                                                snapshotItemRow(item)
                                                if item.id != visibleSnap.last?.id || hasMoreSnap {
                                                    insetDivider
                                                }
                                            }
                                            if hasMoreSnap {
                                                loadMoreListFooter(
                                                    shown: visibleSnap.count,
                                                    total: filteredSnap.count
                                                ) {
                                                    let next = min(visibleSnapCount + cachePageSize, filteredSnap.count)
                                                    if next != visibleSnapCount {
                                                        visibleSnapCount = next
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }

                                if !hasMoreSnap && filteredSnap.count > cachePageSize {
                                    Text(service.t("已显示全部 \(filteredSnap.count) 条", "Showing all \(filteredSnap.count) items"))
                                        .font(.system(size: 11))
                                        .foregroundStyle(.tertiary)
                                        .monospacedDigit()
                                        .frame(maxWidth: .infinity, alignment: .center)
                                        .padding(.top, 2)
                                }
                            }
                        }
                    }
                    .padding(.bottom, 18)
                }
            }
        }
        .padding(.leading, 4)
        .padding(.trailing, 18)
        .onChange(of: cacheSearch) { _ in
            visibleSnapCount = cachePageSize
            visibleOnDemandCount = cachePageSize
        }
        .onAppear {
            visibleSnapCount = cachePageSize
            visibleOnDemandCount = cachePageSize
        }
    }

    private func loadMoreListFooter(shown: Int, total: Int, onLoadMore: @escaping () -> Void) -> some View {
        Button(action: onLoadMore) {
            HStack(spacing: 6) {
                ProgressView()
                    .controlSize(.small)
                    .scaleEffect(0.75)
                Text(service.t(
                    "已显示 \(shown) / \(total) 条 · 继续下滑或点击加载更多",
                    "Showing \(shown) of \(total) · Scroll or click to load more"
                ))
                .font(.system(size: 11.5))
                .foregroundStyle(.secondary)
                .monospacedDigit()
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 10)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .onAppear {
            DispatchQueue.main.async {
                onLoadMore()
            }
        }
    }

    private func onDemandRow(_ item: CachedItemSummary) -> some View {
        let total = max(Double(item.ttlSeconds), 1.0)
        let ratio = min(max(Double(item.remainingSeconds) / total, 0.0), 1.0)

        return HoverRow {
            HStack(spacing: 12) {
                Image(systemName: "key")
                    .font(.system(size: 13))
                    .foregroundStyle(.secondary)
                    .frame(width: 20)

                VStack(alignment: .leading, spacing: 2) {
                    Text(item.targetHint.isEmpty ? friendlyCommandName(item.summary) : item.targetHint)
                        .font(.system(size: 13, weight: .medium))
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Text(friendlyCommandName(item.summary))
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                        .help(item.summary)
                }

                Spacer(minLength: 12)

                luminousProgressBar(ratio: ratio, tint: ratio > 0.25 ? .accentColor : .orange)
                    .frame(width: 64)

                VStack(alignment: .trailing, spacing: 1) {
                    Text(formatShortDuration(item.remainingSeconds))
                        .font(.system(size: 11.5, design: .monospaced))
                        .foregroundStyle(.secondary)
                    Text(formatBytes(item.sizeBytes))
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(.tertiary)
                }
                .frame(width: 58, alignment: .trailing)

                Image(systemName: "chevron.right")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(.tertiary)

                Button {
                    Task { await service.deleteEntry(id: item.id) }
                } label: {
                    Text(service.t("移出", "Remove")).padding(.horizontal, 6)
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .disabled(service.isBusy)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9.5)
            .contentShape(Rectangle())
            .onTapGesture {
                inspectedCacheItem = .onDemand(item)
            }
        }
    }

    private func snapshotItemRow(_ item: SnapshotItemView) -> some View {
        HoverRow {
            HStack(spacing: 12) {
                Image(systemName: categoryIcon(item.category))
                    .font(.system(size: 13))
                    .foregroundStyle(.secondary)
                    .frame(width: 20)

                VStack(alignment: .leading, spacing: 2) {
                    Text(item.title)
                        .font(.system(size: 13, weight: .medium))
                        .lineLimit(1)
                        .truncationMode(.middle)

                    HStack(spacing: 5) {
                        Text(friendlyCategoryName(item.category))
                        if !item.vaultName.isEmpty {
                            Text("·")
                            Text(item.vaultName)
                        }
                    }
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .lineLimit(1)
                }

                Spacer(minLength: 12)

                Image(systemName: "chevron.right")
                    .font(.system(size: 10.5, weight: .semibold))
                    .foregroundStyle(.tertiary)

                Button {
                    Task { await service.deleteSnapshotItem(id: item.id, title: item.title) }
                } label: {
                    Text(service.t("移出", "Remove")).padding(.horizontal, 6)
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .help(service.t("移出后，下次访问该条目将重新触发指纹验证", "Next read of this item will require Touch ID again"))
                .disabled(service.isBusy)
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 9.5)
            .contentShape(Rectangle())
            .onTapGesture {
                inspectedCacheItem = .snapshot(item)
            }
        }
    }

    @ViewBuilder
    private func cacheItemDetailSheet(_ item: InspectedCacheItem) -> some View {
        switch item {
        case .onDemand(let entry):
            VStack(alignment: .leading, spacing: 16) {
                HStack(alignment: .center, spacing: 10) {
                    Image(systemName: "key.fill")
                        .font(.system(size: 16))
                        .foregroundStyle(Color.accentColor)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(entry.targetHint.isEmpty ? friendlyCommandName(entry.summary) : entry.targetHint)
                            .font(.system(size: 15.5, weight: .semibold))
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Text(service.t("按需缓存条目 · 仅存内存，不落盘", "On-Demand Cached Entry · RAM only, never written to disk"))
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }

                VStack(spacing: 0) {
                    sheetKeyValueRow(label: service.t("缓存命令", "Command"), value: entry.summary, monospaced: true)
                    if !entry.targetHint.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: service.t("目标对象", "Target"), value: entry.targetHint)
                    }
                    if !entry.createdAt.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: service.t("缓存时间", "Cached At"), value: fullTimestamp(entry.createdAt), monospaced: true)
                    }
                    if !entry.expiresAt.isEmpty {
                        insetDivider
                        let rem = formatDuration(entry.remainingSeconds)
                        sheetKeyValueRow(
                            label: service.t("过期时间", "Expires"),
                            value: service.t("\(fullTimestamp(entry.expiresAt))（剩余 \(rem)）", "\(fullTimestamp(entry.expiresAt)) (\(rem) left)"),
                            monospaced: true
                        )
                    }
                    insetDivider
                    sheetKeyValueRow(
                        label: service.t("内存占用", "Memory"),
                        value: service.t("\(formatBytes(entry.sizeBytes)) · AES-256-GCM 加密", "\(formatBytes(entry.sizeBytes)) · AES-256-GCM encrypted"),
                        monospaced: true
                    )
                    insetDivider
                    sheetKeyValueRow(label: service.t("缓存编号", "Entry ID"), value: entry.id, monospaced: true)
                }
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.035))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07), lineWidth: 0.75)
                        )
                )

                HStack(spacing: 10) {
                    Button(role: .destructive) {
                        inspectedCacheItem = nil
                        Task { await service.deleteEntry(id: entry.id) }
                    } label: {
                        Text(service.t("移出缓存", "Remove"))
                            .font(.system(size: 13, weight: .medium))
                            .padding(.horizontal, 4)
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Spacer()

                    Button {
                        inspectedCacheItem = nil
                    } label: {
                        Text(service.t("关闭", "Close"))
                            .font(.system(size: 13, weight: .semibold))
                            .padding(.horizontal, 8)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.large)
                    .keyboardShortcut(.defaultAction)
                }
            }
            .padding(22)
            .frame(width: 500)

        case .snapshot(let snapItem):
            VStack(alignment: .leading, spacing: 16) {
                HStack(alignment: .center, spacing: 10) {
                    Image(systemName: categoryIcon(snapItem.category))
                        .font(.system(size: 16))
                        .foregroundStyle(Color.accentColor)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(snapItem.title)
                            .font(.system(size: 15.5, weight: .semibold))
                            .lineLimit(1)
                            .truncationMode(.middle)
                        Text("\(friendlyCategoryName(snapItem.category))\(snapItem.vaultName.isEmpty ? "" : " · \(snapItem.vaultName)")")
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }

                VStack(spacing: 0) {
                    sheetKeyValueRow(label: service.t("条目名称", "Title"), value: snapItem.title)
                    insetDivider
                    sheetKeyValueRow(label: service.t("条目类型", "Category"), value: service.t("\(friendlyCategoryName(snapItem.category))（\(snapItem.category)）", "\(friendlyCategoryName(snapItem.category)) (\(snapItem.category))"))
                    if !snapItem.vaultName.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: service.t("所属保险库", "Vault"), value: snapItem.vaultName)
                    }
                    if !snapItem.tags.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: service.t("标签", "Tags"), value: snapItem.tags.joined(separator: service.isEnglish ? ", " : "、"))
                    }
                    insetDivider
                    sheetKeyValueRow(label: service.t("条目 ID", "Item ID"), value: snapItem.id, monospaced: true)
                    insetDivider
                    sheetKeyValueRow(
                        label: service.t("存储方式", "Storage"),
                        value: snapItem.category.uppercased() == "SSH_KEY"
                            ? service.t("AES-256-GCM 内存加密（同时支持本地 SSH Agent 免弹窗签名）", "AES-256-GCM encrypted in RAM (also serves local SSH Agent signing without prompts)")
                            : service.t("AES-256-GCM 纯内存加密缓存，不落盘，到期自动销毁", "AES-256-GCM encrypted in RAM only; never hits disk and auto-shreds on expiry")
                    )
                }
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.035))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07), lineWidth: 0.75)
                        )
                )

                HStack(spacing: 10) {
                    let vaultPart = snapItem.vaultName.isEmpty ? "Personal" : snapItem.vaultName
                    let refPrefix = "op://\(vaultPart)/\(snapItem.title)/"
                    Button {
                        copyToPasteboard(refPrefix, feedback: service.t("已复制 op:// 引用前缀", "Copied op:// reference prefix"))
                    } label: {
                        Label(service.t("复制引用前缀", "Copy op:// Prefix"), systemImage: "doc.on.doc")
                            .font(.system(size: 13, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Button(role: .destructive) {
                        inspectedCacheItem = nil
                        Task { await service.deleteSnapshotItem(id: snapItem.id, title: snapItem.title) }
                    } label: {
                        Text(service.t("移出缓存", "Remove"))
                            .font(.system(size: 13, weight: .medium))
                            .padding(.horizontal, 4)
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Spacer()

                    Button {
                        inspectedCacheItem = nil
                    } label: {
                        Text(service.t("关闭", "Close"))
                            .font(.system(size: 13, weight: .semibold))
                            .padding(.horizontal, 8)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.large)
                    .keyboardShortcut(.defaultAction)
                }
            }
            .padding(22)
            .frame(width: 500)
        }
    }

    private func sheetKeyValueRow(label: String, value: String, monospaced: Bool = false) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 12) {
            Text(label)
                .font(.system(size: 12))
                .foregroundStyle(.secondary)
                .frame(width: service.isEnglish ? 104 : 72, alignment: .leading)
            Text(value)
                .font(monospaced ? .system(size: 12, design: .monospaced) : .system(size: 12.5))
                .foregroundStyle(.primary)
                .textSelection(.enabled)
                .fixedSize(horizontal: false, vertical: true)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9.5)
    }

    // MARK: - Page 5: Settings

    private var settingsPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                VStack(alignment: .leading, spacing: 7) {
                    sectionHeader(service.t("通用", "General"))

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: service.t("开启密码缓存", "Enable Secret Cache"),
                                subtitle: service.t("关闭后会立即清空已缓存密码，之后每次调用都需要重新验证指纹", "Disabling immediately shreds all cached secrets; every op call will prompt for Touch ID"),
                                hint: service.t(
                                    "全局总开关。\n• 开启：优先从纯内存加密缓存返回密码，避免反复弹 Touch ID。\n• 关闭：立即擦除内存中全部缓存并轮换密钥，所有 op 命令直接透传官方 1Password。",
                                    "Master switch.\n• On: serves matching op reads from encrypted RAM to avoid repeated Touch ID prompts.\n• Off: immediately shreds all RAM secrets and rotates keys; all op calls pass through directly."
                                )
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.enabled },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                enabled: newVal,
                                                notice: newVal
                                                    ? service.t("已开启密码缓存", "Secret cache enabled")
                                                    : service.t("已暂停缓存并清空内存", "Cache paused & RAM cleared")
                                            )
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("外观主题", "Appearance"),
                                subtitle: service.t("切换浅色、深色或自动跟随 macOS 系统外观", "Choose Light, Dark, or follow your macOS system appearance"),
                                hint: service.t("主窗口、菜单栏小窗与详情弹窗会同步生效，选择保存在本机偏好设置中。", "Applies immediately to Dashboard, Menu Bar popover, and sheets.")
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.appearanceMode },
                                        set: { mode in
                                            service.setAppearanceMode(mode)
                                        }
                                    ),
                                    options: [
                                        (AppAppearanceMode.system, service.t("跟随系统", "Auto")),
                                        (AppAppearanceMode.light, service.t("浅色", "Light")),
                                        (AppAppearanceMode.dark, service.t("深色", "Dark")),
                                    ]
                                )
                                .frame(width: 240)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("界面语言", "Language"),
                                subtitle: service.t("跟随系统语言，或手动切换中文 / English", "Follow macOS system language, or switch between Chinese and English"),
                                hint: service.t("立即作用于主窗口、菜单栏小窗、详情弹窗与通知提醒，无需重启应用。", "Applies instantly across Dashboard, Menu Bar popover, sheets, and notifications without restarting.")
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.languageMode },
                                        set: { mode in
                                            service.setLanguageMode(mode)
                                        }
                                    ),
                                    options: [
                                        (AppLanguageMode.system, service.t("跟随系统", "Auto")),
                                        (AppLanguageMode.zhHans, "中文"),
                                        (AppLanguageMode.en, "English"),
                                    ]
                                )
                                .frame(width: 240)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("开机自动启动", "Launch at Login"),
                                subtitle: service.t("登录 macOS 时自动在菜单栏静默运行", "Start quietly in the menu bar when you log in to macOS"),
                                hint: service.t("开启后，每次开机登录 macOS 时会自动在顶部菜单栏静默驻留（不会弹出主窗口），确保锁屏自动清空和 SSH 代理随时就绪。", "Starts in menu-bar-only mode on login so screen-lock auto-clear and SSH Agent are always ready.")
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.launchAtLogin },
                                    set: { service.setLaunchAtLogin($0) }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("后台缓存服务", "Background Service"),
                                subtitle: service.status?.running == true
                                    ? service.t("运行中 · v\(service.status?.daemonVersion ?? "")", "Running · v\(service.status?.daemonVersion ?? "")")
                                    : service.t("待机中（调用 op 时自动启动）", "Standby (starts automatically on op)"),
                                hint: service.t(
                                    "管理纯内存 AES-256-GCM 加密守护进程。\n• 重启：重新加载配置并清空旧内存缓存。\n• 停止：立刻销毁内存中的全部密钥，并自动恢复 1Password 默认 SSH 配置。",
                                    "Manages the in-memory AES-256-GCM cache daemon.\n• Restart: reloads config and shreds existing RAM cache.\n• Stop: immediately shreds all keys and restores default 1Password SSH config."
                                )
                            ) {
                                HStack(spacing: 8) {
                                    if service.status?.running == true {
                                        Button { Task { await service.restartDaemon() } } label: {
                                            Text(service.t("重启", "Restart")).padding(.horizontal, 6)
                                        }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                        Button(role: .destructive) { Task { await service.stopDaemon() } } label: {
                                            Text(service.t("停止", "Stop")).padding(.horizontal, 6)
                                        }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                    } else {
                                        Button { Task { await service.startDaemon() } } label: {
                                            Text(service.t("启动", "Start")).padding(.horizontal, 6)
                                        }
                                        .modifier(TahoeProminentButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                    }
                                }
                            }
                        }
                    }
                }

                VStack(alignment: .leading, spacing: 7) {
                    sectionHeader(service.t("缓存与安全", "Cache & Security"))

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: service.t("提前授权范围", "Pre-Auth Scope"),
                                subtitle: preauthScopeDescription(service.config.preauthScope),
                                hint: service.t(
                                    "决定点「一键提前授权」时批量载入哪些类型的条目：\n• 常用工作：登录、API 密钥、数据库、服务器、SSH Key、密码等\n• 仅开发运维：只载入 API、数据库、服务器、SSH Key\n• 全部非金融：除银行卡、信用卡、证件外的全部条目\n\n银行卡、证件和动态验证码（OTP）永远不会进入缓存。",
                                    "Chooses which item categories are loaded during Pre-Authorize:\n• Work & Dev: Logins, API credentials, databases, servers, SSH keys, passwords, notes, etc.\n• Dev & Ops: API credentials, databases, servers, SSH keys, passwords & logins.\n• All Safe: All non-financial items.\n\nCredit cards, bank accounts, IDs, and live OTP codes are NEVER cached."
                                )
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.preauthScope },
                                        set: { newScope in
                                            Task { await service.updateConfig(preauthScope: newScope) }
                                        }
                                    ),
                                    options: [
                                        ("work", service.t("常用工作", "Work & Dev")),
                                        ("dev", service.t("仅开发运维", "Dev & Ops")),
                                        ("all", service.t("全部非金融", "All Safe")),
                                    ]
                                )
                                .frame(width: 288)
                            }

                            insetDivider

                            FullRowDisclosure(
                                title: scopeFilterDisclosureTitle,
                                titleFont: .system(size: 12.5, weight: .regular),
                                titleColor: hasActiveScopeFilter ? .primary : .secondary,
                                isExpanded: $showScopeFilters
                            ) {
                                preauthScopeFilterBody
                                    .padding(.horizontal, 16)
                                    .padding(.bottom, 14)
                                    .padding(.top, 2)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("缓存有效时长", "Cache Duration"),
                                subtitle: settingsUnifiedDurationSubtitle,
                                hint: service.t(
                                    "全应用统一的密码缓存有效时长（默认 3 天，最长 7 天）：\n• 提前授权生效期间，按需读到的单条密码会自动对齐同一过期时间，跟着整体一起过期。\n• 未提前授权时，单条缓存同样遵循此时长。\n• 快到期前 15 分钟会发系统通知，再点一下提前授权约 1 秒即可续期。",
                                    "Single unified cache duration for the entire app (default 3 days, up to 7 days):\n• On-demand single-item reads during an active Pre-Auth session expire together with the batch.\n• Without Pre-Auth, single-item reads use this same duration.\n• You'll receive a notification 15 minutes before expiry to renew in ~1s."
                                )
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.preauthTTLSeconds },
                                        set: { secs in
                                            Task { await service.updateUnifiedDuration(secs) }
                                        }
                                    ),
                                    options: [
                                        (Int64(14400), "4h"),
                                        (Int64(28800), "8h"),
                                        (Int64(43200), "12h"),
                                        (Int64(86400), "24h"),
                                        (Int64(259200), service.t("3天", "3d")),
                                        (Int64(604800), service.t("7天", "7d")),
                                    ]
                                )
                                .frame(width: 296)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("锁屏或休眠时", "On Lock or Sleep"),
                                subtitle: unifiedLockPolicySubtitle,
                                hint: service.t(
                                    "全应用统一的锁屏保护策略，切换后对当前已生效缓存立即生效：\n• 立即清空：Mac 锁屏、合盖休眠、屏保或切换用户时，1 毫秒内彻底擦除内存缓存与密钥。\n• 继续生效：锁屏期间保留缓存供后台 AI / 脚本读取，到点自动清空。",
                                    "Single unified lock policy for the entire app; takes effect immediately even for active caches:\n• Clear Now: shreds all RAM secrets and rotates keys in <1ms on lock, sleep, screensaver, or user switch.\n• Stay Active: keeps cached secrets available for unattended scripts until expiry."
                                )
                            ) {
                                TahoeSegmentedControl(
                                    selection: unifiedLockSelectionBinding,
                                    options: [
                                        (UnifiedLockSelection.clearOnLock, service.t("立即清空", "Clear Now")),
                                        (UnifiedLockSelection.stayActive, service.t("继续生效", "Stay Active")),
                                    ]
                                )
                                .frame(width: 216)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("查不到时防弹指纹", "Miss Protection"),
                                subtitle: snapshotMissPolicySubtitle,
                                hint: service.t(
                                    "提前授权生效期间，当查询的保险库、条目名或字段名在快照中不存在时的处理策略：\n• AI 与后台（推荐）：AI（Orca / Claude / Codex / Cursor 等）或后台脚本猜错名字时，直接本地拦截并提示正确名称，不弹 Touch ID；你自己打开终端手动敲 op 命令仍正常回源。\n• 全部拦截：所有调用方查不到均本地报错，不弹指纹（查刚新建条目可点同步或加 OP_NO_CACHE=1）。\n• 放行回源：保持旧行为，查不到时一律交由官方 op 验证。",
                                    "How to handle unknown vaults, items, or fields while a complete Pre-Auth snapshot is active:\n• AI & Background (Recommended): Fast-fails for AI agents (Orca / Claude / Codex / Cursor) and non-TTY scripts with helpful name hints and zero Touch ID prompts, while interactive terminal commands still fall back normally.\n• Block All: Fast-fails for all callers (use sync or OP_NO_CACHE=1 for newly added items).\n• Fall Back: Always delegates misses to official op."
                                )
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.snapshotMissPolicy },
                                        set: { newPolicy in
                                            Task {
                                                let msg: String
                                                switch newPolicy {
                                                case "strict":
                                                    msg = service.t("已切换为「全部拦截」：查不到时不弹指纹", "Switched Miss Protection to Block All")
                                                case "passthrough":
                                                    msg = service.t("已切换为「放行回源」：查不到时交由官方 op", "Switched Miss Protection to Fall Back")
                                                default:
                                                    msg = service.t("已切换为「AI 与后台（推荐）」防误弹保护", "Switched Miss Protection to AI & Background")
                                                }
                                                await service.updateConfig(snapshotMissPolicy: newPolicy, notice: msg)
                                            }
                                        }
                                    ),
                                    options: [
                                        ("agents", service.t("AI 与后台", "AI & Scripts")),
                                        ("strict", service.t("全部拦截", "Block All")),
                                        ("passthrough", service.t("放行回源", "Fall Back")),
                                    ]
                                )
                                .frame(width: 268)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("免弹窗代理 SSH / Git 密钥", "Prompt-Free SSH / Git Agent"),
                                subtitle: sshAgentRowSubtitle,
                                hint: service.t(
                                    "开启后，在 ~/.ssh/config 原 1Password 配置上方插入缓存代理规则（复用提前授权里的 SSH 密钥免弹指纹）。\n\n• 默认 OpenSSH 动态模式（Match exec）：应用未启动、退出或闪退时 0ms 自动回退到 1Password。\n• 兼容模式（Host *）：额外支持 tssh（trzsz-ssh）等不支持 Match exec 的客户端。\n\n关闭此开关会彻底还原 ~/.ssh/config。",
                                    "Routes ssh/git through encrypted RAM-cached SSH keys above your original 1Password config.\n\n• OpenSSH (Match exec, default): 0ms fallback to 1Password on stop or crash.\n• Direct (Host *): Compatible with tssh (trzsz-ssh) and other non-OpenSSH clients.\n\nDisabling losslessly restores ~/.ssh/config."
                                )
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.sshAgentEnabled },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                sshAgentEnabled: newVal,
                                                notice: newVal
                                                    ? service.t("已开启 SSH / Git 代理缓存（已自动接管 ~/.ssh/config）", "SSH / Git Agent cache enabled (~/.ssh/config updated)")
                                                    : service.t("已关闭 SSH 代理并恢复 1Password 默认配置", "SSH Agent cache disabled & ~/.ssh/config restored")
                                            )
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            if service.config.sshAgentEnabled {
                                insetDivider

                                settingsRow(
                                    title: service.t("SSH 代理方式", "SSH Routing"),
                                    subtitle: service.config.sshAgentMode == "direct"
                                        ? (service.launchAtLogin
                                            ? service.t("适合 tssh 等第三方 SSH 工具，本应用退出时自动恢复原配置", "For tssh and third-party SSH clients; automatically restores config on quit")
                                            : service.t("适合 tssh 等第三方 SSH 工具；建议开启上方「开机自动启动」防止重启后失联", "For tssh and third-party SSH clients; enabling Launch at Login is recommended for reboot recovery"))
                                        : service.t("适合系统自带 ssh / git，本应用关闭或异常时自动切回 1Password", "Best for built-in ssh / git; automatically falls back to 1Password if this App stops"),
                                    hint: service.t(
                                        "技术原理说明：\n• 标准（推荐）：在 ~/.ssh/config 中使用 OpenSSH Match exec 动态规则，每次连接实时检测进程是否存活，即使崩溃或强制退出也能零延迟自动回退 1Password。\n• 兼容更多工具：写入 Host * 直接指向代理 Socket，兼容 trzsz-ssh（tssh）等不识别 Match exec 的第三方客户端；退出时自动还原配置并挂故障转移软链（若硬断电重启且未开自启，打开 App 或运行 1password-cli-cache ssh-agent restore 即可恢复）。",
                                        "How it works:\n• Standard (Recommended): Uses OpenSSH Match exec rules in ~/.ssh/config for instant fallback to 1Password even on hard crash.\n• Compatible: Writes Host * pointing to the proxy socket so trzsz-ssh (tssh) and other non-OpenSSH clients also use the cache; restores config + failover symlink on exit. After a hard power loss, launch the App or run '1password-cli-cache ssh-agent restore'."
                                    )
                                ) {
                                    TahoeSegmentedControl(
                                        selection: Binding(
                                            get: { service.config.sshAgentMode },
                                            set: { newMode in
                                                Task {
                                                    await service.updateConfig(
                                                        sshAgentMode: newMode,
                                                        notice: newMode == "direct"
                                                            ? service.t("已切换为「兼容更多工具」模式", "Switched to Compatible SSH routing")
                                                            : service.t("已切换为「标准（推荐）」模式", "Switched to Standard SSH routing")
                                                    )
                                                }
                                            }
                                        ),
                                        options: [
                                            ("match", service.t("标准（推荐）", "Standard")),
                                            ("direct", service.t("兼容更多工具", "Compatible")),
                                        ]
                                    )
                                    .frame(width: 252)
                                }

                                if let sc = service.status?.sshClient, !sc.kind.isEmpty && sc.kind != "openssh" && service.config.sshAgentMode != "direct" {
                                    insetDivider

                                    HStack(spacing: 10) {
                                        Image(systemName: "exclamationmark.triangle.fill")
                                            .font(.system(size: 12.5))
                                            .foregroundStyle(.orange)
                                        Text(service.t(
                                            "检测到终端默认 ssh 是 \(sc.kind)，当前标准模式会绕过缓存继续弹指纹",
                                            "Your default ssh client is \(sc.kind), which bypasses Standard mode"
                                        ))
                                        .font(.system(size: 11.5))
                                        .foregroundStyle(.primary)
                                        .fixedSize(horizontal: false, vertical: true)
                                        Spacer(minLength: 8)
                                        Button(service.t("切换为兼容模式", "Switch to Compatible")) {
                                            Task {
                                                await service.updateConfig(
                                                    sshAgentMode: "direct",
                                                    notice: service.t("已切换为「兼容更多工具」模式", "Switched to Compatible SSH routing")
                                                )
                                            }
                                        }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.small)
                                        .fixedSize()
                                    }
                                    .padding(.horizontal, 14)
                                    .padding(.vertical, 10)
                                    .background(Color.orange.opacity(colorScheme == .dark ? 0.14 : 0.08))
                                }
                            }
                        }
                    }
                }

                VStack(alignment: .leading, spacing: 7) {
                    sectionHeader(service.t("调用统计与持久化", "Usage Analytics & Storage"))

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: service.t("本地持久化调用统计", "Persist Usage Analytics"),
                                subtitle: service.t(
                                    "跨午夜、重启和升级后保留历史数据；凭据与私钥仍 100% 仅存内存，绝不落盘",
                                    "Preserves daily & historical stats across midnight, restarts, and upgrades; secrets remain 100% RAM-only"
                                ),
                                hint: service.t(
                                    "使用 macOS 系统原生 SQLite 将脱敏后的命中/弹指纹计数与审计元数据保存到本地 0600 数据库。\n• 每日汇总（daily_stats）永久保留。\n• 任何 1Password 密码原文、密文或 SSH 私钥都不会写入磁盘。",
                                    "Stores sanitized hit/miss counters and audit metadata in a local 0600 SQLite database.\n• Daily summaries are kept forever.\n• Plaintext secrets, ciphertexts, and SSH private keys never touch disk."
                                )
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.analyticsEnabled },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                analyticsEnabled: newVal,
                                                notice: newVal
                                                    ? service.t("已开启调用统计持久化", "Usage analytics persistence enabled")
                                                    : service.t("已关闭调用统计持久化", "Usage analytics persistence disabled")
                                            )
                                            await service.refreshAnalytics(force: true)
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            if service.config.analyticsEnabled {
                                insetDivider

                                settingsRow(
                                    title: service.t("明细记录保留时长", "Detailed Event Retention"),
                                    subtitle: analyticsRetentionSubtitle,
                                    hint: service.t(
                                        "超过设定天数的单条明细会定期清理以控制数据库体积，不影响按天趋势和历史累计总次数。",
                                        "Older detailed events are pruned periodically to keep the database compact while daily totals remain intact."
                                    )
                                ) {
                                    TahoeSegmentedControl(
                                        selection: Binding(
                                            get: { service.config.analyticsRetentionDays },
                                            set: { days in
                                                let label = days == 0
                                                    ? service.t("永久", "Forever")
                                                    : service.t("\(days)天", "\(days)d")
                                                Task {
                                                    await service.updateConfig(
                                                        analyticsRetentionDays: days,
                                                        notice: service.t("明细保留时长已设为 \(label)", "Event retention set to \(label)")
                                                    )
                                                    await service.refreshAnalytics(force: true)
                                                }
                                            }
                                        ),
                                        options: [
                                            (30, service.t("30天", "30d")),
                                            (90, service.t("90天", "90d")),
                                            (365, service.t("365天", "365d")),
                                            (0, service.t("永久", "Forever")),
                                        ]
                                    )
                                    .frame(width: 240)
                                }

                                insetDivider

                                settingsRow(
                                    title: service.t("记录条目标题与 SSH 主机", "Record Item Titles & SSH Hosts"),
                                    subtitle: service.t(
                                        "关闭后落盘明细自动脱敏隐藏条目名与主机名，仅保留次数与调用方",
                                        "When off, item titles and SSH hostnames are stripped before writing to SQLite"
                                    ),
                                    hint: service.t(
                                        "仅影响持久化写入本地 SQLite 的 target_hint 字段，绝不包含任何密码内容。",
                                        "Controls whether non-sensitive target hints are stored in SQLite; secret values are never stored."
                                    )
                                ) {
                                    Toggle("", isOn: Binding(
                                        get: { service.config.analyticsRecordTargetHint },
                                        set: { newVal in
                                            Task {
                                                await service.updateConfig(
                                                    analyticsRecordTargetHint: newVal,
                                                    notice: newVal
                                                        ? service.t("已开启条目标题记录", "Target hint recording enabled")
                                                        : service.t("已关闭条目标题落盘（高隐私模式）", "Target hints redacted from SQLite")
                                                )
                                            }
                                        }
                                    ))
                                    .labelsHidden()
                                    .toggleStyle(.switch)
                                }
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("本地统计数据库", "Local Analytics Database"),
                                subtitle: analyticsStorageSubtitle,
                                hint: service.t(
                                    "数据库位于 ~/.local/share/1password-cli-cache/analytics.db，可直接用 sqlite3 / TablePlus / DuckDB 或 CLI（1password-cli-cache stats export）导出分析。",
                                    "Stored at ~/.local/share/1password-cli-cache/analytics.db. Inspect with sqlite3/DuckDB or export via '1password-cli-cache stats export'."
                                )
                            ) {
                                HStack(spacing: 8) {
                                    Button {
                                        service.revealAnalyticsDatabase()
                                    } label: {
                                        Text(service.t("在 Finder 中显示", "Show in Finder")).padding(.horizontal, 4)
                                    }
                                    .modifier(TahoeRegularButtonModifier())
                                    .controlSize(.regular)

                                    Button(role: .destructive) {
                                        showAnalyticsResetDialog = true
                                    } label: {
                                        Text(service.t("清空统计", "Clear Data")).padding(.horizontal, 4)
                                    }
                                    .modifier(TahoeRegularButtonModifier())
                                    .controlSize(.regular)
                                    .disabled(service.isBusy)
                                }
                            }
                        }
                    }
                }

                translucentGlassList {
                    FullRowDisclosure(
                        title: service.t("高级参数", "Advanced Settings"),
                        isExpanded: $showAdvancedSettings
                    ) {
                        VStack(spacing: 0) {
                            insetDivider

                            settingsRow(
                                title: service.t("目录列表刷新间隔", "Directory List Cache"),
                                subtitle: service.t("仅缓存 op item list / vault list 等目录列举结果，不影响密码缓存时长", "Caches directory listings (op item list / vault list) only; does not affect secret duration"),
                                hint: service.t("控制目录列举命令的短时缓存有效期，避免自动化脚本反复查列表时频繁触发弹窗，同时能较快发现新增条目。", "Controls short-lived cache TTL for directory listing commands so automated loops don't repeatedly prompt while still detecting new items quickly.")
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.listTTLSeconds },
                                        set: { secs in
                                            let label = Self.listTTLLabel(for: secs)
                                            Task {
                                                await service.updateConfig(
                                                    listTTL: label,
                                                    notice: service.t("列表缓存时长已设为 \(label)", "List TTL set to \(label)")
                                                )
                                            }
                                        }
                                    ),
                                    options: [
                                        (Int64(30), "30s"),
                                        (Int64(60), "60s"),
                                        (Int64(300), "5m"),
                                    ]
                                )
                                .frame(width: 176)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("多任务同时验证的等待上限", "Concurrent Wait Timeout"),
                                subtitle: service.t("多个脚本同时查同一条密码时合并为 1 次指纹，其余任务最多等几秒", "Merges concurrent reads of the same uncached item into one Touch ID prompt and waits up to this long"),
                                hint: service.t("底层采用单飞合并（single-flight）机制：当多个并发脚本同时查同一条未缓存密码时，系统只会弹 1 次指纹；其余任务排队等待首个任务完成并直接复用结果，此项设置最长等待时间。", "Uses single-flight deduplication: concurrent reads of the same uncached item trigger only one Touch ID prompt while peers wait up to this timeout and share the result.")
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.inflightTimeoutSeconds },
                                        set: { secs in
                                            let label = "\(secs)s"
                                            Task {
                                                await service.updateConfig(
                                                    inflight: label,
                                                    notice: service.t("并发等待上限已设为 \(label)", "Concurrent timeout set to \(label)")
                                                )
                                            }
                                        }
                                    ),
                                    options: [
                                        (Int64(60), "60s"),
                                        (Int64(180), "180s"),
                                        (Int64(300), "300s"),
                                    ]
                                )
                                .frame(width: 176)
                            }

                            insetDivider

                            settingsRow(
                                title: service.t("最多保留条数", "Max Single-Item Entries"),
                                subtitle: service.t("按需单条缓存超出数量上限后，自动淘汰最早未用的记录", "Maximum ad-hoc cached items kept in memory before oldest entries are evicted"),
                                hint: service.t("限制「按需单条缓存」最多保留多少条记录（达到上限后按 LRU 最近最少使用策略自动淘汰）。不影响「一键提前授权」载入的整批条目数量。", "Caps ad-hoc single-item cache entries using LRU eviction; does not limit Pre-Authorize batch size.")
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.maxEntries },
                                        set: { n in
                                            Task {
                                                await service.updateConfig(
                                                    maxEntries: n,
                                                    notice: service.t("最大条数已设为 \(n)", "Max entries set to \(n)")
                                                )
                                            }
                                        }
                                    ),
                                    options: [
                                        (128, "128"),
                                        (512, "512"),
                                        (1024, "1024"),
                                    ]
                                )
                                .frame(width: 176)
                            }

                            insetDivider

                            HStack(alignment: .center, spacing: 12) {
                                VStack(alignment: .leading, spacing: 3) {
                                    Text(service.status?.configPath ?? "~/.config/1password-cli-cache/config.json")
                                        .font(.system(size: 11, design: .monospaced))
                                        .foregroundStyle(.secondary)
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                    Text(service.status?.socket ?? "~/Library/Caches/op-cache/d.sock")
                                        .font(.system(size: 11, design: .monospaced))
                                        .foregroundStyle(.tertiary)
                                        .lineLimit(1)
                                        .truncationMode(.middle)
                                }
                                Spacer(minLength: 8)
                                HStack(spacing: 8) {
                                    Button(service.t("在 Finder 中显示", "Reveal in Finder")) { service.revealConfigFile() }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                    Button(service.t("恢复默认", "Reset Defaults")) { Task { await service.resetConfig() } }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                }
                                .fixedSize(horizontal: true, vertical: false)
                            }
                            .padding(.horizontal, 16)
                            .padding(.vertical, 12)
                        }
                    }
                }

                // MARK: Uninstall Cleanup (zero-residue preparation before deleting App)
                VStack(alignment: .leading, spacing: 8) {
                    sectionHeader(service.t("卸载与清理", "Uninstall"))
                    translucentGlassList {
                        settingsRow(
                            title: service.t("卸载前一键清理并退出", "Clean Up Before Uninstalling"),
                            subtitle: service.t(
                                "准备把 App 移入废纸篓前点此：自动清除终端配置、SSH 规则、开机自启和本地设置，做到零残留",
                                "Click before dragging App to Trash to remove shell hooks, SSH rules, login item, and local settings with zero residue"
                            ),
                            hint: service.t(
                                "清理范围包括：\n• 停止后台服务并还原 ~/.ssh/config\n• 移除 ~/.zshenv、~/.zprofile、~/.zshrc、~/.profile 中的单行引用与 ~/.local/share/1password-cli-cache\n• 取消开机自启并删除 ~/.config/1password-cli-cache 与本应用偏好设置\n\n注：如果你用 brew uninstall 1password-cli-cache 卸载，系统会自动执行清理。",
                                "Removes:\n• Stops background service & restores ~/.ssh/config\n• Strips shell rc hooks & deletes ~/.local/share/1password-cli-cache\n• Disables Login Item and removes ~/.config/1password-cli-cache & app preferences\n\nNote: `brew uninstall 1password-cli-cache` cleans up automatically."
                            )
                        ) {
                            Button(role: .destructive) {
                                showCleanupConfirm = true
                            } label: {
                                Text(service.t("清理并退出…", "Clean Up & Quit…"))
                                    .font(.system(size: 12.5, weight: .medium))
                            }
                            .modifier(TahoeRegularButtonModifier())
                            .controlSize(.regular)
                            .disabled(service.isBusy)
                        }
                    }
                }
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 18)
        }
        .alert(
            service.t("清理全部配置并退出？", "Clean Up All Integrations & Quit?"),
            isPresented: $showCleanupConfirm
        ) {
            Button(service.t("取消", "Cancel"), role: .cancel) {}
            Button(service.t("确认清理并退出", "Clean Up & Quit"), role: .destructive) {
                Task { await service.cleanupAllIntegrationsAndQuit() }
            }
        } message: {
            Text(service.t(
                "将停止缓存服务、还原 ~/.ssh/config、移除 Shell 启动文件里的 PATH 配置、关闭开机自启，并删除本地配置目录。之后你可以直接把本 App 移入废纸篓（或执行 brew uninstall --cask 1password-cli-cache）。",
                "This stops the daemon, restores ~/.ssh/config, removes shell PATH hooks, disables launch at login, and deletes local config folders. You can then drag the App to Trash (or run brew uninstall --cask 1password-cli-cache)."
            ))
        }
    }

    // MARK: - Hero Glass Notices

    private func opSetupGuidanceStrip(_ issue: OpReadiness) -> some View {
        let headline: String = {
            switch issue.code {
            case "op_missing":
                return issue.appInstalled
                    ? service.t("未检测到官方 1Password CLI（op）", "Official 1Password CLI (op) not found")
                    : service.t("尚未安装 1Password 桌面端与官方 CLI（op）", "1Password Desktop and CLI (op) are not installed")
            case "app_missing":
                return service.t("未检测到 1Password 桌面端", "1Password Desktop app not found")
            case "app_not_setup":
                return service.t("1Password 桌面端尚未登录初始化", "1Password Desktop has not been signed in yet")
            case "cli_integration_disabled":
                return service.t("1Password 尚未开启「与 1Password CLI 集成」", "1Password CLI integration is disabled")
            case "app_not_running":
                return service.t("1Password 桌面端当前未运行", "1Password Desktop is not running")
            default:
                return service.t("1Password 环境尚未就绪", "1Password environment needs setup")
            }
        }()

        let detail: String = {
            switch issue.code {
            case "op_missing":
                return issue.appInstalled
                    ? service.t("安装官方 op CLI 后即可正常缓存与一键提前授权", "Install official op CLI to enable caching and Pre-Auth")
                    : service.t("请先安装 1Password 与官方 CLI，再在 1Password 中开启 CLI 集成", "Install 1Password & CLI first, then enable CLI integration in 1Password")
            case "app_missing":
                return service.t("一键提前授权与指纹解锁需要安装并登录 1Password 桌面端", "Pre-Auth and Touch ID require 1Password Desktop installed and signed in")
            case "app_not_setup":
                return service.t("请先打开 1Password 登录账号，再到「设置 → 开发者」开启 CLI 集成", "Open 1Password to sign in, then enable CLI integration in Settings → Developer")
            case "cli_integration_disabled":
                return service.t("请打开 1Password → 设置 (⌘,) → 开发者，勾选「与 1Password CLI 集成」", "Open 1Password → Settings (⌘,) → Developer → enable \"Integrate with 1Password CLI\"")
            case "app_not_running":
                return service.t("请先启动并解锁 1Password 桌面端，再执行一键提前授权", "Open and unlock 1Password Desktop before running Pre-Auth")
            default:
                return service.localizeDaemonText(issue.actionHint)
            }
        }()

        return HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(.orange)

            VStack(alignment: .leading, spacing: 2) {
                Text(headline)
                    .font(.system(size: 12, weight: .semibold))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                Text(detail)
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
            }

            Spacer(minLength: 8)

            HStack(spacing: 6) {
                if issue.appInstalled && (issue.code == "app_not_setup" || issue.code == "cli_integration_disabled" || issue.code == "app_not_running") {
                    Button(service.t("打开 1Password", "Open 1Password")) {
                        service.open1PasswordApp()
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.regular)
                    .fixedSize()
                } else if issue.code == "app_missing" {
                    Button(service.t("下载 1Password", "Download 1Password")) {
                        service.open1PasswordDownloadPage(forCLI: false)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.regular)
                    .fixedSize()
                } else if issue.code == "op_missing" {
                    Button(service.t("复制安装命令", "Copy Install Cmd")) {
                        let cmd = issue.appInstalled
                            ? "brew install --cask 1password-cli"
                            : "brew install --cask 1password 1password-cli"
                        service.copyInstallCommand(cmd)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.regular)
                    .fixedSize()
                }

                Button(service.t("配置引导", "Setup Guide")) {
                    service.showOpSetupGuide = true
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .fixedSize()
            }
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private var opSetupGuideSheet: some View {
        let r = service.status?.opReadiness
        let appInstalled = r?.appInstalled ?? false
        let opInstalled = r?.opInstalled ?? false
        let appInitialized = r?.appInitialized ?? false
        let appRunning = r?.appRunning ?? false
        let cliEnabled = r?.cliIntegrationEnabled ?? false
        let allReady = (r?.ready ?? false)
        let isNonDesktopAuth = allReady && !(r?.authMode ?? "").isEmpty && r?.authMode != "desktop_app"

        return VStack(alignment: .leading, spacing: 16) {
            HStack(alignment: .center, spacing: 11) {
                ZStack {
                    Circle()
                        .fill((allReady ? Color.green : Color.orange).opacity(colorScheme == .dark ? 0.22 : 0.14))
                        .frame(width: 34, height: 34)
                    Image(systemName: allReady ? "checkmark.shield.fill" : "wrench.and.screwdriver.fill")
                        .font(.system(size: 16, weight: .semibold))
                        .foregroundStyle(allReady ? .green : .orange)
                }

                VStack(alignment: .leading, spacing: 2) {
                    Text(allReady
                        ? service.t("1Password 环境已就绪", "1Password Environment Ready")
                        : service.t("配置 1Password 环境", "Set Up 1Password Environment"))
                        .font(.system(size: 15.5, weight: .semibold))
                    Text(allReady
                        ? service.t("所有前置条件已满足，现在可以立即开始一键提前授权。", "All prerequisites are met. You can start Pre-Authorization now.")
                        : service.t("完成下方检查项后即可一键提前授权，避免授权时卡住无弹窗。", "Complete the checklist below so Pre-Authorization works smoothly without stalling."))
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
                Spacer()
            }

            if isNonDesktopAuth {
                HStack(alignment: .center, spacing: 11) {
                    Image(systemName: "checkmark.circle.fill")
                        .font(.system(size: 15))
                        .foregroundStyle(Color.green)
                        .frame(width: 20)
                    VStack(alignment: .leading, spacing: 2) {
                        Text(service.t("已通过独立 CLI / 令牌模式就绪", "Ready via Standalone CLI / Token Mode"))
                            .font(.system(size: 12.5, weight: .semibold))
                        Text(service.t(
                            "检测到当前认证方式为 \(r?.authMode ?? "")（无需依赖 1Password 桌面端集成）。",
                            "Detected active auth mode: \(r?.authMode ?? "") (no 1Password Desktop integration required)."
                        ))
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                    }
                    Spacer()
                }
                .padding(.horizontal, 14)
                .padding(.vertical, 12)
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.035))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07), lineWidth: 0.75)
                        )
                )
            } else {
                VStack(spacing: 0) {
                    setupCheckRow(
                        step: 1,
                        ok: appInstalled,
                        title: service.t("安装 1Password 桌面端", "Install 1Password Desktop"),
                        subtitle: appInstalled
                            ? service.t("已检测到 1Password 桌面端", "1Password Desktop detected")
                            : service.t("需先安装 1Password 8 桌面端（brew install --cask 1password 或官网下载）", "Install 1Password 8 Desktop via Homebrew or 1password.com")
                    ) {
                        if !appInstalled {
                            HStack(spacing: 6) {
                                Button(service.t("官网下载", "Download")) {
                                    service.open1PasswordDownloadPage(forCLI: false)
                                }
                                .modifier(TahoeRegularButtonModifier())
                                .controlSize(.small)
                                Button(service.t("复制 brew 命令", "Copy brew")) {
                                    service.copyInstallCommand("brew install --cask 1password")
                                }
                                .modifier(TahoeRegularButtonModifier())
                                .controlSize(.small)
                            }
                        }
                    }

                    insetDivider

                    setupCheckRow(
                        step: 2,
                        ok: opInstalled,
                        title: service.t("安装官方 1Password CLI（op）", "Install Official 1Password CLI (op)"),
                        subtitle: opInstalled
                            ? service.t("已检测到官方 op（\(r?.opPath ?? "op")）", "Official op detected (\(r?.opPath ?? "op"))")
                            : service.t("在终端执行 brew install --cask 1password-cli 安装官方命令行工具", "Run brew install --cask 1password-cli in Terminal to install op")
                    ) {
                        if !opInstalled {
                            HStack(spacing: 6) {
                                Button(service.t("复制安装命令", "Copy Command")) {
                                    service.copyInstallCommand("brew install --cask 1password-cli")
                                }
                                .modifier(TahoeRegularButtonModifier())
                                .controlSize(.small)
                                Button(service.t("安装文档", "Docs")) {
                                    service.open1PasswordDownloadPage(forCLI: true)
                                }
                                .modifier(TahoeRegularButtonModifier())
                                .controlSize(.small)
                            }
                        }
                    }

                    insetDivider

                    let appReadyStep = appInstalled && appInitialized && appRunning
                    setupCheckRow(
                        step: 3,
                        ok: appReadyStep,
                        title: service.t("打开并登录 1Password 桌面端", "Open & Sign In to 1Password"),
                        subtitle: {
                            if appReadyStep {
                                return service.t("1Password 桌面端运行中且已完成初始化", "1Password Desktop is running and initialized")
                            }
                            if !appInstalled {
                                return service.t("完成第 1 步安装后，打开 1Password 并登录账号", "After step 1, launch 1Password and sign in to your account")
                            }
                            if !appInitialized {
                                return service.t("检测到已安装 1Password，但尚未打开并登录账号", "1Password is installed but hasn't been opened and signed in yet")
                            }
                            return service.t("1Password 当前未运行，请先打开并解锁", "1Password is currently closed — launch and unlock it first")
                        }()
                    ) {
                        if appInstalled && !appReadyStep {
                            Button(service.t("打开 1Password", "Open 1Password")) {
                                service.open1PasswordApp()
                            }
                            .modifier(TahoeRegularButtonModifier())
                            .controlSize(.small)
                        }
                    }

                    insetDivider

                    setupCheckRow(
                        step: 4,
                        ok: cliEnabled,
                        title: service.t("开启「与 1Password CLI 集成」", "Enable \"Integrate with 1Password CLI\""),
                        subtitle: cliEnabled
                            ? service.t("已开启 1Password 桌面端 CLI 集成", "1Password Desktop CLI integration is enabled")
                            : service.t("在 1Password 中打开「设置 (⌘,) → 开发者」，勾选「与 1Password CLI 集成」", "In 1Password, open Settings (⌘,) → Developer and check \"Integrate with 1Password CLI\"")
                    ) {
                        if appInstalled && !cliEnabled {
                            Button(service.t("打开 1Password", "Open 1Password")) {
                                service.open1PasswordApp()
                            }
                            .modifier(TahoeRegularButtonModifier())
                            .controlSize(.small)
                        }
                    }
                }
                .background(
                    RoundedRectangle(cornerRadius: 12, style: .continuous)
                        .fill(Color.primary.opacity(colorScheme == .dark ? 0.06 : 0.035))
                        .overlay(
                            RoundedRectangle(cornerRadius: 12, style: .continuous)
                                .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07), lineWidth: 0.75)
                        )
                )
            }

            Text(service.t(
                "提示：检查状态每 2 秒自动刷新；如使用 Service Account Token 等纯命令行模式，可直接在终端设置环境变量。",
                "Tip: Status refreshes automatically every 2s. Headless modes (e.g. OP_SERVICE_ACCOUNT_TOKEN) are also supported automatically."
            ))
            .font(.system(size: 11))
            .foregroundStyle(.tertiary)

            HStack(spacing: 10) {
                Button {
                    Task { await service.recheckEnvironment() }
                } label: {
                    Label(service.t("重新检测", "Re-Check"), systemImage: "arrow.clockwise")
                        .font(.system(size: 12.5, weight: .medium))
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.large)
                .disabled(service.isBusy)

                Spacer()

                Button {
                    service.showOpSetupGuide = false
                } label: {
                    Text(service.t("关闭", "Close"))
                        .font(.system(size: 13, weight: allReady ? .medium : .semibold))
                        .padding(.horizontal, 6)
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.large)

                if allReady {
                    Button {
                        service.showOpSetupGuide = false
                        Task { await service.runPreauthWithSavedDefaults() }
                    } label: {
                        Label(service.t("立即一键提前授权", "Pre-Authorize Now"), systemImage: "touchid")
                            .font(.system(size: 13, weight: .semibold))
                            .padding(.horizontal, 4)
                    }
                    .modifier(TahoeProminentButtonModifier())
                    .controlSize(.large)
                    .keyboardShortcut(.defaultAction)
                }
            }
        }
        .padding(22)
        .frame(width: 560)
    }

    private func setupCheckRow<ActionView: View>(
        step: Int,
        ok: Bool,
        title: String,
        subtitle: String,
        @ViewBuilder action: () -> ActionView
    ) -> some View {
        HStack(alignment: .center, spacing: 11) {
            Image(systemName: ok ? "checkmark.circle.fill" : "exclamationmark.circle.fill")
                .font(.system(size: 15))
                .foregroundStyle(ok ? Color.green : Color.orange)
                .frame(width: 20)

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 6) {
                    Text("\(step). \(title)")
                        .font(.system(size: 12.5, weight: .semibold))
                        .foregroundStyle(.primary)
                }
                Text(subtitle)
                    .font(.system(size: 11))
                    .foregroundStyle(.secondary)
                    .fixedSize(horizontal: false, vertical: true)
            }

            Spacer(minLength: 8)

            action()
                .fixedSize(horizontal: true, vertical: false)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10.5)
    }

    private func preauthProgressStrip(_ prog: PreauthProgress) -> some View {
        heroGlassCard(padding: 12) {
            VStack(alignment: .leading, spacing: 7) {
                HStack(spacing: 8) {
                    ProgressView().controlSize(.small)
                    Text(preauthProgressTitle(prog))
                        .font(.system(size: 12, weight: .medium))
                    Spacer()
                    if prog.total > 0 {
                        Text("\(prog.loaded) / \(prog.total)")
                            .font(.system(size: 11.5, design: .monospaced))
                            .foregroundStyle(.secondary)
                    }
                    Button {
                        Task { await service.cancelPreauth() }
                    } label: {
                        Text(service.t("取消", "Cancel"))
                            .padding(.horizontal, 6)
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.regular)
                    .disabled(service.isBusy)
                }
                if prog.total > 0 {
                    let ratio = min(Double(prog.loaded) / Double(max(prog.total, 1)), 1.0)
                    luminousProgressBar(ratio: ratio, tint: .accentColor)
                }
            }
        }
    }

    private func expiringSoonStrip(_ snap: SnapshotSummary) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "clock")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            let rem = formatShortDuration(snap.remainingSeconds)
            Text(service.t("提前授权将在 \(rem) 后自动清空", "Pre-Auth will auto-shred in \(rem)"))
                .font(.system(size: 12))
                .monospacedDigit()
            Spacer()
            Button(service.t("一键续期", "Renew")) {
                Task {
                    await service.runPreauthWithSavedDefaults(
                        vault: snap.vaultFilter.isEmpty ? nil : snap.vaultFilter,
                        tags: snap.tagsFilter.isEmpty ? nil : snap.tagsFilter.joined(separator: ",")
                    )
                }
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)
            .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private func newItemsDetectedStrip(_ snap: SnapshotSummary) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "sparkles")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(Color.accentColor)
            Text(service.t(
                "检测到 1Password 有 \(snap.newItemsDetected) 条未在提前授权中的新条目",
                "Detected \(snap.newItemsDetected) new 1Password item\(snap.newItemsDetected == 1 ? "" : "s") not in Pre-Auth"
            ))
                .font(.system(size: 12))
                .monospacedDigit()
            Spacer()
            Button(service.t("立即同步", "Sync Now")) {
                Task {
                    await service.runPreauthWithSavedDefaults(
                        vault: snap.vaultFilter.isEmpty ? nil : snap.vaultFilter,
                        tags: snap.tagsFilter.isEmpty ? nil : snap.tagsFilter.joined(separator: ",")
                    )
                }
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)
            .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .accentColor))
    }

    private func floatingFeedbackToast(_ msg: String, isError: Bool) -> some View {
        let isNeutralInfo = !isError && (msg.contains("已取消") || msg.lowercased().contains("cancelled"))
        return HStack(spacing: 7) {
            Image(systemName: isError ? "exclamationmark.circle.fill" : (isNeutralInfo ? "info.circle.fill" : "checkmark.circle.fill"))
                .font(.system(size: 13))
                .foregroundStyle(isError ? Color.red : (isNeutralInfo ? Color.secondary : Color.accentColor))
            Text(msg)
                .font(.system(size: 12.5, weight: .medium))
                .foregroundStyle(isError ? Color.red : Color.primary)
                .lineLimit(2)
                .multilineTextAlignment(.leading)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 8.5)
        .frame(maxWidth: 680)
        .modifier(TahoeGlassPillSurface(cornerRadius: 16, tint: isError ? .red : nil))
        .shadow(color: Color.black.opacity(colorScheme == .dark ? 0.35 : 0.12), radius: 14, x: 0, y: 6)
        .help(msg)
    }

    private func snapshotEndedStrip(_ end: SnapshotEndInfo) -> some View {
        let t = CacheService.shortClockTime(end.endedAt)
        let reasonText = service.localizeDaemonText(end.reason)
        let msg: String = {
            if end.kind == "expired" {
                return t.isEmpty
                    ? service.t("上次提前授权已到期自动销毁，当前 op 与 SSH 会重新弹指纹", "Previous Pre-Auth expired & shredded; op and SSH calls will prompt for Touch ID")
                    : service.t("提前授权已于 \(t) 到期自动销毁，当前 op 与 SSH 会重新弹指纹", "Pre-Auth expired at \(t); op and SSH calls now prompt for Touch ID")
            }
            return t.isEmpty
                ? service.t("提前授权已失效（\(reasonText)），当前 op 与 SSH 会重新弹指纹", "Pre-Auth invalidated (\(reasonText)); op and SSH calls will prompt for Touch ID")
                : service.t("提前授权已于 \(t) 失效（\(reasonText)），当前 op 与 SSH 会重新弹指纹", "Pre-Auth invalidated at \(t) (\(reasonText)); op and SSH calls will prompt for Touch ID")
        }()
        return HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text(msg)
                .font(.system(size: 12))
                .monospacedDigit()
            Spacer()
            Button(service.t("一键重新授权", "Re-Authorize")) {
                Task { await service.runPreauthWithSavedDefaults() }
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)
            .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private var sshKeysUnloadedStrip: some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text(service.t(
                "SSH / Git 代理已开启但当前未载入密钥（0 把），ssh / git 每次都会弹指纹",
                "SSH / Git Agent is enabled with 0 cached keys — every ssh / git call will still prompt Touch ID"
            ))
            .font(.system(size: 12))
            Spacer()
            Button(service.t("一键提前授权", "Pre-Authorize")) {
                Task { await service.runPreauthWithSavedDefaults() }
            }
            .modifier(TahoeRegularButtonModifier())
            .controlSize(.regular)
            .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private var sshConfigMissingStrip: some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text(service.t(
                "SSH 代理配置缺失（可能被其他工具改写），当前 ssh / git 会绕过缓存继续弹指纹",
                "SSH proxy rule is missing (possibly overwritten by another tool) — ssh / git will bypass cache"
            ))
            .font(.system(size: 12))
            Spacer()
            Button(service.t("一键修复", "Repair")) { Task { await service.repairSSHConfigRouting() } }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .disabled(service.isBusy)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private func opPathConflictStrip(_ conflictPath: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text(service.t(
                "终端当前会直接调用系统里的 op（\(conflictPath)），暂时绕过了缓存",
                "Terminal currently runs \(conflictPath) directly, bypassing cache"
            ))
            .font(.system(size: 12))
            Spacer()
            Button(service.t("一键修复", "Fix Now")) { Task { await service.fixOpPathShim() } }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .disabled(service.isBusy)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    private func opUpgradeStrip(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text(service.t(
                "1Password 命令行已更新（\(oldVer) → \(newVer)），新功能会自动交由官方直接处理",
                "1Password CLI updated (\(oldVer) → \(newVer)); new commands pass through automatically"
            ))
                .font(.system(size: 12))
            Spacer()
            Button(service.t("知道了", "Got it")) { Task { await service.acknowledgeOpVersion() } }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .disabled(service.isBusy)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 9)
        .modifier(TahoeGlassPillSurface(cornerRadius: 14, tint: .orange))
    }

    // MARK: - Translucent Liquid Glass Surfaces

    private func sectionHeader(_ title: String) -> some View {
        Text(title)
            .font(.system(size: 12, weight: .semibold))
            .foregroundStyle(.secondary)
            .padding(.horizontal, 4)
    }

    @ViewBuilder
    private func heroGlassCard<Content: View>(padding: CGFloat = 15, @ViewBuilder content: () -> Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: 16, style: .continuous)
        let inner = content()
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)

        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            inner.glassEffect(.regular, in: shape)
        } else {
            inner.background(opticalGlassPlate(cornerRadius: 16, elevated: true))
        }
        #else
        inner.background(opticalGlassPlate(cornerRadius: 16, elevated: true))
        #endif
    }

    private func translucentGlassCard<Content: View>(padding: CGFloat = 15, @ViewBuilder content: () -> Content) -> some View {
        content()
            .padding(padding)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(opticalGlassPlate(cornerRadius: 16, elevated: false))
    }

    private func translucentGlassList<Content: View>(@ViewBuilder content: () -> Content) -> some View {
        content()
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(opticalGlassPlate(cornerRadius: 16, elevated: false))
            .clipShape(RoundedRectangle(cornerRadius: 16, style: .continuous))
    }

    private func opticalGlassPlate(cornerRadius: CGFloat, elevated: Bool) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        return ZStack {
            shape.fill(
                colorScheme == .dark
                    ? Color.white.opacity(elevated ? 0.09 : 0.06)
                    : Color.white.opacity(elevated ? 0.94 : 0.84)
            )
            shape.strokeBorder(
                LinearGradient(
                    colors: colorScheme == .dark
                        ? [Color.white.opacity(elevated ? 0.22 : 0.14), Color.white.opacity(0.05)]
                        : [Color.white.opacity(0.95), Color.black.opacity(0.065)],
                    startPoint: .top,
                    endPoint: .bottom
                ),
                lineWidth: 0.75
            )
        }
        .shadow(
            color: colorScheme == .dark ? Color.black.opacity(0.28) : Color.black.opacity(0.04),
            radius: elevated ? 12 : 8,
            x: 0,
            y: elevated ? 4 : 2
        )
    }

    private var insetDivider: some View {
        Divider()
            .opacity(colorScheme == .dark ? 0.28 : 0.35)
            .padding(.leading, 16)
    }

    private func settingsRow<Control: View>(
        title: String,
        subtitle: String? = nil,
        hint: String? = nil,
        @ViewBuilder control: () -> Control
    ) -> some View {
        SettingsRowWithHoverHint(
            title: title,
            subtitle: subtitle,
            hint: hint,
            control: control()
        )
    }

    private func luminousProgressBar(ratio: Double, tint: Color) -> some View {
        GeometryReader { geo in
            let clamped = min(max(ratio, 0), 1)
            ZStack(alignment: .leading) {
                Capsule()
                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.14 : 0.09))
                Capsule()
                    .fill(
                        LinearGradient(
                            colors: [tint, tint.opacity(0.72)],
                            startPoint: .leading,
                            endPoint: .trailing
                        )
                    )
                    .frame(width: max(geo.size.width * clamped, clamped > 0 ? 5 : 0))
                    .shadow(color: tint.opacity(0.45), radius: 6, x: 0, y: 0)
            }
        }
        .frame(height: 5)
    }

    private func quietTag(_ text: String) -> some View {
        Text(text)
            .font(.system(size: 10.5, weight: .medium))
            .foregroundStyle(.secondary)
            .lineLimit(1)
            .fixedSize(horizontal: true, vertical: false)
            .padding(.horizontal, 7)
            .padding(.vertical, 2)
            .background(
                Capsule()
                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.12 : 0.07))
            )
    }

    private func chartLegendItem(color: Color, label: String) -> some View {
        HStack(spacing: 5) {
            RoundedRectangle(cornerRadius: 2.5, style: .continuous)
                .fill(color)
                .frame(width: 8, height: 8)
            Text(label)
                .font(.system(size: 11))
                .foregroundStyle(.secondary)
        }
    }

    private func outcomeMeta(_ outcome: String) -> (String, Color) {
        switch outcome {
        case "hit": return (service.t("免弹窗", "Cached"), Color.accentColor)
        case "miss": return (service.t("弹指纹", "Touch ID"), Color.orange)
        case "blocked": return (service.t("已拦截", "Blocked"), Color.teal)
        case "preauth": return (service.t("提前授权", "Pre-Auth"), Color.green)
        case "keep": return (service.t("锁屏保留", "Kept"), Color.secondary)
        case "clear": return (service.t("已清空", "Cleared"), Color.secondary)
        case "delete": return (service.t("已移出", "Removed"), Color.secondary)
        default: return (outcome, Color.secondary)
        }
    }

    private func emptyStateView(icon: String, title: String, subtitle: String) -> some View {
        VStack(spacing: 8) {
            Image(systemName: icon)
                .font(.system(size: 26, weight: .light))
                .foregroundStyle(.tertiary)
            Text(title)
                .font(.system(size: 14, weight: .medium))
                .foregroundStyle(.secondary)
            Text(subtitle)
                .font(.system(size: 12))
                .foregroundStyle(.tertiary)
                .multilineTextAlignment(.center)
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .padding(32)
    }

    // MARK: - Actions & Formatting Helpers

    private static func listTTLLabel(for secs: Int64) -> String {
        switch secs {
        case 30: return "30s"
        case 60: return "60s"
        case 300: return "5m"
        default: return "\(secs)s"
        }
    }

    private func preauthProgressTitle(_ prog: PreauthProgress) -> String {
        let scope = service.localizeDaemonText(prog.scope)
        switch prog.phase {
        case "waiting_auth":
            return service.t("正在等待 1Password 指纹确认（\(scope)）…", "Waiting for 1Password Touch ID (\(scope))…")
        case "saving":
            return service.t("正在加密存入内存…", "Encrypting into RAM…")
        default:
            if prog.total > 0 {
                return service.t("正在载入加密缓存（\(scope)）…", "Loading encrypted cache (\(scope))…")
            }
            return service.t("正在读取 1Password 条目清单（\(scope)）…", "Listing 1Password items (\(scope))…")
        }
    }

    private func preauthScopeDescription(_ scope: String) -> String {
        switch scope {
        case "dev":
            return service.t(
                "包含 API 凭据、数据库、服务器、SSH 密钥、密码与登录账号。",
                "Includes API credentials, databases, servers, SSH keys, passwords, and logins."
            )
        case "all":
            return service.t(
                "包含工作开发全量、会员与奖励计划，仍排除银行卡、信用卡与个人证件。",
                "Includes all work/dev items plus memberships & rewards; still excludes cards, banks, and IDs."
            )
        default:
            return service.t(
                "包含登录、API 凭据、数据库、服务器、SSH 密钥、密码、备忘录、软件许可、邮箱与路由。",
                "Includes logins, API credentials, databases, servers, SSH keys, passwords, notes, licenses, email & routers."
            )
        }
    }

    private func friendlyCommandName(_ raw: String) -> String {
        switch raw {
        case "op item get": return service.t("读取条目", "Get Item")
        case "op read": return service.t("读取字段", "Read Field")
        case "op item list": return service.t("列出条目", "List Items")
        case "op vault list": return service.t("列出保险库", "List Vaults")
        case "op vault get": return service.t("查看保险库", "Get Vault")
        case "op account list": return service.t("列出账号", "List Accounts")
        case "op account get": return service.t("查看账号", "Get Account")
        case "op user list": return service.t("列出用户", "List Users")
        case "op user get": return service.t("查看用户", "Get User")
        case "op group list": return service.t("列出用户组", "List Groups")
        case "op group get": return service.t("查看用户组", "Get Group")
        case "op whoami": return service.t("当前账号", "Whoami")
        case "git push": return service.t("Git 推送", "Git Push")
        case "git pull": return service.t("Git 拉取", "Git Pull")
        case "git fetch": return service.t("Git 获取", "Git Fetch")
        case "git clone": return service.t("Git 克隆", "Git Clone")
        case "git ls-remote": return service.t("Git 查询远端", "Git Remote Query")
        case "git submodule": return service.t("Git 子模块", "Git Submodule")
        case "git sign": return service.t("Git 提交签名", "Git Commit Sign")
        case "git ssh": return service.t("Git 远程操作", "Git SSH")
        case "ssh": return service.t("SSH 连接", "SSH Connect")
        case "scp": return service.t("文件传输 (scp)", "SCP Transfer")
        case "sftp": return service.t("SFTP 传输", "SFTP Transfer")
        case "rsync": return service.t("文件同步 (rsync)", "Rsync over SSH")
        case "ssh-agent sign": return service.t("SSH / Git 签名", "SSH / Git Sign")
        default: return service.localizeDaemonText(raw)
        }
    }

    private func friendlyCategoryName(_ raw: String) -> String {
        switch raw.uppercased().replacingOccurrences(of: " ", with: "_") {
        case "LOGIN": return service.t("登录", "Login")
        case "API_CREDENTIAL": return service.t("API 凭据", "API Credential")
        case "DATABASE": return service.t("数据库", "Database")
        case "SERVER": return service.t("服务器", "Server")
        case "SSH_KEY": return service.t("SSH 密钥", "SSH Key")
        case "PASSWORD": return service.t("密码", "Password")
        case "SECURE_NOTE": return service.t("备忘录", "Secure Note")
        case "SOFTWARE_LICENSE": return service.t("软件许可", "Software License")
        case "EMAIL_ACCOUNT": return service.t("邮箱", "Email")
        case "WIRELESS_ROUTER": return service.t("路由", "Router")
        case "MEMBERSHIP": return service.t("会员", "Membership")
        case "REWARD_PROGRAM": return service.t("奖励计划", "Reward Program")
        default: return raw
        }
    }

    private func categoryIcon(_ raw: String) -> String {
        switch raw.uppercased().replacingOccurrences(of: " ", with: "_") {
        case "LOGIN": return "person.crop.circle"
        case "API_CREDENTIAL": return "key"
        case "DATABASE": return "cylinder"
        case "SERVER": return "server.rack"
        case "SSH_KEY": return "terminal"
        case "PASSWORD": return "key"
        case "SECURE_NOTE": return "doc.text"
        case "SOFTWARE_LICENSE": return "checkmark.seal"
        case "EMAIL_ACCOUNT": return "envelope"
        case "WIRELESS_ROUTER": return "wifi.router"
        case "MEMBERSHIP", "REWARD_PROGRAM": return "tag"
        default: return "lock.shield"
        }
    }

    private var sshAgentRowSubtitle: String {
        if service.config.sshAgentEnabled {
            if service.status?.sshAgentActive == true {
                let n = service.status?.sshAgentKeys ?? 0
                if n > 0 {
                    return service.t(
                        "已生效 · 已缓存 \(n) 把密钥，连 SSH / Git 时不再弹指纹",
                        "Active · \(n) SSH key\(n == 1 ? "" : "s") cached for prompt-free ssh / git"
                    )
                }
                return service.t(
                    "当前 0 把密钥（ssh / git 会继续弹指纹）· 点「一键提前授权」载入后即可免弹窗",
                    "0 keys loaded (ssh / git will prompt) · click Pre-Authorize to load your SSH keys"
                )
            }
            return service.t(
                "等待后台服务启动；未运行时自动回退到 1Password 原生代理",
                "Waiting for service; falls back to 1Password automatically when stopped"
            )
        }
        return service.t(
            "开启后，用 ssh / git 时也会复用缓存免弹指纹；关闭后自动还原原配置",
            "Reuse cached SSH keys for ssh / git without Touch ID prompts; restores cleanly when off"
        )
    }

    private static let unifiedDurationPresets: [Int64] = [14400, 28800, 43200, 86400, 259200, 604800]

    private var settingsUnifiedDurationSubtitle: String {
        let secs = service.config.preauthTTLSeconds
        let base = secs >= 86400
            ? service.t("提前授权与按需单条缓存共用此时长；适合受控个人电脑长时任务，随时可清空", "Shared by Pre-Auth and on-demand reads; ideal for long tasks on personal Macs, clear anytime")
            : service.t("提前授权与按需单条缓存共用此时长，到期自动清空", "Shared by Pre-Auth and on-demand reads; auto-clears on expiry")
        if !Self.unifiedDurationPresets.contains(secs) {
            let cur = formatShortDuration(secs)
            return service.t("当前：\(cur)（自定义）· \(base)", "Current: \(cur) (Custom) · \(base)")
        }
        return base
    }

    private var unifiedLockSelectionBinding: Binding<UnifiedLockSelection> {
        Binding(
            get: {
                if service.isLegacyMixedLockPolicy {
                    return .legacyMixed
                }
                return service.onDemandSurvivesLock ? .stayActive : .clearOnLock
            },
            set: { next in
                switch next {
                case .clearOnLock:
                    Task { await service.updateUnifiedLockPolicy(keepOnLock: false) }
                case .stayActive:
                    Task { await service.updateUnifiedLockPolicy(keepOnLock: true) }
                case .legacyMixed:
                    break
                }
            }
        )
    }

    private var unifiedLockPolicySubtitle: String {
        if service.isLegacyMixedLockPolicy {
            return service.t(
                "当前为旧版混合策略（锁屏仅保留提前授权、清空按需单条）；点右侧切换为统一策略",
                "Legacy mixed policy (keeps Pre-Auth on lock, clears ad-hoc items); pick an option to unify"
            )
        }
        if service.onDemandSurvivesLock {
            return service.t(
                "离开电脑锁屏期间允许 AI 或后台脚本继续读取，到期自动清空",
                "Allows scripts and AI tools to keep reading while locked until expiry"
            )
        }
        return service.t(
            "电脑锁屏或休眠时立即清空全部缓存，下次调用需重新按指纹",
            "Shreds all cached secrets immediately on lock or sleep"
        )
    }

    private var snapshotMissPolicySubtitle: String {
        switch service.config.snapshotMissPolicy {
        case "strict":
            return service.t(
                "所有调用查不到时均本地报错不弹指纹；查新建条目请点同步或加 OP_NO_CACHE=1",
                "Blocks all callers on missing vaults/items/fields; use Sync or OP_NO_CACHE=1 for new items"
            )
        case "passthrough":
            return service.t(
                "查不到时交由官方 op 验证（AI 猜错名称可能触发 Touch ID 弹窗）",
                "Always falls back to official op (AI blind guesses may trigger Touch ID)"
            )
        default:
            return service.t(
                "AI 或后台脚本猜错名称直接拦住并给提示（0 弹窗）；你在终端手动查仍正常放行",
                "Fast-fails blind guesses from AI & scripts with hints (0 prompts); interactive terminal still falls back"
            )
        }
    }

    private var effectiveKeepOnLock: Bool {
        if let snap = service.status?.snapshot, snap.active {
            return service.snapshotSurvivesLock(snap)
        }
        return service.onDemandSurvivesLock
    }

    private var lockPolicyShortValue: String {
        effectiveKeepOnLock
            ? service.t("锁屏保留", "Kept")
            : service.t("锁屏清空", "Auto-Clear")
    }

    private var lockPolicySubtitle: String {
        if let snap = service.status?.snapshot, snap.active, service.snapshotSurvivesLock(snap) {
            let rem = formatShortDuration(snap.remainingSeconds)
            if service.isLegacyMixedLockPolicy {
                return service.t("仅保留提前授权 · \(rem) 后清空", "Pre-Auth only · \(rem) left")
            }
            return service.t("允许后台读取 · \(rem) 后清空", "Background active · \(rem) left")
        }
        return effectiveKeepOnLock
            ? service.t("锁屏后继续生效 · 到期清空", "Kept on lock · auto-clears")
            : service.t("锁屏或休眠立即清除", "Shreds immediately on lock/sleep")
    }

    private var statusColor: Color {
        if !service.config.enabled { return .orange }
        if service.hasOpSetupIssue || service.snapshotUnexpectedEnd != nil || service.sshNeedsPreauth { return .orange }
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var todayHitRateHasData: Bool {
        let h = service.status?.todayHits ?? 0
        let m = service.status?.todayMisses ?? 0
        return (h + m) > 0
    }

    private var todayHitRateNumber: String {
        let h = service.status?.todayHits ?? 0
        let m = service.status?.todayMisses ?? 0
        let total = h + m
        guard total > 0 else { return "—" }
        return String(format: "%.0f", Double(h) / Double(total) * 100.0)
    }

    private func shortTime(_ iso: String) -> String {
        let f = ISO8601DateFormatter()
        if let date = f.date(from: iso) {
            let out = DateFormatter()
            out.dateFormat = "HH:mm:ss"
            return out.string(from: date)
        }
        return String(iso.suffix(8))
    }

    private func fullTimestamp(_ iso: String) -> String {
        let f = ISO8601DateFormatter()
        if let date = f.date(from: iso) {
            let out = DateFormatter()
            out.dateFormat = "yyyy-MM-dd HH:mm:ss"
            return out.string(from: date)
        }
        return iso
    }

    private func hourRangeLabel(_ hour: String) -> String {
        guard let h = Int(hour.prefix(2)) else { return hour }
        let next = (h + 1) % 24
        return String(format: "%02d:00–%02d:00", h, next)
    }

    private func chartPlotRect(proxy: ChartProxy, geo: GeometryProxy) -> CGRect {
        if #available(macOS 14.0, *) {
            if let anchor = proxy.plotFrame {
                return geo[anchor]
            }
        }
        return geo[proxy.plotAreaFrame]
    }

    private func friendlyMissReason(_ code: String) -> String {
        switch code {
        case "no_snapshot":
            return service.t("尚未开启提前授权（或已过期/清空）", "Pre-Auth is not active (not loaded, expired, or cleared)")
        case "cache_paused":
            return service.t("缓存当前已暂停", "Cache is currently paused")
        case "no_ssh_keys_in_snapshot":
            return service.t("当前提前授权范围内没有 SSH 密钥", "No SSH keys in active Pre-Auth snapshot")
        case "ssh_key_not_cached":
            return service.t("该 SSH 密钥不在当前提前授权缓存中", "This SSH key is not in the active Pre-Auth snapshot")
        case "item_not_found", "item_not_in_snapshot":
            return service.t("条目不在当前缓存中（可能是拼写误差、新增条目或超出授权范围）", "Item not in active cache (possible typo, newly added, or outside Pre-Auth scope)")
        case "field_not_found":
            return service.t("条目已命中缓存，但请求的字段名不存在", "Cached item matched, but requested field name was not found")
        case "ambiguous_field":
            return service.t("条目中存在多个同名字段，交由官方 op 精确解析", "Multiple matching fields on item; delegated to official op")
        case "account_scope_mismatch":
            return service.t("请求账号与当前提前授权账号不一致", "Requested 1Password account differs from active Pre-Auth account")
        case "unknown_vault":
            return service.t("请求的保险库不在当前账号的缓存列表中", "Requested vault does not exist in active Pre-Auth snapshot")
        case "ambiguous_vault":
            return service.t("存在多个同名保险库，交由官方 op 精确解析", "Multiple vaults match name; delegated to official op")
        case "vault_filter_mismatch", "tags_filter_mismatch":
            return service.t("查询范围超出当前提前授权的保险库/标签筛选", "Query vault/tag falls outside active Pre-Auth filter")
        case "excluded_or_uncovered_category":
            return service.t("属于敏感分类（银行卡/证件等）或未包含在授权范围内", "Sensitive category (cards/IDs) or outside Pre-Auth categories")
        case "incomplete_vault", "incomplete_category", "incomplete_snapshot":
            return service.t("快照对应列表有变更或未完整加载，需回源刷新", "Snapshot list metadata is stale or partial; refreshed from 1Password")
        case "bypass_env":
            return service.t("使用了特殊环境变量（如归档/时间戳格式），按需回源", "Special env option (archive/timestamps/encoding) bypassed snapshot")
        case "include_archive", "long_list", "unsupported_format", "unsupported_command_or_flag":
            return service.t("命令包含特殊参数或格式，安全交由官方 op 处理", "Command uses special flags/format; handled directly by official op")
        case "ambiguous_item":
            return service.t("存在同名条目，交由官方 op 精确解析", "Multiple matching items; delegated to official op")
        case "inflight_expired", "daemon_stopped":
            return service.t("等待验证超时或服务停止导致请求中断", "Waiting request timed out or daemon stopped")
        case "unknown":
            return service.t("常规回源验证", "Standard official op authentication")
        default:
            return code
        }
    }

    private func outcomeDetailDescription(_ outcome: String) -> String {
        switch outcome {
        case "hit": return service.t("已直接从加密内存返回，未触发 1Password 指纹弹窗", "Served directly from encrypted RAM without triggering Touch ID")
        case "miss": return service.t("缓存未命中，已回源官方 1Password 并触发验证", "Cache miss — fetched from official 1Password with authentication")
        case "blocked": return service.t("缓存快照未找到目标，已本地拦截并提示可用名称（未触发指纹弹窗）", "Blocked locally by active snapshot with name hints (no Touch ID prompt)")
        case "preauth": return service.t("已通过一次指纹验证批量载入加密内存缓存", "Batch-loaded into encrypted RAM with a single Touch ID prompt")
        case "clear": return service.t("已清空内存缓存并轮换加密密钥", "Shredded RAM cache and rotated ephemeral encryption key")
        case "delete": return service.t("已从内存缓存中移出该条目", "Removed this entry from encrypted RAM cache")
        default: return outcome
        }
    }

    private func extractCacheQuery(from ev: ActivityEvent) -> String? {
        guard ev.outcome == "hit" || ev.outcome == "miss" else { return nil }
        let raw = ev.targetHint.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !raw.isEmpty, !raw.hasPrefix("[") else { return nil }
        // Trim trailing " (Vault) / field" suffix to get the clean item title for search
        if let paren = raw.range(of: " (") {
            let candidate = String(raw[..<paren.lowerBound]).trimmingCharacters(in: .whitespaces)
            return candidate.isEmpty ? raw : candidate
        }
        return raw
    }

    private func copyToPasteboard(_ text: String, feedback: String) {
        let pb = NSPasteboard.general
        pb.clearContents()
        pb.setString(text, forType: .string)
        service.showFeedback(feedback, isError: false)
    }

    private func formatDuration(_ secs: Int64) -> String {
        L10n.formatDuration(secs, en: service.isEnglish)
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

// MARK: - True macOS 26/27 Tahoe Liquid Glass Primitives

struct TahoeWindowBackdrop: View {
    @Environment(\.colorScheme) private var colorScheme

    var body: some View {
        ZStack {
            // Soft, non-transparent macOS canvas — comfortable on eyes and never murky over dark windows
            if colorScheme == .dark {
                Color(red: 0.115, green: 0.122, blue: 0.142)
            } else {
                Color(red: 0.938, green: 0.946, blue: 0.964)
            }

            RadialGradient(
                colors: colorScheme == .dark
                    ? [Color.accentColor.opacity(0.11), Color.clear]
                    : [Color.accentColor.opacity(0.075), Color.clear],
                center: .topTrailing,
                startRadius: 20,
                endRadius: 560
            )
        }
    }
}

struct VisualEffectBackdropView: NSViewRepresentable {
    let material: NSVisualEffectView.Material
    let blendingMode: NSVisualEffectView.BlendingMode
    var isAlwaysActive: Bool = true

    func makeNSView(context: Context) -> NSVisualEffectView {
        let view = NSVisualEffectView()
        view.material = material
        view.blendingMode = blendingMode
        view.state = isAlwaysActive ? .active : .followsWindowActiveState
        return view
    }

    func updateNSView(_ nsView: NSVisualEffectView, context: Context) {
        nsView.material = material
        nsView.blendingMode = blendingMode
        nsView.state = isAlwaysActive ? .active : .followsWindowActiveState
    }
}

struct TahoeFloatingGlassContainer: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    let cornerRadius: CGFloat

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            content.glassEffect(.regular, in: shape)
        } else {
            fallbackGlassContainer(content: content, shape: shape)
        }
        #else
        fallbackGlassContainer(content: content, shape: shape)
        #endif
    }

    private func fallbackGlassContainer(content: Content, shape: RoundedRectangle) -> some View {
        content
            .background(.ultraThinMaterial, in: shape)
            .overlay(
                shape.strokeBorder(
                    LinearGradient(
                        colors: colorScheme == .dark
                            ? [Color.white.opacity(0.24), Color.white.opacity(0.06)]
                            : [Color.white.opacity(0.86), Color.white.opacity(0.25)],
                        startPoint: .top,
                        endPoint: .bottom
                    ),
                    lineWidth: 0.9
                )
            )
            .shadow(color: Color.black.opacity(colorScheme == .dark ? 0.28 : 0.08), radius: 16, x: 0, y: 6)
    }
}

private struct SidebarSelectionGlassModifier: ViewModifier {
    @Environment(\.colorScheme) private var colorScheme
    let isSelected: Bool
    let namespace: Namespace.ID

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: 11, style: .continuous)
        if isSelected {
            #if compiler(>=6.2)
            if #available(macOS 26.0, *) {
                content
                    .glassEffect(.regular.interactive(), in: shape)
                    .glassEffectID("sidebar-selection", in: namespace)
            } else {
                fallbackSelection(content: content, shape: shape)
            }
            #else
            fallbackSelection(content: content, shape: shape)
            #endif
        } else {
            content
        }
    }

    private func fallbackSelection(content: Content, shape: RoundedRectangle) -> some View {
        content
            .background(
                shape.fill(colorScheme == .dark ? Color.white.opacity(0.14) : Color.white.opacity(0.76))
            )
            .overlay(
                shape.strokeBorder(Color.white.opacity(colorScheme == .dark ? 0.22 : 0.9), lineWidth: 0.7)
            )
            .shadow(color: Color.black.opacity(0.08), radius: 6, x: 0, y: 2)
    }
}

struct TahoeProminentButtonModifier: ViewModifier {
    func body(content: Content) -> some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            content.buttonStyle(.glassProminent)
        } else {
            content.buttonStyle(.borderedProminent)
        }
        #else
        content.buttonStyle(.borderedProminent)
        #endif
    }
}

struct TahoeRegularButtonModifier: ViewModifier {
    func body(content: Content) -> some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            content.buttonStyle(.glass)
        } else {
            content.buttonStyle(.bordered)
        }
        #else
        content.buttonStyle(.bordered)
        #endif
    }
}

struct TahoeGlassPillSurface: ViewModifier {
    let cornerRadius: CGFloat
    var tint: Color? = nil

    func body(content: Content) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            if let tint {
                content.glassEffect(.regular.tint(tint.opacity(0.22)), in: shape)
            } else {
                content.glassEffect(.regular, in: shape)
            }
        } else {
            fallbackPill(content: content, shape: shape)
        }
        #else
        fallbackPill(content: content, shape: shape)
        #endif
    }

    private func fallbackPill(content: Content, shape: RoundedRectangle) -> some View {
        content
            .background(.ultraThinMaterial, in: shape)
            .overlay(
                shape.strokeBorder(
                    (tint ?? Color.white).opacity(0.32),
                    lineWidth: 0.8
                )
            )
    }
}

private struct ToolbarGlassIconButton: View {
    let systemName: String
    let helpText: String
    let isDisabled: Bool
    let action: () -> Void
    @State private var isHovering = false

    var body: some View {
        Button(action: action) {
            Image(systemName: systemName)
                .font(.system(size: 13, weight: .medium))
                .foregroundStyle(isDisabled ? .tertiary : .primary)
                .frame(width: 28, height: 28)
                .background(
                    Circle()
                        .fill(isHovering && !isDisabled ? Color.primary.opacity(0.08) : Color.clear)
                )
                .contentShape(Circle())
        }
        .buttonStyle(.plain)
        .disabled(isDisabled)
        .help(helpText)
        .onHover { hovering in
            isHovering = hovering
        }
    }
}

struct LiveStatusDot: View {
    let color: Color
    var size: CGFloat = 7.5

    var body: some View {
        Circle()
            .fill(color)
            .frame(width: size, height: size)
            .shadow(color: color == .green ? color.opacity(0.6) : .clear, radius: 5, x: 0, y: 0)
    }
}

private struct HoverRow<Content: View>: View {
    @ViewBuilder let content: () -> Content
    @State private var isHovering = false

    var body: some View {
        content()
            .background(isHovering ? Color.primary.opacity(0.045) : Color.clear)
            .onHover { hovering in
                isHovering = hovering
            }
    }
}

private struct FullRowDisclosure<Content: View>: View {
    let title: String
    var titleFont: Font = .system(size: 13, weight: .medium)
    var titleColor: Color = .primary
    @Binding var isExpanded: Bool
    @ViewBuilder let content: () -> Content
    @State private var isHovering = false

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button {
                withAnimation(.easeInOut(duration: 0.18)) {
                    isExpanded.toggle()
                }
            } label: {
                HStack(spacing: 8) {
                    Image(systemName: "chevron.right")
                        .font(.system(size: 11, weight: .semibold))
                        .foregroundStyle(.secondary)
                        .rotationEffect(.degrees(isExpanded ? 90 : 0))
                        .frame(width: 12)
                    Text(title)
                        .font(titleFont)
                        .foregroundStyle(titleColor)
                    Spacer()
                }
                .padding(.horizontal, 16)
                .padding(.vertical, 12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(isHovering ? Color.primary.opacity(0.045) : Color.clear)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .onHover { hovering in
                isHovering = hovering
            }

            if isExpanded {
                content()
            }
        }
    }
}

private struct TahoeSearchField: View {
    let placeholder: String
    @Binding var text: String

    var body: some View {
        HStack(spacing: 7) {
            Image(systemName: "magnifyingglass")
                .font(.system(size: 13))
                .foregroundStyle(.tertiary)
            TextField(placeholder, text: $text)
                .textFieldStyle(.plain)
                .font(.system(size: 13))
            if !text.isEmpty {
                Button {
                    text = ""
                } label: {
                    Image(systemName: "xmark.circle.fill")
                        .font(.system(size: 13))
                        .foregroundStyle(.tertiary)
                }
                .buttonStyle(.plain)
            }
        }
        .padding(.horizontal, 12)
        .frame(height: 32)
        .modifier(TahoeGlassPillSurface(cornerRadius: 999))
    }
}

private struct SettingsRowWithHoverHint<Control: View>: View {
    let title: String
    let subtitle: String?
    let hint: String?
    let control: Control

    @State private var isHoveringRow = false
    @State private var isHoveringIcon = false
    @State private var isHoveringPopover = false
    @State private var showPopover = false
    @State private var hoverTask: Task<Void, Never>?

    private func scheduleCloseCheck() {
        hoverTask?.cancel()
        hoverTask = Task {
            try? await Task.sleep(nanoseconds: 200_000_000)
            guard !Task.isCancelled else { return }
            await MainActor.run {
                if !isHoveringIcon && !isHoveringPopover {
                    showPopover = false
                }
            }
        }
    }

    var body: some View {
        HStack(alignment: .center, spacing: 14) {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 5) {
                    Text(title)
                        .font(.system(size: 13))
                    if let hint, !hint.isEmpty {
                        Button {
                            hoverTask?.cancel()
                            showPopover.toggle()
                        } label: {
                            Image(systemName: "info.circle")
                                .font(.system(size: 12))
                                .foregroundStyle(isHoveringIcon || showPopover ? Color.accentColor : Color.secondary.opacity(0.65))
                                .frame(width: 16, height: 16)
                                .contentShape(Circle())
                        }
                        .buttonStyle(.plain)
                        .opacity(isHoveringRow || showPopover ? 1 : 0)
                        .animation(.easeOut(duration: 0.15), value: isHoveringRow || showPopover)
                        .onHover { hovering in
                            isHoveringIcon = hovering
                            if hovering {
                                hoverTask?.cancel()
                                hoverTask = Task {
                                    try? await Task.sleep(nanoseconds: 130_000_000)
                                    guard !Task.isCancelled else { return }
                                    await MainActor.run {
                                        if isHoveringIcon {
                                            showPopover = true
                                        }
                                    }
                                }
                            } else {
                                scheduleCloseCheck()
                            }
                        }
                        .popover(isPresented: $showPopover, arrowEdge: .top) {
                            VStack(alignment: .leading, spacing: 6) {
                                Text(title)
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(.primary)
                                Text(hint)
                                    .font(.system(size: 12))
                                    .foregroundStyle(.secondary)
                                    .lineSpacing(2.5)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .padding(12)
                            .frame(width: 270, alignment: .leading)
                            .onHover { hovering in
                                isHoveringPopover = hovering
                                if hovering {
                                    hoverTask?.cancel()
                                } else {
                                    scheduleCloseCheck()
                                }
                            }
                        }
                    }
                }
                if let subtitle, !subtitle.isEmpty {
                    Text(subtitle)
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                        .fixedSize(horizontal: false, vertical: true)
                }
            }
            Spacer(minLength: 12)
            if let hint, !hint.isEmpty {
                control.help(hint)
            } else {
                control
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 11.5)
        .contentShape(Rectangle())
        .onHover { hovering in
            isHoveringRow = hovering
            if !hovering {
                scheduleCloseCheck()
            }
        }
        .onDisappear {
            hoverTask?.cancel()
            isHoveringRow = false
            isHoveringIcon = false
            isHoveringPopover = false
            showPopover = false
        }
    }
}

/// Fixed equal-width Apple Tahoe segmented control that never resizes segments when switching selection.
struct TahoeSegmentedControl<Value: Hashable>: View {
    @Environment(\.colorScheme) private var colorScheme
    @Binding var selection: Value
    let options: [(Value, String)]
    var height: CGFloat = 30
    var fontSize: CGFloat = 12.5

    @Namespace private var pillNS
    @State private var hoveredValue: Value?

    var body: some View {
        HStack(spacing: 2) {
            ForEach(Array(options.enumerated()), id: \.offset) { _, opt in
                let isSelected = selection == opt.0
                let isHovered = hoveredValue == opt.0 && !isSelected
                Button {
                    guard selection != opt.0 else { return }
                    withAnimation(.spring(response: 0.24, dampingFraction: 0.86)) {
                        selection = opt.0
                    }
                } label: {
                    Text(opt.1)
                        .font(.system(size: fontSize, weight: .medium))
                        .foregroundStyle(isSelected ? Color.primary : Color.secondary)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, maxHeight: .infinity)
                        .background {
                            if isSelected {
                                RoundedRectangle(cornerRadius: 7.5, style: .continuous)
                                    .fill(
                                        colorScheme == .dark
                                            ? Color.white.opacity(0.18)
                                            : Color.white
                                    )
                                    .overlay(
                                        RoundedRectangle(cornerRadius: 7.5, style: .continuous)
                                            .strokeBorder(
                                                colorScheme == .dark
                                                    ? Color.white.opacity(0.16)
                                                    : Color.black.opacity(0.06),
                                                lineWidth: 0.6
                                            )
                                    )
                                    .shadow(
                                        color: Color.black.opacity(colorScheme == .dark ? 0.28 : 0.08),
                                        radius: 3, x: 0, y: 1
                                    )
                                    .matchedGeometryEffect(id: "tahoe-seg-pill", in: pillNS)
                            } else if isHovered {
                                RoundedRectangle(cornerRadius: 7.5, style: .continuous)
                                    .fill(Color.primary.opacity(colorScheme == .dark ? 0.07 : 0.045))
                            }
                        }
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .onHover { hovering in
                    hoveredValue = hovering ? opt.0 : (hoveredValue == opt.0 ? nil : hoveredValue)
                }
            }
        }
        .padding(2.5)
        .frame(height: height)
        .background(
            RoundedRectangle(cornerRadius: 9.5, style: .continuous)
                .fill(Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.065))
                .overlay(
                    RoundedRectangle(cornerRadius: 9.5, style: .continuous)
                        .strokeBorder(Color.primary.opacity(colorScheme == .dark ? 0.10 : 0.05), lineWidth: 0.6)
                )
        )
    }
}

/// Native macOS 13+ wrapping horizontal flow layout for multi-select tag pills.
private struct TagFlowLayout: Layout {
    var spacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0
        var usedWidth: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > 0 && x + size.width > maxWidth {
                y += rowHeight + spacing
                x = 0
                rowHeight = 0
            }
            x += size.width + spacing
            usedWidth = max(usedWidth, min(x - spacing, maxWidth))
            rowHeight = max(rowHeight, size.height)
        }
        return CGSize(width: proposal.width ?? usedWidth, height: y + rowHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        var y = bounds.minY
        var rowHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > bounds.minX && x + size.width > bounds.maxX {
                y += rowHeight + spacing
                x = bounds.minX
                rowHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + spacing
            rowHeight = max(rowHeight, size.height)
        }
    }
}
