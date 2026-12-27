import MochyCore
import SwiftUI

private struct MochyAdaptiveMetricsKey: EnvironmentKey {
    static let defaultValue: AdaptiveLayoutMetrics = .compactDefault
}

public extension AdaptiveLayoutMetrics {
    var divisionCGRects: [CGRect] {
        divisionRegions.map { CGRect(x: $0.x, y: $0.y, width: $0.width, height: $0.height) }
    }

    var occlusionCGRects: [CGRect] {
        occlusionRegions.map { CGRect(x: $0.x, y: $0.y, width: $0.width, height: $0.height) }
    }
}

public extension EnvironmentValues {
    var mochyAdaptiveMetrics: AdaptiveLayoutMetrics {
        get { self[MochyAdaptiveMetricsKey.self] }
        set { self[MochyAdaptiveMetricsKey.self] = newValue }
    }
}
