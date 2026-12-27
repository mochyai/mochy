import MochyCore
import SwiftUI

/// Conversation row supporting Web's 3 exact sidebar densities:
/// - Standard `56pt` two-line row with `2×2` meta grid
/// - Compact `44pt` single-line row (`conversationListCompact == true`, regular weight title)
/// - Nested `32pt` indented branch row (`40pt` leading indent + tree connector)
/// Plus ephemeral draft rows (`新对话`) with promoted quiet ink on pinned plates / selected rows.
struct ConversationRowView: View {
    let item: ConversationSummary
    let place: SidebarRowPlace
    let models: [ModelEntry]
    let compact: Bool
    let isSelected: Bool
    let isDraft: Bool
    let useRunningHalo: Bool
    let pauseAnimations: Bool
    let pinnedTimeWidth: CGFloat
    let isPinPending: Bool
    let isPinAnimating: Bool

    @Environment(\.mochyTokens) private var tokens

    private var isOneLine: Bool { compact || place.nested }

    private var rowHeight: CGFloat {
        if place.nested { return 32 }
        return compact ? 44 : 56
    }

    private var avatarEntries: [AvatarEntry] {
        guard !isDraft else { return [] }
        return AvatarEntry.from(responders: item.responders, models: models)
    }

    private var previewText: String {
        let cleaned = MarkdownPreviewText.plain(item.lastMessage)
        return cleaned.isEmpty ? "还没有消息" : cleaned
    }

    private var timeText: String {
        ConversationTimestampFormatter.string(for: place.time)
    }

    private var showRunningHalo: Bool {
        !isDraft && item.isRunning && useRunningHalo && !pauseAnimations
    }

    private var showStatusSlot: Bool {
        guard !isDraft else { return false }
        if item.isRunning {
            return !useRunningHalo
        }
        return item.hasUnread
    }

    private var resolvedAgentState: AgentVisualState {
        guard !isDraft else { return .rest }
        if item.isRunning { return .working }
        if isSelected { return .rest }
        switch item.unreadRunOutcome {
        case .succeeded:
            return .done
        case .failed, .interrupted:
            return .failed
        default:
            return .rest
        }
    }

    private var subagentAccessibilityLabel: String {
        if let starter = place.subagentStarter, !starter.isEmpty {
            return "子任务 · 由「\(starter)」启动"
        }
        return "子任务"
    }

    var body: some View {
        HStack(spacing: 12) {
            ModelAvatarView(
                entries: avatarEntries,
                size: isOneLine ? .compact : .list,
                agentState: resolvedAgentState,
                showRunningHalo: showRunningHalo
            )

            textColumn
                .frame(maxWidth: .infinity, alignment: .leading)

            metaColumn
                .fixedSize(horizontal: true, vertical: false)
        }
        .padding(.leading, place.nested ? 40 : 8)
        .padding(.trailing, 8)
        .frame(height: rowHeight)
        .overlay(alignment: .leading) {
            if place.nested {
                nestedTreeConnector
            }
        }
        .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
    }

    // MARK: - Text Column

    @ViewBuilder
    private var textColumn: some View {
        if place.nested {
            Text(previewText)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .lineLimit(1)
                .frame(height: 16, alignment: .leading)
        } else if compact {
            HStack(spacing: 6) {
                if item.isSubagent {
                    subagentChip
                }
                Text(isDraft ? "新对话" : item.title)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)

                if let former = place.matchedPreviousTitle, !former.isEmpty {
                    Text("曾用名：\(former)")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
            }
            .frame(height: 20, alignment: .leading)
        } else {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 6) {
                    if item.isSubagent {
                        subagentChip
                    }
                    Text(isDraft ? "新对话" : item.title)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                }
                .frame(height: 20, alignment: .leading)

                Text(subtitleText)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
                    .frame(height: 16, alignment: .leading)
            }
        }
    }

    private var subtitleText: String {
        if let former = place.matchedPreviousTitle, !former.isEmpty {
            return "曾用名：\(former)"
        }
        return previewText
    }

    private var subagentChip: some View {
        Text("子任务")
            .font(MochyFont.meta)
            .foregroundStyle(tokens.ink2)
            .padding(.horizontal, 4)
            .padding(.vertical, 2)
            .background(
                tokens.fill2,
                in: RoundedRectangle(cornerRadius: 4, style: .continuous)
            )
            .fixedSize()
            .accessibilityLabel(subagentAccessibilityLabel)
    }

    // MARK: - Meta Column (2x2 Grid vs Single-Line)

    @ViewBuilder
    private var metaColumn: some View {
        if isOneLine {
            HStack(spacing: 6) {
                if showStatusSlot {
                    statusGlyph
                }
                if !isDraft && item.pinned {
                    pinGlyph
                }
                timeLabel
                if let line = place.line {
                    // Reserves exact footprint for the interactive LineToggleChip overlay.
                    LineToggleChipView(branchCount: line.branchCount, expanded: line.expanded)
                        .opacity(0)
                        .accessibilityHidden(true)
                }
            }
        } else {
            VStack(alignment: .trailing, spacing: 2) {
                HStack(spacing: 4) {
                    if !isDraft && item.pinned {
                        pinGlyph
                    }
                    timeLabel
                }
                .frame(height: 20, alignment: .trailing)

                HStack(spacing: 4) {
                    if let line = place.line {
                        if showStatusSlot {
                            statusGlyph
                        }
                        LineToggleChipView(branchCount: line.branchCount, expanded: line.expanded)
                            .opacity(0)
                            .accessibilityHidden(true)
                    } else if showStatusSlot {
                        statusGlyph
                    } else {
                        Color.clear
                            .frame(width: 12, height: 12)
                    }
                }
                .frame(height: 16, alignment: .trailing)
            }
        }
    }

    private var timeLabel: some View {
        Text(timeText)
            .font(MochyFont.metaMono)
            .monospacedDigit()
            .foregroundStyle(tokens.ink3)
            .lineLimit(1)
            .frame(
                minWidth: (!isDraft && item.pinned && pinnedTimeWidth > 0) ? pinnedTimeWidth : nil,
                alignment: .trailing
            )
    }

    private var pinGlyph: some View {
        MochyPinIcon(size: 12, animateInsert: isPinAnimating)
            .foregroundStyle(tokens.accent)
            .opacity(isPinPending ? 0 : 1)
            .accessibilityLabel("已置顶")
    }

    private var statusGlyph: some View {
        Group {
            if item.isRunning {
                MochyRunningSpinnerArcView(size: 12)
            } else {
                Circle()
                    .fill(tokens.mark)
                    .frame(width: 6, height: 6)
                    .accessibilityLabel("未读")
            }
        }
        .frame(width: 12, height: 12)
    }

    /// Subtle tree connector linking a nested `32pt` branch row to its line head's `32pt` avatar column.
    private var nestedTreeConnector: some View {
        Canvas { context, size in
            var path = Path()
            let stemX: CGFloat = 24
            let midY = size.height * 0.5
            path.move(to: CGPoint(x: stemX, y: 0))
            path.addLine(to: CGPoint(x: stemX, y: midY - 3))
            path.addQuadCurve(
                to: CGPoint(x: stemX + 4, y: midY),
                control: CGPoint(x: stemX, y: midY)
            )
            path.addLine(to: CGPoint(x: 34, y: midY))
            context.stroke(
                path,
                with: .color(tokens.line),
                style: StrokeStyle(lineWidth: 1, lineCap: .round, lineJoin: .round)
            )
        }
        .frame(width: 38, height: 32)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}
