import AppKit
import SwiftUI

struct PopoverView: View {
    @ObservedObject var service: CacheService
    let onOpenDashboard: () -> Void

    private let ttlPresets: [(label: String, value: String, seconds: Int64)] = [
        ("30m", "30m", 1800),
        ("2h", "2h", 7200),
        ("4h", "4h", 14400),
        ("8h", "8h", 28800),
        ("12h", "12h", 43200),
    ]

    var body: some View {
        VStack(alignment: .leading, spacing: 11) {
            headerSection
            if let st = service.status, st.opVersionChanged {
                opVersionBanner(from: st.knownOpVersion, to: st.realOpVersion)
            }
            metricsRow
            quickActionsSection
            Divider()
            quickTTLSection
            if let msg = service.feedbackMessage {
                feedbackBanner(msg, isError: service.feedbackIsError)
            }
            Divider()
            footerSection
        }
        .padding(14)
        .frame(width: 332)
        .task {
            await service.refresh()
            while !Task.isCancelled {
                let fastPoll = service.isPreauthRunning
                let ns: UInt64 = fastPoll ? 1_000_000_000 : 5_000_000_000
                try? await Task.sleep(nanoseconds: ns)
                guard !Task.isCancelled else { break }
                await service.refresh()
            }
        }
    }

    private var headerSection: some View {
        HStack(spacing: 10) {
            ZStack(alignment: .bottomTrailing) {
                Image(nsImage: NSApp.applicationIconImage)
                    .resizable()
                    .interpolation(.high)
                    .frame(width: 34, height: 34)
                Circle()
                    .fill(statusColor)
                    .frame(width: 9, height: 9)
                    .overlay(Circle().stroke(Color(nsColor: .windowBackgroundColor), lineWidth: 1.5))
                    .offset(x: 1, y: 1)
            }

            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 5) {
                    Text("1Password CLI Cache")
                        .font(.system(size: 13, weight: .semibold))
                    if let ver = service.status?.version, !ver.isEmpty {
                        Text("v\(ver)")
                            .font(.system(size: 10, design: .monospaced))
                            .foregroundStyle(.secondary)
                    }
                }
                HStack(spacing: 5) {
                    Circle().fill(statusColor).frame(width: 7, height: 7)
                    Text(statusSubtitle)
                        .font(.system(size: 11))
                        .foregroundStyle(.secondary)
                }
            }

            Spacer()

            Button {
                onOpenDashboard()
            } label: {
                Image(systemName: "macwindow")
                    .font(.system(size: 13))
            }
            .buttonStyle(.bordered)
            .controlSize(.small)
            .help("打开主界面")
        }
    }

    private func opVersionBanner(from oldVer: String, to newVer: String) -> some View {
        HStack(spacing: 6) {
            Image(systemName: "exclamationmark.triangle.fill")
                .font(.system(size: 11))
                .foregroundStyle(.orange)
            Text("op 已更新：\(oldVer) → \(newVer)")
                .font(.system(size: 11, weight: .medium))
            Spacer()
            Button("知道了") {
                Task { await service.acknowledgeOpVersion() }
            }
            .buttonStyle(.bordered)
            .controlSize(.mini)
            .disabled(service.isBusy)
        }
        .padding(7)
        .background(RoundedRectangle(cornerRadius: 7).fill(Color.orange.opacity(0.12)))
    }

    private var metricsRow: some View {
        HStack(spacing: 8) {
            metricCard(title: "今日已省指纹", value: "\(service.status?.todayHits ?? 0)", sub: "今日授权 \(service.status?.todayMisses ?? 0)")
            if let snap = service.status?.snapshot, snap.active {
                metricCard(title: "预授权索引", value: "\(snap.itemCount) 条", sub: "剩余 \(formatShortDuration(snap.remainingSeconds))")
            } else {
                metricCard(title: "当前缓存", value: "\(service.status?.entries ?? 0)", sub: "上限 \(service.config.maxEntries)")
            }
            metricCard(title: "有效期", value: formatShortDuration(service.config.ttlSeconds), sub: "列表 \(formatShortDuration(service.config.listTTLSeconds))")
        }
    }

    private func metricCard(title: String, value: String, sub: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(title).font(.system(size: 10)).foregroundStyle(.secondary)
            Text(value).font(.system(size: 15, weight: .semibold, design: .rounded)).monospacedDigit()
            Text(sub).font(.system(size: 9.5)).foregroundStyle(.tertiary).lineLimit(1)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(.horizontal, 8)
        .padding(.vertical, 6)
        .background(RoundedRectangle(cornerRadius: 8).fill(Color.primary.opacity(0.045)))
    }

    private var quickActionsSection: some View {
        VStack(spacing: 8) {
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
                Text("启用内存缓存").font(.system(size: 12, weight: .medium))
            }
            .toggleStyle(.switch)
            .controlSize(.small)
            .disabled(service.isBusy)

            HStack(spacing: 7) {
                Button {
                    onOpenDashboard()
                } label: {
                    Label("打开主界面", systemImage: "rectangle.grid.2x2")
                        .font(.system(size: 11.5, weight: .medium))
                        .frame(maxWidth: .infinity)
                }
                .buttonStyle(.borderedProminent)
                .controlSize(.small)

                Button {
                    Task { await service.runPreauthWithSavedDefaults() }
                } label: {
                    if service.isPreauthRunning {
                        ProgressView().controlSize(.small)
                    } else {
                        Label("一键预授权", systemImage: "bolt.shield.fill")
                            .font(.system(size: 11.5, weight: .medium))
                    }
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .help("按 1 次指纹预授权（当前默认：\(service.preauthQuickLabel)，自动跳过银行卡/证件）")
                .disabled(service.isPreauthRunning || service.isBusy || !service.config.enabled)

                Button {
                    Task { await service.clearCache() }
                } label: {
                    Image(systemName: "trash")
                        .font(.system(size: 11.5))
                }
                .buttonStyle(.bordered)
                .tint(((service.status?.entries ?? 0) > 0 || service.status?.snapshot?.active == true) ? .orange : .secondary)
                .controlSize(.small)
                .help("清空全部缓存")
                .disabled(service.isBusy)
            }
        }
    }

    private var quickTTLSection: some View {
        VStack(alignment: .leading, spacing: 5) {
            Text("快捷切换单条缓存时长")
                .font(.system(size: 11, weight: .medium))
                .foregroundStyle(.secondary)
            HStack(spacing: 5) {
                ForEach(ttlPresets, id: \.value) { preset in
                    Button {
                        Task { await service.updateConfig(ttl: preset.value, notice: "单条缓存已设为 \(preset.label)") }
                    } label: {
                        let selected = service.config.ttlSeconds == preset.seconds
                        Text(preset.label)
                            .font(.system(size: 11, weight: selected ? .semibold : .regular))
                            .frame(maxWidth: .infinity)
                            .padding(.vertical, 3.5)
                            .background(RoundedRectangle(cornerRadius: 6).fill(selected ? Color.accentColor : Color.primary.opacity(0.06)))
                            .foregroundStyle(selected ? Color.white : Color.primary)
                    }
                    .buttonStyle(.plain)
                    .disabled(service.isBusy)
                }
            }
        }
    }

    private func feedbackBanner(_ msg: String, isError: Bool) -> some View {
        HStack(spacing: 6) {
            Image(systemName: isError ? "exclamationmark.triangle.fill" : "checkmark.circle.fill").font(.system(size: 11))
            Text(msg).font(.system(size: 11)).lineLimit(2)
            Spacer()
        }
        .foregroundStyle(isError ? Color.red : Color.green)
        .padding(.horizontal, 8)
        .padding(.vertical, 5)
        .background(RoundedRectangle(cornerRadius: 6).fill((isError ? Color.red : Color.green).opacity(0.1)))
    }

    private var footerSection: some View {
        HStack(spacing: 10) {
            if let opVer = service.status?.realOpVersion, !opVer.isEmpty {
                Text("op \(opVer)")
                    .font(.system(size: 10.5, design: .monospaced))
                    .foregroundStyle(.tertiary)
            }
            Spacer()
            Menu("退出") {
                Button("仅退出菜单栏（后台缓存继续）") {
                    NSApplication.shared.terminate(nil)
                }
                Button("退出并停止后台缓存") {
                    service.stopDaemonAndQuit()
                }
            }
            .menuStyle(.borderlessButton)
            .fixedSize()
            .font(.system(size: 11))
        }
    }

    private var statusColor: Color {
        if !service.config.enabled { return .orange }
        if service.status?.running == true { return .green }
        return .secondary
    }

    private var statusSubtitle: String {
        if !service.config.enabled { return "缓存已暂停" }
        if let prog = service.status?.preauthProgress, prog.running {
            if prog.total > 0 {
                return "正在装载预授权：\(prog.loaded)/\(prog.total) 条…"
            }
            return prog.phase == "waiting_auth" ? "等待指纹确认…" : "正在读取条目清单…"
        }
        if let snap = service.status?.snapshot, snap.active {
            return snap.keepOnLock ? "挂机预授权中 · \(snap.itemCount) 条（锁屏保留）" : "预授权生效中 · \(snap.itemCount) 条"
        }
        if service.status?.running == true {
            return service.config.clearOnScreenLock ? "运行中 · 锁屏同步清空" : "运行中 · 锁屏不自动清空"
        }
        return "待机（按需自启）"
    }

    private func formatShortDuration(_ secs: Int64) -> String {
        if secs < 60 { return "\(secs)s" }
        if secs % 3600 == 0 { return "\(secs / 3600)h" }
        if secs < 3600 { return "\(secs / 60)m" }
        let h = secs / 3600
        let m = (secs % 3600) / 60
        return m == 0 ? "\(h)h" : "\(h)h\(m)m"
    }
}
