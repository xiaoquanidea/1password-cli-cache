import AppKit
import Carbon
import SwiftUI
import UserNotifications

private let reopenDashboardNotification = NSNotification.Name("com.xiaoquanidea.1password-cli-cache.openDashboard")

// MARK: - Bespoke Vault Ring Menu Bar Template Icon

enum MenuBarIconState: Hashable {
    case opVersionChanged
    case attentionNeeded
    case paused
    case preauthActive
    case running
    case standby
}

@MainActor
enum MenuBarIconRenderer {
    private static var cache: [MenuBarIconState: NSImage] = [:]

    static func state(for service: CacheService) -> MenuBarIconState {
        if service.status?.opVersionChanged == true { return .opVersionChanged }
        if !service.config.enabled { return .paused }
        if service.status?.snapshot?.active == true { return .preauthActive }
        if service.needsPreauthAttention { return .attentionNeeded }
        if service.status?.running == true { return .running }
        return .standby
    }

    static func image(for state: MenuBarIconState) -> NSImage {
        if let cached = cache[state] {
            return cached
        }
        let img = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { _ in
            guard let ctx = NSGraphicsContext.current?.cgContext else { return false }
            ctx.setAllowsAntialiasing(true)
            ctx.setShouldAntialias(true)

            let black = NSColor.black

            func shieldPath(inset: CGFloat = 0) -> CGMutablePath {
                // Crisp Apple-style geometric security shield centered in 18x18 canvas
                let p = CGMutablePath()
                let topY: CGFloat = 1.65 + inset
                let shoulderY: CGFloat = 4.05 + inset * 0.7
                let leftX: CGFloat = 2.85 + inset
                let rightX: CGFloat = 15.15 - inset
                let midX: CGFloat = 9.0
                let curveStartY: CGFloat = 8.95
                let bottomY: CGFloat = 16.45 - inset

                p.move(to: CGPoint(x: midX, y: topY))
                p.addLine(to: CGPoint(x: rightX, y: shoulderY))
                p.addLine(to: CGPoint(x: rightX, y: curveStartY))
                p.addCurve(
                    to: CGPoint(x: midX, y: bottomY),
                    control1: CGPoint(x: rightX, y: 12.65 - inset * 0.4),
                    control2: CGPoint(x: 12.15 - inset * 0.3, y: 15.35 - inset * 0.6)
                )
                p.addCurve(
                    to: CGPoint(x: leftX, y: curveStartY),
                    control1: CGPoint(x: 5.85 + inset * 0.3, y: 15.35 - inset * 0.6),
                    control2: CGPoint(x: leftX, y: 12.65 - inset * 0.4)
                )
                p.addLine(to: CGPoint(x: leftX, y: shoulderY))
                p.closeSubpath()
                return p
            }

            func keyholePath() -> CGMutablePath {
                // Crisp minimal geometric keyhole centered inside the shield
                let p = CGMutablePath()
                let headCenter = CGPoint(x: 9.0, y: 7.55)
                let headR: CGFloat = 1.82
                let stemHalfBot: CGFloat = 1.15
                let stemTopY: CGFloat = 8.65
                let stemBotY: CGFloat = 11.95
                let botCornerR: CGFloat = 0.78

                let startAngle = asin(min(max((stemTopY - headCenter.y) / headR, -1), 1))
                p.addArc(
                    center: headCenter,
                    radius: headR,
                    startAngle: startAngle,
                    endAngle: .pi - startAngle,
                    clockwise: true
                )
                p.addLine(to: CGPoint(x: 9.0 - stemHalfBot, y: stemBotY - botCornerR))
                p.addQuadCurve(
                    to: CGPoint(x: 9.0 - stemHalfBot + botCornerR, y: stemBotY),
                    control: CGPoint(x: 9.0 - stemHalfBot, y: stemBotY)
                )
                p.addLine(to: CGPoint(x: 9.0 + stemHalfBot - botCornerR, y: stemBotY))
                p.addQuadCurve(
                    to: CGPoint(x: 9.0 + stemHalfBot, y: stemBotY - botCornerR),
                    control: CGPoint(x: 9.0 + stemHalfBot, y: stemBotY)
                )
                p.closeSubpath()
                return p
            }

            switch state {
            case .preauthActive:
                // Solid shield emblem with crisp punched-out keyhole (even-odd rule)
                let combined = CGMutablePath()
                combined.addPath(shieldPath(inset: 0))
                combined.addPath(keyholePath())
                ctx.setFillColor(black.cgColor)
                ctx.addPath(combined)
                ctx.fillPath(using: .evenOdd)

            case .running:
                // Crisp outline shield + solid keyhole
                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.6)
                ctx.setLineJoin(.round)
                ctx.addPath(shieldPath(inset: 0.65))
                ctx.strokePath()

                ctx.setFillColor(black.cgColor)
                ctx.addPath(keyholePath())
                ctx.fillPath()

            case .standby:
                // Quieter outline shield + subtle keyhole
                let muted = black.withAlphaComponent(0.56)
                ctx.setStrokeColor(muted.cgColor)
                ctx.setLineWidth(1.45)
                ctx.setLineJoin(.round)
                ctx.addPath(shieldPath(inset: 0.65))
                ctx.strokePath()

                ctx.setFillColor(muted.cgColor)
                ctx.addPath(keyholePath())
                ctx.fillPath()

            case .paused:
                // Muted shield outline with crisp diagonal slash
                ctx.setStrokeColor(black.withAlphaComponent(0.42).cgColor)
                ctx.setLineWidth(1.45)
                ctx.setLineJoin(.round)
                ctx.addPath(shieldPath(inset: 0.65))
                ctx.strokePath()

                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.65)
                ctx.setLineCap(.round)
                ctx.move(to: CGPoint(x: 3.1, y: 14.9))
                ctx.addLine(to: CGPoint(x: 14.9, y: 3.1))
                ctx.strokePath()

            case .opVersionChanged, .attentionNeeded:
                // Outline shield + keyhole + crisp top-right notification/attention dot
                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.55)
                ctx.setLineJoin(.round)
                ctx.addPath(shieldPath(inset: 0.65))
                ctx.strokePath()

                ctx.setFillColor(black.cgColor)
                ctx.addPath(keyholePath())
                ctx.fillPath()

                // Clear small halo around notification dot so it reads cleanly
                ctx.saveGState()
                ctx.setBlendMode(.clear)
                ctx.addEllipse(in: CGRect(x: 11.7, y: 1.0, width: 5.5, height: 5.5))
                ctx.fillPath()
                ctx.restoreGState()

                ctx.setFillColor(black.cgColor)
                ctx.addEllipse(in: CGRect(x: 12.45, y: 1.75, width: 4.0, height: 4.0))
                ctx.fillPath()
            }

            return true
        }
        img.isTemplate = true
        cache[state] = img
        return img
    }
}

// MARK: - Window Manager (macOS Tahoe Liquid Glass Chrome)

@MainActor
final class DashboardWindowManager: NSObject, NSWindowDelegate {
    static let shared = DashboardWindowManager()
    private var window: NSWindow?

    func show(service: CacheService) {
        if let existing = window {
            existing.appearance = service.appearanceMode.nsAppearance
            NSApp.setActivationPolicy(.regular)
            Task { await service.refresh() }
            DispatchQueue.main.async {
                if existing.isMiniaturized {
                    existing.deminiaturize(nil)
                }
                existing.makeKeyAndOrderFront(nil)
                NSApp.activate(ignoringOtherApps: true)
            }
            return
        }

        let hosting = NSHostingController(rootView: DashboardView(service: service) { [weak self] title in
            self?.window?.title = title
        })
        let win = NSWindow(contentViewController: hosting)
        win.appearance = service.appearanceMode.nsAppearance
        win.title = DashboardTab.overview.title(en: service.isEnglish)
        win.setContentSize(NSSize(width: 980, height: 660))
        win.minSize = NSSize(width: 840, height: 580)
        win.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        win.titleVisibility = .hidden
        win.titlebarAppearsTransparent = true
        win.isMovableByWindowBackground = true
        win.isOpaque = true
        win.backgroundColor = .windowBackgroundColor
        win.hasShadow = true
        win.isReleasedWhenClosed = false
        win.center()
        win.delegate = self

        self.window = win
        NSApp.setActivationPolicy(.regular)
        DispatchQueue.main.async {
            win.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
        }
    }

    func windowWillClose(_ notification: Notification) {
        // Quietly return to menu-bar-only mode when main window closes so Dock stays clean
        // while lock-screen auto-clear stays active in the background.
        DispatchQueue.main.async { [weak self] in
            guard self?.window?.isVisible != true else { return }
            NSApp.setActivationPolicy(.accessory)
        }
    }
}

@MainActor
enum AppStore {
    static let service = CacheService()
}

final class AppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    private var reopenObserver: NSObjectProtocol?

    func applicationDidFinishLaunching(_ notification: Notification) {
        if let icon = Bundle.main.image(forResource: "AppIcon") {
            NSApp.applicationIconImage = icon
        }

        let isBackgroundLaunch = CommandLine.arguments.contains("--background") || Self.launchedAsLoginItem()

        if let bundleID = Bundle.main.bundleIdentifier {
            let others = NSRunningApplication.runningApplications(withBundleIdentifier: bundleID)
                .filter { $0.processIdentifier != ProcessInfo.processInfo.processIdentifier }
            if !others.isEmpty {
                if !isBackgroundLaunch {
                    DistributedNotificationCenter.default().postNotificationName(
                        reopenDashboardNotification,
                        object: nil,
                        userInfo: nil,
                        deliverImmediately: true
                    )
                }
                NSApplication.shared.terminate(nil)
                return
            }
        }

        if Bundle.main.bundleURL.pathExtension == "app" && Bundle.main.bundleIdentifier != nil {
            UNUserNotificationCenter.current().delegate = self
        }

        // Start initial status refresh only after confirming we are the single live instance.
        MainActor.assumeIsolated {
            AppStore.service.applyAppearance()
            AppStore.service.start()
        }

        reopenObserver = DistributedNotificationCenter.default().addObserver(
            forName: reopenDashboardNotification,
            object: nil,
            queue: .main
        ) { _ in
            MainActor.assumeIsolated {
                DashboardWindowManager.shared.show(service: AppStore.service)
            }
        }

        if !isBackgroundLaunch {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) {
                MainActor.assumeIsolated {
                    DashboardWindowManager.shared.show(service: AppStore.service)
                }
            }
        }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        MainActor.assumeIsolated {
            DashboardWindowManager.shared.show(service: AppStore.service)
        }
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        MainActor.assumeIsolated {
            AppStore.service.handleAppWillTerminate()
        }
    }

    // Ensure 15-minute preauth expiry banners also display when Dashboard is in foreground.
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification,
        withCompletionHandler completionHandler: @escaping (UNNotificationPresentationOptions) -> Void
    ) {
        completionHandler([.banner])
    }

    private static func launchedAsLoginItem() -> Bool {
        guard let event = NSAppleEventManager.shared().currentAppleEvent else {
            return false
        }
        guard event.eventID == kAEOpenApplication else {
            return false
        }
        if let propData = event.paramDescriptor(forKeyword: keyAEPropData) {
            return propData.enumCodeValue == keyAELaunchedAsLogInItem
        }
        return false
    }

    deinit {
        if let reopenObserver {
            DistributedNotificationCenter.default().removeObserver(reopenObserver)
        }
    }
}

@main
struct CLICacheApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) var appDelegate
    @ObservedObject private var service = AppStore.service

    var body: some Scene {
        MenuBarExtra {
            PopoverView(service: service) {
                DashboardWindowManager.shared.show(service: service)
            }
        } label: {
            Image(nsImage: MenuBarIconRenderer.image(for: MenuBarIconRenderer.state(for: service)))
                .accessibilityLabel("1Password CLI Cache")
        }
        .menuBarExtraStyle(.window)
    }
}
