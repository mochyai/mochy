import Foundation

/// Viewport layout tier driving compact stack vs regular split-shell presentation.
public enum AdaptiveViewportTier: String, Sendable, Equatable {
    case compact
    case regularMedium
    case regularExpanded
}

/// Physical hinge posture reported by the hosting window on foldable devices.
public enum AdaptiveHingePosture: Sendable, Equatable {
    case unavailable
    case closed
    case partiallyOpen(angleRadians: Double)
    case fullyOpen
}

/// Platform-neutral rectangle matching window coordinate space in points.
public struct AdaptiveRect: Sendable, Equatable {
    public let x: Double
    public let y: Double
    public let width: Double
    public let height: Double

    public var maxX: Double { x + width }
    public var maxY: Double { y + height }

    public init(x: Double, y: Double, width: Double, height: Double) {
        self.x = x
        self.y = y
        self.width = width
        self.height = height
    }
}

/// Logical leading/trailing point insets required to steer a content pane clear of a physical
/// vertical occluding hinge or positive-width unsnapped division band.
public struct AdaptiveHorizontalClearInset: Sendable, Equatable {
    public let start: Double
    public let end: Double

    public static let zero = AdaptiveHorizontalClearInset()

    public init(start: Double = 0, end: Double = 0) {
        self.start = start
        self.end = end
    }
}

/// Physical horizontal span `[left, right]` of a pane inside the window's coordinate space (`[0, width]`).
public struct AdaptiveHorizontalSpan: Sendable, Equatable {
    public let left: Double
    public let right: Double

    public var width: Double { max(0, right - left) }

    public init(left: Double, right: Double) {
        self.left = left
        self.right = right
    }
}

/// Inputs consumed by `AdaptiveLayoutCalculator.resolve(_:)`.
public struct AdaptiveLayoutInput: Sendable, Equatable {
    public let isRegularHorizontalSizeClass: Bool
    public let width: Double
    public let height: Double
    public let hinge: AdaptiveHingePosture
    public let divisionRegions: [AdaptiveRect]
    public let occlusionRegions: [AdaptiveRect]
    public let isRTL: Bool
    public let leadingSafeInset: Double
    public let trailingSafeInset: Double

    public init(
        isRegularHorizontalSizeClass: Bool,
        width: Double,
        height: Double,
        hinge: AdaptiveHingePosture = .unavailable,
        divisionRegions: [AdaptiveRect] = [],
        occlusionRegions: [AdaptiveRect] = [],
        isRTL: Bool = false,
        leadingSafeInset: Double = 0,
        trailingSafeInset: Double = 0
    ) {
        self.isRegularHorizontalSizeClass = isRegularHorizontalSizeClass
        self.width = width
        self.height = height
        self.hinge = hinge
        self.divisionRegions = divisionRegions
        self.occlusionRegions = occlusionRegions
        self.isRTL = isRTL
        self.leadingSafeInset = leadingSafeInset
        self.trailingSafeInset = trailingSafeInset
    }
}

/// Resolved adaptive layout metrics shared across shells, split views, and scroll surfaces.
public struct AdaptiveLayoutMetrics: Sendable, Equatable {
    public let tier: AdaptiveViewportTier
    public let width: Double
    public let height: Double
    public let hinge: AdaptiveHingePosture
    public let divisionRegions: [AdaptiveRect]
    public let occlusionRegions: [AdaptiveRect]
    public let isRTL: Bool
    public let leadingSafeInset: Double
    public let trailingSafeInset: Double
    public let verticalOcclusionRects: [AdaptiveRect]
    public let verticalDivisionRects: [AdaptiveRect]
    public let isMasterHingeSnapped: Bool
    public let masterColumnWidth: Double
    public let hingeExtraSeam: Double
    public let prefersOverlayMasterWhenExpanded: Bool

    public var isRegularShell: Bool { tier != .compact }
    public var isUltraNarrowCompact: Bool { width < 360 }
    public var isShortLandscapeCompact: Bool { !isRegularShell && height < 480 }
    public var verticalPositiveDivisionRects: [AdaptiveRect] {
        verticalDivisionRects.filter { $0.width > 0 }
    }
    public var verticalOcclusionBounds: AdaptiveRect? {
        verticalOcclusionRects.max(by: { $0.width < $1.width })
    }
    public var hasVerticalOcclusion: Bool { verticalOcclusionBounds != nil }
    public var shellEdge: Double { isRegularShell ? 8 : 12 }
    public var shellSeam: Double { 12 }
    public var chatReadingMaxWidth: Double { 784 }
    public var nearBottomScrollThreshold: Double { isRegularShell ? 220 : 400 }

    public var isPartiallyFolded: Bool {
        if case .partiallyOpen = hinge { return true }
        return false
    }

    public var isTabletopLandscapePose: Bool {
        guard isPartiallyFolded else { return false }
        return resolveHorizontalFoldBand() != nil
    }

    public static let compactDefault = AdaptiveLayoutCalculator.resolve(
        AdaptiveLayoutInput(isRegularHorizontalSizeClass: false, width: 390, height: 844)
    )
}
