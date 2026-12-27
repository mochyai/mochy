import MochyCore
import SwiftUI

/// Shared callbacks & data context passed to `SessionPanelTilesView`, `SessionPanelDrawerView`,
/// and `SessionPanelSectionRouter`.
struct SessionPanelContext {
    let controller: SessionPanelController
    let branchId: String?
    let treeId: String?
    let messages: [ChatMessageItem]
    let canShare: Bool
    let isWideViewport: Bool

    let onClose: () -> Void
    let onShare: () -> Void
    let onOpenSaveDialog: () -> Void
    let onManage: () -> Void
    let onCompact: () -> Void
    let onOpenSubagent: (String) -> Void
    let onOpenFile: (PreviewFile) -> Void

    @MainActor var envLocked: Bool { controller.isEnvLocked(branchId: branchId) }
    @MainActor var activeFileCount: Int { controller.branchFiles.filter { !$0.deleted }.count }
    @MainActor func isChatMode(responder: ResponderStore) -> Bool { responder.mode == .chat }
    @MainActor func manageLabel(responder: ResponderStore) -> String {
        isChatMode(responder: responder) ? "管理模型" : "管理 Agent"
    }
    @MainActor func usageSummary(responder: ResponderStore) -> SessionUsageSummary? {
        SessionUsageCalculator.summarize(
            messages: messages,
            window: responder.selectedModel?.contextWindow,
            compactionThreshold: responder.selectedModel?.effectiveCompactionThreshold
        )
    }
}

/// Dual-layout SessionPanel router dynamically switching between `tiles` (control-center popover)
/// and `drawer` (full-height slide-over sheet) based on `preferencesStore.sessionPanelLayout`.
struct SessionPanelView: View {
    let context: SessionPanelContext

    @Environment(PreferencesStore.self) private var preferencesStore

    var body: some View {
        if preferencesStore.sessionPanelLayout == .drawer {
            SessionPanelDrawerView(context: context)
        } else {
            SessionPanelTilesView(context: context)
        }
    }
}

/// Routes a `SessionPanelSection` to its corresponding detail view across both layouts.
struct SessionPanelSectionRouter: View {
    let section: SessionPanelSection
    let context: SessionPanelContext
    let onOpenImageModel: () -> Void

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(ResponderStore.self) private var responderStore
    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        switch section {
        case .machine:
            SessionPanelEnvironmentSection(
                controller: context.controller,
                branchId: context.branchId
            )
        case .tools:
            SessionPanelCapabilitiesSection(
                mode: .tools,
                controller: context.controller,
                onOpenImageModel: onOpenImageModel
            )
        case .imageModel:
            SessionPanelCapabilitiesSection(
                mode: .imageModel,
                controller: context.controller,
                onOpenImageModel: onOpenImageModel
            )
        case .skills:
            SessionPanelCapabilitiesSection(
                mode: .skills,
                controller: context.controller,
                onOpenImageModel: onOpenImageModel
            )
        case .running:
            SessionPanelResourcesSection(
                mode: .running,
                controller: context.controller,
                branchId: context.branchId,
                treeId: context.treeId,
                onOpenSubagent: context.onOpenSubagent,
                onOpenFile: context.onOpenFile
            )
        case .files:
            SessionPanelResourcesSection(
                mode: .files,
                controller: context.controller,
                branchId: context.branchId,
                treeId: context.treeId,
                onOpenSubagent: context.onOpenSubagent,
                onOpenFile: context.onOpenFile
            )
        case .monitor:
            SessionPanelResourcesSection(
                mode: .monitor,
                controller: context.controller,
                branchId: context.branchId,
                treeId: context.treeId,
                onOpenSubagent: context.onOpenSubagent,
                onOpenFile: context.onOpenFile
            )
        case .usage:
            if let usage = context.usageSummary(responder: responderStore) {
                UsageDetailsView(
                    usage: usage,
                    showCompact: context.branchId != nil,
                    canCompact: chatSessionStore.canCompactContext
                        && !(responderStore.selectedModel?.isPureImage ?? false),
                    isCompacting: context.controller.isCompacting,
                    onCompact: context.onCompact
                )
                .padding(.horizontal, 6)
            } else {
                Text("还没有用量数据。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            }
        }
    }
}

/// Shared tile factory ensuring identical labels, values, lamps, and disabled rules across
/// both `tiles` and `drawer` layouts (`PNL-02`).
@MainActor
enum SessionPanelTileFactory {
    static func lockUnavailableBanner(tokens: MochyTokens) -> some View {
        Text("默认锁定环境需要沙箱部署")
            .font(MochyFont.meta)
            .foregroundStyle(tokens.warnInk)
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
    }

    static func machineTile(
        context: SessionPanelContext,
        environments: EnvironmentsStore,
        capabilities: CapabilitiesStore,
        responder: ResponderStore,
        selected: Bool,
        action: @escaping () -> Void
    ) -> SessionTileView {
        let focus = context.controller.focusLabel(environments: environments, branchId: context.branchId)
        let count = context.controller.mountedCount(
            environments: environments,
            capabilities: capabilities,
            branchId: context.branchId
        )
        let value = count > 1 ? "\(focus) · \(count)" : focus
        let mounted = context.controller.mountedComputerBadge(
            environments: environments,
            capabilities: capabilities,
            branchId: context.branchId
        )
        return SessionTileView(
            icon: .laptop,
            label: "环境",
            value: value,
            note: context.controller.envTileNote(environments: environments, capabilities: capabilities),
            isOn: mounted != nil || count > 0,
            isSelected: selected,
            isDisabled: context.isChatMode(responder: responder),
            lamp: mounted.map { $0.online ? .ok : .idle },
            action: action
        )
    }

    static func lockTile(
        context: SessionPanelContext,
        chat: ChatSessionStore,
        responder: ResponderStore,
        capabilities: CapabilitiesStore,
        tactile: TactileEngine
    ) -> SessionTileView {
        let locked = context.envLocked
        let canToggle = context.controller.canToggleLock(
            responder: responder,
            capabilities: capabilities,
            branchId: context.branchId
        )
        return SessionTileView(
            icon: .lock,
            label: "锁定环境",
            value: locked ? "已锁定 · 只读" : "未锁定",
            isOn: locked,
            isToggleOn: locked,
            isDisabled: context.isChatMode(responder: responder) || !canToggle || context.controller.lockBusy
        ) {
            tactile.modeToggle()
            Task {
                await context.controller.toggleLock(
                    chat: chat,
                    responder: responder,
                    capabilities: capabilities,
                    branchId: context.branchId
                )
            }
        }
    }

    static func toolsTile(
        context: SessionPanelContext,
        responder: ResponderStore,
        selected: Bool,
        action: @escaping () -> Void
    ) -> SessionTileView {
        let count = context.controller.draftTools.count
        return SessionTileView(
            icon: .slidersHorizontal,
            label: "能力",
            value: "\(count) 项已开",
            isOn: count > 0,
            isSelected: selected,
            isDisabled: context.isChatMode(responder: responder),
            action: action
        )
    }

    static func skillsTile(
        context: SessionPanelContext,
        responder: ResponderStore,
        selected: Bool,
        action: @escaping () -> Void
    ) -> SessionTileView {
        let count = context.controller.draftSkills.count
        return SessionTileView(
            icon: .layers,
            label: "Skills",
            value: count > 0 ? "\(count) 个已开" : "未开启",
            isOn: count > 0,
            isSelected: selected,
            isDisabled: context.isChatMode(responder: responder),
            action: action
        )
    }
}
