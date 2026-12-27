import MochyCore
import SwiftUI

// MARK: - Consecutive File Tool Grouping (`groupToolCalls`)

enum ToolCallGroupEntry: Identifiable {
    case single(ToolCallItem)
    case fileGroup(id: String, kind: FileGroupKind, calls: [ToolCallItem])

    var id: String {
        switch self {
        case .single(let call): return call.id
        case .fileGroup(let id, _, _): return id
        }
    }
}

enum ToolCallGrouper {
    static func group(_ calls: [ToolCallItem]) -> [ToolCallGroupEntry] {
        var entries: [ToolCallGroupEntry] = []
        var i = 0
        while i < calls.count {
            let current = calls[i]
            let kind = FriendlyToolFormatter.present(current).kind.fileGroupType
            if let kind {
                var run: [ToolCallItem] = [current]
                var j = i + 1
                while j < calls.count,
                      FriendlyToolFormatter.present(calls[j]).kind.fileGroupType == kind {
                    run.append(calls[j])
                    j += 1
                }
                if run.count >= 2 {
                    entries.append(.fileGroup(id: "fg-\(kind.rawValue)-\(current.id)", kind: kind, calls: run))
                } else {
                    entries.append(.single(current))
                }
                i = j
            } else {
                entries.append(.single(current))
                i += 1
            }
        }
        return entries
    }
}

// MARK: - Grouped File Operations View (`ToolCallFileGroupBubble.vue`, `T-17`)

struct ToolCallFileGroupView: View {
    let groupId: String
    let kind: FileGroupKind
    let calls: [ToolCallItem]
    let retainedState: TranscriptRetainedState?
    let autoCollapseInner: Bool
    let onToggleFeedback: () -> Void
    let onOpenSource: ([ToolCallItem]) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var localExpandedIds: Set<String> = []
    @State private var localInnerExpandedIds: Set<String> = []

    private var groupTickStatus: ToolStatusTickView.Status {
        // Error takes precedence over running, then done.
        if calls.contains(where: { FriendlyToolFormatter.extractFailure(from: $0) != nil }) {
            return .error
        }
        if calls.contains(where: { $0.status == .running }) {
            return .running
        }
        if calls.allSatisfy({ $0.status == .aborted || $0.status == .notExecuted }) {
            return .aborted
        }
        return .done
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            HStack(spacing: 6) {
                ToolStatusTickView(status: groupTickStatus)
                    .frame(width: 6, height: 16)

                MochyHugeicon(kind.icon, size: 12)
                    .foregroundStyle(tokens.accent)

                Text(kind.title)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)

                Text("\(calls.count)")
                    .font(MochyFont.metaMono)
                    .monospacedDigit()
                    .foregroundStyle(tokens.ink3)

                Spacer(minLength: 4)
            }
            .frame(minHeight: 24)

            VStack(alignment: .leading, spacing: 4) {
                ForEach(calls) { call in
                    fileRow(call)
                }
            }
            .padding(.leading, 12)
        }
        .accessibilityIdentifier("toolFileGroup.\(groupId)")
    }

    private func isExpanded(_ id: String) -> Bool {
        retainedState?.expandedToolIds.contains(id) ?? localExpandedIds.contains(id)
    }

    private func toggleExpanded(_ id: String) {
        onToggleFeedback()
        let action = {
            if let retainedState {
                retainedState.toggleTool(id)
            } else if localExpandedIds.contains(id) {
                localExpandedIds.remove(id)
            } else {
                localExpandedIds.insert(id)
            }
        }
        if reduceMotion { action() } else { withAnimation(MochyMotion.layout) { action() } }
    }

    private func isInnerExpanded(_ key: String) -> Bool {
        if !autoCollapseInner { return true }
        return retainedState?.expandedInnerFoldIds.contains(key) ?? localInnerExpandedIds.contains(key)
    }

    private func toggleInner(_ key: String) {
        onToggleFeedback()
        let action = {
            if let retainedState {
                retainedState.toggleInnerFold(key)
            } else if localInnerExpandedIds.contains(key) {
                localInnerExpandedIds.remove(key)
            } else {
                localInnerExpandedIds.insert(key)
            }
        }
        if reduceMotion { action() } else { withAnimation(MochyMotion.layout) { action() } }
    }

    @ViewBuilder
    private func fileRow(_ call: ToolCallItem) -> some View {
        let pres = FriendlyToolFormatter.present(call)
        let failure = FriendlyToolFormatter.extractFailure(from: call)
        let notice = FriendlyToolFormatter.extractOutputNotice(from: call)
        let expanded = isExpanded(call.id)
        let pathText = pres.summary ?? fallbackPlaceholder

        VStack(alignment: .leading, spacing: 4) {
            Button {
                toggleExpanded(call.id)
            } label: {
                HStack(spacing: 6) {
                    MochyHugeicon(.fileText, size: 12)
                        .foregroundStyle(tokens.ink3)

                    Text(pathText)
                        .font(MochyFont.codeSmall)
                        .foregroundStyle(tokens.inkSoft)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    Spacer(minLength: 4)

                    if !expanded, let notice {
                        ToolOutputBadgeView(notice: notice)
                    }

                    fileRowMetrics(call: call, pres: pres)

                    MochyHugeicon(.chevronRight, size: 12)
                        .foregroundStyle(tokens.ink3)
                        .rotationEffect(.degrees(expanded ? 90 : 0))
                        .frame(width: 20, height: 24)
                }
                .frame(minHeight: 24)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            if let failure, !failure.isEmpty {
                ToolCallFailureBarView(message: failure, expanded: expanded)
            }

            if expanded {
                ToolCallFileDetailsView(
                    call: call,
                    kind: kind,
                    innerExpanded: isInnerExpanded("\(call.id):file"),
                    onToggleInner: { toggleInner("\(call.id):file") }
                )
                .padding(.bottom, 4)

                if let notice {
                    ToolOutputNoticeView(notice: notice)
                }
            }
        }
    }

    @ViewBuilder
    private func fileRowMetrics(call: ToolCallItem, pres: FriendlyToolPresentation) -> some View {
        if kind == .read && !pres.filterPills.isEmpty {
            HStack(spacing: 4) {
                ForEach(pres.filterPills, id: \.self) { pill in
                    Text(pill)
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)
                        .padding(.horizontal, 5)
                        .padding(.vertical, 1)
                        .background(tokens.fill1, in: Capsule())
                }
            }
        } else if let added = call.diffAdded, let removed = call.diffRemoved, (added > 0 || removed > 0) {
            HStack(spacing: 4) {
                if added > 0 {
                    ToolCallFlipCountView(value: added, prefix: "+", color: tokens.okInk)
                }
                if removed > 0 {
                    ToolCallFlipCountView(value: removed, prefix: "-", color: tokens.dangerInk)
                }
            }
        } else if kind == .write, let added = call.diffAdded, added > 0 {
            ToolCallFlipCountView(value: added, prefix: "+", color: tokens.okInk)
        }
    }

    private var fallbackPlaceholder: String {
        switch kind {
        case .read: "正在读取文件路径..."
        case .write: "正在写入文件路径..."
        case .edit: "正在编辑文件..."
        }
    }
}

// MARK: - In-Place Expandable File Details (`ToolCallFileDetails.vue` / `ToolCallEditDiff.vue` / `ToolCallFileLines.vue`)

struct ToolCallFileDetailsView: View {
    let call: ToolCallItem
    let kind: FileGroupKind
    let innerExpanded: Bool
    let onToggleInner: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let args = FriendlyToolFormatter.parseLenientJSONObject(call.argumentsJSON)
        switch kind {
        case .edit:
            editDiffSection(args: args)
        case .write:
            let content = (args?["content"] as? String) ?? (args?["new_string"] as? String) ?? ""
            if !content.isEmpty {
                fileLinesWell(text: content, pinBottom: call.status == .running)
            }
        case .read:
            let text = call.resultText ?? ""
            if !text.isEmpty {
                fileLinesWell(text: text, pinBottom: false)
            }
        }
    }

    @ViewBuilder
    private func editDiffSection(args: [String: Any]?) -> some View {
        let oldStr = (args?["old_string"] as? String) ?? (args?["old_str"] as? String) ?? ""
        let newStr = (args?["new_string"] as? String) ?? (args?["new_str"] as? String) ?? ""
        if oldStr.isEmpty && newStr.isEmpty {
            if let result = call.resultText, !result.isEmpty {
                fileLinesWell(text: result, pinBottom: false)
            } else {
                Text("正在解析编辑内容...")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
            }
        } else {
            let oldLines = oldStr.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
            let newLines = newStr.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
            let totalChanged = oldLines.count + newLines.count

            ToolInnerFoldView(
                shouldFold: totalChanged > 6,
                isExpanded: innerExpanded,
                collapsedHeight: 100,
                expandLabel: "展开完整 Diff（\(totalChanged) 行）",
                collapseLabel: "收起 Diff",
                onToggle: onToggleInner
            ) {
                ScrollView(.horizontal, showsIndicators: false) {
                    VStack(alignment: .leading, spacing: 0) {
                        ForEach(Array(oldLines.enumerated()), id: \.offset) { _, line in
                            diffLine(prefix: "−", text: line, isAddition: false)
                        }
                        ForEach(Array(newLines.enumerated()), id: \.offset) { _, line in
                            diffLine(prefix: "+", text: line, isAddition: true)
                        }
                    }
                    .padding(.vertical, 6)
                }
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        }
    }

    private func diffLine(prefix: String, text: String, isAddition: Bool) -> some View {
        HStack(alignment: .top, spacing: 6) {
            Text(prefix)
                .font(MochyFont.codeSmall)
                .foregroundStyle(isAddition ? tokens.okInk : tokens.dangerInk)
                .frame(width: 12, alignment: .center)
            Text(text.isEmpty ? " " : text)
                .font(MochyFont.codeSmall)
                .foregroundStyle(tokens.ink)
                .textSelection(.enabled)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 8)
        .padding(.vertical, 1)
        .background(isAddition ? tokens.okSoft : tokens.dangerSoft)
    }

    private func fileLinesWell(text: String, pinBottom: Bool) -> some View {
        let lines = text.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        let shouldFold = lines.count > 3 || text.count > 300

        return ToolInnerFoldView(
            shouldFold: shouldFold,
            isExpanded: innerExpanded,
            pinBottom: pinBottom,
            collapsedHeight: 58,
            expandLabel: "展开全部（\(lines.count) 行）",
            collapseLabel: "收起",
            onToggle: onToggleInner
        ) {
            ScrollView(.horizontal, showsIndicators: false) {
                VStack(alignment: .leading, spacing: 1) {
                    ForEach(Array(lines.prefix(200).enumerated()), id: \.offset) { idx, line in
                        HStack(alignment: .top, spacing: 8) {
                            Text("\(idx + 1)")
                                .font(MochyFont.metaMono)
                                .monospacedDigit()
                                .foregroundStyle(tokens.ink3)
                                .frame(minWidth: 22, alignment: .trailing)
                            Text(line.isEmpty ? " " : line)
                                .font(MochyFont.codeSmall)
                                .foregroundStyle(tokens.ink)
                                .textSelection(.enabled)
                        }
                    }
                }
                .padding(10)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
    }
}
