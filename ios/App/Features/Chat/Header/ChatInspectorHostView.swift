import MochyCore
import SwiftUI

/// Shared inspector pane reading `router.chatInspector` directly as single source of truth so
/// opening a file always supersedes an open tool-source pane and Chat never restores FileSpace's
/// preview. Registers dynamic Escape priority (`fullScreenInspector` when undocked, `dockedInspector`
/// when docked side-by-side) scoped to `.chat`.
struct ChatInspectorContentView: View {
    var isDocked: Bool = false
    var allowHeaderDrag: Bool = true
    let onSwitchBranch: (String) -> Void
    let onOpenPreviewDestination: (PreviewDestinationTarget) -> Void
    let onQuoteFromPreview: (String) -> Void

    @Environment(FilePreviewStore.self) private var filePreviewStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router: AppNavigationRouter?

    @State private var escapeHandlerId = UUID()
    @State private var modalInputId = UUID()

    private var hasInspector: Bool { router?.chatInspector != nil }

    var body: some View {
        Group {
            switch router?.chatInspector {
            case .toolSource(let calls) where !calls.isEmpty:
                ToolSourcePaneView(
                    calls: calls,
                    isDocked: isDocked,
                    allowHeaderDrag: allowHeaderDrag,
                    onCopyFeedback: { tactile.branchSwitchTick() },
                    onClose: { router?.closeChatInspector() }
                )
                .transition(.opacity)

            case .filePreview(let previewFile):
                let activeChat = router?.effectiveActiveTab == .chat
                FilePreviewPaneView(
                    isDocked: isDocked,
                    allowHeaderDrag: allowHeaderDrag,
                    onClose: {
                        router?.closeChatInspector()
                        filePreviewStore.close()
                    },
                    onOpenInDestination: onOpenPreviewDestination,
                    onQuoteFile: onQuoteFromPreview,
                    onOpenConversation: { branchId in
                        router?.closeChatInspector()
                        filePreviewStore.close()
                        onSwitchBranch(branchId)
                    }
                )
                .task(id: "\(previewFile.id):\(activeChat)") {
                    guard activeChat else { return }
                    await filePreviewStore.ensureLoaded(previewFile)
                }
                .transition(.opacity)

            default:
                EmptyView()
            }
        }
        .onAppear { syncInspectorEscapeAndModalState() }
        .onChange(of: isDocked) { _, _ in syncInspectorEscapeAndModalState() }
        .onChange(of: hasInspector) { _, _ in syncInspectorEscapeAndModalState() }
        .onDisappear {
            router?.unregisterEscapeHandler(id: escapeHandlerId)
            router?.setModalInputActive(false, id: modalInputId, tab: .chat)
        }
    }

    private func syncInspectorEscapeAndModalState() {
        guard let router else { return }
        if hasInspector {
            let priority = isDocked
                ? EscapeHandlerPriority.dockedInspector
                : EscapeHandlerPriority.fullScreenInspector
            let preview = filePreviewStore
            router.registerEscapeHandler(id: escapeHandlerId, priority: priority, tab: .chat) { [weak router, weak preview] in
                guard let router, router.effectiveActiveTab == .chat, let inspector = router.chatInspector else {
                    return false
                }
                router.closeChatInspector()
                switch inspector {
                case .filePreview:
                    preview?.close()
                case .toolSource(let calls):
                    let key = FilePreviewStore.toolSourceKey(for: calls)
                    if !key.isEmpty {
                        preview?.clearToolSourceViewport(for: key)
                    }
                }
                return true
            }
            router.setModalInputActive(!isDocked, id: modalInputId, tab: .chat)
        } else {
            router.unregisterEscapeHandler(id: escapeHandlerId)
            router.setModalInputActive(false, id: modalInputId, tab: .chat)
        }
    }
}

/// Share-preview mode host bridging `ChatViewCoordinator` bindings to `ChatSharePreviewView`.
struct ChatSharePreviewHost: View {
    @Bindable var coordinator: ChatViewCoordinator
    let title: String
    let avatars: [AvatarEntry]
    let visibleMessages: [ChatMessageItem]

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(PreferencesStore.self) private var preferencesStore
    @Environment(ImageSourceLoader.self) private var imageSourceLoader
    @Environment(TactileEngine.self) private var tactile

    var body: some View {
        ChatSharePreviewView(
            title: title,
            avatars: avatars,
            visibleMessages: visibleMessages,
            isStreaming: chatSessionStore.isStreaming,
            preset: preferencesStore.accentPreset,
            lightStyle: preferencesStore.lightStyle,
            showShadow: preferencesStore.showShadow,
            imageLoader: imageSourceLoader,
            branchId: chatSessionStore.activeBranchId,
            selectedIds: $coordinator.shareSelectedIds,
            includeRetries: $coordinator.shareIncludeRetries,
            shareTheme: $coordinator.shareTheme,
            onToggleSelection: { coordinator.toggleShareSelection($0, tactile: tactile) },
            onSelectAll: { coordinator.selectAllShare(visibleMessages, tactile: tactile) },
            onDeselectAll: { coordinator.deselectAllShare(tactile: tactile) },
            onFeedback: { tactile.runEnded(succeeded: $0) }
        )
    }
}
