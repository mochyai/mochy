import MochyCore
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Pushed Cloud Space folder detail view over `MochyWindowCanvas()` with native edge-swipe pop,
/// PhotosPicker & fileImporter uploads, responsive file rows, pagination, and modals (CS-02/03/04).
struct FileSpaceDetailView: View {
    let initialPath: String
    let activePreviewEntryId: String?
    var showBackButton: Bool = true
    var showMasterToggle: Bool = false
    var searchClearToken: Int = 0
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    var onSearchActiveChange: (Bool) -> Void = { _ in }
    let onNavigateDirectory: (String) -> Void
    let onOpenFile: (CloudFile) -> Void
    let onQuoteFile: (String) -> Void

    @Environment(CloudSpaceStore.self) private var store
    @Environment(FilePreviewStore.self) private var previewStore
    @Environment(ConversationListStore.self) private var conversationListStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset

    @State private var controller = FileSpaceDetailController()
    @State private var searchText = ""
    @State private var isSearchExpanded = false
    @State private var searchDebounceTask: Task<Void, Never>?
    @State private var isMounted = false
    @State private var selectedPhotoItems: [PhotosPickerItem] = []
    @State private var paneWidth: CGFloat = 390

    private var normalizedPath: String { CloudSpacePathRules.normalize(initialPath) }
    private var isCurrentActiveDirectory: Bool {
        normalizedPath == CloudSpacePathRules.normalize(store.currentPath)
    }
    private func uploadPickerBinding(for kind: FileSpaceUploadPickerKind) -> Binding<Bool> {
        Binding(
            get: {
                isMounted && isCurrentActiveDirectory
                    && store.activePickerIntent == FileSpaceActivePickerIntent(kind: kind, targetDirectory: normalizedPath)
            },
            set: { next in
                if next {
                    store.presentUploadPicker(kind, targetDirectory: normalizedPath)
                } else if isMounted && isCurrentActiveDirectory {
                    store.dismissUploadPicker(ifMatching: kind)
                }
            }
        )
    }
    private var snapshot: CloudSpaceDirectorySnapshot { store.snapshot(for: normalizedPath) }
    private var currentURI: String { CloudSpacePathRules.formatURI(normalizedPath) }
    private var agentKind: CloudSpaceAgentKind? { CloudSpacePathRules.agentSpaceKind(normalizedPath) }
    private var inHiddenPath: Bool {
        agentKind == nil && CloudSpacePathRules.isHiddenPath(normalizedPath)
    }

    private var visibleEntries: [CloudFile] { snapshot.visibleFiles(showHidden: store.showHidden) }
    private var onlySessionFolders: Bool {
        !visibleEntries.isEmpty && visibleEntries.allSatisfy { ($0.sessionTree?.isEmpty == false) }
    }
    private var showDateColumn: Bool { paneWidth >= 440 }
    private var showSizeColumn: Bool { paneWidth >= 340 }
    private var isSearchActive: Bool {
        isSearchExpanded || !searchText.isEmpty || !snapshot.searchQuery.isEmpty
    }

    var body: some View {
        ZStack {
            if showBackButton {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }

            VStack(spacing: 0) {
                FileSpaceToolbarView(
                    breadcrumbs: snapshot.breadcrumbs,
                    currentURI: currentURI,
                    pathCopied: controller.pathCopied,
                    agentKind: agentKind,
                    inHiddenPath: inHiddenPath,
                    showBackButton: showBackButton,
                    showMasterToggle: showMasterToggle,
                    searchText: $searchText,
                    isSearchExpanded: $isSearchExpanded,
                    isUploading: store.isUploading || controller.uploadProgress != nil,
                    onBack: onBack,
                    onToggleMaster: onToggleMaster,
                    onNavigate: navigateToDirectory,
                    onCopyURI: { controller.copyURI(currentURI, tactile: tactile) },
                    onNewFolder: {
                        tactile.modeToggle()
                        store.setPendingModalDraft(
                            FileSpacePendingModalDraft(kind: .newFolder(parentPath: normalizedPath, name: ""))
                        )
                    },
                    onUploadFromFiles: {
                        tactile.modeToggle()
                        store.presentUploadPicker(.files, targetDirectory: normalizedPath)
                    },
                    onUploadFromPhotos: {
                        tactile.modeToggle()
                        store.presentUploadPicker(.photos, targetDirectory: normalizedPath)
                    }
                )

                if let progress = controller.uploadProgress {
                    FileSpaceUploadProgressCard(done: progress.done, total: progress.total)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 8)
                } else if store.isUploading {
                    FileSpaceUploadProgressCard(done: store.uploadDone, total: store.uploadTotal)
                        .padding(.horizontal, 12)
                        .padding(.bottom, 8)
                }

                if let actionError = store.actionError, !actionError.isEmpty {
                    Text(actionError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .padding(.horizontal, 12)
                        .padding(.vertical, 6)
                        .background(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(tokens.dangerSoft)
                        )
                        .padding(.horizontal, 12)
                        .padding(.bottom, 8)
                }

                listContainer
                    .frame(maxWidth: .infinity, maxHeight: .infinity)

                FileSpacePaginationFooterView(
                    summaryText: footerSummaryText,
                    page: snapshot.page,
                    totalPages: snapshot.totalPages,
                    showPagination: snapshot.total > snapshot.pageSize,
                    onGoToPage: goToPage
                )
            }
            .padding(.top, 4)
            .safeAreaPadding(.bottom, regularBottomSafeInset)
        }
        .background {
            if showBackButton {
                InteractivePopGestureEnabler()
            }
        }
        .toolbar(.hidden, for: .navigationBar)
        .onAppear {
            isMounted = true
            store.activatePath(normalizedPath)
            onSearchActiveChange(isSearchActive)
        }
        .onChange(of: isSearchActive) { _, active in
            if normalizedPath == CloudSpacePathRules.normalize(store.currentPath) {
                onSearchActiveChange(active)
            }
        }
        .onChange(of: searchClearToken) { _, _ in
            guard normalizedPath == CloudSpacePathRules.normalize(store.currentPath) else { return }
            searchDebounceTask?.cancel()
            searchText = ""
            isSearchExpanded = false
        }
        .onGeometryChange(for: CGFloat.self) { proxy in
            proxy.size.width
        } action: { newWidth in
            paneWidth = newWidth
        }
        .task(id: initialPath) {
            let norm = CloudSpacePathRules.normalize(initialPath)
            let snap = store.snapshot(for: norm)
            store.activatePath(norm)
            searchText = snap.searchQuery
            if snap.files.isEmpty && !snap.isLoading {
                await store.loadDirectory(path: norm)
            }
        }
        .onChange(of: searchText) { _, nextQuery in
            searchDebounceTask?.cancel()
            let trimmed = nextQuery.trimmingCharacters(in: .whitespacesAndNewlines)
            let expectedPath = normalizedPath
            guard trimmed != snapshot.searchQuery else { return }
            searchDebounceTask = Task { @MainActor in
                do { try await Task.sleep(for: .milliseconds(260)) } catch { return }
                guard normalizedPath == expectedPath else { return }
                store.setSearchQuery(trimmed, for: expectedPath)
                await store.loadDirectory(path: expectedPath)
            }
        }
        .fileImporter(
            isPresented: uploadPickerBinding(for: .files),
            allowedContentTypes: [.item],
            allowsMultipleSelection: true
        ) { result in
            let targetDir = store.activePickerIntent?.targetDirectory ?? normalizedPath
            store.dismissUploadPicker(ifMatching: .files)
            controller.handleFileImportResult(result, path: targetDir, store: store, tactile: tactile)
        }
        .photosPicker(
            isPresented: uploadPickerBinding(for: .photos),
            selection: $selectedPhotoItems,
            maxSelectionCount: 20,
            matching: .any(of: [.images, .videos])
        )
        .onChange(of: selectedPhotoItems) { _, items in
            guard !items.isEmpty else { return }
            let picked = items
            selectedPhotoItems = []
            let targetDir = store.activePickerIntent?.targetDirectory ?? normalizedPath
            store.dismissUploadPicker(ifMatching: .photos)
            guard let target = store.captureUploadTarget(path: targetDir) else {
                store.actionError = MochyAPIError.notAuthenticated.localizedDescription
                return
            }
            Task { await controller.uploadPickedPhotos(picked, target: target, store: store, tactile: tactile) }
        }
        .sheet(item: $controller.shareItem) { item in
            MochyActivityShareSheet(items: [item.url]) { _ in
                previewStore.cleanupExportedTemporaryFile(at: item.url)
                if controller.shareItem?.id == item.id {
                    controller.shareItem = nil
                }
            }
            .presentationDetents([.medium, .large])
        }
        .onDisappear {
            isMounted = false
            searchDebounceTask?.cancel()
            controller.cancelTimers()
        }
    }

    // MARK: - List Body

    @ViewBuilder
    private var listContainer: some View {
        let snap = snapshot
        if snap.isLoading && snap.files.isEmpty {
            ProgressView().tint(tokens.ink3).frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if let loadError = snap.loadError, snap.files.isEmpty {
            VStack(spacing: 12) {
                MochyHugeicon(.alertCircle, size: 24).foregroundStyle(tokens.dangerInk)
                Text(loadError)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink2)
                    .multilineTextAlignment(.center)
                    .padding(.horizontal, 24)
                Button { Task { await store.loadDirectory(path: normalizedPath) } } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.refreshCw, size: 14)
                        Text("重试")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else if visibleEntries.isEmpty {
            VStack(spacing: 8) {
                MochyHugeicon(.folderOpen, size: 24).foregroundStyle(tokens.ink3)
                Text(searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ? "当前目录为空" : "没有匹配的文件")
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink2)
            }
            .frame(maxWidth: .infinity, maxHeight: .infinity)
        } else {
            ScrollView {
                VStack(alignment: .leading, spacing: 2) {
                    if !onlySessionFolders {
                        FileSpaceTableHeaderView(
                            showSizeColumn: showSizeColumn,
                            showDateColumn: showDateColumn
                        )
                    }

                    LazyVStack(spacing: 2) {
                        ForEach(visibleEntries) { entry in
                            FileSpaceEntryRowView(
                                entry: entry,
                                isSelected: !entry.isDir && (
                                    activePreviewEntryId == CloudSpaceFormatters.entryKey(entry)
                                        || activePreviewEntryId == entry.id
                                ),
                                isDownloading: controller.downloadingEntryId == entry.id,
                                showSize: showSizeColumn,
                                showDate: showDateColumn,
                                sessionTitle: CloudSpaceFormatters.resolveSessionTitle(
                                    for: entry,
                                    conversations: conversationListStore.conversations
                                ),
                                onOpen: { handleOpenEntry(entry) },
                                onDownload: {
                                    controller.downloadAndShare(
                                        entry,
                                        store: store,
                                        previewStore: previewStore,
                                        tactile: tactile
                                    )
                                },
                                onCopyPath: {
                                    controller.copyURI(
                                        CloudSpacePathRules.formatURI(entry.path),
                                        tactile: tactile
                                    )
                                },
                                onQuote: {
                                    tactile.branchSwitchTick()
                                    onQuoteFile(CloudSpacePathRules.formatURI(entry.path))
                                },
                                onRename: {
                                    tactile.modeToggle()
                                    store.setPendingModalDraft(
                                        FileSpacePendingModalDraft(kind: .rename(target: entry, inputValue: entry.name))
                                    )
                                },
                                onMove: {
                                    tactile.modeToggle()
                                    store.setPendingModalDraft(
                                        FileSpacePendingModalDraft(
                                            kind: .move(target: entry, inputValue: CloudSpacePathRules.normalize(entry.path))
                                        )
                                    )
                                },
                                onDelete: {
                                    tactile.modeToggle()
                                    store.setPendingModalDraft(
                                        FileSpacePendingModalDraft(
                                            kind: .delete(target: entry, impact: nil, impactDrifted: false)
                                        )
                                    )
                                }
                            )
                        }
                    }
                }
                .padding(.horizontal, 12)
                .padding(.bottom, 8)
            }
            .refreshable {
                await store.loadDirectory(path: normalizedPath)
            }
        }
    }

    private var footerSummaryText: String {
        if !searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return "匹配 \(visibleEntries.count) 项"
        }
        let hidden = snapshot.hiddenCount(showHidden: store.showHidden)
        if hidden > 0 {
            return "共 \(visibleEntries.count) 项 · \(hidden) 项隐藏"
        }
        return "共 \(visibleEntries.count) 项"
    }

    private func navigateToDirectory(_ path: String) {
        let norm = CloudSpacePathRules.normalize(path)
        tactile.branchSwitchTick()
        searchDebounceTask?.cancel()
        onNavigateDirectory(norm)
    }

    private func handleOpenEntry(_ entry: CloudFile) {
        tactile.branchSwitchTick()
        if entry.isDir {
            navigateToDirectory(entry.path)
        } else {
            onOpenFile(entry)
        }
    }

    private func goToPage(_ next: Int) {
        tactile.branchSwitchTick()
        let path = normalizedPath
        store.setPage(next, for: path)
        Task { await store.loadDirectory(path: path) }
    }
}
