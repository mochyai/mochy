import MochyCore
import SwiftUI

/// Interactive bidirectional swipe wrapper matching `SwipeConversationRow.vue` and `motion.md` §4:
/// - Adapts to `56pt` standard, `44pt` compact, and `32pt` nested row densities.
/// - `99ms` velocity projection (`0.99 / (1 - 0.99)` ms), `1.35×` horizontal lock, `0.22` overscroll damping.
/// - Disables swipe/context menu on ephemeral drafts; locks interaction when `isBusy == true`.
/// - Keeps swipe track open during the `180ms` slide-left delete exit animation.
/// - Overlays the interactive `LineToggleChip` outside the row button so tapping `N枝` never selects the row.
struct SwipeConversationRowView: View {
    let item: ConversationSummary
    let place: SidebarRowPlace
    let models: [ModelEntry]
    let compact: Bool
    let isSelected: Bool
    let isDraft: Bool
    let isBusy: Bool
    let useRunningHalo: Bool
    let pauseAnimations: Bool
    let pinnedTimeWidth: CGFloat
    let isPinPending: Bool
    let isPinAnimating: Bool
    @Binding var openRowId: String?

    let onSelect: () -> Void
    let onToggleLine: (() -> Void)?
    let onTogglePin: () -> Void
    let onToggleRead: () -> Void
    let onRename: () -> Void
    let onDelete: () async -> Bool
    let onThresholdSnap: () -> Void

    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var offset: CGFloat = 0
    @State private var dragStartOffset: CGFloat = 0
    @State private var dragAxis: DragAxis = .undecided
    @State private var crossedThreshold = false
    @State private var suppressNextTap = false
    @State private var isDeletingExit = false

    private enum DragAxis {
        case undecided
        case horizontal
        case vertical
    }

    private enum OpenSide {
        case none
        case leading
        case trailing
    }

    private let buttonGap: CGFloat = 6
    /// iOS fast scroll deceleration projection (`0.99 / (1 - 0.99)` ms = 99ms).
    private let projectionSeconds: CGFloat = 0.099

    private var isOneLine: Bool { compact || place.nested }

    private var rowHeight: CGFloat {
        if place.nested { return 32 }
        return compact ? 44 : 56
    }

    private var actionStripHeight: CGFloat {
        if place.nested { return 28 }
        return compact ? 38 : 50
    }

    private var leadingRevealWidth: CGFloat { isOneLine ? 168 : 152 }
    private var trailingRevealWidth: CGFloat { isOneLine ? 148 : 136 }
    private var isSwipeDisabled: Bool { isDraft || isBusy || isDeletingExit }
    private var isOpenRow: Bool { openRowId == item.branchId }

    var body: some View {
        GeometryReader { proxy in
            let exitShift: CGFloat = isDeletingExit ? -(proxy.size.width + 16) : 0

            ZStack {
                if !isDraft && offset > 1 {
                    HStack(spacing: 0) {
                        SidebarLeadingSwipeStrip(
                            item: item,
                            isOneLine: isOneLine,
                            isNested: place.nested,
                            isBusy: isBusy,
                            buttonGap: buttonGap,
                            height: actionStripHeight,
                            onTogglePin: {
                                onThresholdSnap()
                                settle(to: .none)
                                onTogglePin()
                            },
                            onToggleRead: {
                                onThresholdSnap()
                                settle(to: .none)
                                onToggleRead()
                            }
                        )
                        .frame(width: leadingRevealWidth - buttonGap)
                        .offset(x: offset - leadingRevealWidth)
                        Spacer(minLength: 0)
                    }
                }

                if !isDraft && offset < -1 {
                    HStack(spacing: 0) {
                        Spacer(minLength: 0)
                        SidebarTrailingSwipeStrip(
                            isOneLine: isOneLine,
                            isNested: place.nested,
                            isBusy: isBusy,
                            buttonGap: buttonGap,
                            height: actionStripHeight,
                            onRename: {
                                onThresholdSnap()
                                settle(to: .none)
                                onRename()
                            },
                            onDelete: triggerDeleteExit
                        )
                        .frame(width: trailingRevealWidth - buttonGap)
                        .offset(x: offset + trailingRevealWidth)
                    }
                }

                rowButtonSurface
                    .offset(x: offset)
                    .overlay(alignment: .trailing) {
                        if let line = place.line, let onToggleLine, !isDraft {
                            lineToggleOverlay(line: line, action: onToggleLine)
                                .offset(x: offset)
                        }
                    }
            }
            .offset(x: exitShift)
            .opacity(isDeletingExit ? 0 : 1)
        }
        .frame(height: rowHeight)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        .simultaneousGesture(horizontalSwipeGesture, isEnabled: !isSwipeDisabled)
        .onChange(of: openRowId) { _, newValue in
            if newValue != item.branchId && offset != 0 && dragAxis != .horizontal && !isDeletingExit {
                settle(to: .none)
            }
        }
    }

    // MARK: - Row Surface

    @ViewBuilder
    private var rowButtonSurface: some View {
        let baseButton = Button {
            handleTap()
        } label: {
            ConversationRowView(
                item: item,
                place: place,
                models: models,
                compact: compact,
                isSelected: isSelected,
                isDraft: isDraft,
                useRunningHalo: useRunningHalo,
                pauseAnimations: pauseAnimations,
                pinnedTimeWidth: pinnedTimeWidth,
                isPinPending: isPinPending,
                isPinAnimating: isPinAnimating
            )
        }
        .buttonStyle(
            SidebarRowButtonStyle(
                onPinnedPlate: place.underPin,
                isSelected: isSelected,
                suppressHighlight: dragAxis == .horizontal || offset != 0
            )
        )
        .accessibilityIdentifier("conversationRow.\(item.branchId)")

        if isDraft {
            baseButton
                .hoverEffect(.highlight)
        } else {
            baseButton
                .hoverEffect(.highlight)
                .contextMenu {
                    contextMenuContent
                }
                .accessibilityActions {
                    Button(item.pinned ? "取消置顶" : "置顶", action: onTogglePin)
                    Button(item.hasUnread ? "标为已读" : "标为未读", action: onToggleRead)
                    Button("重命名", action: onRename)
                    Button("删除", role: .destructive) {
                        triggerDeleteExit()
                    }
                }
        }
    }

    private func lineToggleOverlay(
        line: SidebarRowPlace.LineInfo,
        action: @escaping () -> Void
    ) -> some View {
        Button {
            if openRowId != nil {
                openRowId = nil
            }
            action()
        } label: {
            LineToggleChipView(branchCount: line.branchCount, expanded: line.expanded)
                .frame(minWidth: 32, minHeight: 28, alignment: .trailing)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .padding(.trailing, 8)
        .padding(.top, isOneLine ? 0 : 18)
        .accessibilityLabel(line.expanded ? "收起分支" : "展开 \(line.branchCount) 条分支")
        .accessibilityIdentifier("lineToggle.\(line.key)")
    }

    // MARK: - Gesture (`99ms` Velocity Projection)

    private var horizontalSwipeGesture: some Gesture {
        DragGesture(minimumDistance: 14, coordinateSpace: .global)
            .onChanged { value in
                guard !isSwipeDisabled else { return }
                let dx = value.translation.width
                let dy = value.translation.height

                if dragAxis == .undecided {
                    if max(abs(dx), abs(dy)) < 12 { return }
                    if abs(dx) > abs(dy) * 1.35 {
                        dragAxis = .horizontal
                        dragStartOffset = offset
                        crossedThreshold = abs(offset) >= threshold(for: offset)
                        suppressNextTap = true
                        if openRowId != nil && openRowId != item.branchId {
                            openRowId = nil
                        }
                    } else {
                        dragAxis = .vertical
                        return
                    }
                }

                guard dragAxis == .horizontal else { return }

                let raw = dragStartOffset + dx
                let nextOffset = dampedOffset(for: raw)
                offset = nextOffset

                let nowCrossed = abs(nextOffset) >= threshold(for: nextOffset)
                if nowCrossed != crossedThreshold {
                    crossedThreshold = nowCrossed
                    if nowCrossed {
                        onThresholdSnap()
                    }
                }
            }
            .onEnded { value in
                defer {
                    dragAxis = .undecided
                    crossedThreshold = false
                }
                guard dragAxis == .horizontal else { return }

                let projected = offset + value.velocity.width * projectionSeconds
                if projected < -(trailingRevealWidth / 3.0) {
                    settle(to: .trailing)
                } else if projected > (leadingRevealWidth / 3.0) {
                    settle(to: .leading)
                } else {
                    settle(to: .none)
                }
                Task { @MainActor in
                    suppressNextTap = false
                }
            }
    }

    private func dampedOffset(for raw: CGFloat) -> CGFloat {
        if raw > leadingRevealWidth {
            return leadingRevealWidth + (raw - leadingRevealWidth) * 0.22
        }
        if raw < -trailingRevealWidth {
            return -trailingRevealWidth + (raw + trailingRevealWidth) * 0.22
        }
        return raw
    }

    private func threshold(for value: CGFloat) -> CGFloat {
        value >= 0 ? leadingRevealWidth / 3.0 : trailingRevealWidth / 3.0
    }

    private func settle(to side: OpenSide) {
        let target: CGFloat
        switch side {
        case .none:
            target = 0
            if openRowId == item.branchId { openRowId = nil }
        case .leading:
            target = leadingRevealWidth
            openRowId = item.branchId
        case .trailing:
            target = -trailingRevealWidth
            openRowId = item.branchId
        }

        if reduceMotion {
            offset = target
        } else {
            withAnimation(MochyMotion.layout) {
                offset = target
            }
        }
    }

    private func handleTap() {
        if suppressNextTap {
            suppressNextTap = false
            return
        }
        if offset != 0 || isOpenRow {
            settle(to: .none)
            return
        }
        onSelect()
    }

    private func triggerDeleteExit() {
        guard !isBusy && !isDeletingExit else { return }
        onThresholdSnap()
        if reduceMotion {
            isDeletingExit = true
        } else {
            withAnimation(.timingCurve(0.4, 0, 1, 1, duration: 0.18)) {
                isDeletingExit = true
            }
        }
        Task { @MainActor in
            if !reduceMotion {
                do {
                    try await Task.sleep(for: .milliseconds(180))
                } catch {
                    isDeletingExit = false
                    settle(to: .none)
                    return
                }
            }
            let deleted = await onDelete()
            if !deleted {
                isDeletingExit = false
                settle(to: .none)
            } else if openRowId == item.branchId {
                openRowId = nil
            }
        }
    }

    @ViewBuilder
    private var contextMenuContent: some View {
        Button { onTogglePin() } label: {
            Label(item.pinned ? "取消置顶" : "置顶", systemImage: item.pinned ? "pin.slash" : "pin")
        }
        .disabled(isBusy)

        Button { onToggleRead() } label: {
            Label(
                item.hasUnread ? "标为已读" : "标为未读",
                systemImage: item.hasUnread ? "envelope.open" : "envelope.badge"
            )
        }
        .disabled(isBusy)

        Button { onRename() } label: {
            Label("重命名", systemImage: "pencil")
        }
        .disabled(isBusy)

        Divider()

        Button(role: .destructive) { triggerDeleteExit() } label: {
            Label("删除", systemImage: "trash")
        }
        .disabled(isBusy)
    }
}
