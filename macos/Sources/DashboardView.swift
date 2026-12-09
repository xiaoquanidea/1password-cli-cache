import AppKit
import Charts
import SwiftUI

enum DashboardTab: String, CaseIterable, Identifiable {
    case overview = "概览"
    case activity = "近期授权"
    case preauth = "一键预授权"
    case cache = "当前缓存"
    case settings = "参数设置"

    var id: String { rawValue }

    var icon: String {
        switch self {
        case .overview: return "chart.bar.xaxis"
        case .activity: return "clock.arrow.circlepath"
        case .preauth: return "bolt.shield.fill"
        case .cache: return "memorychip"
        case .settings: return "slider.horizontal.3"
        }
    }
}

struct DashboardView: View {
    @ObservedObject var service: CacheService
    @State private var selectedTab: DashboardTab = .overview
    @State private var activityFilter: String = "all"
    @State private var activitySearch: String = ""
    @State private var cacheSearch: String = ""

    // Optional narrowing inside Pre-auth page (collapsed by default)
    @State private var showScopeFilters: Bool = false
    @State private var preauthVaultFilter: String = ""
    @State private var preauthTagsFilter: String = ""

    // Advanced parameters disclosure in Settings (collapsed by default)
    @State private var showAdvancedSettings: Bool = false
    @State private var customTTLInput: String = ""

    var body: some View {
        NavigationSplitView {
            sidebar
        } detail: {
            VStack(spacing: 0) {
                if let msg = service.feedbackMessage {
                    topToast(msg, isError: service.feedbackIsError)
                }
                if let prog = service.status?.preauthProgress, prog.running {
                    preauthProgressBanner(prog)
                } else if let snap = service.status?.snapshot, snap.active, snap.remainingSeconds > 0, snap.remainingSeconds <= 900 {
                    expiringSoonBanner(snap)
                }
                if let st = service.status, st.opVersionChanged {
                    opUpgradeStrip(from: st.knownOpVersion, to: st.realOpVersion)
                }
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
        }
        .navigationSplitViewStyle(.balanced)
        .frame(minWidth: 820, minHeight: 560)
        // Poll every 1s while pre-auth is actively loading, else 5s ONLY while window is visible.
        .task {
            await service.refresh()
            while !Task.isCancelled {
                let ns: UInt64 = service.isPreauthRunning ? 1_000_000_000 : 5_000_000_000
                try? await Task.sleep(nanoseconds: ns)
                guard !Task.isCancelled else { break }
                await service.refresh()
            }
        }
    }

    // MARK: - Sidebar

    private var sidebar: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 10) {
                ZStack(alignment: .bottomTrailing) {
                    Image(nsImage: NSApp.applicationIconImage)
                        .resizable()
                        .interpolation(.high)
                        .frame(width: 36, height: 36)
                    Circle()
                        .fill(statusColor)
                        .frame(width: 10, height: 10)
                        .overlay(Circle().stroke(Color(nsColor: .windowBackgroundColor), lineWidth: 1.5))
                        .offset(x: 1, y: 1)
                }
                VStack(alignment: .leading, spacing: 1) {
                    Text("1Password CLI Cache")
                        .font(.system(size: 12.5, weight: .semibold))
                        .lineLimit(1)
                        .minimumScaleFactor(0.85)
                    Text(statusShortText)
                        .font(.system(size: 10.5))
                        .foregroundStyle(.secondary)
                }
            }
            .padding(.horizontal, 14)
            .padding(.top, 14)
            .padding(.bottom, 10)

            List(DashboardTab.allCases, selection: $selectedTab) { tab in
                HStack {
                    Label(tab.rawValue, systemImage: tab.icon)
                        .font(.system(size: 13))
                    Spacer()
                    if tab == .cache, service.totalCachedCount > 0 {
                        badgePill("\(service.totalCachedCount)", color: .accentColor)
                    } else if tab == .preauth, service.status?.snapshot?.active == true {
                        badgePill("已就绪", color: .green)
                    }
                }
                .tag(tab)
            }
            .listStyle(.sidebar)

            Divider()

            HStack {
                if let opVer = service.status?.realOpVersion, !opVer.isEmpty {
                    Text("op \(opVer)")
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(.secondary)
                }
                Spacer()
                if let ver = service.status?.version, !ver.isEmpty {
                    Text("v\(ver)")
                        .font(.system(size: 10.5, design: .monospaced))
                        .foregroundStyle(.tertiary)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
        }
        .navigationSplitViewColumnWidth(min: 195, ideal: 205, max: 230)
    }

    // MARK: - Page 1: Overview

    private var overviewPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                HStack(alignment: .center) {
                    VStack(alignment: .leading, spacing: 3) {
                        Text("运行概览")
                            .font(.system(size: 20, weight: .bold))
                        Text(overviewSubtitle)
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                    }
                    Spacer()

                    HStack(spacing: 8) {
                        Button {
                            Task { await service.runPreauthWithSavedDefaults() }
                        } label: {
                            if service.isPreauthRunning {
                                HStack(spacing: 5) {
                                    ProgressView().controlSize(.small)
                                    Text("预授权中…")
                                }
                            } else {
                                Label("一键预授权", systemImage: "bolt.shield.fill")
                            }
                        }
                        .buttonStyle(.borderedProminent)
                        .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
                        .help("按 1 次指纹预授权（当前默认：\(service.preauthQuickLabel)，自动跳过银行卡/证件）")

                        Button {
                            Task { await service.clearCache() }
                        } label: {
                            Label("清空缓存", systemImage: "trash")
                        }
                        .buttonStyle(.bordered)
                        .tint(service.totalCachedCount > 0 ? .orange : .secondary)
                        .disabled(service.isBusy)

                        Button {
                            Task { await service.refresh(checkOpVersion: true) }
                        } label: {
                            Image(systemName: "arrow.clockwise")
                        }
                        .buttonStyle(.bordered)
                        .help("刷新并检查官方 op 版本")
                    }
                    .fixedSize(horizontal: true, vertical: false)
                }

                if let snap = service.status?.snapshot, snap.active {
                    snapshotActiveStrip(snap, showInspectButton: true)
                }

                // 4 KPI Cards
                LazyVGrid(columns: Array(repeating: GridItem(.flexible(), spacing: 12), count: 4), spacing: 12) {
                    kpiCard(
                        title: "今日已省指纹",
                        value: "\(service.status?.todayHits ?? 0)",
                        subtitle: "累计免弹窗 \(service.status?.hits ?? 0) 次",
                        accent: .green,
                        icon: "hand.thumbsup.fill"
                    )
                    kpiCard(
                        title: "今日命中率",
                        value: todayHitRateText,
                        subtitle: "今日授权 \(service.status?.todayMisses ?? 0) 次",
                        accent: .blue,
                        icon: "gauge.with.needle.fill"
                    )
                    kpiCard(
                        title: "内存加密缓存",
                        value: "\(service.totalCachedCount) 条",
                        subtitle: "占用 \(formatBytes(Int(service.status?.totalBytes ?? 0))) · 纯内存",
                        accent: .purple,
                        icon: "memorychip.fill"
                    )
                    kpiCard(
                        title: "锁屏安全策略",
                        value: lockPolicyShortValue,
                        subtitle: lockPolicySubtitle,
                        accent: .orange,
                        icon: "lock.shield.fill"
                    )
                }

                // Swift Charts: Last 12 Hours Hit vs Miss Bar Chart
                VStack(alignment: .leading, spacing: 10) {
                    HStack {
                        Text("近 12 小时缓存命中与授权趋势")
                            .font(.system(size: 13.5, weight: .semibold))
                        Spacer()
                        HStack(spacing: 12) {
                            legendDot(color: .green, label: "免弹窗命中")
                            legendDot(color: .orange, label: "触发授权")
                        }
                    }

                    let hourly = service.status?.hourly ?? []
                    if hourly.allSatisfy({ $0.hits == 0 && $0.misses == 0 }) {
                        VStack(spacing: 6) {
                            Image(systemName: "chart.bar")
                                .font(.system(size: 24))
                                .foregroundStyle(.tertiary)
                            Text("近 12 小时暂无调用记录，脚本或 AI 调用 op 后将自动绘制趋势图")
                                .font(.system(size: 12))
                                .foregroundStyle(.secondary)
                        }
                        .frame(maxWidth: .infinity)
                        .frame(height: 165)
                    } else {
                        Chart {
                            ForEach(hourly) { bucket in
                                BarMark(
                                    x: .value("时段", bucket.hour),
                                    y: .value("次数", Int(bucket.hits))
                                )
                                .foregroundStyle(Color.green.gradient)
                                .position(by: .value("类型", "命中"))

                                BarMark(
                                    x: .value("时段", bucket.hour),
                                    y: .value("次数", Int(bucket.misses))
                                )
                                .foregroundStyle(Color.orange.gradient)
                                .position(by: .value("类型", "授权"))
                            }
                        }
                        .chartYAxis {
                            AxisMarks(position: .leading)
                        }
                        .frame(height: 170)
                    }
                }
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)

                // Recent activity preview
                VStack(alignment: .leading, spacing: 8) {
                    HStack {
                        Text("近期动态（谁查了什么）")
                            .font(.system(size: 13.5, weight: .semibold))
                        Spacer()
                        Button("查看全部 →") {
                            selectedTab = .activity
                        }
                        .buttonStyle(.borderless)
                        .font(.system(size: 11.5))
                    }

                    let events = Array((service.status?.recentEvents ?? []).prefix(6))
                    if events.isEmpty {
                        Text("暂无近期授权或命中记录")
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                            .padding(.vertical, 8)
                    } else {
                        ForEach(events) { ev in
                            activityRow(ev)
                        }
                    }
                }
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)
            }
            .padding(20)
        }
    }

    // MARK: - Page 2: Recent Activity / Auth Audit Log

    private var activityPage: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("近期授权与调用溯源")
                        .font(.system(size: 19, weight: .bold))
                    Text("清晰记录每次调用的 Agent / 脚本与 1Password 真实条目标题，绝不记录任何明文密码")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button {
                    Task { await service.refresh() }
                } label: {
                    Label("刷新", systemImage: "arrow.clockwise")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
            }

            HStack(spacing: 10) {
                segmentedSelector(
                    options: [
                        ("all", "全部"),
                        ("miss", "触发指纹"),
                        ("hit", "免弹窗命中"),
                        ("clear", "清空/移出"),
                    ],
                    selection: $activityFilter
                )
                .fixedSize(horizontal: true, vertical: false)

                Spacer(minLength: 8)

                TextField("搜索调用方 / 条目名称", text: $activitySearch)
                    .textFieldStyle(.roundedBorder)
                    .frame(minWidth: 150, idealWidth: 190, maxWidth: 220)
            }

            let filtered = filteredEvents
            if filtered.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "tray")
                        .font(.system(size: 28))
                        .foregroundStyle(.tertiary)
                    Text("暂无符合条件的调用记录")
                        .font(.system(size: 12.5))
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(spacing: 6) {
                        ForEach(filtered) { ev in
                            activityRow(ev)
                        }
                    }
                    .padding(.vertical, 4)
                }
            }
        }
        .padding(20)
    }

    private var filteredEvents: [ActivityEvent] {
        let all = service.status?.recentEvents ?? []
        let q = activitySearch.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        return all.filter { ev in
            switch activityFilter {
            case "miss": if ev.outcome != "miss" { return false }
            case "hit": if ev.outcome != "hit" { return false }
            case "clear": if ev.outcome != "clear" && ev.outcome != "delete" { return false }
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
        HStack(spacing: 10) {
            Text(shortTime(ev.timestamp))
                .font(.system(size: 11, design: .monospaced))
                .foregroundStyle(.secondary)
                .frame(width: 62, alignment: .leading)

            outcomeBadge(ev.outcome)
                .frame(width: 78, alignment: .leading)

            Text(ev.caller)
                .font(.system(size: 11, weight: .medium))
                .padding(.horizontal, 7)
                .padding(.vertical, 2.5)
                .background(RoundedRectangle(cornerRadius: 5).fill(Color.primary.opacity(0.065)))
                .lineLimit(1)

            Text(friendlyCommandName(ev.command))
                .font(.system(size: 11.5))
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .help(ev.command)

            if !ev.targetHint.isEmpty {
                Text(ev.targetHint)
                    .font(.system(size: 12, weight: .medium))
                    .foregroundStyle(.primary)
                    .lineLimit(1)
                    .truncationMode(.middle)
                    .help(ev.targetHint)
            }

            Spacer(minLength: 8)

            if ev.sizeBytes > 0 {
                Text(formatBytes(ev.sizeBytes))
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 7)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(Color.primary.opacity(0.035))
        )
    }

    // MARK: - Page 3: One-Click Pre-Authorization (Simple, Safe, Unattended)

    private var preauthPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                if let snap = service.status?.snapshot, snap.active {
                    snapshotActiveStrip(snap, showInspectButton: true)
                }

                VStack(alignment: .leading, spacing: 16) {
                    HStack(alignment: .top, spacing: 16) {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("离开电脑前，按 1 次指纹安心挂机")
                                .font(.system(size: 18, weight: .bold))
                            Text("不用提前猜 Agent 会查哪条密码。点一次按钮将工作凭据装入加密内存，后续自动命中、绝不卡在指纹框里。")
                                .font(.system(size: 12))
                                .foregroundStyle(.secondary)
                                .fixedSize(horizontal: false, vertical: true)
                        }
                        .frame(maxWidth: .infinity, alignment: .leading)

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
                                    Text("预授权进行中…")
                                }
                            } else {
                                Label(service.status?.snapshot?.active == true ? "重新预授权" : "一键预授权", systemImage: "bolt.shield.fill")
                            }
                        }
                        .buttonStyle(.borderedProminent)
                        .controlSize(.large)
                        .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
                        .fixedSize(horizontal: true, vertical: false)
                    }

                    Divider()

                    // Persisted Scope Selector
                    VStack(alignment: .leading, spacing: 8) {
                        Text("预授权范围（自动跳过银行卡、信用卡、证件与实时验证码）")
                            .font(.system(size: 12, weight: .medium))
                            .foregroundStyle(.secondary)

                        segmentedSelector(
                            options: [
                                ("work", "工作开发（推荐）"),
                                ("dev", "纯开发运维"),
                                ("all", "全量非金融"),
                            ],
                            selection: Binding(
                                get: { service.config.preauthScope },
                                set: { newScope in
                                    Task { await service.updateConfig(preauthScope: newScope) }
                                }
                            )
                        )
                        .disabled(service.isBusy)

                        Text(preauthScopeDescription(service.config.preauthScope))
                            .font(.system(size: 11))
                            .foregroundStyle(.secondary)
                    }

                    // Persisted Duration + Unattended Lock Policy (stacked cleanly for 820px min width)
                    VStack(alignment: .leading, spacing: 10) {
                        HStack(spacing: 8) {
                            Text("有效时长")
                                .font(.system(size: 12))
                                .foregroundStyle(.secondary)
                            Picker("", selection: Binding(
                                get: { service.config.preauthTTLSeconds },
                                set: { secs in
                                    Task { await service.updateConfig(preauthTTL: "\(secs)") }
                                }
                            )) {
                                Text("4 小时").tag(Int64(14400))
                                Text("8 小时（推荐一整天）").tag(Int64(28800))
                                Text("12 小时").tag(Int64(43200))
                                if ![Int64(14400), 28800, 43200].contains(service.config.preauthTTLSeconds) {
                                    Text("自定义（\(formatShortDuration(service.config.preauthTTLSeconds))）")
                                        .tag(service.config.preauthTTLSeconds)
                                }
                            }
                            .labelsHidden()
                            .pickerStyle(.menu)
                            .fixedSize()
                            .disabled(service.isBusy)
                        }

                        Toggle(isOn: Binding(
                            get: { service.config.preauthKeepOnLock },
                            set: { keep in
                                Task { await service.updateConfig(preauthKeepOnLock: keep) }
                            }
                        )) {
                            Text("离开电脑挂机：有效期内锁屏不清空（到点自动销毁）")
                                .font(.system(size: 12))
                        }
                        .toggleStyle(.checkbox)
                        .disabled(service.isBusy)
                    }

                    // Optional Vault / Tag narrowing (collapsed by default so screen stays clean)
                    DisclosureGroup(isExpanded: $showScopeFilters) {
                        HStack(spacing: 10) {
                            TextField("限定保险库（留空 = 全部保险库）", text: $preauthVaultFilter)
                                .textFieldStyle(.roundedBorder)
                                .frame(maxWidth: 240)

                            TextField("限定标签（可选，逗号分隔如 dev,ops）", text: $preauthTagsFilter)
                                .textFieldStyle(.roundedBorder)
                        }
                        .padding(.top, 8)
                    } label: {
                        Text("按保险库或标签进一步缩小范围（可选）")
                            .font(.system(size: 11.5))
                            .foregroundStyle(.secondary)
                    }

                    Divider()

                    HStack(spacing: 8) {
                        Image(systemName: "checkmark.shield.fill")
                            .foregroundStyle(.green)
                        Text("纯内存 AES-256-GCM 加密绝不落盘 · 银行卡/证件/OTP 始终走官方指纹 · 随时可在「当前缓存」查看或移出任意单条")
                            .font(.system(size: 11.5))
                            .foregroundStyle(.secondary)
                    }
                }
                .padding(16)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)
            }
            .padding(20)
        }
    }

    // MARK: - Page 4: Active Cache Entries (Full Transparency: Index + On-Demand)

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
            HStack(alignment: .center) {
                VStack(alignment: .leading, spacing: 2) {
                    Text("当前加密内存缓存（共 \(service.totalCachedCount) 条）")
                        .font(.system(size: 19, weight: .bold))
                    Text("以下所有条目均以随机 AES-256-GCM 密钥存于后台内存，随时可移出任意单条（后续访问该条将重新触发指纹）")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                }
                Spacer()
                Button {
                    Task { await service.clearCache() }
                } label: {
                    Label("全部销毁", systemImage: "trash")
                }
                .buttonStyle(.bordered)
                .tint(.orange)
                .disabled(service.isBusy || service.totalCachedCount == 0)
            }

            if service.totalCachedCount > 0 {
                HStack(spacing: 10) {
                    TextField("搜索条目标题 / 分类 / 保险库", text: $cacheSearch)
                        .textFieldStyle(.roundedBorder)
                        .frame(maxWidth: 300)
                    Spacer()
                    if let snap, snap.active {
                        Text("预授权索引剩余 \(formatShortDuration(snap.remainingSeconds)) · \(formatBytes(Int(service.status?.totalBytes ?? 0)))")
                            .font(.system(size: 11.5))
                            .foregroundStyle(.secondary)
                    }
                }
            }

            if service.totalCachedCount == 0 {
                VStack(spacing: 10) {
                    Image(systemName: "lock.shield")
                        .font(.system(size: 32))
                        .foregroundStyle(.tertiary)
                    Text("当前内存中没有缓存任何凭据")
                        .font(.system(size: 13.5, weight: .medium))
                        .foregroundStyle(.secondary)
                    Text("可在「一键预授权」按 1 次指纹装入工作凭据，或正常调用 op 时自动按需缓存")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.tertiary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else if filteredOnDemand.isEmpty && filteredSnap.isEmpty {
                VStack(spacing: 8) {
                    Image(systemName: "magnifyingglass")
                        .font(.system(size: 26))
                        .foregroundStyle(.tertiary)
                    Text("没有匹配「\(cacheSearch)」的缓存条目")
                        .font(.system(size: 13))
                        .foregroundStyle(.secondary)
                }
                .frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                ScrollView {
                    LazyVStack(alignment: .leading, spacing: 12) {
                        // Section 1: On-Demand Cached Entries (if any)
                        if !filteredOnDemand.isEmpty {
                            Text("按需单条缓存（\(filteredOnDemand.count) 条）")
                                .font(.system(size: 12.5, weight: .semibold))
                                .foregroundStyle(.secondary)

                            ForEach(filteredOnDemand) { item in
                                HStack(spacing: 12) {
                                    VStack(alignment: .leading, spacing: 4) {
                                        HStack(spacing: 8) {
                                            Text(friendlyCommandName(item.summary))
                                                .font(.system(size: 11, weight: .medium))
                                                .padding(.horizontal, 6)
                                                .padding(.vertical, 1.5)
                                                .background(RoundedRectangle(cornerRadius: 4).fill(Color.primary.opacity(0.06)))
                                                .help(item.summary)
                                            if !item.targetHint.isEmpty {
                                                Text(item.targetHint)
                                                    .font(.system(size: 12.5, weight: .semibold))
                                                    .lineLimit(1)
                                                    .truncationMode(.middle)
                                            }
                                        }

                                        let total = max(Double(item.ttlSeconds), 1.0)
                                        let ratio = min(max(Double(item.remainingSeconds) / total, 0.0), 1.0)
                                        ProgressView(value: ratio)
                                            .tint(ratio > 0.25 ? .green : .orange)
                                            .frame(maxWidth: 280)
                                    }

                                    Spacer()

                                    VStack(alignment: .trailing, spacing: 2) {
                                        Text("剩余 \(formatShortDuration(item.remainingSeconds))")
                                            .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                                        Text(formatBytes(item.sizeBytes))
                                            .font(.system(size: 10.5, design: .monospaced))
                                            .foregroundStyle(.secondary)
                                    }

                                    Button("移出") {
                                        Task { await service.deleteEntry(id: item.id) }
                                    }
                                    .buttonStyle(.bordered)
                                    .controlSize(.mini)
                                    .disabled(service.isBusy)
                                }
                                .padding(11)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(cardBackground)
                            }
                        }

                        // Section 2: Pre-Auth Encrypted Vault Index Items
                        if let snap, snap.active {
                            HStack(spacing: 8) {
                                Text("预授权加密索引（\(filteredSnap.count) / \(snap.itemCount) 条）")
                                    .font(.system(size: 12.5, weight: .semibold))
                                    .foregroundStyle(.secondary)
                                if snap.keepOnLock {
                                    badgePill("挂机锁屏保留", color: .teal)
                                }
                            }
                            .padding(.top, filteredOnDemand.isEmpty ? 0 : 6)

                            if filteredSnap.isEmpty {
                                Text("没有匹配「\(cacheSearch)」的索引条目")
                                    .font(.system(size: 12))
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 12)
                            } else {
                                ForEach(filteredSnap) { item in
                                    HStack(spacing: 10) {
                                        Text(friendlyCategoryName(item.category))
                                            .font(.system(size: 10.5, weight: .semibold))
                                            .lineLimit(1)
                                            .padding(.horizontal, 7)
                                            .padding(.vertical, 2)
                                            .frame(minWidth: 58, alignment: .center)
                                            .background(Capsule().fill(categoryColor(item.category).opacity(0.14)))
                                            .foregroundStyle(categoryColor(item.category))

                                        Text(item.title)
                                            .font(.system(size: 12.5, weight: .medium))
                                            .lineLimit(1)
                                            .truncationMode(.middle)

                                        if !item.vaultName.isEmpty {
                                            Text(item.vaultName)
                                                .font(.system(size: 11))
                                                .foregroundStyle(.secondary)
                                                .lineLimit(1)
                                        }

                                        Spacer(minLength: 8)

                                        Button("移出") {
                                            Task { await service.deleteSnapshotItem(id: item.id, title: item.title) }
                                        }
                                        .buttonStyle(.bordered)
                                        .controlSize(.mini)
                                        .help("从加密内存索引移出此条，后续访问将重新触发指纹")
                                        .disabled(service.isBusy)
                                    }
                                    .padding(.horizontal, 11)
                                    .padding(.vertical, 7)
                                    .frame(maxWidth: .infinity, alignment: .leading)
                                    .background(
                                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                                            .fill(Color.primary.opacity(0.035))
                                    )
                                }
                            }
                        }
                    }
                    .padding(.vertical, 2)
                }
            }
        }
        .padding(20)
    }

    // MARK: - Page 5: Settings (Low-Friction Core + Collapsible Advanced)

    private var settingsPage: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("参数设置")
                    .font(.system(size: 19, weight: .bold))

                // Card 1: Master toggle & Daemon status
                VStack(alignment: .leading, spacing: 12) {
                    Toggle(isOn: Binding(
                        get: { service.config.enabled },
                        set: { newVal in
                            Task {
                                await service.updateConfig(
                                    enabled: newVal,
                                    notice: newVal ? "已启用内存缓存" : "已暂停缓存并清空内存"
                                )
                            }
                        }
                    )) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("启用内存缓存")
                                .font(.system(size: 13.5, weight: .semibold))
                            Text("关闭后所有 op 命令直接走官方 1Password CLI，同时立即清空内存中的全部加密缓存")
                                .font(.system(size: 11.5))
                                .foregroundStyle(.secondary)
                        }
                    }
                    .toggleStyle(.switch)
                    .disabled(service.isBusy)

                    Divider()

                    HStack(spacing: 10) {
                        Text("后台服务状态：")
                            .font(.system(size: 12))
                            .foregroundStyle(.secondary)
                        Text(service.status?.running == true ? "运行中 (v\(service.status?.daemonVersion ?? ""))" : "待机（按需自动启动）")
                            .font(.system(size: 12, weight: .medium))
                        Spacer()
                        if service.status?.running == true {
                            Button("重启") { Task { await service.restartDaemon() } }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                                .disabled(service.isBusy)
                            Button("停止") { Task { await service.stopDaemon() } }
                                .buttonStyle(.bordered)
                                .tint(.red)
                                .controlSize(.small)
                                .disabled(service.isBusy)
                        } else {
                            Button("启动") { Task { await service.startDaemon() } }
                                .buttonStyle(.borderedProminent)
                                .controlSize(.small)
                                .disabled(service.isBusy)
                        }
                    }
                }
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)

                // Card 2: Everyday Safety & Duration
                VStack(alignment: .leading, spacing: 14) {
                    Text("日常安全与有效期")
                        .font(.system(size: 13.5, weight: .semibold))

                    VStack(alignment: .leading, spacing: 6) {
                        Text("日常按需缓存有效期 — 当前 \(formatShortDuration(service.config.ttlSeconds))")
                            .font(.system(size: 12))
                        HStack(spacing: 6) {
                            ForEach([("30m", Int64(1800)), ("2h", 7200), ("4h", 14400), ("8h", 28800), ("12h", 43200)], id: \.0) { p in
                                choiceChip(p.0, selected: service.config.ttlSeconds == p.1) {
                                    Task { await service.updateConfig(ttl: p.0, notice: "默认缓存时长已设为 \(p.0)") }
                                }
                            }
                        }
                    }

                    Divider()

                    Toggle(isOn: Binding(
                        get: { service.config.clearOnScreenLock },
                        set: { newVal in
                            Task {
                                await service.updateConfig(
                                    clearOnLock: newVal,
                                    notice: newVal ? "已开启锁屏/休眠同步清空" : "已关闭锁屏自动清空"
                                )
                            }
                        }
                    )) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("锁屏 / 休眠 / 屏保时自动清空内存缓存")
                                .font(.system(size: 12.5))
                            Text("普通模式下锁屏即刻擦除密钥（<1ms）；若开启了「一键预授权」挂机保留，则在倒计时内不受影响")
                                .font(.system(size: 11))
                                .foregroundStyle(.secondary)
                        }
                    }
                    .toggleStyle(.switch)
                    .disabled(service.isBusy)

                    Toggle(isOn: Binding(
                        get: { service.launchAtLogin },
                        set: { service.setLaunchAtLogin($0) }
                    )) {
                        Text("开机自动启动（常驻菜单栏）")
                            .font(.system(size: 12.5))
                    }
                    .toggleStyle(.switch)
                }
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)

                // Card 3: Collapsible Advanced Settings (Hidden by default to keep entry barrier low)
                DisclosureGroup(isExpanded: $showAdvancedSettings) {
                    VStack(alignment: .leading, spacing: 14) {
                        HStack(spacing: 8) {
                            Text("自定义单条有效期：")
                                .font(.system(size: 12))
                                .foregroundStyle(.secondary)
                            TextField("如 6h / 90m", text: $customTTLInput)
                                .textFieldStyle(.roundedBorder)
                                .frame(width: 110)
                                .disabled(service.isBusy)
                                .onSubmit { applyCustomTTL() }
                            Button("应用") { applyCustomTTL() }
                                .buttonStyle(.bordered)
                                .controlSize(.small)
                                .disabled(service.isBusy || customTTLInput.trimmingCharacters(in: .whitespaces).isEmpty)
                        }

                        LazyVGrid(
                            columns: [
                                GridItem(.flexible(minimum: 150), spacing: 16, alignment: .topLeading),
                                GridItem(.flexible(minimum: 150), spacing: 16, alignment: .topLeading),
                                GridItem(.flexible(minimum: 140), spacing: 16, alignment: .topLeading),
                            ],
                            alignment: .leading,
                            spacing: 12
                        ) {
                            VStack(alignment: .leading, spacing: 6) {
                                Text("列表查询有效期")
                                    .font(.system(size: 12))
                                HStack(spacing: 6) {
                                    ForEach([("30s", Int64(30)), ("60s", 60), ("5m", 300)], id: \.0) { p in
                                        choiceChip(p.0, selected: service.config.listTTLSeconds == p.1) {
                                            Task { await service.updateConfig(listTTL: p.0, notice: "列表缓存已设为 \(p.0)") }
                                        }
                                    }
                                }
                            }

                            VStack(alignment: .leading, spacing: 6) {
                                Text("并发单飞等待超时")
                                    .font(.system(size: 12))
                                HStack(spacing: 6) {
                                    ForEach([("60s", Int64(60)), ("180s", 180), ("300s", 300)], id: \.0) { p in
                                        choiceChip(p.0, selected: service.config.inflightTimeoutSeconds == p.1) {
                                            Task { await service.updateConfig(inflight: p.0, notice: "单飞等待已设为 \(p.0)") }
                                        }
                                    }
                                }
                            }

                            VStack(alignment: .leading, spacing: 6) {
                                Text("最大单条缓存数")
                                    .font(.system(size: 12))
                                HStack(spacing: 6) {
                                    ForEach([128, 512, 1024], id: \.self) { n in
                                        choiceChip("\(n)", selected: service.config.maxEntries == n) {
                                            Task { await service.updateConfig(maxEntries: n, notice: "最大条数已设为 \(n)") }
                                        }
                                    }
                                }
                            }
                        }

                        Divider()

                        HStack(spacing: 12) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text("配置文件：\(service.status?.configPath ?? "~/.config/onepassword-cli-cache/config.json")")
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                                Text("Socket：\(service.status?.socket ?? "~/Library/Caches/op-cache/d.sock")")
                                    .font(.system(size: 11, design: .monospaced))
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                            }
                            Spacer(minLength: 8)
                            HStack(spacing: 8) {
                                Button("在 Finder 中显示") { service.revealConfigFile() }
                                    .buttonStyle(.bordered)
                                    .controlSize(.small)
                                Button("恢复默认") { Task { await service.resetConfig() } }
                                    .buttonStyle(.bordered)
                                    .controlSize(.small)
                                    .disabled(service.isBusy)
                            }
                            .fixedSize(horizontal: true, vertical: false)
                        }
                    }
                    .padding(.top, 12)
                } label: {
                    Text("高级参数（一般无需修改）")
                        .font(.system(size: 12.5, weight: .medium))
                        .foregroundStyle(.secondary)
                }
                .padding(14)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(cardBackground)
            }
            .padding(20)
        }
    }

    // MARK: - Shared Banners & Components

    private func snapshotActiveStrip(_ snap: SnapshotSummary, showInspectButton: Bool) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 10) {
                Image(systemName: "bolt.shield.fill")
                    .font(.system(size: 16))
                    .foregroundStyle(.green)

                VStack(alignment: .leading, spacing: 2) {
                    HStack(spacing: 8) {
                        Text("全量预授权生效中")
                            .font(.system(size: 13, weight: .semibold))
                        badgePill("\(snap.itemCount) 条", color: .green)
                        if snap.keepOnLock {
                            badgePill("挂机模式 · 锁屏保留", color: .teal)
                        }
                    }
                    Text("\(snap.scopeLabel) · 剩余 \(formatShortDuration(snap.remainingSeconds))（到期自动销毁）")
                        .font(.system(size: 11.5))
                        .foregroundStyle(.secondary)
                }

                Spacer()

                if showInspectButton {
                    Button("查看明细") {
                        selectedTab = .cache
                    }
                    .buttonStyle(.bordered)
                    .controlSize(.small)
                }

                Button("立即销毁") {
                    Task { await service.clearCache() }
                }
                .buttonStyle(.bordered)
                .tint(.orange)
                .controlSize(.small)
                .disabled(service.isBusy)
            }

            let total = max(Double(snap.ttlSeconds), 1.0)
            let ratio = min(max(Double(snap.remainingSeconds) / total, 0.0), 1.0)
            ProgressView(value: ratio)
                .tint(ratio > 0.2 ? .green : .orange)
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(Color.green.opacity(0.08))
                .overlay(
                    RoundedRectangle(cornerRadius: 10, style: .continuous)
                        .stroke(Color.green.opacity(0.25), lineWidth: 1)
                )
        )
    }

    private func preauthProgressBanner(_ prog: PreauthProgress) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 8) {
                ProgressView().controlSize(.small)
                Text(preauthProgressTitle(prog))
                    .font(.system(size: 12, weight: .semibold))
                Spacer()
                if prog.total > 0 {
                    Text("\(prog.loaded) / \(prog.total) 条")
                        .font(.system(size: 11.5, weight: .medium, design: .monospaced))
                        .foregroundStyle(.secondary)
                }
                Button("取消") {
                    Task { await service.cancelPreauth() }
                }
                .buttonStyle(.bordered)
                .controlSize(.mini)
                .disabled(service.isBusy)
            }
            if prog.total > 0 {
                ProgressView(value: min(Double(prog.loaded) / Double(max(prog.total, 1)), 1.0))
                    .tint(.accentColor)
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 9)
        .background(Color.accentColor.opacity(0.09))
    }

    private func expiringSoonBanner(_ snap: SnapshotSummary) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "clock.badge.exclamationmark")
                .foregroundStyle(.orange)
            Text("预授权索引将在 \(formatShortDuration(snap.remainingSeconds)) 后自动销毁，如需继续挂机可一键续期")
                .font(.system(size: 12))
            Spacer()
            Button("一键续期") {
                Task {
                    await service.runPreauthWithSavedDefaults(
                        vault: snap.vaultFilter.isEmpty ? nil : snap.vaultFilter,
                        tags: snap.tagsFilter.isEmpty ? nil : snap.tagsFilter.joined(separator: ",")
                    )
                }
            }
            .buttonStyle(.borderedProminent)
            .controlSize(.small)
            .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background(Color.orange.opacity(0.12))
    }

    private func preauthProgressTitle(_ prog: PreauthProgress) -> String {
        switch prog.phase {
        case "waiting_auth":
            return "正在等待 1Password 指纹确认（\(prog.scope)）…"
        case "saving":
            return "正在加密写入守护进程内存索引…"
        default:
            if prog.total > 0 {
                return "正在并发装载加密内存索引（\(prog.scope)）…"
            }
            return "正在获取 1Password 条目清单（\(prog.scope)）…"
        }
    }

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

    private func segmentedSelector(
        options: [(id: String, label: String)],
        selection: Binding<String>
    ) -> some View {
        HStack(spacing: 3) {
            ForEach(options, id: \.id) { opt in
                let isSelected = selection.wrappedValue == opt.id
                Button {
                    withAnimation(.easeInOut(duration: 0.14)) {
                        selection.wrappedValue = opt.id
                    }
                } label: {
                    Text(opt.label)
                        .font(.system(size: 12, weight: isSelected ? .semibold : .regular))
                        .lineLimit(1)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 5)
                        .background(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(isSelected ? Color.accentColor : Color.clear)
                        )
                        .foregroundStyle(isSelected ? Color.white : Color.primary)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
            }
        }
        .padding(3)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(Color.primary.opacity(0.06))
        )
    }

    private func choiceChip(_ label: String, selected: Bool, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            Text(label)
                .font(.system(size: 11.5, weight: selected ? .semibold : .regular))
                .padding(.horizontal, 10)
                .padding(.vertical, 4)
                .background(
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(selected ? Color.accentColor : Color.primary.opacity(0.06))
                )
                .foregroundStyle(selected ? .white : .primary)
        }
        .buttonStyle(.plain)
        .disabled(service.isBusy)
    }

    private func kpiCard(title: String, value: String, subtitle: String, accent: Color, icon: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text(title)
                    .font(.system(size: 11, weight: .medium))
                    .foregroundStyle(.secondary)
                Spacer()
                Image(systemName: icon)
                    .font(.system(size: 12))
                    .foregroundStyle(accent)
            }
            Text(value)
                .font(.system(size: 21, weight: .bold, design: .rounded))
                .monospacedDigit()
                .lineLimit(1)
                .minimumScaleFactor(0.8)
            Text(subtitle)
                .font(.system(size: 10.5))
                .foregroundStyle(.secondary)
                .lineLimit(1)
                .minimumScaleFactor(0.85)
        }
        .padding(12)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(cardBackground)
    }

    private func legendDot(color: Color, label: String) -> some View {
        HStack(spacing: 4) {
            Circle().fill(color).frame(width: 8, height: 8)
            Text(label).font(.system(size: 11)).foregroundStyle(.secondary)
        }
    }

    private func badgePill(_ text: String, color: Color) -> some View {
        Text(text)
            .font(.system(size: 10, weight: .semibold, design: .monospaced))
            .padding(.horizontal, 6)
            .padding(.vertical, 1.5)
            .background(Capsule().fill(color.opacity(0.15)))
            .foregroundStyle(color)
    }

    private func outcomeBadge(_ outcome: String) -> some View {
        let (text, color): (String, Color) = {
            switch outcome {
            case "hit": return ("免弹窗命中", .green)
            case "miss": return ("触发指纹", .orange)
            case "preauth": return ("全量预授权", .purple)
            case "keep": return ("锁屏保留", .teal)
            case "clear": return ("清空缓存", .blue)
            case "delete": return ("移出单条", .secondary)
            default: return (outcome, .secondary)
            }
        }()
        return Text(text)
            .font(.system(size: 10.5, weight: .semibold))
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(Capsule().fill(color.opacity(0.15)))
            .foregroundStyle(color)
    }

    private func topToast(_ msg: String, isError: Bool) -> some View {
        HStack(spacing: 6) {
            Image(systemName: isError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill")
            Text(msg).font(.system(size: 12))
            Spacer()
        }
        .foregroundStyle(isError ? Color.red : Color.green)
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background((isError ? Color.red : Color.green).opacity(0.1))
    }

    private func opUpgradeStrip(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 10) {
            Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.orange)
            Text("检测到官方 op 已更新：\(oldVer) → \(newVer)（未适配的新命令或新参数已自动直通官方 op）")
                .font(.system(size: 12))
            Spacer()
            Button("知道了") { Task { await service.acknowledgeOpVersion() } }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(service.isBusy)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .background(Color.orange.opacity(0.12))
    }

    private var cardBackground: some View {
        RoundedRectangle(cornerRadius: 10, style: .continuous)
            .fill(Color.primary.opacity(0.035))
            .overlay(
                RoundedRectangle(cornerRadius: 10, style: .continuous)
                    .stroke(Color.primary.opacity(0.06), lineWidth: 1)
            )
    }

    // MARK: - Formatting & Labels

    private func preauthScopeDescription(_ scope: String) -> String {
        switch scope {
        case "dev":
            return "仅包含：API 凭据、数据库、服务器、SSH 密钥、密码与登录账号"
        case "all":
            return "包含工作/开发全量 + 会员与奖励计划（仍严格排除银行卡、信用卡与个人证件）"
        default:
            return "包含：登录、API 凭据、数据库、服务器、SSH 密钥、密码、备忘录、软件许可、邮箱与路由"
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

    private func categoryColor(_ raw: String) -> Color {
        switch raw.uppercased().replacingOccurrences(of: " ", with: "_") {
        case "API_CREDENTIAL": return .purple
        case "DATABASE", "SERVER": return .orange
        case "SSH_KEY": return .teal
        case "LOGIN": return .blue
        case "SECURE_NOTE": return .indigo
        default: return .secondary
        }
    }

    private var lockPolicyShortValue: String {
        if let snap = service.status?.snapshot, snap.active, snap.keepOnLock {
            return "挂机保留"
        }
        return service.config.clearOnScreenLock ? "锁屏清空" : "手动清空"
    }

    private var lockPolicySubtitle: String {
        if let snap = service.status?.snapshot, snap.active, snap.keepOnLock {
            return "剩余 \(formatShortDuration(snap.remainingSeconds)) 到期自毁"
        }
        return service.config.clearOnScreenLock ? "休眠/锁屏 <1ms 擦除" : "到期或手动清空"
    }

    private var statusColor: Color {
        if !service.config.enabled { return .orange }
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var statusShortText: String {
        if !service.config.enabled { return "已暂停" }
        if service.status?.snapshot?.active == true { return "预授权生效中" }
        if service.status?.running == true { return "运行中" }
        return "待机"
    }

    private var overviewSubtitle: String {
        if let st = service.status, st.running {
            return "加密守护进程 v\(st.daemonVersion) 运行中 · 已持续 \(formatDuration(st.uptimeSeconds)) · 官方 op \(st.realOpVersion)"
        }
        return "守护进程待机中，首次调用 op 或点击一键预授权时自动拉起"
    }

    private var todayHitRateText: String {
        let h = service.status?.todayHits ?? 0
        let m = service.status?.todayMisses ?? 0
        let total = h + m
        guard total > 0 else { return "--" }
        return String(format: "%.0f%%", Double(h) / Double(total) * 100.0)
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

    private func formatDuration(_ secs: Int64) -> String {
        if secs < 60 { return "\(secs)s" }
        let mins = secs / 60
        if mins < 60 { return "\(mins)m" }
        let hrs = mins / 60
        let remMins = mins % 60
        return remMins == 0 ? "\(hrs)h" : "\(hrs)h\(remMins)m"
    }

    private func formatShortDuration(_ secs: Int64) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs % 3600 == 0 { return "\(secs / 3600)h" }
        if secs < 3600 { return "\(secs / 60)m" }
        let h = secs / 3600
        let m = (secs % 3600) / 60
        return m == 0 ? "\(h)h" : "\(h)h\(m)m"
    }

    private func formatBytes(_ bytes: Int) -> String {
        if bytes < 1024 { return "\(bytes)B" }
        if bytes < 1024 * 1024 {
            return String(format: "%.1fKB", Double(bytes) / 1024.0)
        }
        return String(format: "%.1fMB", Double(bytes) / (1024.0 * 1024.0))
    }
}
