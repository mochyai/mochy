import MochyCore
import SwiftUI

/// Top-level Cloud Space tab destination hosting the master tree, multi-level pushed folder stack
/// on compact widths, dual-pane split layout on regular widths, and full-screen Layer-3
/// `FilePreviewPaneView` (CS-01 .. CS-06).
struct FileSpaceRootView: View {
    let onQuoteFile: (String) -> Void
    let onOpenConversation: (String) -> Void

    @Environment(AppNavigationRouter.self) var router
    @Environment(CloudSpaceStore.self) var store
    @Environment(FilePreviewStore.self) var previewStore
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) var tokens
    @Environment(\.mochyAdaptiveMetrics) var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) var reduceMotion
    @State var isMounted = false
    @State var previewEscapeId = UUID()
    @State var searchEscapeId = UUID()
    @State var isSearchVisibleInDetail = false
    @State var searchClearToken = 0

    init(
        onQuoteFile: @escaping (String) -> Void = { _ in },
        onOpenConversation: @escaping (String) -> Void = { _ in }
    ) {
        self.onQuoteFile = onQuoteFile
        self.onOpenConversation = onOpenConversation
    }

    var isCompact: Bool { !adaptiveMetrics.isRegularShell }
    var activeDirectoryPath: String { CloudSpacePathRules.normalize(store.currentPath) }
    var activePreviewFile: PreviewFile? { router.fileSpacePreviewFile }
    var isPreviewPresented: Bool { activePreviewFile != nil }
    var activePreviewEntryId: String? { activePreviewFile?.id }
    var canDockPreview: Bool {
        guard !isCompact else { return false }
        return adaptiveMetrics.supportsDockedInspector(
            masterDocked: !adaptiveMetrics.prefersOverlayMasterWhenExpanded && !router.isMasterCollapsed(for: .cloudSpace)
        )
    }
    var isDockedPreviewVisible: Bool {
        !isCompact && isPreviewPresented && canDockPreview
    }
    var previewSyncKey: String {
        guard router.effectiveActiveTab == .cloudSpace, let file = activePreviewFile else { return "" }
        return "\(file.id):\(file.path):\(file.name):\(file.size)"
    }
    private var coverPreviewBinding: Binding<Bool> {
        Binding(
            get: { router.effectiveActiveTab == .cloudSpace && isPreviewPresented && !isDockedPreviewVisible },
            set: { next in
                if !next && isMounted && router.effectiveActiveTab == .cloudSpace && !isDockedPreviewVisible {
                    closePreview()
                }
            }
        )
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas()
                .ignoresSafeArea()

            if isCompact {
                compactNavigationView
            } else {
                regularSplitView
            }

            FileSpaceModalsView(
                onEntryMoved: { entry, destPath in
                    handleEntryMoved(entry, destPath: destPath)
                },
                onFileDeleted: { deleted in
                    handleEntryDeleted(deleted)
                }
            )
        }
        .onAppear {
            isMounted = true
            registerPreviewEscapeHandler()
            registerSearchEscapeHandler()
        }
        .onDisappear {
            isMounted = false
            router.unregisterEscapeHandler(id: previewEscapeId)
            router.unregisterEscapeHandler(id: searchEscapeId)
        }
        .onChange(of: isDockedPreviewVisible) { _, _ in
            registerPreviewEscapeHandler()
        }
        .onChange(of: isPreviewPresented) { _, _ in
            registerPreviewEscapeHandler()
        }
        .onChange(of: isCompact) { _, _ in
            registerSearchEscapeHandler()
        }
        .task {
            if store.rootFolders.isEmpty {
                await store.loadDirectoryTree(path: "")
            }
            expandAncestors(for: activeDirectoryPath)
        }
        .task(id: previewSyncKey) {
            await syncPreviewStoreIfNeeded()
        }
        .onChange(of: activeDirectoryPath) { _, nextPath in
            expandAncestors(for: nextPath)
        }
        .onChange(of: adaptiveMetrics.isRegularShell) { _, isRegular in
            syncNavigationForSizeClass(isNowCompact: !isRegular)
        }
        .background {
            if router.effectiveActiveTab == .cloudSpace {
                Button("切换隐藏文件") {
                    guard !MochyInputCompositionGuard.isFirstResponderComposing,
                          router.effectiveActiveTab == .cloudSpace else { return }
                    tactile.branchSwitchTick()
                    store.showHidden.toggle()
                }
                .keyboardShortcut(".", modifiers: [.command, .shift])
                .frame(width: 0, height: 0)
                .opacity(0)
                .allowsHitTesting(false)
                .accessibilityHidden(true)
            }
        }
        .fullScreenCover(isPresented: coverPreviewBinding) {
            filePreviewPane(isDocked: false, allowHeaderDrag: true)
        }
    }

    private var compactNavigationView: some View {
        @Bindable var bindableRouter = router
        return NavigationStack(path: $bindableRouter.cloudSpacePath) {
            FileSpaceMasterTreeView(
                activePath: store.currentPath,
                onSelectPath: { path in
                    openDirectory(path)
                }
            )
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: CloudSpaceRoute.self) { route in
                switch route {
                case .directory(let path):
                    FileSpaceDetailView(
                        initialPath: path,
                        activePreviewEntryId: activePreviewEntryId,
                        showBackButton: true,
                        searchClearToken: searchClearToken,
                        onBack: {
                            tactile.branchSwitchTick()
                            if !router.cloudSpacePath.isEmpty {
                                router.cloudSpacePath.removeLast()
                            }
                        },
                        onSearchActiveChange: { isSearchVisibleInDetail = $0 },
                        onNavigateDirectory: { nextPath in
                            navigateFolderStack(to: nextPath)
                        },
                        onOpenFile: { entry in
                            openFilePreview(entry)
                        },
                        onQuoteFile: onQuoteFile
                    )
                }
            }
        }
    }

    private var regularSplitView: some View {
        RegularMasterDetailContainer(
            isMasterCollapsed: router.isMasterCollapsed(for: .cloudSpace),
            overlayDismissLabel: "收起文件目录",
            isInspectorOpen: isPreviewPresented,
            onCollapseMaster: {
                router.collapseRegularMaster(for: .cloudSpace, reduceMotion: reduceMotion)
            }
        ) { isOverlay in
            FileSpaceMasterTreeView(
                activePath: activeDirectoryPath,
                onSelectPath: { path in
                    openDirectory(path)
                    if isOverlay {
                        router.collapseRegularMaster(for: .cloudSpace, reduceMotion: reduceMotion)
                    }
                }
            )
        } detail: { showMasterToggle in
            FileSpaceDetailView(
                initialPath: activeDirectoryPath,
                activePreviewEntryId: activePreviewEntryId,
                showBackButton: false,
                showMasterToggle: showMasterToggle,
                searchClearToken: searchClearToken,
                onBack: {},
                onToggleMaster: {
                    router.toggleRegularMaster(for: .cloudSpace, reduceMotion: reduceMotion)
                },
                onSearchActiveChange: { isSearchVisibleInDetail = $0 },
                onNavigateDirectory: { nextPath in
                    openDirectory(nextPath)
                },
                onOpenFile: { entry in
                    openFilePreview(entry)
                },
                onQuoteFile: onQuoteFile
            )
        } trailingInspector: {
            filePreviewPane(isDocked: true, allowHeaderDrag: false)
        }
    }

    private func filePreviewPane(isDocked: Bool, allowHeaderDrag: Bool) -> some View {
        FilePreviewPaneView(
            isDocked: isDocked,
            allowHeaderDrag: allowHeaderDrag,
            onClose: {
                closePreview()
            },
            onOpenInDestination: nil,
            onQuoteFile: { uri in
                closePreview()
                onQuoteFile(uri)
            },
            onOpenConversation: { branchId in
                closePreview()
                onOpenConversation(branchId)
            }
        )
    }
}
