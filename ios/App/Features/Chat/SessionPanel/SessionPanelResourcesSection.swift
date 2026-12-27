import MochyCore
import SwiftUI

/// Running background tasks & subagents (`PNL-07`), branch files (`PNL-08`), and timed monitors (`PNL-09`)
/// matching `SessionPanelSections.vue` & `SessionFilesSection.vue`.
struct SessionPanelResourcesSection: View {
    enum Mode {
        case running
        case files
        case monitor
    }

    let mode: Mode
    @Bindable var controller: SessionPanelController
    let branchId: String?
    let treeId: String?
    let onOpenSubagent: (String) -> Void
    let onOpenFile: (PreviewFile) -> Void

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(ConversationListStore.self) private var listStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var showEndedResources = false
    @State private var showEndedMonitors = false

    var body: some View {
        switch mode {
        case .running:
            runningSectionView
        case .files:
            filesSectionView
        case .monitor:
            monitorSectionView
        }
    }

    // MARK: - Running Tasks & Subagents (`PNL-07`)

    private var runningSectionView: some View {
        let lists = controller.resourceLists(listStore: listStore)
        return VStack(alignment: .leading, spacing: 4) {
            if lists.running.isEmpty {
                Text("没有运行中的后台任务或子 Agent。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            } else {
                ForEach(lists.running) { item in
                    resourceRow(item, isEnded: false)
                }
            }

            if !lists.ended.isEmpty {
                endedExpanderButton(count: lists.ended.count, isExpanded: $showEndedResources)
                if showEndedResources {
                    ForEach(lists.ended) { item in
                        resourceRow(item, isEnded: true)
                    }
                    .transition(.opacity)
                }
            }
        }
    }

    private func resourceRow(_ item: SessionResourceItem, isEnded: Bool) -> some View {
        HStack(spacing: 10) {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(isEnded ? tokens.fill1 : tokens.runSoft)
                .frame(width: 28, height: 28)
                .overlay {
                    if item.kind == .agent {
                        AgentSymbolView(size: 14, state: isEnded ? .done : .working)
                            .foregroundStyle(isEnded ? tokens.ink3 : tokens.runInk)
                    } else {
                        MochyHugeicon(.terminalSquare, size: 14)
                            .foregroundStyle(isEnded ? tokens.ink3 : tokens.runInk)
                    }
                }

            VStack(alignment: .leading, spacing: 2) {
                Text(item.title)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Text(item.stopping ? "正在停止…" : item.detail)
                    .font(MochyFont.meta)
                    .foregroundStyle(item.stopFailed ? tokens.dangerInk : tokens.ink2)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if let sessionId = item.sessionId, !sessionId.isEmpty {
                Button {
                    tactile.branchSwitchTick()
                    onOpenSubagent(sessionId)
                } label: {
                    Text("打开")
                        .font(MochyFont.metaMedium)
                        .foregroundStyle(tokens.ink)
                        .padding(.horizontal, 10)
                        .frame(height: 28)
                        .background(tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("打开 \(item.title)")
            }

            if !isEnded && (item.taskId != nil || item.sessionId != nil) {
                Button {
                    tactile.modeToggle()
                    Task {
                        await controller.stopResource(
                            item,
                            chat: chatSessionStore,
                            treeId: treeId ?? branchId
                        )
                    }
                } label: {
                    Group {
                        if item.stopping {
                            MochyRunningSpinnerArcView(size: 12)
                        } else {
                            MochyHugeicon(.square, size: 12)
                                .foregroundStyle(tokens.ink2)
                        }
                    }
                    .frame(width: 32, height: 28)
                    .background(tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
                .disabled(item.stopping)
                .accessibilityLabel("停止 \(item.title)")
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 44)
        .opacity(isEnded ? 0.6 : 1.0)
    }

    // MARK: - Files (`PNL-08`)

    private var filesSectionView: some View {
        VStack(alignment: .leading, spacing: 4) {
            if controller.filesLoading && controller.branchFiles.isEmpty {
                HStack(spacing: 8) {
                    MochyRunningSpinnerArcView(size: 14)
                    Text("正在加载文件…")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
            } else if let error = controller.filesError, controller.branchFiles.isEmpty {
                HStack(spacing: 8) {
                    Text(error)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                        .frame(maxWidth: .infinity, alignment: .leading)
                    Button {
                        tactile.branchSwitchTick()
                        Task { await controller.refreshFiles(chat: chatSessionStore, branchId: branchId) }
                    } label: {
                        HStack(spacing: 4) {
                            MochyHugeicon(.refreshCw, size: 12)
                            Text("重试")
                                .font(MochyFont.metaMedium)
                        }
                        .foregroundStyle(tokens.ink)
                        .padding(.horizontal, 10)
                        .frame(height: 28)
                        .background(tokens.fill1, in: Capsule())
                    }
                    .buttonStyle(.plain)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
            } else if controller.branchFiles.isEmpty {
                Text("本会话还没有相关文件。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            } else {
                ForEach(controller.branchFiles) { file in
                    fileRowView(file)
                }
            }
        }
    }

    private func fileRowView(_ file: BranchFileItem) -> some View {
        Button {
            guard !file.deleted, let branchId else { return }
            tactile.branchSwitchTick()
            let preview = SessionFilePresentation.makePreviewFile(
                from: file,
                branchId: branchId,
                cloudSpaceEnabled: capabilitiesStore.cloudSpace
            )
            onOpenFile(preview)
        } label: {
            HStack(spacing: 10) {
                MochyHugeicon(SessionFilePresentation.icon(for: file), size: 15)
                    .foregroundStyle(tokens.ink3)

                VStack(alignment: .leading, spacing: 2) {
                    Text(file.deleted ? "[附件已删除] \(file.name)" : file.name)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                        .truncationMode(.middle)
                    Text(SessionFilePresentation.subtitle(for: file))
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minHeight: 44)
            .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
        }
        .buttonStyle(.plain)
        .disabled(file.deleted)
        .opacity(file.deleted ? 0.6 : 1.0)
    }

    // MARK: - Monitors (`PNL-09`)

    private var monitorSectionView: some View {
        let lists = controller.monitorLists()
        return VStack(alignment: .leading, spacing: 4) {
            if lists.active.isEmpty {
                Text("没有运行中的 Monitor。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            } else {
                ForEach(lists.active) { row in
                    monitorRowView(row, isEnded: false)
                }
            }

            if !lists.ended.isEmpty {
                endedExpanderButton(count: lists.ended.count, isExpanded: $showEndedMonitors)
                if showEndedMonitors {
                    ForEach(lists.ended) { row in
                        monitorRowView(row, isEnded: true)
                    }
                    .transition(.opacity)
                }
            }
        }
    }

    private func monitorRowView(_ row: SessionMonitorRow, isEnded: Bool) -> some View {
        HStack(alignment: .top, spacing: 10) {
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(isEnded ? tokens.fill1 : tokens.runSoft)
                .frame(width: 28, height: 28)
                .overlay {
                    MochyHugeicon(.eye, size: 14)
                        .foregroundStyle(isEnded ? tokens.ink3 : tokens.runInk)
                }

            VStack(alignment: .leading, spacing: 2) {
                Text(row.title)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                if !row.schedule.isEmpty {
                    Text(row.schedule)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)
                }
                Text(row.detail)
                    .font(MochyFont.meta)
                    .foregroundStyle(row.cancelFailed ? tokens.dangerInk : tokens.ink2)
                    .lineLimit(1)
                if let error = row.error {
                    Text(error)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.dangerInk)
                        .lineLimit(2)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            if !isEnded {
                Button {
                    tactile.modeToggle()
                    Task {
                        await controller.cancelMonitor(
                            row,
                            chat: chatSessionStore,
                            treeId: treeId ?? branchId
                        )
                    }
                } label: {
                    Group {
                        if row.stopping {
                            MochyRunningSpinnerArcView(size: 12)
                        } else {
                            MochyHugeicon(.square, size: 12)
                                .foregroundStyle(tokens.ink2)
                        }
                    }
                    .frame(width: 32, height: 28)
                    .background(tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
                .disabled(row.stopping)
                .accessibilityLabel("取消 \(row.title)")
            }
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 44)
        .opacity(isEnded ? 0.6 : 1.0)
    }

    private func endedExpanderButton(count: Int, isExpanded: Binding<Bool>) -> some View {
        Button {
            tactile.branchSwitchTick()
            if reduceMotion {
                isExpanded.wrappedValue.toggle()
            } else {
                withAnimation(MochyMotion.layout) {
                    isExpanded.wrappedValue.toggle()
                }
            }
        } label: {
            HStack(spacing: 4) {
                Text("已结束 \(count)")
                    .font(MochyFont.metaMedium.monospacedDigit())
                MochyHugeicon(.chevronDown, size: 12)
                    .rotationEffect(.degrees(isExpanded.wrappedValue ? 180 : 0))
            }
            .foregroundStyle(tokens.ink2)
            .padding(.horizontal, 10)
            .padding(.vertical, 6)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }
}
