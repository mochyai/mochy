import Foundation
import UIKit
import UserNotifications

@MainActor
final class MochyAppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    private var pendingAPNsToken: String?
    private var pendingBranchID: String?

    var onAPNsToken: ((String) -> Void)? {
        didSet {
            if let handler = onAPNsToken, let token = pendingAPNsToken {
                pendingAPNsToken = nil
                handler(token)
            }
        }
    }

    var onOpenBranchFromNotification: ((String) -> Void)? {
        didSet {
            if let handler = onOpenBranchFromNotification, let branchId = pendingBranchID {
                pendingBranchID = nil
                handler(branchId)
            }
        }
    }

    var activeViewedBranchId: (() -> String?)?

    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        return true
    }

    func application(
        _ application: UIApplication,
        didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data
    ) {
        let hex = deviceToken.map { String(format: "%02x", $0) }.joined()
        if let onAPNsToken {
            onAPNsToken(hex)
        } else {
            pendingAPNsToken = hex
        }
    }

    func application(
        _ application: UIApplication,
        didFailToRegisterForRemoteNotificationsWithError error: Error
    ) {
        // Simulator and unsigned dev builds do not provide APNs tokens; keep app fully functional.
    }

    // Suppress foreground alert when the user is already viewing the exact branch (runs.md §9).
    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        let branchId = Self.extractBranchID(from: notification.request.content.userInfo)
        let current = await MainActor.run { self.activeViewedBranchId?() }
        if let branchId, let current, branchId == current {
            return []
        }
        return [.banner, .sound, .badge]
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        guard let branchId = Self.extractBranchID(from: response.notification.request.content.userInfo) else {
            return
        }
        await MainActor.run {
            if let handler = self.onOpenBranchFromNotification {
                handler(branchId)
            } else {
                self.pendingBranchID = branchId
            }
        }
    }

    private nonisolated static func extractBranchID(from userInfo: [AnyHashable: Any]) -> String? {
        if let mochy = userInfo["mochy"] as? [AnyHashable: Any],
           let nested = mochy["branch_id"] as? String,
           !nested.isEmpty {
            return nested
        }
        if let topLevel = userInfo["branch_id"] as? String, !topLevel.isEmpty {
            return topLevel
        }
        return nil
    }
}
