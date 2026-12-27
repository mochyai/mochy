import Foundation
import MochyCore
import Observation
import os
import UIKit
import UserNotifications

/// Device-level state and lifecycle bridge (notification permission, reachability, push
/// registration, auth sync, and sign-out) injected via SwiftUI environment without exposing
/// the composition root to Feature or Shared views.
@Observable
@MainActor
final class AppDeviceController {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "AppDeviceController")

    var notificationStatus: UNAuthorizationStatus = .notDetermined
    var isOffline: Bool = false

    @ObservationIgnored var onRegisterPushDevice: @MainActor () async -> Void
    @ObservationIgnored var onUnregisterPushDevice: @MainActor () async -> Void
    @ObservationIgnored var onSignOut: @MainActor () async -> Void
    @ObservationIgnored var onAuthStateUpdated: @MainActor () async -> Void
    @ObservationIgnored var onRefreshCapabilities: @MainActor (_ force: Bool) async -> Void

    init(
        onRegisterPushDevice: @escaping @MainActor () async -> Void = {},
        onUnregisterPushDevice: @escaping @MainActor () async -> Void = {},
        onSignOut: @escaping @MainActor () async -> Void = {},
        onAuthStateUpdated: @escaping @MainActor () async -> Void = {},
        onRefreshCapabilities: @escaping @MainActor (_ force: Bool) async -> Void = { _ in }
    ) {
        self.onRegisterPushDevice = onRegisterPushDevice
        self.onUnregisterPushDevice = onUnregisterPushDevice
        self.onSignOut = onSignOut
        self.onAuthStateUpdated = onAuthStateUpdated
        self.onRefreshCapabilities = onRefreshCapabilities
    }

    func refreshNotificationStatus() async {
        let settings = await UNUserNotificationCenter.current().notificationSettings()
        notificationStatus = settings.authorizationStatus
    }

    func requestPushNotifications() async {
        let center = UNUserNotificationCenter.current()
        do {
            let granted = try await center.requestAuthorization(options: [.alert, .sound, .badge])
            await refreshNotificationStatus()
            if granted {
                UIApplication.shared.registerForRemoteNotifications()
            }
        } catch {
            Self.logger.error("Push authorization request failed: \(error.localizedDescription, privacy: .public)")
            await refreshNotificationStatus()
        }
    }

    /// Toggles system notifications and reconciles APNs device registration with the server.
    /// Returns a user-facing error message if OS notification permission was denied.
    func setSystemNotificationsEnabled(
        _ enabled: Bool,
        preferencesStore: PreferencesStore
    ) async -> String? {
        if !enabled {
            preferencesStore.systemNotifications = false
            await onUnregisterPushDevice()
            return nil
        }

        await requestPushNotifications()
        let isAuthorized: Bool = switch notificationStatus {
        case .authorized, .provisional, .ephemeral: true
        default: false
        }

        if isAuthorized {
            preferencesStore.systemNotifications = true
            await onRegisterPushDevice()
            return nil
        }

        preferencesStore.systemNotifications = false
        return "系统未允许通知，请在系统设置的「通知」里允许 Mochy"
    }

    func signOut() async {
        await onSignOut()
    }

    func syncAfterAuthChange() async {
        await onAuthStateUpdated()
    }

    func refreshCapabilities(force: Bool = false) async {
        await onRefreshCapabilities(force)
    }
}
