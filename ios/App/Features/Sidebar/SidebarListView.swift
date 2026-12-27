import MochyCore
import SwiftUI

struct SidebarListView: View {
    @Environment(ConversationListStore.self) var listStore
    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(ResponderStore.self) private var responderStore
    @Environment(PreferencesStore.self) private var preferencesStore
    @Environment(AppNavigationRouter.self) var router
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) var reduceMotion
    @Environment(\.scenePhase) private var scenePhase
    @FocusState var searchFocused: Bool

    @State var activity = SidebarActivityController()
    @State var searchQuery = ""
    @State private var searchRetryToken = 0
    @State var openRowId: String?
    @State var expandedLines: Set<String> = []
    @State var pendingPinIds: Set<String> = []
    @State var animatingPinIds: Set<String> = []
    @State var renameTarget: ConversationSummary?
    @State var renameDraft = ""
    @State var focusSearchTask: Task<Void, Never>?
    @State var searchEscapeId = UUID()

    let topAnchorId = "sidebar-list-top"

    private var trimmedQuery: String { searchQuery.trimmingCharacters(in: .whitespacesAndNewlines) }
    var isSearching: Bool { !trimmedQuery.isEmpty }
    private var compactRows: Bool { preferencesStore.conversationListCompact }
    var hideSubagents: Bool { preferencesStore.hideSubagentConversations }
    private var useRunningHalo: Bool { preferencesStore.conversationRunningHalo }

    private var activeBranchId: String? { router.activeBranchInPath }

    private var isDraftOpen: Bool { router.chatPath.last == .newDraft }
    private var isOverlayMasterVisible: Bool {
        adaptiveMetrics.prefersOverlayMasterWhenExpanded && !router.isMasterCollapsed(for: .chat)
    }

    var listItems: [SidebarListItem] {
        SidebarDisplayBuilder.buildItems(
            allConversations: listStore.allBranches,
            searchItems: listStore.searchItems,
            searchQuery: trimmedQuery,
            isSearching: isSearching,
            hideSubagents: hideSubagents,
            activeBranchId: activeBranchId,
            expandedLines: expandedLines,
            draft: isSearching ? nil : activity.ephemeralDraft
        )
    }

    private var pinnedItems: [SidebarListItem] { listItems.filter(\.underPin) }
    private var unpinnedItems: [SidebarListItem] { listItems.filter { !$0.underPin } }
    private var pinnedTimeWidth: CGFloat { SidebarDisplayBuilder.pinnedTimeWidth(for: pinnedItems) }
    private var searchTaskKey: String { "\(trimmedQuery)#\(searchRetryToken)" }

    var body: some View {
        ZStack(alignment: .top) {
            MochyWindowCanvas()
                .ignoresSafeArea()

            VStack(spacing: 0) {
                SidebarHeaderView(
                    feedStatus: listStore.feedStatus,
                    manualSyncing: listStore.manualSyncing,
                    searchQuery: $searchQuery,
                    searchFocused: $searchFocused,
                    isSearching: listStore.isSearching,
                    onRetrySync: { listStore.startFeed() },
                    onNewChat: {
                        openRowId = nil
                        searchFocused = false
                        tactile.modeToggle()
                        router.openNewDraft()
                        collapseOverlayMasterIfNeeded()
                    }
                )

                conversationScrollList
            }

            if let toast = activity.toastMessage {
                SidebarToastBannerView(message: toast)
                    .padding(.top, 10)
                    .padding(.horizontal, 16)
                    .transition(.move(edge: .top).combined(with: .opacity))
                    .zIndex(10)
            }
        }
        .toolbar(.hidden, for: .navigationBar)
        .onAppear {
            activity.syncEphemeralDraft(from: chatSessionStore)
            consumePendingSearchFocusIfNeeded()
            registerSearchEscapeHandler()
        }
        .onDisappear {
            focusSearchTask?.cancel()
            router.unregisterEscapeHandler(id: searchEscapeId)
        }
        .onChange(of: adaptiveMetrics.isRegularShell) { _, _ in
            registerSearchEscapeHandler()
        }
        .onChange(of: isOverlayMasterVisible) { _, _ in
            registerSearchEscapeHandler()
        }
        .onChange(of: chatSessionStore.draftText) { _, _ in
            activity.syncEphemeralDraft(from: chatSessionStore)
        }
        .onChange(of: chatSessionStore.activeBranchId) { _, _ in
            activity.syncEphemeralDraft(from: chatSessionStore)
        }
        .task(id: searchTaskKey) {
            if trimmedQuery.isEmpty {
                await listStore.search(query: "")
            } else {
                do {
                    try await Task.sleep(for: .milliseconds(200))
                } catch {
                    return
                }
                if !Task.isCancelled {
                    await listStore.search(query: trimmedQuery)
                }
            }
        }
        .onChange(of: searchQuery) { _, _ in openRowId = nil }
        .onChange(of: compactRows) { _, _ in openRowId = nil }
        .onChange(of: router.pendingSearchFocus) { _, isPending in
            if isPending { consumePendingSearchFocusIfNeeded() }
        }
        .onChange(of: hideSubagents) { _, _ in
            openRowId = nil
            Task { await autoFillShortFilteredListIfNeeded() }
        }
        .alert(
            "重命名对话",
            isPresented: Binding(
                get: { renameTarget != nil },
                set: { if !$0 { renameTarget = nil } }
            )
        ) {
            TextField("对话标题", text: $renameDraft)
            Button("取消", role: .cancel) { renameTarget = nil }
            Button("保存") { commitRename() }
        }
    }

    // MARK: - Scroll List

    private var conversationScrollList: some View {
        ScrollViewReader { proxy in
            ScrollView {
                LazyVStack(alignment: .leading, spacing: 0) {
                    Color.clear.frame(height: 0).id(topAnchorId)

                    if listItems.isEmpty {
                        SidebarEmptyStateView(
                            isSearching: isSearching,
                            isSearchLoading: listStore.isSearching,
                            searchError: listStore.searchError,
                            onNewChat: {
                                tactile.modeToggle()
                                router.openNewDraft()
                                collapseOverlayMasterIfNeeded()
                            },
                            onClearSearch: {
                                searchQuery = ""
                                searchFocused = false
                            },
                            onRetrySearch: {
                                tactile.modeToggle()
                                searchRetryToken &+= 1
                            }
                        )
                    } else {
                        if !pinnedItems.isEmpty {
                            SidebarPinnedBackingPlate {
                                ForEach(pinnedItems) { item in
                                    renderListItem(item)
                                }
                            }
                        }

                        VStack(alignment: .leading, spacing: 2) {
                            ForEach(Array(unpinnedItems.enumerated()), id: \.element.id) { index, item in
                                renderListItem(item)
                                    .onAppear {
                                        if !isSearching && index >= max(0, unpinnedItems.count - 5) {
                                            Task { await listStore.loadMore() }
                                        }
                                    }
                            }
                        }

                        if !isSearching && listStore.isLoadingMore {
                            HStack {
                                Spacer()
                                SidebarSpinnerView(size: 12)
                                    .foregroundStyle(tokens.ink3)
                                Spacer()
                            }
                            .padding(.vertical, 12)
                            .accessibilityLabel("正在加载更多对话")
                        }
                    }
                }
                .padding(.horizontal, 8)
                .padding(.bottom, 16)
            }
            .scrollDismissesKeyboard(.interactively)
            .refreshable {
                openRowId = nil
                await listStore.syncFeed()
            }
            .animation(reduceMotion ? nil : MochyMotion.layout, value: listItems.map(\.id))
            .onChange(of: router.chatScrollToTopToken) { _, _ in scrollToTop(proxy: proxy) }
            .onChange(of: hideSubagents) { _, _ in scrollToTop(proxy: proxy) }
            .onChange(of: isSearching) { _, _ in scrollToTop(proxy: proxy) }
            .task(id: "\(listStore.allBranches.count)-\(hideSubagents)") {
                await autoFillShortFilteredListIfNeeded()
            }
        }
    }

    // MARK: - Item Rendering

    @ViewBuilder
    private func renderListItem(_ item: SidebarListItem) -> some View {
        switch item {
        case .rule(_, let label):
            SidebarDayRuleView(label: label)

        case .draft(let draft):
            let (summary, place) = SidebarDisplayBuilder.draftRowModel(for: draft)
            makeSwipeRow(summary: summary, place: place, isDraft: true, isSelected: isDraftOpen)

        case .row(_, let conv, let place):
            makeSwipeRow(
                summary: conv,
                place: place,
                isDraft: false,
                isSelected: activeBranchId == conv.branchId
            )
        }
    }

    @ViewBuilder
    private func makeSwipeRow(
        summary conv: ConversationSummary,
        place: SidebarRowPlace,
        isDraft: Bool,
        isSelected: Bool
    ) -> some View {
        let row = SwipeConversationRowView(
            item: conv,
            place: place,
            models: responderStore.models,
            compact: compactRows,
            isSelected: isSelected,
            isDraft: isDraft,
            isBusy: !isDraft && activity.actionPendingId != nil,
            useRunningHalo: useRunningHalo,
            pauseAnimations: scenePhase != .active,
            pinnedTimeWidth: (!isDraft && conv.pinned) ? pinnedTimeWidth : 0,
            isPinPending: !isDraft && pendingPinIds.contains(conv.branchId),
            isPinAnimating: !isDraft && animatingPinIds.contains(conv.branchId),
            openRowId: $openRowId,
            onSelect: {
                searchFocused = false
                if isDraft {
                    router.activeTab = .chat
                    router.chatPath = [.newDraft]
                } else {
                    if isSearching,
                       let match = listStore.searchItems.first(where: { $0.branch.branchId == conv.branchId }) {
                        listStore.recordSelectedSearchResult(match)
                    }
                    router.openConversation(conv.branchId)
                }
                collapseOverlayMasterIfNeeded()
            },
            onToggleLine: isDraft ? nil : place.line.map { lineInfo in
                {
                    tactile.branchSwitchTick()
                    toggleLine(lineInfo.key)
                }
            },
            onTogglePin: {
                guard !isDraft else { return }
                let willPin = !conv.pinned
                Task { await handleTogglePin(branchId: conv.branchId, willPin: willPin) }
            },
            onToggleRead: {
                guard !isDraft else { return }
                Task {
                    await activity.toggleRead(
                        branchId: conv.branchId,
                        markAsRead: conv.hasUnread,
                        listStore: listStore
                    )
                }
            },
            onRename: {
                guard !isDraft else { return }
                renameTarget = conv
                renameDraft = conv.title
            },
            onDelete: {
                guard !isDraft else { return false }
                return await activity.deleteBranch(
                    branchId: conv.branchId,
                    listStore: listStore,
                    router: router
                )
            },
            onThresholdSnap: { tactile.swipeThresholdSnap() }
        )
        if isSelected && !place.underPin {
            row.mochyPromotedQuietInk()
        } else {
            row
        }
    }
}
