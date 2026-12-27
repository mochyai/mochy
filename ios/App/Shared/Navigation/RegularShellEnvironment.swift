import SwiftUI

private struct MochyRegularBottomSafeInsetKey: EnvironmentKey {
    static let defaultValue: CGFloat = 0
}

private struct MochySupportsDockedInspectorKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

private struct MochyIsCoveredByOverlayMasterKey: EnvironmentKey {
    static let defaultValue: Bool = false
}

extension EnvironmentValues {
    /// Remaining bottom safe-area clearance inside Regular workspace plates after the outer
    /// shell consumes `adaptiveMetrics.shellEdge` at the bottom of the screen.
    var mochyRegularBottomSafeInset: CGFloat {
        get { self[MochyRegularBottomSafeInsetKey.self] }
        set { self[MochyRegularBottomSafeInsetKey.self] = newValue }
    }

    /// True when the enclosing `RegularMasterDetailContainer` detail plate is wide enough
    /// (`regularExpanded` with measured plate width `>= 760pt`) to host a trailing docked inspector.
    var mochySupportsDockedInspector: Bool {
        get { self[MochySupportsDockedInspectorKey.self] }
        set { self[MochySupportsDockedInspectorKey.self] = newValue }
    }

    /// True while the `<700pt` overlay master drawer is expanded over the detail and inspector panes.
    var mochyIsCoveredByOverlayMaster: Bool {
        get { self[MochyIsCoveredByOverlayMasterKey.self] }
        set { self[MochyIsCoveredByOverlayMasterKey.self] = newValue }
    }
}
