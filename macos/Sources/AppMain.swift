import AppKit
import Carbon
import SwiftUI
import UserNotifications

private let reopenDashboardNotification = NSNotification.Name("com.xiaoquanidea.onepassword-cli-cache.openDashboard")

@MainActor
final class DashboardWindowManager: NSObject, NSWindowDelegate {
    static let shared = DashboardWindowManager()
    private var window: NSWindow?

    func show(service: CacheService) {
        if let existing = window {
            NSApp.setActivationPolicy(.regular)
            DispatchQueue.main.async {
                if existing.isMiniaturized {
                    existing.deminiaturize(nil)
                }
                existing.makeKeyAndOrderFront(nil)
                NSApp.activate(ignoringOtherApps: true)
            }
            return
        }

        let hosting = NSHostingController(rootView: DashboardView(service: service))
        let win = NSWindow(contentViewController: hosting)
        win.title = "1Password CLI Cache"
        win.setContentSize(NSSize(width: 900, height: 620))
        win.minSize = NSSize(width: 820, height: 560)
        win.styleMask = [.titled, .closable, .miniaturizable, .resizable, .fullSizeContentView]
        win.titlebarAppearsTransparent = false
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
struct OnePasswordCLICacheApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) var appDelegate
    @ObservedObject private var service = AppStore.service

    var body: some Scene {
        MenuBarExtra {
            PopoverView(service: service) {
                DashboardWindowManager.shared.show(service: service)
            }
        } label: {
            Image(systemName: service.menuBarIconName)
                .accessibilityLabel("1Password CLI Cache")
        }
        .menuBarExtraStyle(.window)
    }
}
