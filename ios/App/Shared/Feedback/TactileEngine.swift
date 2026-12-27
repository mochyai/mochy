import Foundation
import Observation
import UIKit

/// Crisp, restrained physical feedback engine.
/// Never triggers on streaming tokens; only on meaningful tactile state boundaries.
@Observable
@MainActor
public final class TactileEngine {
    private let isEnabledProvider: @MainActor () -> Bool

    public var isEnabled: Bool { isEnabledProvider() }

    private let lightImpact = UIImpactFeedbackGenerator(style: .light)
    private let mediumImpact = UIImpactFeedbackGenerator(style: .medium)
    private let rigidImpact = UIImpactFeedbackGenerator(style: .rigid)
    private let selectionGenerator = UISelectionFeedbackGenerator()
    private let notificationGenerator = UINotificationFeedbackGenerator()

    public init(isEnabled: @escaping @MainActor () -> Bool = { true }) {
        self.isEnabledProvider = isEnabled
        prepare()
    }

    public func prepare() {
        lightImpact.prepare()
        mediumImpact.prepare()
        rigidImpact.prepare()
        selectionGenerator.prepare()
        notificationGenerator.prepare()
    }

    public func sendLanding() {
        guard isEnabled else { return }
        lightImpact.impactOccurred(intensity: 0.78)
        lightImpact.prepare()
    }

    public func thinkingDetent() {
        guard isEnabled else { return }
        rigidImpact.impactOccurred(intensity: 0.55)
        rigidImpact.prepare()
    }

    public func modeToggle() {
        guard isEnabled else { return }
        lightImpact.impactOccurred(intensity: 0.65)
        lightImpact.prepare()
    }

    public func swipeThresholdSnap() {
        guard isEnabled else { return }
        mediumImpact.impactOccurred(intensity: 0.65)
        mediumImpact.prepare()
    }

    public func branchSwitchTick() {
        guard isEnabled else { return }
        selectionGenerator.selectionChanged()
        selectionGenerator.prepare()
    }

    public func contextMenuLift() {
        guard isEnabled else { return }
        mediumImpact.impactOccurred(intensity: 0.5)
        mediumImpact.prepare()
    }

    /// Gentle double-pulse nudge when AskUserQuestion or mount approval needs input.
    public func questionNudge() {
        guard isEnabled else { return }
        lightImpact.impactOccurred(intensity: 0.60)
        Task { @MainActor [weak self] in
            do { try await Task.sleep(for: .milliseconds(115)) } catch { return }
            guard let self, self.isEnabled else { return }
            self.lightImpact.impactOccurred(intensity: 0.85)
            self.lightImpact.prepare()
        }
    }

    public func runEnded(succeeded: Bool) {
        guard isEnabled else { return }
        notificationGenerator.notificationOccurred(succeeded ? .success : .warning)
        notificationGenerator.prepare()
    }
}
