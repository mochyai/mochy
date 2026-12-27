import MochyCore
import SwiftUI

/// Full-screen opaque mobile tool source viewer matching `ToolSourcePane.vue` (`T-31`):
/// - Opaque `tokens.plateSolid` backing (zero blur so chat composer/transcript never bleeds through).
/// - `48pt` header (`工具原文`, `N / M` counter, `Info` legend collapsible fold, `X` close).
/// - Horizontal multi-call lamp tab strip (`StatusLampView` + index + truncated tool name).
/// - Live raw args & result `.tool-code-well` sections via `ToolSourceLayoutEngine` with exact raw copy,
///   `ToolCallFailureBarView(expanded: true, framed: true)`, `ToolOutputNoticeView(framed: true)`, and images.
struct ToolSourcePaneView: View {
    let calls: [ToolCallItem]
    var initialIndex: Int = 0
    var isDocked: Bool = false
    var allowHeaderDrag: Bool = true
    var onCopyFeedback: (() -> Void)? = nil
    let onClose: () -> Void

    @Environment(FilePreviewStore.self) private var previewStore: FilePreviewStore?
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var activeIndex: Int = 0
    @State private var legendOpen = false
    @State private var copiedKey: String?
    @State private var scrollPosition = ScrollPosition()
    @State private var currentScrollOffsetY: Double = 0
    @State private var pendingRestoreOffsetY: CGFloat?
    @State private var didDismiss = false

    private struct ScrollMetrics: Equatable { let y, contentH, viewH: CGFloat }

    private var viewportKey: String { FilePreviewStore.toolSourceKey(for: calls) }
    private var safeIndex: Int { calls.isEmpty ? 0 : min(max(activeIndex, 0), calls.count - 1) }
    private var activeCall: ToolCallItem? { calls.isEmpty ? nil : calls[safeIndex] }

    var body: some View {
        VStack(spacing: 0) {
            headerBar
            if legendOpen { ToolSourceLegendView().transition(reduceMotion ? .identity : .opacity) }
            if calls.count > 1 { multiCallTabStrip }

            if let call = activeCall {
                ScrollView {
                    callContent(call).padding(16)
                }
                .scrollPosition($scrollPosition)
                .onScrollPhaseChange { _, phase in
                    if phase == .tracking || phase == .interacting || phase == .decelerating {
                        pendingRestoreOffsetY = nil
                    }
                }
                .onScrollGeometryChange(for: ScrollMetrics.self) { geo in
                    ScrollMetrics(y: max(0, geo.visibleRect.minY), contentH: geo.contentSize.height, viewH: geo.containerSize.height)
                } action: { _, m in
                    handleScrollMetrics(m)
                }
            } else {
                Text("未找到对应的工具调用")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
            }
        }
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background {
            if !isDocked {
                tokens.plateSolid.ignoresSafeArea()
            }
        }
        .onAppear { restoreViewport() }
        .onChange(of: activeIndex) { _, _ in persistViewport() }
        .onChange(of: legendOpen) { _, _ in persistViewport() }
        .paneInteractiveDismiss(allowHeaderDrag: allowHeaderDrag, onDismiss: dismissPane)
        .accessibilityIdentifier("workspace.toolSourcePane")
    }

    private func restoreViewport() {
        didDismiss = false
        if let saved = previewStore?.toolSourceViewport(for: viewportKey) {
            activeIndex = min(max(saved.activeIndex, 0), max(0, calls.count - 1))
            legendOpen = saved.legendOpen
            currentScrollOffsetY = max(0, saved.scrollOffsetY)
            pendingRestoreOffsetY = saved.scrollOffsetY > 0 ? CGFloat(saved.scrollOffsetY) : nil
        } else {
            activeIndex = min(max(initialIndex, 0), max(0, calls.count - 1))
            legendOpen = false
            currentScrollOffsetY = 0
            pendingRestoreOffsetY = nil
        }
    }

    private func handleScrollMetrics(_ m: ScrollMetrics) {
        if let target = pendingRestoreOffsetY {
            let maxY = max(0, m.contentH - m.viewH)
            if maxY > 0 {
                pendingRestoreOffsetY = nil
                let clamped = min(target, maxY)
                currentScrollOffsetY = Double(clamped)
                scrollPosition.scrollTo(y: clamped)
            }
            return
        }
        let nextY = Double(m.y)
        if abs(currentScrollOffsetY - nextY) > 0.5 {
            currentScrollOffsetY = nextY
            persistViewport()
        }
    }

    private func persistViewport() {
        guard !didDismiss, !viewportKey.isEmpty else { return }
        previewStore?.setToolSourceViewport(
            ToolSourceViewportSnapshot(activeIndex: safeIndex, legendOpen: legendOpen, scrollOffsetY: currentScrollOffsetY),
            for: viewportKey
        )
    }

    private func dismissPane() {
        didDismiss = true
        if !viewportKey.isEmpty { previewStore?.clearToolSourceViewport(for: viewportKey) }
        onClose()
    }

    private var hairlineBottom: some View {
        Rectangle().fill(tokens.line).frame(height: 0.5)
    }

    private func pillBadge(_ text: String, font: Font, foreground: Color, background: Color) -> some View {
        Text(text)
            .font(font)
            .foregroundStyle(foreground)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(background, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
    }

    // MARK: - 48pt Header Bar

    private var headerBar: some View {
        HStack(spacing: 8) {
            Text("工具原文")
                .font(MochyFont.heading)
                .foregroundStyle(tokens.ink)

            if calls.count > 1 {
                Text("\(safeIndex + 1) / \(calls.count)")
                    .font(MochyFont.caption)
                    .monospacedDigit()
                    .foregroundStyle(tokens.ink3)
            }

            Spacer(minLength: 8)

            Button {
                onCopyFeedback?()
                if reduceMotion { legendOpen.toggle() } else { withAnimation(MochyMotion.layout) { legendOpen.toggle() } }
            } label: {
                MochyHugeicon(.info, size: 20)
                    .foregroundStyle(legendOpen ? tokens.ink : tokens.ink2)
                    .frame(width: 44, height: 44)
                    .background(legendOpen ? tokens.fill2 : .clear, in: Circle())
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel(legendOpen ? "隐藏显示约定" : "查看显示约定")

            Button(action: dismissPane) {
                MochyHugeicon(.x, size: 20)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 44, height: 44)
                    .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("关闭工具原文")
        }
        .padding(.leading, 16)
        .padding(.trailing, 8)
        .frame(minHeight: 48)
        .overlay(alignment: .bottom) { hairlineBottom }
        .paneDismissHeader()
    }

    // MARK: - Multi-Call Lamp Tab Strip

    private var multiCallTabStrip: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 4) {
                ForEach(Array(calls.enumerated()), id: \.element.id) { idx, call in
                    let selected = idx == safeIndex
                    Button {
                        onCopyFeedback?()
                        if activeIndex != idx {
                            currentScrollOffsetY = 0; pendingRestoreOffsetY = nil
                            scrollPosition.scrollTo(y: 0); activeIndex = idx
                        }
                    } label: {
                        HStack(spacing: 6) {
                            StatusLampView(kind: lampKind(for: call), size: 6)
                            Text("\(idx + 1)").font(MochyFont.metaMono).monospacedDigit().foregroundStyle(tokens.ink3)
                            Text(call.name)
                                .font(selected ? MochyFont.captionMedium : MochyFont.codeSmall)
                                .foregroundStyle(selected ? tokens.ink : tokens.ink2)
                                .lineLimit(1)
                                .frame(maxWidth: 160, alignment: .leading)
                        }
                        .padding(.horizontal, 8)
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .background(selected ? tokens.fill2 : .clear, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
                        .mochyElevation(selected ? .elev0 : .contact)
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 16)
            .padding(.vertical, 8)
        }
        .overlay(alignment: .bottom) { hairlineBottom }
    }

    // MARK: - Call Body

    private func callContent(_ call: ToolCallItem) -> some View {
        let failure = FriendlyToolFormatter.extractFailure(from: call)
        let notice = FriendlyToolFormatter.extractOutputNotice(from: call)

        return VStack(alignment: .leading, spacing: 16) {
            VStack(alignment: .leading, spacing: 4) {
                HStack(spacing: 8) {
                    Text(call.name)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .textSelection(.enabled)

                    Spacer(minLength: 8)

                    HStack(spacing: 6) {
                        StatusLampView(kind: lampKind(for: call), size: 6)
                        Text(statusLabel(for: call, hasFailure: failure != nil))
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                    }
                }

                Text(call.id)
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)
                    .textSelection(.enabled)
            }

            if let failure, !failure.isEmpty {
                ToolCallFailureBarView(message: failure, expanded: true, framed: true)
            }

            sourceWell(
                title: "输入",
                copyId: "\(call.id)-args",
                rawText: call.argumentsJSON,
                tool: call.name,
                part: .args,
                isStreaming: call.status == .running && call.isArgumentsIncomplete,
                emptyPlaceholder: "没有收到参数"
            )

            sourceWell(
                title: "输出",
                copyId: "\(call.id)-result",
                rawText: call.resultText,
                tool: call.name,
                part: .result,
                isStreaming: false,
                emptyPlaceholder: resultEmptyPlaceholder(for: call)
            )

            if let notice {
                ToolOutputNoticeView(notice: notice, framed: true)
            }

            if !call.resultImages.isEmpty {
                VStack(alignment: .leading, spacing: 0) {
                    HStack(spacing: 8) {
                        Text("图片").font(MochyFont.captionMedium).foregroundStyle(tokens.ink)
                        pillBadge("\(call.resultImages.count) 张", font: MochyFont.metaMono, foreground: tokens.ink3, background: tokens.fill1)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 12)
                    .padding(.vertical, 8)
                    .overlay(alignment: .bottom) { hairlineBottom }

                    MessageAttachmentsView(attachments: call.resultImages, alignment: .leading).padding(12)
                }
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
            }
        }
    }

    private func sourceWell(
        title: String, copyId: String, rawText: String?, tool: String,
        part: ToolSourceLayoutEngine.ToolSourcePart, isStreaming: Bool, emptyPlaceholder: String
    ) -> some View {
        let nonEmpty = rawText.map { !$0.isEmpty } ?? false
        let layout = rawText.flatMap { $0.isEmpty ? nil : ToolSourceLayoutEngine.layout($0, tool: tool, part: part, streaming: isStreaming) }

        return VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Text(title).font(MochyFont.captionMedium).foregroundStyle(tokens.ink)
                if let layout {
                    pillBadge(layout.formatBadge, font: MochyFont.metaMono, foreground: tokens.ink3, background: tokens.fill1)
                }
                if isStreaming {
                    pillBadge("接收中", font: MochyFont.meta, foreground: tokens.runInk, background: tokens.runSoft)
                }
                Spacer(minLength: 4)
                if let rawText, nonEmpty {
                    Button {
                        UIPasteboard.general.string = rawText
                        onCopyFeedback?()
                        copiedKey = copyId
                        Task { @MainActor in
                            do { try await Task.sleep(for: .milliseconds(1500)) } catch { return }
                            if copiedKey == copyId { copiedKey = nil }
                        }
                    } label: {
                        HStack(spacing: 4) {
                            MochyHugeicon(copiedKey == copyId ? .check : .copy, size: 12)
                            Text(copiedKey == copyId ? "已复制" : "复制").font(MochyFont.metaMedium)
                        }
                        .foregroundStyle(copiedKey == copyId ? tokens.okInk : tokens.ink2)
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 4)
            .overlay(alignment: .bottom) { hairlineBottom }

            if let layout {
                ScrollView(.horizontal, showsIndicators: false) {
                    ToolSourceLayoutView(layout: layout)
                }
            } else if rawText == "" {
                Text("（空）")
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)
                    .padding(12)
            } else {
                HStack(spacing: 6) {
                    if part == .result && activeCall?.status == .running {
                        StatusLampView(kind: .running, size: 6)
                    }
                    Text(emptyPlaceholder)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(12)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func resultEmptyPlaceholder(for call: ToolCallItem) -> String {
        switch call.status {
        case .running: "等待结果…"
        case .notExecuted: "调用未执行"
        case .aborted: "调用已中止"
        default: "没有结果"
        }
    }

    private func lampKind(for call: ToolCallItem) -> StatusLampView.Kind {
        let hasFailure = FriendlyToolFormatter.extractFailure(from: call) != nil
        switch call.status {
        case .running: return .running
        case .completed: return hasFailure ? .error : .ok
        case .failed: return .error
        case .aborted, .notExecuted: return .idle
        }
    }

    private func statusLabel(for call: ToolCallItem, hasFailure: Bool) -> String {
        switch call.status {
        case .running: "运行中"
        case .completed: hasFailure ? "失败" : "已完成"
        case .failed: "失败"
        case .aborted: "已中止"
        case .notExecuted: "未执行"
        }
    }
}
