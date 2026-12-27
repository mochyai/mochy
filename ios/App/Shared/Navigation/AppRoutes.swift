import Foundation
import MochyCore

/// Web-parity capability-gated top-level destinations for the iOS 26 Liquid Glass dock.
enum AppDockTab: String, Hashable, CaseIterable, Sendable {
    case chat
    case cloudSpace
    case environments
    case settings
}

/// Typed navigation destinations pushed onto the `消息` tab `NavigationStack`.
enum ChatRoute: Hashable {
    case branch(String)
    case newDraft
}

/// Typed navigation destinations pushed onto the `文件空间` tab `NavigationStack`
/// so each subfolder level supports true interactive edge-swipe pop.
enum CloudSpaceRoute: Hashable {
    case directory(String)
}

/// Destination opened when tapping the footer link inside `FilePreviewPaneView`.
enum PreviewDestinationTarget: Sendable, Equatable, Hashable {
    case cloudSpace(path: String)
    case environment(id: String)
}

/// Single-source-of-truth inspector payload for the Chat destination so opening a file
/// always supersedes an active tool-source inspector and survives Compact<->Regular transitions.
enum ChatInspectorItem: Equatable {
    case filePreview(PreviewFile)
    case toolSource([ToolCallItem])
}

/// Priority bands for the ordered Escape responder chain on `AppNavigationRouter`.
/// Higher priority runs first so foreground menus, modals, and full-screen overlays dismiss
/// before docked panes, inline edit mode, or the `<700pt` overlay master column.
enum EscapeHandlerPriority {
    static let messageMenu = 700
    static let modalDialog = 600
    static let fullScreenInspector = 580
    static let sessionDrawer = 550
    static let overlayMasterSearch = 530
    static let overlayMaster = 520
    static let mapDetail = 500
    static let mapOverview = 400
    static let dockedInspector = 200
    static let editMode = 150
    static let searchSelection = 120
    static let terminalFallback = 50
}
