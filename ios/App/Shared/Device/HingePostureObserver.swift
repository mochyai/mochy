import MochyCore
import SwiftUI
import UIKit

/// Immutable snapshot of foldable hinge posture and active reserved regions in window coordinates.
struct AdaptivePostureSnapshot: Equatable, Sendable {
    var hinge: AdaptiveHingePosture
    var divisionRegions: [CGRect]
    var occlusionRegions: [CGRect]
    var leadingSafeInset: Double
    var trailingSafeInset: Double

    static let unavailable = AdaptivePostureSnapshot(
        hinge: .unavailable,
        divisionRegions: [],
        occlusionRegions: [],
        leadingSafeInset: 0,
        trailingSafeInset: 0
    )

    var adaptiveDivisionRects: [AdaptiveRect] {
        divisionRegions.map(Self.toAdaptiveRect)
    }

    var adaptiveOcclusionRects: [AdaptiveRect] {
        occlusionRegions.map(Self.toAdaptiveRect)
    }

    private static func toAdaptiveRect(_ rect: CGRect) -> AdaptiveRect {
        AdaptiveRect(
            x: Double(rect.origin.x),
            y: Double(rect.origin.y),
            width: Double(rect.size.width),
            height: Double(rect.size.height)
        )
    }
}

/// Observes foldable hinge posture (`UIHingeInteraction`) and active `.division`/`.occlusion`
/// reserved regions on iOS 27.1+, falling back to `.unavailable` with empty regions on iOS 26.
private struct AdaptivePostureHostView: UIViewRepresentable {
    let onSnapshotChange: (AdaptivePostureSnapshot) -> Void

    func makeUIView(context: Context) -> AdaptivePostureObserverUIView {
        let view = AdaptivePostureObserverUIView()
        view.onSnapshotChange = onSnapshotChange
        return view
    }

    func updateUIView(_ uiView: AdaptivePostureObserverUIView, context: Context) {
        uiView.onSnapshotChange = onSnapshotChange
        uiView.refreshRegionsIfNeeded()
    }
}

@MainActor
private final class AdaptivePostureObserverUIView: UIView {
    var onSnapshotChange: ((AdaptivePostureSnapshot) -> Void)?

    private var currentHinge: AdaptiveHingePosture = .unavailable
    private var lastEmittedSnapshot: AdaptivePostureSnapshot?
    private var hasPendingEmission = false
    private var installedHingeInteraction: AnyObject?

    override init(frame: CGRect) {
        super.init(frame: frame)
        isUserInteractionEnabled = false
        backgroundColor = .clear
        installHingeObserverIfAvailable()
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func didMoveToWindow() {
        super.didMoveToWindow()
        refreshRegionsIfNeeded()
    }

    override func layoutSubviews() {
        super.layoutSubviews()
        refreshRegionsIfNeeded()
    }

    override func safeAreaInsetsDidChange() {
        super.safeAreaInsetsDidChange()
        refreshRegionsIfNeeded()
    }

    func refreshRegionsIfNeeded() {
        scheduleSnapshotEmission()
    }

    private func installHingeObserverIfAvailable() {
        if #available(iOS 27.1, *) {
            let interaction = UIHingeInteraction { [weak self] _, update in
                guard let self else { return }
                self.currentHinge = Self.mapHinge(update.hinge)
                self.scheduleSnapshotEmission()
            }
            addInteraction(interaction)
            installedHingeInteraction = interaction
        }
    }

    private func scheduleSnapshotEmission() {
        guard !hasPendingEmission else { return }
        hasPendingEmission = true
        Task { @MainActor [weak self] in
            guard let self else { return }
            self.hasPendingEmission = false
            self.emitSnapshotIfChanged()
        }
    }

    private func emitSnapshotIfChanged() {
        let next = currentSnapshot()
        guard next != lastEmittedSnapshot else { return }
        lastEmittedSnapshot = next
        onSnapshotChange?(next)
    }

    private func currentHorizontalSafeInsets() -> (leading: Double, trailing: Double) {
        let insets = window?.safeAreaInsets ?? safeAreaInsets
        let left = insets.left.isFinite ? max(0, Double(insets.left)) : 0
        let right = insets.right.isFinite ? max(0, Double(insets.right)) : 0
        if effectiveUserInterfaceLayoutDirection == .rightToLeft {
            return (leading: right, trailing: left)
        }
        return (leading: left, trailing: right)
    }

    private func currentSnapshot() -> AdaptivePostureSnapshot {
        let safeInsets = currentHorizontalSafeInsets()
        guard #available(iOS 27.1, *), window != nil, bounds.width > 0, bounds.height > 0 else {
            return AdaptivePostureSnapshot(
                hinge: currentHinge,
                divisionRegions: [],
                occlusionRegions: [],
                leadingSafeInset: safeInsets.leading,
                trailingSafeInset: safeInsets.trailing
            )
        }
        let divisions = activeFrames(for: .division)
        let occlusions = activeFrames(for: .occlusion)
        return AdaptivePostureSnapshot(
            hinge: currentHinge,
            divisionRegions: divisions,
            occlusionRegions: occlusions,
            leadingSafeInset: safeInsets.leading,
            trailingSafeInset: safeInsets.trailing
        )
    }

    @available(iOS 27.1, *)
    private func activeFrames(for kind: UIView.ReservedRegion.Kind) -> [CGRect] {
        reservedRegions(kind: kind)
            .filter { region in
                guard region.isActive else { return false }
                if kind == .division {
                    return region.frame.width > 0 || region.frame.height > 0
                }
                return region.frame.width > 0 && region.frame.height > 0
            }
            .map { convert($0.frame, to: window) }
    }

    @available(iOS 27.1, *)
    private static func mapHinge(_ hinge: UIHinge?) -> AdaptiveHingePosture {
        guard let hinge else { return .unavailable }
        switch hinge.status {
        case .unknown:
            return .unavailable
        case .closed:
            return .closed
        case .partiallyOpen:
            return .partiallyOpen(angleRadians: Double(hinge.angle))
        case .fullyOpen:
            return .fullyOpen
        @unknown default:
            return .unavailable
        }
    }
}

private struct AdaptivePostureObserverModifier: ViewModifier {
    @Environment(\.horizontalSizeClass) private var horizontalSizeClass
    @Environment(\.layoutDirection) private var layoutDirection
    @State private var viewportSize: CGSize = .zero
    @State private var snapshot: AdaptivePostureSnapshot = .unavailable

    private var resolvedMetrics: AdaptiveLayoutMetrics {
        guard viewportSize.width > 0, viewportSize.height > 0 else {
            return .compactDefault
        }
        return AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                isRegularHorizontalSizeClass: horizontalSizeClass == .regular,
                width: Double(viewportSize.width),
                height: Double(viewportSize.height),
                hinge: snapshot.hinge,
                divisionRegions: snapshot.adaptiveDivisionRects,
                occlusionRegions: snapshot.adaptiveOcclusionRects,
                isRTL: layoutDirection == .rightToLeft,
                leadingSafeInset: snapshot.leadingSafeInset,
                trailingSafeInset: snapshot.trailingSafeInset
            )
        )
    }

    func body(content: Content) -> some View {
        content
            .background {
                AdaptivePostureHostView { next in
                    snapshot = next
                }
                .onGeometryChange(for: CGSize.self) { proxy in
                    proxy.size
                } action: { newSize in
                    updateViewportSize(newSize)
                }
                .ignoresSafeArea()
                .allowsHitTesting(false)
                .accessibilityHidden(true)
            }
            .environment(\.mochyAdaptiveMetrics, resolvedMetrics)
    }

    private func updateViewportSize(_ newSize: CGSize) {
        guard newSize.width > 0, newSize.height > 0, newSize != viewportSize else { return }
        viewportSize = newSize
    }
}

extension View {
    /// Observes window geometry, horizontal size class, foldable hinge state, and active
    /// reserved regions, injecting Mochy's adaptive layout values into the environment.
    func mochyObserveAdaptivePosture() -> some View {
        modifier(AdaptivePostureObserverModifier())
    }
}
