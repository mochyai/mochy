import MochyCore
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// Container & paired-machine file browser matching `web/src/components/environments/EnvironmentFilesTab.vue`.
struct EnvironmentFilesTabView: View {
    let env: ContainerDetail
    let busy: Bool
    let onWake: () -> Void
    let onOpenPreview: (PreviewFile) -> Void

    @Environment(EnvironmentsStore.self) var store
    @Environment(FilePreviewStore.self) var filePreviewStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var searchQuery: String = ""
    @State private var searchExpanded: Bool = false
    @State var uploadingName: String = ""
    @State var uploadingEnvId: String?
    @State var uploadError: String = ""
    @State var pathCopied: Bool = false
    @State private var showingFileImporter: Bool = false
    @State var shareFileURL: IdentifiableURL?
    @State var copyResetTask: Task<Void, Never>?
    @State var loadedTargetId: String = ""

    @FocusState private var searchFocused: Bool

    var targetId: String { env.targetId }
    var rootDir: String { EnvironmentDisplay.envRootPath(env) }

    private var filteredEntries: [ContainerFileEntry] {
        let q = searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        let base = q.isEmpty
            ? store.fileEntries
            : store.fileEntries.filter { $0.name.lowercased().contains(q) }
        return base.sorted { a, b in
            if a.isDir != b.isDir { return a.isDir }
            return a.name.localizedStandardCompare(b.name) == .orderedAscending
        }
    }

    private var activeErrorMessage: String? {
        if !uploadError.isEmpty { return uploadError }
        if let err = store.filesError, !err.isEmpty { return err }
        return nil
    }

    var body: some View {
        Group {
            if !env.isRunning {
                EnvironmentSleepingStateView(
                    title: "环境已休眠",
                    subtitle: nil,
                    actionLabel: "唤醒并浏览文件",
                    actionIcon: .play,
                    actionVariant: .primary,
                    isBusy: busy,
                    onAction: onWake
                )
            } else {
                runningExplorerView
            }
        }
        .fileImporter(
            isPresented: $showingFileImporter,
            allowedContentTypes: [.item],
            allowsMultipleSelection: false
        ) { result in
            handleFileImport(result)
        }
        .sheet(item: $shareFileURL) { item in
            MochyActivityShareSheet(items: [item.url]) { _ in
                filePreviewStore.cleanupExportedTemporaryFile(at: item.url)
                if shareFileURL?.id == item.id {
                    shareFileURL = nil
                }
            }
            .presentationDetents([.medium, .large])
        }
        .task(id: "\(targetId):\(env.state)") {
            await syncDirectoryForEnv()
        }
        .onDisappear {
            copyResetTask?.cancel()
            copyResetTask = nil
        }
    }

    private var runningExplorerView: some View {
        VStack(spacing: 0) {
            EnvironmentFilesToolbarView(
                currentPath: store.currentFilesPath,
                isLoading: store.isFilesLoading,
                isUploading: !uploadingName.isEmpty,
                pathCopied: pathCopied,
                searchExpanded: searchExpanded,
                onNavigate: { navigate(to: $0) },
                onCopyCurrentPath: { copyPath(store.currentFilesPath.isEmpty ? "/" : store.currentFilesPath) },
                onToggleSearch: toggleSearch,
                onTapUpload: {
                    tactile.modeToggle()
                    showingFileImporter = true
                },
                onTapRefresh: refreshCurrentDirectory
            )

            if searchExpanded {
                searchInputBar
            }

            if !uploadingName.isEmpty {
                EnvironmentFilesUploadingBannerView(filename: uploadingName)
            }

            if let errorMessage = activeErrorMessage {
                Text(errorMessage)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.dangerInk)
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(tokens.dangerSoft)
                    )
                    .padding(.horizontal, 16)
                    .padding(.bottom, 8)
            }

            fileListScrollView

            footerBar
        }
    }

    private var searchInputBar: some View {
        MochySurfaceInputWell(isFocused: searchFocused) {
            HStack(spacing: 6) {
                MochyHugeicon(.search, size: 13)
                    .foregroundStyle(tokens.ink3)
                TextField("筛选文件…", text: $searchQuery)
                    .font(MochyFont.caption)
                    .focused($searchFocused)
                if !searchQuery.isEmpty {
                    Button {
                        searchQuery = ""
                    } label: {
                        MochyHugeicon(.x, size: 12)
                            .foregroundStyle(tokens.ink3)
                            .frame(width: 28, height: 28)
                    }
                    .buttonStyle(.plain)
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 8)
        .transition(.opacity)
    }

    private var fileListScrollView: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 2) {
                HStack(spacing: 8) {
                    Text("名称")
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Text("大小")
                        .frame(width: 72, alignment: .trailing)
                    Spacer()
                        .frame(width: 40)
                }
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink3)
                .padding(.horizontal, 10)
                .padding(.bottom, 4)

                if store.isFilesLoading && store.fileEntries.isEmpty {
                    HStack {
                        Spacer()
                        ProgressView()
                            .tint(tokens.ink3)
                        Spacer()
                    }
                    .padding(.vertical, 48)
                } else if filteredEntries.isEmpty {
                    VStack(spacing: 8) {
                        MochyHugeicon(.folderOpen, size: 24)
                            .foregroundStyle(tokens.ink3)
                        Text(searchQuery.isEmpty ? "当前目录为空" : "没有匹配的文件")
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink2)
                    }
                    .frame(maxWidth: .infinity)
                    .padding(.vertical, 48)
                } else {
                    LazyVStack(spacing: 2) {
                        ForEach(filteredEntries) { entry in
                            EnvironmentFileRowView(
                                entry: entry,
                                isSelected: !entry.isDir
                                    && router.environmentPreviewFile?.id == targetId
                                    && router.environmentPreviewFile?.path == entry.path,
                                onOpen: { openEntry(entry) },
                                onCopyPath: { copyPath(entry.path) },
                                onDownload: { downloadEntry(entry) }
                            )
                        }
                    }

                    if !store.filesNextCursor.isEmpty || store.filesTruncated {
                        HStack {
                            Spacer()
                            if !store.filesNextCursor.isEmpty {
                                Button(store.isFilesLoading ? "加载中…" : "加载更多") {
                                    loadMore()
                                }
                                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                                .disabled(store.isFilesLoading)
                            } else {
                                Text("列表已截断")
                                    .font(MochyFont.meta)
                                    .foregroundStyle(tokens.ink3)
                            }
                            Spacer()
                        }
                        .padding(.vertical, 12)
                    }
                }
            }
            .padding(.horizontal, 12)
            .padding(.bottom, 12)
        }
        .refreshable {
            await store.loadFiles(
                environmentId: targetId,
                path: store.currentFilesPath.isEmpty ? rootDir : store.currentFilesPath
            )
        }
    }

    private var footerBar: some View {
        HStack {
            Text(
                searchQuery.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
                    ? "共 \(filteredEntries.count) 项"
                    : "匹配 \(filteredEntries.count) 项"
            )
            .font(MochyFont.meta)
            .foregroundStyle(tokens.ink3)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 18)
        .padding(.vertical, 8)
    }

    // MARK: - Actions

    private func syncDirectoryForEnv() async {
        uploadError = ""
        guard env.isRunning else { return }
        let startPath = (loadedTargetId == targetId && !store.currentFilesPath.isEmpty)
            ? store.currentFilesPath
            : rootDir
        loadedTargetId = targetId
        searchQuery = ""
        await store.loadFiles(environmentId: targetId, path: startPath)
    }

    private func toggleSearch() {
        tactile.branchSwitchTick()
        if reduceMotion {
            searchExpanded.toggle()
        } else {
            withAnimation(MochyMotion.layout) { searchExpanded.toggle() }
        }
        if searchExpanded {
            searchFocused = true
        } else {
            searchQuery = ""
            searchFocused = false
        }
    }

    private func refreshCurrentDirectory() {
        tactile.branchSwitchTick()
        let path = store.currentFilesPath.isEmpty ? rootDir : store.currentFilesPath
        Task { await store.loadFiles(environmentId: targetId, path: path) }
    }

    private func navigate(to path: String) {
        searchQuery = ""
        Task { await store.loadFiles(environmentId: targetId, path: path) }
    }

    private func loadMore() {
        let cursor = store.filesNextCursor
        guard !cursor.isEmpty else { return }
        let path = store.currentFilesPath.isEmpty ? rootDir : store.currentFilesPath
        Task {
            await store.loadFiles(environmentId: targetId, path: path, cursor: cursor, append: true)
        }
    }

    private func openEntry(_ entry: ContainerFileEntry) {
        tactile.branchSwitchTick()
        if entry.isDir {
            navigate(to: entry.path)
            return
        }
        let previewFile = PreviewFile(containerEntry: entry, containerId: targetId)
        onOpenPreview(previewFile)
    }
}
