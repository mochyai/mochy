import MochyCore
import SwiftUI
import UIKit

/// Queued turns section matching `QueuedTurns.vue` (`T-26`):
/// - Dashed `tokens.lineStrong` top divider over `tokens.fill1` tint.
/// - `"还没发出 · 运行中排队"` `12pt ink2` label + optional `inboxError` banner with `刷新状态`.
/// - Queued image thumbnails (`48×48pt`, muted), trailing muted user bubbles (`12pt/4pt` tail),
///   and `28×28pt` circular `MochyHugeicon` actions: `zap` (插队/立即发送), `listEnd` (本轮结束后发送),
///   `arrowDownToLine` (取回编辑/撤回), and `refreshCw` (确认状态).
/// - Keeps original `init(items:onSendNow:onWithdraw:)` 100% backwards-compatible.
struct InboxQueueStripView: View {
    let items: [InboxQueuedItem]
    var recallingItemIds: Set<String> = []
    var isTabletopSplit: Bool = false
    var inboxError: String? = nil
    var onRefreshInbox: (() -> Void)? = nil
    var onToggleRunEnd: ((String, Bool) -> Void)? = nil
    let onSendNow: (String) -> Void
    let onWithdraw: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var listContentHeight: CGFloat = 0

    private var maxListHeight: CGFloat {
        isTabletopSplit ? 56 : 132
    }

    private var queuedBubbleShape: UnevenRoundedRectangle {
        UnevenRoundedRectangle(
            topLeadingRadius: 12,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: 4,
            topTrailingRadius: 12,
            style: .continuous
        )
    }

    var body: some View {
        VStack(alignment: .leading, spacing: isTabletopSplit ? 4 : 8) {
            DashedDividerShape()
                .stroke(
                    tokens.lineStrong,
                    style: StrokeStyle(lineWidth: 1, dash: [4, 4])
                )
                .frame(height: 1)

            HStack(spacing: 8) {
                Text("还没发出 · 运行中排队")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                Spacer(minLength: 0)
            }
            .padding(.horizontal, 16)

            if let inboxError, !inboxError.isEmpty {
                HStack(spacing: 8) {
                    Text(inboxError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                    if let onRefreshInbox {
                        Button("刷新状态", action: onRefreshInbox)
                            .font(MochyFont.captionMedium)
                            .underline()
                            .foregroundStyle(tokens.ink2)
                            .buttonStyle(.plain)
                    }
                }
                .padding(.horizontal, 16)
            }

            ScrollView(.vertical, showsIndicators: listContentHeight > maxListHeight) {
                VStack(alignment: .trailing, spacing: 8) {
                    ForEach(items) { item in
                        queuedTurnRow(item)
                            .transition(
                                reduceMotion
                                    ? .identity
                                    : .scale(scale: 0.85, anchor: .bottomTrailing)
                                        .combined(with: .offset(y: 12))
                                        .combined(with: .opacity)
                            )
                    }
                }
                .padding(.horizontal, 16)
                .padding(.bottom, isTabletopSplit ? 4 : 8)
                .onGeometryChange(for: CGFloat.self) { $0.size.height } action: { newHeight in
                    if newHeight > 0 { listContentHeight = newHeight }
                }
            }
            .scrollBounceBehavior(.basedOnSize)
            .frame(
                height: listContentHeight > 0 ? min(listContentHeight, maxListHeight) : nil,
                alignment: .top
            )
            .frame(maxHeight: maxListHeight)
        }
        .background(tokens.fill1)
        .accessibilityIdentifier("chat.inboxQueueStrip")
    }

    private func queuedTurnRow(_ item: InboxQueuedItem) -> some View {
        let isSettled = item.status == "queued"
        let isRecalling = recallingItemIds.contains(item.item)
        let isRunEnd = item.deliver == "run_end"
        let canSendNow = isSettled && !isRecalling && item.deliver != "now" && !item.isolated
        let canRecall = isSettled && !isRecalling

        return VStack(alignment: .trailing, spacing: 4) {
            if !item.images.isEmpty {
                HStack(spacing: 6) {
                    ForEach(item.images) { img in
                        queuedThumbnail(img)
                    }
                }
            }

            if !item.text.isEmpty {
                Text(item.text)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(6)
                    .padding(.horizontal, 16)
                    .padding(.vertical, 8)
                    .background(tokens.surface.opacity(0.6), in: queuedBubbleShape)
                    .opacity(item.status == "queued" || item.status == "delivered" ? 1.0 : 0.6)
            }

            HStack(spacing: 4) {
                Text(statusLabel(for: item))
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .padding(.trailing, 4)

                Button {
                    onSendNow(item.id)
                } label: {
                    MochyHugeicon(.zap, size: 14)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 28, height: 28)
                        .background(tokens.fill1, in: Circle())
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(!canSendNow)
                .opacity(canSendNow ? 1.0 : 0.4)
                .accessibilityLabel("插队立即发送")

                if let onToggleRunEnd {
                    Button {
                        onToggleRunEnd(item.id, !isRunEnd)
                    } label: {
                        MochyHugeicon(.listEnd, size: 14)
                            .foregroundStyle(isRunEnd ? tokens.accentInk : tokens.ink2)
                            .frame(width: 28, height: 28)
                            .background(isRunEnd ? tokens.accentFill1 : tokens.fill1, in: Circle())
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .disabled(!isSettled || isRecalling || item.isolated)
                    .opacity(isSettled && !isRecalling && !item.isolated ? 1.0 : 0.4)
                    .accessibilityLabel("本轮结束后发送")
                }

                Button {
                    onWithdraw(item.id)
                } label: {
                    MochyHugeicon(.arrowDownToLine, size: 14)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 28, height: 28)
                        .background(tokens.fill1, in: Circle())
                        .contentShape(Circle())
                }
                .buttonStyle(.plain)
                .disabled(!canRecall)
                .opacity(canRecall ? 1.0 : 0.4)
                .accessibilityLabel("取回编辑")
            }
        }
        .frame(maxWidth: .infinity, alignment: .trailing)
        .padding(.leading, 44)
    }

    @ViewBuilder
    private func queuedThumbnail(_ img: MessageAttachment) -> some View {
        Group {
            if let b64 = img.inlineBase64,
               let data = Data(base64Encoded: b64),
               let uiImg = UIImage(data: data) {
                Image(uiImage: uiImg)
                    .resizable()
                    .scaledToFill()
            } else if let raw = img.url, let url = URL(string: raw) {
                AsyncImage(url: url) { phase in
                    if case .success(let image) = phase {
                        image.resizable().scaledToFill()
                    } else {
                        MochyHugeicon(.image, size: 16).foregroundStyle(tokens.ink3)
                    }
                }
            } else {
                MochyHugeicon(.image, size: 16).foregroundStyle(tokens.ink3)
            }
        }
        .frame(width: 48, height: 48)
        .background(tokens.fill2)
        .clipShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        .saturation(0.6)
        .opacity(0.7)
    }

    private func statusLabel(for item: InboxQueuedItem) -> String {
        if item.deliver == "now" { return "立即发送中" }
        if item.deliver == "run_end" { return "本轮结束后发送" }
        return "下一步送达"
    }
}

private struct DashedDividerShape: Shape {
    func path(in rect: CGRect) -> Path {
        var path = Path()
        path.move(to: CGPoint(x: rect.minX, y: rect.midY))
        path.addLine(to: CGPoint(x: rect.maxX, y: rect.midY))
        return path
    }
}
