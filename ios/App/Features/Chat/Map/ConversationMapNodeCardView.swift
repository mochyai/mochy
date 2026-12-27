import MochyCore
import SwiftUI

/// Renders either an Overview Work Card (`244pt`, `MAP-03`) or a Detail Message Node (`180pt`, `MAP-03`/`MAP-04`),
/// including stacked rear tool surfaces, live writing preview (`MAP-05`), leaf branch labels, and
/// selected-node quick actions (`Fork` / `重试` / `阅读本轮回复`, `MAP-06`).
struct ConversationMapNodeCardView: View {
    let node: ConversationMapNode
    let cardSize: CGSize
    let zoom: CGFloat
    let isSelected: Bool
    let isActiveBranchLeaf: Bool
    let showLeafBranchName: Bool
    let liveText: String?
    let retryDisabled: Bool
    let onTap: () -> Void
    let onQuickAction: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var screenW: CGFloat { cardSize.width * zoom }
    private var screenH: CGFloat { cardSize.height * zoom }
    private var isWork: Bool { node.work != nil }
    private var isUser: Bool { node.message.role == .user }
    private var stackLayers: Int { node.stackLayerCount }
    private var radius: CGFloat { ConversationMapGeometry.cornerRadius(for: node) }
    private var tail: ConversationMapGeometry.TailCorner { ConversationMapGeometry.tailCorner(for: node) }

    var body: some View {
        ZStack(alignment: .topLeading) {
            ZStack(alignment: .topLeading) {
                if stackLayers > 0 {
                    stackedSurfaceBackground
                } else {
                    singleSurfaceBackground
                }

                cardContent
                    .frame(width: screenW, height: screenH, alignment: .topLeading)
                    .contentShape(Rectangle())
                    .onTapGesture(perform: onTap)
            }
            .offset(y: isSelected ? -ConversationMapGeometry.selectedLift : 0)
            .animation(reduceMotion ? nil : MochyMotion.layout, value: isSelected)

            if isSelected {
                quickActionButton
                    .offset(
                        x: screenW + 4,
                        y: (isUser ? 0 : max(0, screenH - 36)) - ConversationMapGeometry.selectedLift
                    )
                    .transition(.opacity)
            }

            if showLeafBranchName, let branchName = node.branchName, !branchName.isEmpty {
                Text(branchName)
                    .font(MochyFont.caption)
                    .foregroundStyle(isActiveBranchLeaf ? tokens.accent : tokens.ink2)
                    .lineLimit(1)
                    .fixedSize()
                    .frame(width: screenW)
                    .offset(
                        y: screenH + CGFloat(stackLayers) * ConversationMapGeometry.stackStep + 8
                    )
            }
        }
        .frame(width: screenW, height: screenH, alignment: .topLeading)
    }

    // MARK: - Surface Backgrounds (`MAP-03` & `MAP-04`)

    private var fillColor: Color {
        isUser ? tokens.bubbleUser : tokens.bubbleAssistant
    }

    private var singleSurfaceBackground: some View {
        let shape = BubbleCardShape(radius: radius, tail: tail)
        return shape
            .fill(fillColor)
            .background {
                shape.fill(tokens.plate.opacity(0.65))
            }
            .overlay {
                if isSelected {
                    shape.strokeBorder(tokens.accent.opacity(0.45), lineWidth: 1)
                }
            }
            .mochyElevation(isSelected ? .elev2 : .elev0)
    }

    private var stackedSurfaceBackground: some View {
        let step = ConversationMapGeometry.stackStep
        let offset = CGFloat(stackLayers) * step
        return Canvas { context, size in
            let rect = CGRect(x: offset, y: 0, width: screenW, height: screenH)
            let geom = ConversationMapGeometry.stackPaths(in: rect, layers: stackLayers, radius: radius, step: step)
            // Single union fill prevents alpha-stacking dark bands on narrow exposed rims.
            context.fill(geom.outline, with: .color(tokens.plateSolid.opacity(0.92)))
            context.fill(geom.outline, with: .color(fillColor))
            let seamGradient = Gradient(stops: [
                .init(color: tokens.ink3.opacity(0.14), location: 0.0),
                .init(color: tokens.ink3.opacity(0.0), location: 0.42),
            ])
            context.stroke(
                geom.seams,
                with: .linearGradient(
                    seamGradient,
                    startPoint: CGPoint(x: rect.minX - offset, y: rect.maxY + offset),
                    endPoint: CGPoint(x: rect.maxX, y: rect.minY)
                ),
                lineWidth: 1
            )
        }
        .frame(width: screenW + offset, height: screenH + offset)
        .offset(x: -offset, y: 0)
        .mochyElevation(isSelected ? .elev2 : .elev0)
        .allowsHitTesting(false)
    }

    // MARK: - Card Inner Content

    @ViewBuilder
    private var cardContent: some View {
        if let work = node.work {
            workCardContent(work)
        } else if let live = node.live {
            ConversationMapLiveWritingView(run: live, liveText: liveText)
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
        } else {
            detailNodeContent
        }
    }

    private func workCardContent(_ work: ConversationMapWorkGroup) -> some View {
        VStack(alignment: .leading, spacing: 8) {
            HStack(spacing: 6) {
                workStatusBadge(work.status)
                Spacer(minLength: 4)
                if work.branchCount > 0 {
                    HStack(spacing: 3) {
                        MochyHugeicon(.gitBranch, size: 12)
                        Text("\(work.branchCount)")
                            .font(MochyFont.caption.monospacedDigit())
                    }
                    .foregroundStyle(tokens.ink2)
                }
            }

            Text(workPreviewText)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink)
                .lineLimit(3)
                .frame(maxWidth: .infinity, maxHeight: 54, alignment: .topLeading)

            Spacer(minLength: 0)

            HStack(spacing: 6) {
                Text(workFooterSummary(work))
                    .font(MochyFont.caption.monospacedDigit())
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
                Spacer(minLength: 4)
                MochyHugeicon(.arrowUpRight, size: 14)
                    .foregroundStyle(tokens.ink2)
            }
            .padding(.top, 8)
            .overlay(alignment: .top) {
                Rectangle().fill(tokens.edge).frame(height: 1)
            }
        }
        .padding(.horizontal, 15)
        .padding(.vertical, 12)
    }

    @ViewBuilder
    private func workStatusBadge(_ status: ConversationMapWorkStatus) -> some View {
        HStack(spacing: 5) {
            switch status {
            case .running:
                MochyRunningSpinnerArcView(size: 12)
                Text("进行中")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.accentInk)
            case .done:
                MochyHugeicon(.check, size: 12)
                    .foregroundStyle(tokens.okInk)
                Text("已完成")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.okInk)
            case .error:
                Circle()
                    .fill(tokens.warn)
                    .frame(width: 5, height: 5)
                Text("有异常记录")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.warnInk)
            }
        }
    }

    private var workPreviewText: String {
        let cleaned = MarkdownPreviewText.plain(node.summary)
        return cleaned.isEmpty ? "（无文本摘要）" : cleaned
    }

    private func workFooterSummary(_ work: ConversationMapWorkGroup) -> String {
        if work.toolCount > 0 {
            return "\(work.messageCount) 条消息 · \(work.toolCount) 次工具"
        }
        return "\(work.messageCount) 条消息"
    }

    private var detailNodeContent: some View {
        let cleaned = MarkdownPreviewText.plain(node.summary)
        let preview = cleaned.isEmpty
            ? (node.message.toolCalls.isEmpty ? "…" : "\(node.message.toolCalls.count) 次工具调用")
            : cleaned
        return VStack(alignment: .leading, spacing: 4) {
            Text(preview)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink)
                .lineLimit(3)
                .truncationMode(.tail)
                .frame(maxWidth: .infinity, alignment: .leading)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
    }

    // MARK: - Side Quick Action (`MAP-06`)

    private var quickActionButton: some View {
        let icon: MochyIconName
        let label: String
        let disabled: Bool
        if isWork {
            icon = .fileText
            label = "阅读本轮回复"
            disabled = false
        } else if isUser {
            icon = .gitFork
            label = "修改后另开一枝 (Fork)"
            disabled = false
        } else {
            icon = .rotateCcw
            label = "重试"
            disabled = retryDisabled
        }
        return Button(action: onQuickAction) {
            MochyHugeicon(icon, size: isUser ? 13 : 12)
                .foregroundStyle(tokens.accentInk)
                .frame(width: 24, height: 24)
                .background(tokens.accentFill1, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                .frame(width: 36, height: 36)
                .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
        .disabled(disabled)
        .opacity(disabled ? 0.45 : 1.0)
        .accessibilityLabel(label)
    }
}

private struct BubbleCardShape: InsettableShape {
    let radius: CGFloat
    let tail: ConversationMapGeometry.TailCorner
    var insetAmount: CGFloat = 0

    func inset(by amount: CGFloat) -> BubbleCardShape {
        var copy = self
        copy.insetAmount += amount
        return copy
    }

    func path(in rect: CGRect) -> Path {
        ConversationMapGeometry.bubblePath(
            in: rect.insetBy(dx: insetAmount, dy: insetAmount),
            radius: max(0, radius - insetAmount),
            tail: tail
        )
    }
}
