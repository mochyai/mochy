import SwiftUI

/// Borderless reasoning/thinking chrome row above an assistant bubble matching `MessageBubble.vue` (`T-09`):
/// - Wires `showHeader` (`preferencesStore.reasoningShowHeader`) and `autoCollapse` (`preferencesStore.secondaryLongContentAutoCollapse`).
/// - Concise mode (`showHeader == false`): hides header while streaming; when expanded & done, exposes a bottom-trailing
///   `22×22pt` (`36×36pt` tap target) collapse chevron; header appears smoothly when collapsed.
/// - Renders downgraded Markdown (`12pt` body, `14pt` H1–H3, no zebra shading) + muted `StreamCursorView` while streaming.
/// - Preserves original `init(text:durationMs:isStreaming:)` signature.
struct ThinkingCardView: View {
    let text: String
    let durationMs: Int?
    let isStreaming: Bool
    var showHeader: Bool = false
    var autoCollapse: Bool = true
    var messageId: String = ""
    var retainedState: TranscriptRetainedState? = nil
    var onToggleFeedback: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var localExpanded = false
    @State private var userToggled = false
    @State private var pulseDim = false
    @State private var autoCollapseTask: Task<Void, Never>?

    private var isExpanded: Bool {
        if let retainedState, !messageId.isEmpty, let stored = retainedState.expandedThinkingIds[messageId] {
            return stored
        }
        return localExpanded
    }

    private var shouldShowHeaderRow: Bool {
        showHeader || !isExpanded
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 4) {
            if shouldShowHeaderRow {
                Button {
                    toggleExpanded()
                } label: {
                    HStack(spacing: 6) {
                        MochyThinkingBulbIcon(mode: .normal, size: 16)
                            .foregroundStyle(tokens.ink3)
                            .offset(y: -1)
                            .opacity(isStreaming && !reduceMotion && pulseDim ? 0.4 : 1.0)

                        Text(isStreaming ? "思考中" : formattedDurationLabel)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                            .monospacedDigit()

                        MochyHugeicon(isExpanded ? .chevronDown : .chevronRight, size: 12)
                            .foregroundStyle(tokens.ink3)
                    }
                    .padding(.vertical, 2)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .transition(reduceMotion ? .identity : .opacity)
                .accessibilityIdentifier("chat.thinkingCard.toggle")
            }

            if isExpanded && !text.isEmpty {
                ZStack(alignment: .bottomTrailing) {
                    MarkdownTextView(
                        text: text,
                        isStreaming: isStreaming,
                        isThinkingStyle: true,
                        onCopyCode: { _ in }
                    )
                    .padding(.leading, 12)
                    .padding(.trailing, !showHeader && !isStreaming ? 28 : 0)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .overlay(alignment: .leading) {
                        Rectangle()
                            .fill(tokens.lineStrong.opacity(0.6))
                            .frame(width: 2)
                    }
                    .padding(.leading, 2)
                    .padding(.top, 2)

                    if !showHeader && !isStreaming {
                        Button {
                            toggleExpanded()
                        } label: {
                            MochyHugeicon(.chevronUp, size: 14)
                                .foregroundStyle(tokens.ink3.opacity(0.7))
                                .frame(width: 22, height: 22)
                                .frame(width: 36, height: 36)
                                .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .offset(x: 6, y: 4)
                        .accessibilityLabel("收起思考过程")
                    }
                }
                .transition(reduceMotion ? .identity : .opacity)
            }
        }
        .padding(.leading, 4)
        .padding(.bottom, 4)
        .onAppear {
            if isStreaming {
                if !userToggled { setExpanded(true, animated: false) }
                startBulbPulse()
            } else if !autoCollapse && !userToggled {
                setExpanded(true, animated: false)
            }
        }
        .onDisappear {
            autoCollapseTask?.cancel()
        }
        .onChange(of: isStreaming) { wasStreaming, nowStreaming in
            if nowStreaming {
                autoCollapseTask?.cancel()
                if !userToggled { setExpanded(true, animated: true) }
                startBulbPulse()
            } else if wasStreaming {
                pulseDim = false
                guard autoCollapse, !userToggled else { return }
                autoCollapseTask?.cancel()
                autoCollapseTask = Task { @MainActor in
                    do {
                        try await Task.sleep(for: .milliseconds(300))
                    } catch {
                        return
                    }
                    guard !Task.isCancelled, !userToggled, !isStreaming else { return }
                    setExpanded(false, animated: true)
                }
            }
        }
    }

    private func toggleExpanded() {
        userToggled = true
        autoCollapseTask?.cancel()
        onToggleFeedback?()
        setExpanded(!isExpanded, animated: true)
    }

    private func setExpanded(_ value: Bool, animated: Bool) {
        let apply = {
            localExpanded = value
            if let retainedState, !messageId.isEmpty {
                retainedState.expandedThinkingIds[messageId] = value
            }
        }
        if animated && !reduceMotion {
            withAnimation(MochyMotion.layout) { apply() }
        } else {
            apply()
        }
    }

    private func startBulbPulse() {
        guard isStreaming, !reduceMotion else {
            pulseDim = false
            return
        }
        pulseDim = false
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) {
            pulseDim = true
        }
    }

    private var formattedDurationLabel: String {
        guard let ms = durationMs, ms > 0 else {
            return "思考过程"
        }
        let totalSeconds = max(1, Int((Double(ms) / 1000.0).rounded()))
        if totalSeconds < 60 {
            return "思考 \(totalSeconds) 秒"
        }
        let minutes = totalSeconds / 60
        let seconds = totalSeconds % 60
        return "思考 \(minutes) 分 \(seconds) 秒"
    }
}
