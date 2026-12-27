import MochyCore
import SwiftUI

/// Mobile master directory tree for Cloud Space (CS-01):
/// - 52pt `文件空间` header
/// - Section 1 `位置` (`space:/`): `主目录 /` + recursive expandable tree with `selection-slip`
/// - Section 2 `记忆与技能` (`/.agents`): `记忆` & `技能` shortcuts
/// - Section 3 `隐藏目录` (`dot-prefix`, shown iff `showHidden == true`)
/// - Bottom footer with gradient hairline and full-width 44pt `显示隐藏文件` switch row
struct FileSpaceMasterTreeView: View {
    let activePath: String
    let onSelectPath: (String) -> Void

    @Environment(CloudSpaceStore.self) private var store
    @Environment(ConversationListStore.self) private var conversationListStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Namespace private var slipNamespace

    private var normalizedActivePath: String { CloudSpacePathRules.normalize(activePath) }
    private var activeAgentKind: CloudSpaceAgentKind? {
        CloudSpacePathRules.agentSpaceKind(normalizedActivePath)
    }

    private var visibleRootFolders: [CloudFile] {
        store.rootFolders.filter { !CloudSpacePathRules.isHiddenSegment($0.name) }
    }

    private var hiddenRootFolders: [CloudFile] {
        guard store.showHidden else { return [] }
        return store.rootFolders.filter { CloudSpacePathRules.isHiddenSegment($0.name) }
    }

    var body: some View {
        ZStack {
            if !adaptiveMetrics.isRegularShell {
                MochyWindowCanvas()
                    .ignoresSafeArea()
            }

            VStack(spacing: 0) {
                if !adaptiveMetrics.isRegularShell {
                    MochyPageHeader("文件空间")
                }

                ScrollView {
                    VStack(alignment: .leading, spacing: 20) {
                        locationsSection
                        agentShortcutsSection
                        if !hiddenRootFolders.isEmpty {
                            hiddenDirectoriesSection
                        }
                    }
                    .padding(.horizontal, 8)
                    .padding(.top, adaptiveMetrics.isRegularShell ? 6 : 0)
                    .padding(.bottom, 16)
                }
                .refreshable {
                    await store.refreshTree()
                }

                hiddenFilesFooter
            }
            .safeAreaPadding(.bottom, regularBottomSafeInset)
        }
    }

    // MARK: - Section 1: 位置 (space:/)

    private var locationsSection: some View {
        VStack(alignment: .leading, spacing: 2) {
            sectionHeader(title: "位置", meta: "space:/")

            HStack(spacing: 2) {
                Color.clear
                    .frame(width: 44, height: 44)
                    .accessibilityHidden(true)

                let isHomeActive = normalizedActivePath.isEmpty
                Button {
                    selectDirectory("")
                } label: {
                    HStack(spacing: 8) {
                        MochyHugeicon(.home, size: 17)
                            .foregroundStyle(tokens.ink3)
                        Text("主目录")
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        Text("/")
                            .font(MochyFont.metaMono)
                            .foregroundStyle(tokens.ink3)
                    }
                    .padding(.horizontal, 10)
                    .frame(minHeight: 44, alignment: .leading)
                    .background {
                        if isHomeActive {
                            selectionSlipBackground
                        }
                    }
                    .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(TreeRowPressStyle(isActive: isHomeActive))
                .accessibilityAddTraits(isHomeActive ? [.isButton, .isSelected] : .isButton)
            }

            if store.isLoadingRootTree && store.rootFolders.isEmpty {
                HStack {
                    Spacer()
                    ProgressView()
                        .tint(tokens.ink3)
                    Spacer()
                }
                .padding(.vertical, 24)
            } else {
                ForEach(visibleRootFolders) { folder in
                    FileSpaceTreeBranchView(
                        folder: folder,
                        depth: 0,
                        activePath: normalizedActivePath,
                        expandedPaths: store.expandedPaths,
                        childrenByPath: store.childrenByPath,
                        showHidden: store.showHidden,
                        conversations: conversationListStore.conversations,
                        slipNamespace: slipNamespace,
                        onSelect: selectDirectory,
                        onToggle: toggleBranch
                    )
                }
            }
        }
    }

    // MARK: - Section 2: 记忆与技能 (/.agents)

    private var agentShortcutsSection: some View {
        VStack(alignment: .leading, spacing: 2) {
            sectionHeader(title: "记忆与技能", meta: "/.agents")

            shortcutRow(
                title: "记忆",
                icon: .bookOpenText,
                path: ".agents/memories",
                isActive: activeAgentKind == .memories
            )

            shortcutRow(
                title: "技能",
                icon: .zap,
                path: ".agents/skills",
                isActive: activeAgentKind == .skills
            )
        }
    }

    private func shortcutRow(
        title: String,
        icon: MochyIconName,
        path: String,
        isActive: Bool
    ) -> some View {
        Button {
            selectDirectory(path)
        } label: {
            HStack(spacing: 10) {
                MochyHugeicon(icon, size: 17)
                    .foregroundStyle(isActive ? tokens.accentInk : tokens.ink2)
                Text(title)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, 10)
            .frame(minHeight: 44, alignment: .leading)
            .background {
                if isActive {
                    selectionSlipBackground
                }
            }
            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .buttonStyle(TreeRowPressStyle(isActive: isActive))
        .accessibilityAddTraits(isActive ? [.isButton, .isSelected] : .isButton)
    }

    // MARK: - Section 3: 隐藏目录 (dot-prefix)

    private var hiddenDirectoriesSection: some View {
        VStack(alignment: .leading, spacing: 2) {
            sectionHeader(title: "隐藏目录", meta: "dot-prefix")

            ForEach(hiddenRootFolders) { folder in
                FileSpaceTreeBranchView(
                    folder: folder,
                    depth: 0,
                    activePath: normalizedActivePath,
                    expandedPaths: store.expandedPaths,
                    childrenByPath: store.childrenByPath,
                    showHidden: store.showHidden,
                    conversations: conversationListStore.conversations,
                    slipNamespace: slipNamespace,
                    onSelect: selectDirectory,
                    onToggle: toggleBranch
                )
            }
        }
    }

    // MARK: - Footer: 显示隐藏文件 (⌘⇧.)

    private var hiddenFilesFooter: some View {
        VStack(spacing: 0) {
            MochyGradientHairline(axis: .horizontal, inset: 8)

            Button {
                toggleShowHidden()
            } label: {
                HStack(spacing: 8) {
                    Text("显示隐藏文件")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)

                    Spacer(minLength: 8)

                    MochySwitchIndicatorView(isOn: store.showHidden, size: .small)
                }
                .padding(.horizontal, 10)
                .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
            }
            .buttonStyle(TreeRowPressStyle(isActive: false))
            .padding(.horizontal, 8)
            .padding(.vertical, 8)
            .accessibilityLabel("显示隐藏文件")
            .accessibilityValue(store.showHidden ? "开" : "关")
        }
    }

    // MARK: - Shared Subviews & Actions

    private func sectionHeader(title: String, meta: String) -> some View {
        HStack {
            Text(title)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
            Spacer(minLength: 8)
            Text(meta)
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink3)
        }
        .padding(.horizontal, 10)
        .padding(.bottom, 4)
    }

    private var selectionSlipBackground: some View {
        RoundedRectangle(cornerRadius: 6, style: .continuous)
            .fill(tokens.fill2)
            .mochyElevation(.elev0)
            .matchedGeometryEffect(
                id: "cloud-tree-slip",
                in: slipNamespace,
                isSource: true
            )
    }

    private func selectDirectory(_ path: String) {
        tactile.branchSwitchTick()
        if reduceMotion {
            onSelectPath(path)
        } else {
            withAnimation(MochyMotion.layout) {
                onSelectPath(path)
            }
        }
    }

    private func toggleBranch(_ path: String) {
        tactile.branchSwitchTick()
        Task {
            if reduceMotion {
                await store.toggleExpanded(path: path)
            } else {
                await store.toggleExpanded(path: path)
            }
        }
    }

    private func toggleShowHidden() {
        tactile.modeToggle()
        if reduceMotion {
            store.showHidden.toggle()
        } else {
            withAnimation(MochyMotion.pop) {
                store.showHidden.toggle()
            }
        }
    }
}
