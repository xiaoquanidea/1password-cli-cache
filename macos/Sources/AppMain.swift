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

            func circlePath(radius: CGFloat) -> CGMutablePath {
                let p = CGMutablePath()
                p.addEllipse(in: CGRect(x: 9.0 - radius, y: 9.0 - radius, width: radius * 2.0, height: radius * 2.0))
                return p
            }

            func boltPath(scale: CGFloat = 1.0) -> CGMutablePath {
                // Crisp center-symmetric lightning bolt inside the vault ring (cache acceleration motif)
                let pts: [(CGFloat, CGFloat)] = [
                    (10.05, 5.15),
                    (6.55, 9.55),
                    (8.95, 9.55),
                    (7.95, 12.85),
                    (11.45, 8.45),
                    (9.05, 8.45),
                ]
                func pt(_ x: CGFloat, _ y: CGFloat) -> CGPoint {
                    CGPoint(x: 9.0 + (x - 9.0) * scale, y: 9.0 + (y - 9.0) * scale)
                }
                let p = CGMutablePath()
                p.move(to: pt(pts[0].0, pts[0].1))
                for i in 1..<pts.count {
                    p.addLine(to: pt(pts[i].0, pts[i].1))
                }
                p.closeSubpath()
                return p
            }

            switch state {
            case .preauthActive:
                // Outer vault ring + solid core with punched-out lightning bolt (distinct from official 1Password)
                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.35)
                ctx.addPath(circlePath(radius: 7.45))
                ctx.strokePath()

                let core = CGMutablePath()
                core.addPath(circlePath(radius: 5.35))
                core.addPath(boltPath(scale: 1.0))
                ctx.setFillColor(black.cgColor)
                ctx.addPath(core)
                ctx.fillPath(using: .evenOdd)

            case .running:
                // Crisp vault ring + solid lightning bolt
                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.45)
                ctx.addPath(circlePath(radius: 7.45))
                ctx.strokePath()

                ctx.setFillColor(black.cgColor)
                ctx.addPath(boltPath(scale: 1.06))
                ctx.fillPath()

            case .standby:
                // Quieter vault ring + subtle lightning bolt
                let muted = black.withAlphaComponent(0.55)
                ctx.setStrokeColor(muted.cgColor)
                ctx.setLineWidth(1.4)
                ctx.addPath(circlePath(radius: 7.45))
                ctx.strokePath()

                ctx.setFillColor(muted.cgColor)
                ctx.addPath(boltPath(scale: 1.06))
                ctx.fillPath()

            case .paused:
                // Muted vault ring + bolt with crisp diagonal slash
                ctx.setStrokeColor(black.withAlphaComponent(0.42).cgColor)
                ctx.setLineWidth(1.4)
                ctx.addPath(circlePath(radius: 7.45))
                ctx.strokePath()

                ctx.setFillColor(black.withAlphaComponent(0.35).cgColor)
                ctx.addPath(boltPath(scale: 1.06))
                ctx.fillPath()

                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.65)
                ctx.setLineCap(.round)
                ctx.move(to: CGPoint(x: 3.1, y: 14.9))
                ctx.addLine(to: CGPoint(x: 14.9, y: 3.1))
                ctx.strokePath()

            case .opVersionChanged, .attentionNeeded:
                // Vault ring + bolt + crisp top-right attention dot
                ctx.setStrokeColor(black.cgColor)
                ctx.setLineWidth(1.45)
                ctx.addPath(circlePath(radius: 7.45))
                ctx.strokePath()

                ctx.setFillColor(black.cgColor)
                ctx.addPath(boltPath(scale: 1.06))
                ctx.fillPath()

                // Clear small halo around notification dot so it reads cleanly
                ctx.saveGState()
                ctx.setBlendMode(.clear)
                ctx.addEllipse(in: CGRect(x: 11.3, y: 0.7, width: 6.0, height: 6.0))
                ctx.fillPath()
                ctx.restoreGState()

                ctx.setFillColor(black.cgColor)
                ctx.addEllipse(in: CGRect(x: 12.3, y: 1.7, width: 4.0, height: 4.0))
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
