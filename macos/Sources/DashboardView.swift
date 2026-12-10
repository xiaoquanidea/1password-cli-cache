import AppKit
import Charts
import SwiftUI

enum DashboardTab: String, CaseIterable, Identifiable {
    case overview = "概览"
    case activity = "调用记录"
    case preauth = "提前授权"
    case cache = "已缓存"
    case settings = "设置"

    var id: String { rawValue }

    var icon: String {
        switch self {
        case .overview: return "chart.bar"
        case .activity: return "clock"
        case .preauth: return "touchid"
        case .cache: return "memorychip"
        case .settings: return "gearshape"
        }
    }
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
    @State private var selectedChartHour: String? = nil
    @State private var hoveredChartHour: String? = nil
    @State private var inspectedEvent: ActivityEvent? = nil
    @State private var inspectedCacheItem: InspectedCacheItem? = nil

    // Optional narrowing inside Pre-auth page (collapsed by default)
    @State private var showScopeFilters: Bool = false
    @State private var preauthVaultFilter: String = ""
    @State private var preauthTagsFilter: String = ""

    // Advanced parameters disclosure in Settings (collapsed by default)
    @State private var showAdvancedSettings: Bool = false
    @State private var customTTLInput: String = ""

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
                    .frame(width: 200)
                    .padding(.leading, 12)
                    .padding(.top, 34)
                    .padding(.bottom, 12)

                VStack(spacing: 0) {
                    floatingTopBar
                        .padding(.top, 14)
                        .padding(.bottom, 12)
                        .padding(.trailing, 18)

                    noticeStack

                    Group {
                        switch selectedTab {
                        case .overview:
                            overviewPage
                        case .activity:
                            activityPage
                        case .preauth:
                            preauthPage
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
                Button("") { selectedTab = .preauth }.keyboardShortcut("3", modifiers: .command)
                Button("") { selectedTab = .cache }.keyboardShortcut("4", modifiers: .command)
                Button("") { selectedTab = .settings }.keyboardShortcut("5", modifiers: .command)
            }
            .opacity(0)
            .allowsHitTesting(false)
        }
        .sheet(item: $inspectedEvent) { ev in
            eventDetailSheet(ev)
                .preferredColorScheme(service.appearanceMode.preferredColorScheme)
        }
        .sheet(item: $inspectedCacheItem) { item in
            cacheItemDetailSheet(item)
                .preferredColorScheme(service.appearanceMode.preferredColorScheme)
        }
        .preferredColorScheme(service.appearanceMode.preferredColorScheme)
        .onAppear {
            onTitleChange?(selectedTab.rawValue)
        }
        .onChange(of: selectedTab) { newTab in
            if newTab != .activity {
                activityHourFilter = nil
            }
            if newTab != .overview {
                hoveredChartHour = nil
                selectedChartHour = nil
            }
            if newTab != .cache && cacheSearchFromJump {
                cacheSearch = ""
                cacheSearchFromJump = false
            }
            onTitleChange?(newTab.rawValue)
            Task { await service.refresh() }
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

    // MARK: - Floating Liquid Glass Sidebar Island (Scheme A)

    private var floatingGlassSidebar: some View {
        VStack(alignment: .leading, spacing: 0) {
            sidebarNavItems
                .padding(.horizontal, 10)
                .padding(.top, 10)

            Spacer()

            Divider()
                .opacity(colorScheme == .dark ? 0.25 : 0.3)
                .padding(.horizontal, 12)

            HStack(spacing: 6) {
                LiveStatusDot(color: statusColor, size: 7)
                Text(statusShortText)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                if let opVer = service.status?.realOpVersion, !opVer.isEmpty {
                    Text("op \(opVer)")
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(.tertiary)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
        }
        .frame(maxHeight: .infinity)
        .modifier(TahoeFloatingGlassContainer(cornerRadius: 18))
    }

    @ViewBuilder
    private var sidebarNavItems: some View {
        #if compiler(>=6.2)
        if #available(macOS 26.0, *) {
            GlassEffectContainer(spacing: 4) {
                VStack(spacing: 3) {
                    ForEach(DashboardTab.allCases) { tab in
                        sidebarRowButton(tab)
                    }
                }
            }
        } else {
            VStack(spacing: 3) {
                ForEach(DashboardTab.allCases) { tab in
                    sidebarRowButton(tab)
                }
            }
        }
        #else
        VStack(spacing: 3) {
            ForEach(DashboardTab.allCases) { tab in
                sidebarRowButton(tab)
            }
        }
        #endif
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

                Text(tab.rawValue)
                    .font(.system(size: 13, weight: isSelected ? .semibold : .medium))
                    .foregroundStyle(isSelected ? .primary : .secondary)

                Spacer()

                if tab == .cache, service.totalCachedCount > 0 {
                    Text("\(service.totalCachedCount)")
                        .font(.system(size: 11, weight: .medium))
                        .monospacedDigit()
                        .foregroundStyle(.secondary)
                } else if tab == .preauth, service.status?.snapshot?.active == true {
                    LiveStatusDot(color: .green, size: 6.5)
                }
            }
            .padding(.horizontal, 11)
            .padding(.vertical, 8.5)
            .frame(maxWidth: .infinity, alignment: .leading)
            .contentShape(RoundedRectangle(cornerRadius: 11, style: .continuous))
            .modifier(SidebarSelectionGlassModifier(isSelected: isSelected, namespace: sidebarGlassNS))
        }
        .buttonStyle(.plain)
    }

    // MARK: - Floating Liquid Glass Top Toolbar

    private var floatingTopBar: some View {
        HStack(alignment: .center, spacing: 12) {
            VStack(alignment: .leading, spacing: 2) {
                Text(selectedTab.rawValue)
                    .font(.system(size: 18, weight: .semibold))
                Text(currentNavigationSubtitle)
                    .font(.system(size: 11.5))
                    .foregroundStyle(.secondary)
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
                        Button {
                            Task { await service.runPreauthWithSavedDefaults() }
                        } label: {
                            if service.isPreauthRunning {
                                HStack(spacing: 5) {
                                    ProgressView().controlSize(.small)
                                    Text("授权中…")
                                }
                            } else {
                                Label("一键提前授权", systemImage: "touchid")
                                    .font(.system(size: 12.5, weight: .semibold))
                            }
                        }
                        .buttonStyle(.glassProminent)
                        .controlSize(.large)
                        .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
                        .help("按 1 次指纹载入常用密码（已生效时自动仅同步新增/改动条目并续期；当前默认：\(service.preauthQuickLabel)）")

                        ToolbarGlassIconButton(
                            systemName: "trash",
                            helpText: "立即清空内存中全部已缓存密码",
                            isDisabled: service.isBusy || service.totalCachedCount == 0
                        ) {
                            Task { await service.clearCache() }
                        }
                        .padding(3)
                        .glassEffect(.regular, in: .circle)
                    } else if selectedTab == .cache {
                        Button {
                            Task { await service.clearCache() }
                        } label: {
                            Label("清空全部", systemImage: "trash")
                                .font(.system(size: 12.5, weight: .medium))
                        }
                        .buttonStyle(.glass)
                        .controlSize(.large)
                        .disabled(service.isBusy || service.totalCachedCount == 0)
                        .help("立即清空内存中全部已缓存密码")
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
                    Label(service.isPreauthRunning ? "授权中…" : "一键提前授权", systemImage: "touchid")
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.large)
                .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
            }
            if selectedTab == .overview || selectedTab == .cache {
                Button {
                    Task { await service.clearCache() }
                } label: {
                    if selectedTab == .cache {
                        Label("清空全部", systemImage: "trash")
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
                return "后台缓存服务运行中 · 已运行 \(formatDuration(st.uptimeSeconds))"
            }
            return service.config.enabled ? "待机中 · 调用 op 时自动启动" : "缓存已暂停"
        case .activity:
            let count = service.status?.recentEvents.count ?? 0
            return count > 0 ? "最近 \(count) 条 · 只记谁查了哪条，绝不记密码内容" : "只记谁查了哪条，绝不记密码内容"
        case .preauth:
            if let snap = service.status?.snapshot, snap.active {
                return "生效中 · 已缓存 \(snap.itemCount) 条 · 剩余 \(formatShortDuration(snap.remainingSeconds))"
            }
            return "先按 1 次指纹，后续脚本或 AI 读取密码免弹窗"
        case .cache:
            let count = service.totalCachedCount
            if count > 0 {
                return "已缓存 \(count) 条 · 占用内存 \(formatBytes(Int(service.status?.totalBytes ?? 0)))"
            }
            return "当前内存中没有缓存密码"
        case .settings:
            let opVer = service.status?.realOpVersion ?? ""
            let appVer = service.status?.version ?? ""
            if !opVer.isEmpty && !appVer.isEmpty {
                return "v\(appVer) · 1Password CLI \(opVer)"
            }
            return "缓存时长与安全保护选项"
        }
    }

    // MARK: - Top Notice Stack

    @ViewBuilder
    private var noticeStack: some View {
        let snap = service.status?.snapshot
        let isExpiring = snap?.active == true && (snap?.remainingSeconds ?? 0) > 0 && (snap?.remainingSeconds ?? 0) <= 900
        let hasNewItems = snap?.active == true && (snap?.newItemsDetected ?? 0) > 0
        let hasNotice = service.status?.preauthProgress?.running == true
            || isExpiring
            || hasNewItems
            || service.status?.opVersionChanged == true

        if hasNotice {
            VStack(spacing: 8) {
                if let prog = service.status?.preauthProgress, prog.running {
                    preauthProgressStrip(prog)
                } else if let snap, isExpiring {
                    expiringSoonStrip(snap)
                } else if let snap, hasNewItems {
                    newItemsDetectedStrip(snap)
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
                if let snap = service.status?.snapshot, snap.active {
                    snapshotActiveGlassCard(snap, showInspectButton: true)
                }

                telemetryStrip

                // 12-Hour Trend Card
                VStack(alignment: .leading, spacing: 7) {
                    let hourly = service.status?.hourly ?? []
                    let activeHour = selectedChartHour ?? hoveredChartHour
                    let activeBucket = activeHour.flatMap { h in hourly.first(where: { $0.hour == h }) }

                    HStack(alignment: .center, spacing: 10) {
                        sectionHeader("近 12 小时调用趋势")
                        if let b = activeBucket {
                            let total = b.hits + b.misses
                            let rateText = total > 0 ? "\(Int((Double(b.hits) / Double(total) * 100.0).rounded()))%" : "--"
                            HStack(spacing: 6) {
                                Text(hourRangeLabel(b.hour))
                                    .font(.system(size: 11, weight: .semibold, design: .monospaced))
                                    .foregroundStyle(.primary)
                                Text("免弹窗 \(b.hits) · 弹指纹 \(b.misses) · \(rateText)")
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
                                            Text("看明细")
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
                                    .help("取消选中时段")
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
                        Spacer()
                        HStack(spacing: 14) {
                            chartLegendItem(color: Color.accentColor, label: "免弹窗命中")
                            chartLegendItem(color: Color.primary.opacity(0.22), label: "弹了指纹")
                        }
                    }
                    .frame(height: 22)

                    translucentGlassCard(padding: 15) {
                        if hourly.allSatisfy({ $0.hits == 0 && $0.misses == 0 }) {
                            VStack(spacing: 6) {
                                Image(systemName: "chart.bar")
                                    .font(.system(size: 20, weight: .light))
                                    .foregroundStyle(.tertiary)
                                Text("近 12 小时暂无调用记录")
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
                }

                // Recent Activity List
                VStack(alignment: .leading, spacing: 7) {
                    HStack(alignment: .firstTextBaseline) {
                        sectionHeader("最近调用")
                        Spacer()
                        Button {
                            withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                selectedTab = .activity
                            }
                        } label: {
                            HStack(spacing: 3) {
                                Text("查看全部")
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
                            Text("暂无近期调用记录")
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

    private var telemetryStrip: some View {
        HStack(spacing: 12) {
            metricTile(
                label: "今日免弹窗",
                icon: "checkmark.shield",
                value: "\(service.status?.todayHits ?? 0)",
                unit: "次",
                detail: "累计免指纹 \(service.status?.hits ?? 0) 次"
            )
            metricTile(
                label: "免弹窗比例",
                icon: "chart.pie",
                value: todayHitRateNumber,
                unit: todayHitRateHasData ? "%" : nil,
                detail: "今日弹指纹 \(service.status?.todayMisses ?? 0) 次"
            )
            metricTile(
                label: "已缓存凭据",
                icon: "memorychip",
                value: "\(service.totalCachedCount)",
                unit: "条",
                detail: "\(formatBytes(Int(service.status?.totalBytes ?? 0))) · 仅存内存"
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
        let isProtected = lockPolicyIsProtected
        let dotColor: Color = {
            if service.status?.snapshot?.active == true && service.status?.snapshot?.keepOnLock == true {
                return .accentColor
            }
            return isProtected ? .green : .secondary.opacity(0.5)
        }()

        return VStack(alignment: .leading, spacing: 0) {
            HStack(alignment: .center) {
                Text("锁屏保护")
                    .font(.system(size: 11.5, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                Image(systemName: isProtected ? "lock.shield" : "lock.open")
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
                        ("all", "全部"),
                        ("miss", "弹指纹"),
                        ("hit", "免弹窗"),
                        ("clear", "清空记录"),
                    ]
                )
                .frame(width: 304)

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
                        .help("清除时段筛选")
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

                TahoeSearchField(placeholder: "搜索调用方或条目名称", text: $activitySearch)
                    .frame(width: 256)
            }
            .frame(height: 32)

            let filtered = filteredEvents
            if filtered.isEmpty {
                emptyStateView(
                    icon: "clock",
                    title: "暂无调用记录",
                    subtitle: {
                        if let hour = activityHourFilter {
                            return "\(hourRangeLabel(hour)) 时段没有匹配的调用记录"
                        }
                        return activitySearch.isEmpty ? "脚本或 AI 工具调用 op 后会显示在这里" : "没有找到包含「\(activitySearch)」的记录"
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
            case "hit": if ev.outcome != "hit" { return false }
            case "clear": if ev.outcome != "clear" && ev.outcome != "delete" && ev.outcome != "keep" { return false }
            default: break
            }
            if q.isEmpty { return true }
            return ev.caller.lowercased().contains(q)
                || ev.command.lowercased().contains(q)
                || friendlyCommandName(ev.command).lowercased().contains(q)
                || ev.targetHint.lowercased().contains(q)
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
                .frame(width: 76, alignment: .leading)

                Text(ev.caller)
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
                    Text(ev.targetHint)
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.primary)
                        .lineLimit(1)
                        .truncationMode(.middle)
                        .help(ev.targetHint)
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
                    Text("调用详情 · \(outcomeText)")
                        .font(.system(size: 15.5, weight: .semibold))
                    Text(outcomeDetailDescription(ev.outcome))
                        .font(.system(size: 12))
                        .foregroundStyle(.secondary)
                }
                Spacer()
            }

            VStack(spacing: 0) {
                sheetKeyValueRow(label: "完整时间", value: fullTimestamp(ev.timestamp), monospaced: true)
                insetDivider
                sheetKeyValueRow(label: "调用来源", value: ev.caller)
                insetDivider
                sheetKeyValueRow(label: "原始命令", value: ev.command, monospaced: true)
                if !ev.targetHint.isEmpty {
                    insetDivider
                    sheetKeyValueRow(label: "目标对象", value: ev.targetHint)
                }
                if ev.sizeBytes > 0 {
                    insetDivider
                    sheetKeyValueRow(label: "数据体积", value: "\(formatBytes(ev.sizeBytes))（\(ev.sizeBytes) 字节）", monospaced: true)
                }
                insetDivider
                sheetKeyValueRow(label: "记录编号", value: ev.id, monospaced: true)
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
                        "时间：\(fullTimestamp(ev.timestamp))",
                        "结果：\(outcomeText)",
                        "来源：\(ev.caller)",
                        "命令：\(ev.command)",
                        ev.targetHint.isEmpty ? nil : "目标：\(ev.targetHint)",
                        ev.sizeBytes > 0 ? "体积：\(formatBytes(ev.sizeBytes))" : nil
                    ].compactMap { $0 }.joined(separator: "\n")
                    copyToPasteboard(summary, feedback: "已复制调用详情")
                } label: {
                    Label("复制详情", systemImage: "doc.on.doc")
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
                        Label("在「已缓存」中查看", systemImage: "magnifyingglass")
                            .font(.system(size: 13, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)
                }

                Spacer()

                Button {
                    inspectedEvent = nil
                } label: {
                    Text("关闭")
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

    // MARK: - Page 3: Pre-Authorization

    private var preauthPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                heroGlassCard {
                    VStack(alignment: .leading, spacing: 14) {
                        HStack(alignment: .center, spacing: 16) {
                            VStack(alignment: .leading, spacing: 4) {
                                HStack(spacing: 8) {
                                    if service.status?.snapshot?.active == true {
                                        LiveStatusDot(color: .green, size: 8)
                                        Text("提前授权生效中")
                                            .font(.system(size: 15.5, weight: .semibold))
                                    } else {
                                        Text("先按 1 次指纹，后续免弹窗")
                                            .font(.system(size: 15.5, weight: .semibold))
                                    }
                                }
                                Text("一次性将选定范围的密码加密缓存在内存中，有效期内脚本或 AI 读取时不再反复弹出指纹。")
                                    .font(.system(size: 12))
                                    .foregroundStyle(.secondary)
                                    .fixedSize(horizontal: false, vertical: true)
                            }
                            .frame(maxWidth: .infinity, alignment: .leading)

                            HStack(spacing: 8) {
                                if service.status?.snapshot?.active == true {
                                    Button("立即清空") {
                                        Task { await service.clearCache() }
                                    }
                                    .modifier(TahoeRegularButtonModifier())
                                    .controlSize(.large)
                                    .disabled(service.isBusy)
                                }

                                Button {
                                    Task {
                                        await service.runPreauthWithSavedDefaults(
                                            vault: preauthVaultFilter,
                                            tags: preauthTagsFilter
                                        )
                                    }
                                } label: {
                                    if service.isPreauthRunning {
                                        HStack(spacing: 6) {
                                            ProgressView().controlSize(.small)
                                            Text("授权中…")
                                        }
                                    } else {
                                        Text("一键提前授权")
                                    }
                                }
                                .modifier(TahoeProminentButtonModifier())
                                .controlSize(.large)
                                .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
                                .help("按 1 次指纹将选定范围载入加密内存；若已生效，内部自动仅同步新增/改动条目并重置有效期")
                            }
                            .fixedSize(horizontal: true, vertical: false)
                        }

                        if let snap = service.status?.snapshot, snap.active {
                            Divider().opacity(0.3)

                            VStack(alignment: .leading, spacing: 8) {
                                HStack {
                                    Text("\(snap.itemCount) 条 · \(snap.scopeLabel)")
                                        .font(.system(size: 12, weight: .medium))
                                        .monospacedDigit()
                                    if snap.keepOnLock {
                                        quietTag("锁屏后继续生效")
                                    }
                                    Spacer()
                                    Text("剩余 \(formatShortDuration(snap.remainingSeconds))")
                                        .font(.system(size: 12))
                                        .monospacedDigit()
                                        .foregroundStyle(.secondary)
                                    Button("查看已缓存条目") {
                                        withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                            selectedTab = .cache
                                        }
                                    }
                                    .buttonStyle(.link)
                                    .font(.system(size: 12))
                                }
                                let total = max(Double(snap.ttlSeconds), 1.0)
                                let ratio = min(max(Double(snap.remainingSeconds) / total, 0.0), 1.0)
                                luminousProgressBar(ratio: ratio, tint: snap.remainingSeconds <= 900 ? .orange : .accentColor)
                            }
                        }
                    }
                }

                VStack(alignment: .leading, spacing: 7) {
                    sectionHeader("授权选项")

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: "授权范围",
                                subtitle: preauthScopeDescription(service.config.preauthScope),
                                hint: "决定点「一键提前授权」时批量载入哪些类型的条目：\n• 常用工作：登录、API 密钥、数据库、服务器、SSH Key、密码等\n• 仅开发运维：只载入 API、数据库、服务器、SSH Key\n• 全部非金融：除银行卡、信用卡、证件外的全部条目\n\n银行卡、证件和动态验证码（OTP）永远不会进入缓存。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.preauthScope },
                                        set: { newScope in
                                            Task { await service.updateConfig(preauthScope: newScope) }
                                        }
                                    ),
                                    options: [
                                        ("work", "常用工作"),
                                        ("dev", "仅开发运维"),
                                        ("all", "全部非金融"),
                                    ]
                                )
                                .frame(width: 288)
                            }

                            insetDivider

                            settingsRow(
                                title: "提前授权有效时长",
                                subtitle: service.config.preauthTTLSeconds >= 86400
                                    ? "适合个人受控机器跨夜/多天长时任务，不用时可随时点「立即清空」"
                                    : "点「一键提前授权」后，这整批密码一共能用多久，到期自动销毁",
                                hint: "只管「一键提前授权」载入的那整批密码与 SSH 密钥（最长支持 7 天）。\n\n• 日常办公推荐 8 小时；跨夜或多天挂机跑 AI / 构建任务可选 24 小时、3 天或 7 天。\n• 快到期前 15 分钟会发系统通知，再点一下授权会自动增量续期，约 1 秒完成。\n\n它和设置页里的「临时单条保留时长」分开计算、互不影响。"
                            ) {
                                Picker("", selection: Binding(
                                    get: { service.config.preauthTTLSeconds },
                                    set: { secs in
                                        Task { await service.updateConfig(preauthTTL: "\(secs)") }
                                    }
                                )) {
                                    Text("4 小时").tag(Int64(14400))
                                    Text("8 小时（推荐）").tag(Int64(28800))
                                    Text("12 小时").tag(Int64(43200))
                                    Text("24 小时（跨夜）").tag(Int64(86400))
                                    Text("3 天（长时任务）").tag(Int64(259200))
                                    Text("7 天（持续挂机）").tag(Int64(604800))
                                    if ![Int64(14400), 28800, 43200, 86400, 259200, 604800].contains(service.config.preauthTTLSeconds) {
                                        Text("自定义（\(formatShortDuration(service.config.preauthTTLSeconds))）")
                                            .tag(service.config.preauthTTLSeconds)
                                    }
                                }
                                .labelsHidden()
                                .pickerStyle(.menu)
                                .frame(width: 168)
                            }

                            insetDivider

                            settingsRow(
                                title: "锁屏后仍允许后台脚本读取",
                                subtitle: "离开电脑让 AI 或脚本继续运行时开启；到点会自动清空，关闭后锁屏立即清空",
                                hint: "开启后，Mac 锁屏期间这批提前授权依然有效（适合挂机跑长任务），到点会自动销毁；但平时零散查出来的临时单条缓存，锁屏时依然会立刻清空。\n\n关闭后，锁屏会连同这批提前授权一起立刻清空。"
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.preauthKeepOnLock },
                                    set: { keep in
                                        Task { await service.updateConfig(preauthKeepOnLock: keep) }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            insetDivider

                            FullRowDisclosure(
                                title: "仅授权指定保险库或标签（可选）",
                                titleFont: .system(size: 12.5, weight: .regular),
                                titleColor: .secondary,
                                isExpanded: $showScopeFilters
                            ) {
                                HStack(spacing: 12) {
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text("保险库名称")
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(.secondary)
                                        TextField("留空表示全部保险库", text: $preauthVaultFilter)
                                            .textFieldStyle(.roundedBorder)
                                            .controlSize(.large)
                                            .font(.system(size: 13))
                                    }
                                    VStack(alignment: .leading, spacing: 4) {
                                        Text("标签（英文逗号分隔）")
                                            .font(.system(size: 11.5))
                                            .foregroundStyle(.secondary)
                                        TextField("例如 dev,ops", text: $preauthTagsFilter)
                                            .textFieldStyle(.roundedBorder)
                                            .controlSize(.large)
                                            .font(.system(size: 13))
                                    }
                                }
                                .padding(.horizontal, 16)
                                .padding(.bottom, 14)
                                .padding(.top, 2)
                            }
                        }
                    }

                    Text("所有密码均在内存中加密保存，绝不写入硬盘；银行卡、证件和动态验证码不会缓存，始终需要你亲自按指纹。")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.tertiary)
                        .padding(.horizontal, 4)
                        .padding(.top, 2)
                }
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 18)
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

        return VStack(alignment: .leading, spacing: 12) {
            if service.totalCachedCount > 0 {
                HStack(spacing: 12) {
                    TahoeSearchField(placeholder: "搜索条目标题、保险库或类型", text: $cacheSearch)
                        .frame(width: 256)
                    Spacer()
                    if let snap, snap.active {
                        Text("提前授权剩余 \(formatShortDuration(snap.remainingSeconds)) · 占用 \(formatBytes(Int(service.status?.totalBytes ?? 0)))")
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
                        Text("当前没有缓存密码")
                            .font(.system(size: 14, weight: .medium))
                            .foregroundStyle(.secondary)
                        Text("点下方按钮按 1 次指纹载入常用密码，或平时调用 op 时自动缓存")
                            .font(.system(size: 12))
                            .foregroundStyle(.tertiary)
                            .multilineTextAlignment(.center)
                    }
                    Button {
                        Task { await service.runPreauthWithSavedDefaults() }
                    } label: {
                        Label(service.isPreauthRunning ? "授权中…" : "一键提前授权", systemImage: "touchid")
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
                    title: "无匹配条目",
                    subtitle: "没有找到包含「\(cacheSearch)」的条目"
                )
            } else {
                ScrollView {
                    VStack(alignment: .leading, spacing: 16) {
                        if !filteredOnDemand.isEmpty {
                            VStack(alignment: .leading, spacing: 7) {
                                sectionHeader("单条读取缓存（\(filteredOnDemand.count)）")

                                translucentGlassList {
                                    LazyVStack(spacing: 0) {
                                        ForEach(Array(filteredOnDemand.enumerated()), id: \.element.id) { idx, item in
                                            onDemandRow(item)
                                            if idx < filteredOnDemand.count - 1 {
                                                insetDivider
                                            }
                                        }
                                    }
                                }
                            }
                        }

                        if let snap, snap.active {
                            VStack(alignment: .leading, spacing: 7) {
                                HStack(spacing: 8) {
                                    sectionHeader("提前授权缓存（\(filteredSnap.count) / \(snap.itemCount)）")
                                    if snap.keepOnLock {
                                        quietTag("锁屏后继续生效")
                                    }
                                }

                                translucentGlassList {
                                    if filteredSnap.isEmpty {
                                        Text("没有找到包含「\(cacheSearch)」的条目")
                                            .font(.system(size: 12.5))
                                            .foregroundStyle(.secondary)
                                            .frame(maxWidth: .infinity)
                                            .padding(.vertical, 20)
                                    } else {
                                        LazyVStack(spacing: 0) {
                                            ForEach(Array(filteredSnap.enumerated()), id: \.element.id) { idx, item in
                                                snapshotItemRow(item)
                                                if idx < filteredSnap.count - 1 {
                                                    insetDivider
                                                }
                                            }
                                        }
                                    }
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
                    Text("移出").padding(.horizontal, 6)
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
                    Text("移出").padding(.horizontal, 6)
                }
                .modifier(TahoeRegularButtonModifier())
                .controlSize(.regular)
                .help("移出后，下次访问该条目将重新触发指纹验证")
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
                        Text("按需缓存条目 · 仅存内存，不落盘")
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                    }
                    Spacer()
                }

                VStack(spacing: 0) {
                    sheetKeyValueRow(label: "缓存命令", value: entry.summary, monospaced: true)
                    if !entry.targetHint.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: "目标对象", value: entry.targetHint)
                    }
                    if !entry.createdAt.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: "缓存时间", value: fullTimestamp(entry.createdAt), monospaced: true)
                    }
                    if !entry.expiresAt.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: "过期时间", value: "\(fullTimestamp(entry.expiresAt))（剩余 \(formatDuration(entry.remainingSeconds))）", monospaced: true)
                    }
                    insetDivider
                    sheetKeyValueRow(label: "内存占用", value: "\(formatBytes(entry.sizeBytes)) · AES-256-GCM 加密", monospaced: true)
                    insetDivider
                    sheetKeyValueRow(label: "缓存编号", value: entry.id, monospaced: true)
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
                        Text("移出缓存")
                            .font(.system(size: 13, weight: .medium))
                            .padding(.horizontal, 4)
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Spacer()

                    Button {
                        inspectedCacheItem = nil
                    } label: {
                        Text("关闭")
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
                    sheetKeyValueRow(label: "条目名称", value: snapItem.title)
                    insetDivider
                    sheetKeyValueRow(label: "条目类型", value: "\(friendlyCategoryName(snapItem.category))（\(snapItem.category)）")
                    if !snapItem.vaultName.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: "所属保险库", value: snapItem.vaultName)
                    }
                    if !snapItem.tags.isEmpty {
                        insetDivider
                        sheetKeyValueRow(label: "标签", value: snapItem.tags.joined(separator: "、"))
                    }
                    insetDivider
                    sheetKeyValueRow(label: "条目 ID", value: snapItem.id, monospaced: true)
                    insetDivider
                    sheetKeyValueRow(
                        label: "存储方式",
                        value: snapItem.category.uppercased() == "SSH_KEY"
                            ? "AES-256-GCM 内存加密（同时支持本地 SSH Agent 免弹窗签名）"
                            : "AES-256-GCM 纯内存加密缓存，不落盘，到期自动销毁"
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
                        copyToPasteboard(refPrefix, feedback: "已复制 op:// 引用前缀")
                    } label: {
                        Label("复制引用前缀", systemImage: "doc.on.doc")
                            .font(.system(size: 13, weight: .medium))
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Button(role: .destructive) {
                        inspectedCacheItem = nil
                        Task { await service.deleteSnapshotItem(id: snapItem.id, title: snapItem.title) }
                    } label: {
                        Text("移出缓存")
                            .font(.system(size: 13, weight: .medium))
                            .padding(.horizontal, 4)
                    }
                    .modifier(TahoeRegularButtonModifier())
                    .controlSize(.large)

                    Spacer()

                    Button {
                        inspectedCacheItem = nil
                    } label: {
                        Text("关闭")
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
                .frame(width: 72, alignment: .leading)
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
                    sectionHeader("通用")

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: "开启密码缓存",
                                subtitle: "关闭后会立即清空已缓存密码，之后每次调用都需要重新验证指纹",
                                hint: "全局总开关。\n• 开启：优先从纯内存加密缓存返回密码，避免反复弹 Touch ID。\n• 关闭：立即擦除内存中全部缓存并轮换密钥，所有 op 命令直接透传官方 1Password。"
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.enabled },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                enabled: newVal,
                                                notice: newVal ? "已开启密码缓存" : "已暂停缓存并清空内存"
                                            )
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            insetDivider

                            settingsRow(
                                title: "外观主题",
                                subtitle: "切换浅色、深色或自动跟随 macOS 系统外观",
                                hint: "主窗口、菜单栏小窗与详情弹窗会同步生效，选择保存在本机偏好设置中。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.appearanceMode },
                                        set: { mode in
                                            service.setAppearanceMode(mode)
                                        }
                                    ),
                                    options: [
                                        (AppAppearanceMode.system, "跟随系统"),
                                        (AppAppearanceMode.light, "浅色"),
                                        (AppAppearanceMode.dark, "深色"),
                                    ]
                                )
                                .frame(width: 240)
                            }

                            insetDivider

                            settingsRow(
                                title: "开机自动启动",
                                subtitle: "登录 macOS 时自动在菜单栏静默运行",
                                hint: "开启后，每次开机登录 macOS 时会自动在顶部菜单栏静默驻留（不会弹出主窗口），确保锁屏自动清空和 SSH 代理随时就绪。"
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
                                title: "后台缓存服务",
                                subtitle: service.status?.running == true
                                    ? "运行中 · v\(service.status?.daemonVersion ?? "")"
                                    : "待机中（调用 op 时自动启动）",
                                hint: "管理纯内存 AES-256-GCM 加密守护进程。\n• 重启：重新加载配置并清空旧内存缓存。\n• 停止：立刻销毁内存中的全部密钥，并自动恢复 1Password 默认 SSH 配置。"
                            ) {
                                HStack(spacing: 8) {
                                    if service.status?.running == true {
                                        Button { Task { await service.restartDaemon() } } label: {
                                            Text("重启").padding(.horizontal, 6)
                                        }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                        Button(role: .destructive) { Task { await service.stopDaemon() } } label: {
                                            Text("停止").padding(.horizontal, 6)
                                        }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                        .disabled(service.isBusy)
                                    } else {
                                        Button { Task { await service.startDaemon() } } label: {
                                            Text("启动").padding(.horizontal, 6)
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
                    sectionHeader("缓存与安全")

                    translucentGlassList {
                        VStack(spacing: 0) {
                            settingsRow(
                                title: "临时单条保留时长",
                                subtitle: "没点提前授权时，平时脚本临时查到某一条后顺手记住 \(formatShortDuration(service.config.ttlSeconds))",
                                hint: "管「没点一键提前授权」（或查到不在提前授权范围内条目）时的按需缓存。\n\n例如脚本临时读了一条密码并按了 1 次指纹，接下来在设定时长内再次读取这一条不再弹窗。\n\n它和「提前授权有效时长」分开计算，互不覆盖。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.ttlSeconds },
                                        set: { secs in
                                            let label = Self.ttlPresetLabel(for: secs)
                                            Task { await service.updateConfig(ttl: label, notice: "保留时长已设为 \(label)") }
                                        }
                                    ),
                                    options: [
                                        (Int64(3600), "1h"),
                                        (Int64(14400), "4h"),
                                        (Int64(28800), "8h"),
                                        (Int64(43200), "12h"),
                                        (Int64(86400), "24h"),
                                    ]
                                )
                                .frame(width: 260)
                            }

                            insetDivider

                            settingsRow(
                                title: "锁屏或休眠时自动清空密码",
                                subtitle: "电脑锁屏时立即清除普通缓存；若「提前授权」开启了锁屏后继续生效，则按其倒计时清空",
                                hint: "开启后，只要 Mac 锁屏、合盖休眠、进入屏保或切换用户，1 毫秒内就会擦除普通内存缓存和加密密钥。\n\n如果你在「提前授权」里开启了挂机保留，提前授权那批仍按其倒计时过期。"
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.clearOnScreenLock },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                clearOnLock: newVal,
                                                notice: newVal ? "已开启锁屏自动清空" : "已关闭锁屏自动清空"
                                            )
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }

                            insetDivider

                            settingsRow(
                                title: "免弹窗代理 SSH / Git 密钥",
                                subtitle: sshAgentRowSubtitle,
                                hint: "开启后，在 ~/.ssh/config 原 1Password 配置上方加入一条动态条件：仅当本应用运行中时，ssh / git 才走本应用的内存缓存签名（复用提前授权里的 SSH 密钥免弹指纹）。\n\n应用未启动、退出或闪退时会自动回退到 1Password 默认代理；关闭此开关会彻底还原 ~/.ssh/config。"
                            ) {
                                Toggle("", isOn: Binding(
                                    get: { service.config.sshAgentEnabled },
                                    set: { newVal in
                                        Task {
                                            await service.updateConfig(
                                                sshAgentEnabled: newVal,
                                                notice: newVal
                                                    ? "已开启 SSH / Git 代理缓存（已自动接管 ~/.ssh/config）"
                                                    : "已关闭 SSH 代理并恢复 1Password 默认配置"
                                            )
                                        }
                                    }
                                ))
                                .labelsHidden()
                                .toggleStyle(.switch)
                            }
                        }
                    }
                }

                translucentGlassList {
                    FullRowDisclosure(
                        title: "高级参数",
                        isExpanded: $showAdvancedSettings
                    ) {
                        VStack(spacing: 0) {
                            insetDivider

                            settingsRow(
                                title: "自定义保留时长",
                                subtitle: "支持如 90m、6h 等自定义时长",
                                hint: "为「临时单条保留时长」设置上方预设之外的自定义时间（如 45m、6h，最长 24h）。"
                            ) {
                                HStack(spacing: 8) {
                                    TextField("如 6h / 90m", text: $customTTLInput)
                                        .textFieldStyle(.roundedBorder)
                                        .controlSize(.large)
                                        .font(.system(size: 13))
                                        .frame(width: 124)
                                        .disabled(service.isBusy)
                                        .onSubmit { applyCustomTTL() }
                                    Button { applyCustomTTL() } label: {
                                        Text("应用").padding(.horizontal, 6)
                                    }
                                    .modifier(TahoeRegularButtonModifier())
                                    .controlSize(.large)
                                    .disabled(service.isBusy || customTTLInput.trimmingCharacters(in: .whitespaces).isEmpty)
                                }
                            }

                            insetDivider

                            settingsRow(
                                title: "条目列表缓存时长",
                                subtitle: "列出条目或保险库（如 op item list）时的缓存时间",
                                hint: "控制 op item list、op vault list 这类目录列举命令的缓存有效期，避免自动化脚本反复查列表时触发弹窗。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.listTTLSeconds },
                                        set: { secs in
                                            let label = Self.listTTLLabel(for: secs)
                                            Task { await service.updateConfig(listTTL: label, notice: "列表缓存时长已设为 \(label)") }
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
                                title: "多任务同时验证的等待上限",
                                subtitle: "多个脚本同时读取同一条密码并触发指纹时，其余任务最多等待多久",
                                hint: "当多个并发脚本同时查同一条未缓存密码时，系统只会弹 1 次指纹；其余任务会排队等待首个任务完成并直接复用结果，此项设置最长等待时间。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.inflightTimeoutSeconds },
                                        set: { secs in
                                            let label = "\(secs)s"
                                            Task { await service.updateConfig(inflight: label, notice: "并发等待上限已设为 \(label)") }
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
                                title: "最多缓存条目数",
                                subtitle: "超出数量上限后会自动淘汰最早的普通缓存",
                                hint: "限制「临时单条缓存」最多保留多少条记录（达到上限后按 LRU 自动淘汰最早的一条）。不影响「一键提前授权」载入的整批条目数量。"
                            ) {
                                TahoeSegmentedControl(
                                    selection: Binding(
                                        get: { service.config.maxEntries },
                                        set: { n in
                                            Task { await service.updateConfig(maxEntries: n, notice: "最大条数已设为 \(n)") }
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
                                    Button("在 Finder 中显示") { service.revealConfigFile() }
                                        .modifier(TahoeRegularButtonModifier())
                                        .controlSize(.regular)
                                    Button("恢复默认") { Task { await service.resetConfig() } }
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
            }
            .padding(.leading, 4)
            .padding(.trailing, 18)
            .padding(.bottom, 18)
        }
    }

    // MARK: - Hero Glass Card & Notices

    private func snapshotActiveGlassCard(_ snap: SnapshotSummary, showInspectButton: Bool) -> some View {
        heroGlassCard {
            VStack(alignment: .leading, spacing: 11) {
                HStack(spacing: 10) {
                    LiveStatusDot(color: .green, size: 8)

                    VStack(alignment: .leading, spacing: 2) {
                        HStack(spacing: 8) {
                            Text("提前授权生效中")
                                .font(.system(size: 13.5, weight: .semibold))
                            Text("\(snap.itemCount) 条")
                                .font(.system(size: 12.5))
                                .monospacedDigit()
                                .foregroundStyle(.secondary)
                            if snap.keepOnLock {
                                quietTag("锁屏后继续生效")
                            }
                            if service.config.sshAgentEnabled && service.status?.sshAgentActive == true {
                                let k = service.status?.sshAgentKeys ?? 0
                                quietTag(k > 0 ? "SSH 免弹窗 · \(k) 把密钥" : "SSH 代理运行中")
                            }
                        }
                        Text("\(snap.scopeLabel) · 剩余 \(formatShortDuration(snap.remainingSeconds))，到期自动清空")
                            .font(.system(size: 11.5))
                            .monospacedDigit()
                            .foregroundStyle(.secondary)
                    }

                    Spacer()

                    HStack(spacing: 8) {
                        if showInspectButton {
                            Button("查看已缓存") {
                                withAnimation(.spring(response: 0.28, dampingFraction: 0.84)) {
                                    selectedTab = .cache
                                }
                            }
                            .modifier(TahoeRegularButtonModifier())
                            .controlSize(.regular)
                        }

                        Button("立即清空") {
                            Task { await service.clearCache() }
                        }
                        .modifier(TahoeRegularButtonModifier())
                        .controlSize(.regular)
                        .disabled(service.isBusy)
                    }
                }

                let total = max(Double(snap.ttlSeconds), 1.0)
                let ratio = min(max(Double(snap.remainingSeconds) / total, 0.0), 1.0)
                luminousProgressBar(ratio: ratio, tint: snap.remainingSeconds <= 900 ? .orange : .accentColor)
            }
        }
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
                        Text("取消")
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
            Text("提前授权将在 \(formatShortDuration(snap.remainingSeconds)) 后自动清空")
                .font(.system(size: 12))
                .monospacedDigit()
            Spacer()
            Button("一键续期") {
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
            Text("检测到 1Password 有 \(snap.newItemsDetected) 条未在提前授权中的新条目")
                .font(.system(size: 12))
                .monospacedDigit()
            Spacer()
            Button("立即同步") {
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
        let isNeutralInfo = !isError && msg.contains("已取消")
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

    private func opUpgradeStrip(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle")
                .font(.system(size: 12, weight: .medium))
                .foregroundStyle(.orange)
            Text("检测到 1Password CLI 已更新：\(oldVer) → \(newVer)（新增命令将自动直接调用官方 op）")
                .font(.system(size: 12))
            Spacer()
            Button("知道了") { Task { await service.acknowledgeOpVersion() } }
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
        case "hit": return ("免弹窗", Color.accentColor)
        case "miss": return ("弹指纹", Color.orange)
        case "preauth": return ("提前授权", Color.green)
        case "keep": return ("锁屏保留", Color.secondary)
        case "clear": return ("已清空", Color.secondary)
        case "delete": return ("已移出", Color.secondary)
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

    private func applyCustomTTL() {
        let trimmed = customTTLInput.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, !service.isBusy else { return }
        Task {
            let ok = await service.updateConfig(ttl: trimmed, notice: "默认缓存时长已设为 \(trimmed)")
            if ok && customTTLInput.trimmingCharacters(in: .whitespacesAndNewlines) == trimmed {
                customTTLInput = ""
            }
        }
    }

    private static func ttlPresetLabel(for secs: Int64) -> String {
        switch secs {
        case 3600: return "1h"
        case 14400: return "4h"
        case 28800: return "8h"
        case 43200: return "12h"
        case 86400: return "24h"
        default: return "\(secs)s"
        }
    }

    private static func listTTLLabel(for secs: Int64) -> String {
        switch secs {
        case 30: return "30s"
        case 60: return "60s"
        case 300: return "5m"
        default: return "\(secs)s"
        }
    }

    private func preauthProgressTitle(_ prog: PreauthProgress) -> String {
        switch prog.phase {
        case "waiting_auth":
            return "正在等待 1Password 指纹确认（\(prog.scope)）…"
        case "saving":
            return "正在加密存入内存…"
        default:
            if prog.total > 0 {
                return "正在载入加密缓存（\(prog.scope)）…"
            }
            return "正在读取 1Password 条目清单（\(prog.scope)）…"
        }
    }

    private func preauthScopeDescription(_ scope: String) -> String {
        switch scope {
        case "dev":
            return "包含 API 凭据、数据库、服务器、SSH 密钥、密码与登录账号。"
        case "all":
            return "包含工作开发全量、会员与奖励计划，仍排除银行卡、信用卡与个人证件。"
        default:
            return "包含登录、API 凭据、数据库、服务器、SSH 密钥、密码、备忘录、软件许可、邮箱与路由。"
        }
    }

    private func friendlyCommandName(_ raw: String) -> String {
        switch raw {
        case "op item get": return "读取条目"
        case "op read": return "读取字段"
        case "op item list": return "列出条目"
        case "op vault list": return "列出保险库"
        case "op vault get": return "查看保险库"
        case "op account list": return "列出账号"
        case "op account get": return "查看账号"
        case "op user list": return "列出用户"
        case "op user get": return "查看用户"
        case "op group list": return "列出用户组"
        case "op group get": return "查看用户组"
        case "op whoami": return "当前账号"
        case "ssh-agent sign": return "SSH / Git 签名"
        default: return raw
        }
    }

    private func friendlyCategoryName(_ raw: String) -> String {
        switch raw.uppercased().replacingOccurrences(of: " ", with: "_") {
        case "LOGIN": return "登录"
        case "API_CREDENTIAL": return "API 凭据"
        case "DATABASE": return "数据库"
        case "SERVER": return "服务器"
        case "SSH_KEY": return "SSH 密钥"
        case "PASSWORD": return "密码"
        case "SECURE_NOTE": return "备忘录"
        case "SOFTWARE_LICENSE": return "软件许可"
        case "EMAIL_ACCOUNT": return "邮箱"
        case "WIRELESS_ROUTER": return "路由"
        case "MEMBERSHIP": return "会员"
        case "REWARD_PROGRAM": return "奖励计划"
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
                    return "代理运行中 · 已缓存 \(n) 把 SSH 密钥（仅本应用运行时生效，退出或崩溃自动走 1Password 默认代理；关闭开关即彻底还原 ~/.ssh/config）"
                }
                return "代理运行中（点「一键提前授权」后生效）；未运行本应用时自动走 1Password，关闭开关彻底还原 ~/.ssh/config"
            }
            return "等待后台服务启动；未运行本应用时自动走 1Password 默认代理"
        }
        return "仅在本应用运行时自动接管 ssh / git 免弹指纹（原 1Password 配置不动，退出/崩溃自动回退）；关闭开关彻底还原 ~/.ssh/config"
    }

    private var lockPolicyIsProtected: Bool {
        if let snap = service.status?.snapshot, snap.active, snap.keepOnLock {
            return true
        }
        return service.config.clearOnScreenLock
    }

    private var lockPolicyShortValue: String {
        if let snap = service.status?.snapshot, snap.active, snap.keepOnLock {
            return "锁屏保留"
        }
        return service.config.clearOnScreenLock ? "锁屏清空" : "手动清空"
    }

    private var lockPolicySubtitle: String {
        if let snap = service.status?.snapshot, snap.active, snap.keepOnLock {
            return "允许后台读取 · \(formatShortDuration(snap.remainingSeconds)) 后清空"
        }
        return service.config.clearOnScreenLock ? "锁屏或休眠立即清除" : "仅到期或手动清空"
    }

    private var statusColor: Color {
        if !service.config.enabled { return .orange }
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var statusShortText: String {
        if !service.config.enabled { return "已暂停" }
        if service.status?.snapshot?.active == true { return "提前授权中" }
        if service.status?.running == true { return "运行中" }
        return "待机"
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

    private func outcomeDetailDescription(_ outcome: String) -> String {
        switch outcome {
        case "hit": return "已直接从加密内存返回，未触发 1Password 指纹弹窗"
        case "miss": return "缓存未命中，已回源官方 1Password 并触发验证"
        case "preauth": return "已通过一次指纹验证批量载入加密内存缓存"
        case "clear": return "已清空内存缓存并轮换加密密钥"
        case "delete": return "已从内存缓存中移出该条目"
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
        if secs < 60 { return "\(secs)s" }
        if secs >= 86400 {
            let days = secs / 86400
            let remHrs = (secs % 86400) / 3600
            return remHrs == 0 ? "\(days) 天" : "\(days) 天 \(remHrs)h"
        }
        let mins = secs / 60
        if mins < 60 { return "\(mins)m" }
        let hrs = mins / 60
        let remMins = mins % 60
        return remMins == 0 ? "\(hrs)h" : "\(hrs)h\(remMins)m"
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

// MARK: - Appearance Mapping

extension AppAppearanceMode {
    var preferredColorScheme: ColorScheme? {
        switch self {
        case .system: return nil
        case .light: return .light
        case .dark: return .dark
        }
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
