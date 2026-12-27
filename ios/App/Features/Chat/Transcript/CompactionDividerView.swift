import SwiftUI

/// Context compaction boundary divider matching `CompactionDivider.vue` (`T-04`):
/// - Two 1pt gradient hairlines fading outward to zero-alpha copy of `tokens.line` (never `.clear`).
/// - Three states: `.compacting` (`CompactSymbolView(working: true)` + `正在压缩中` pulse),
///   `.completed` with expandable summary pill (`上下文已压缩` + rotating chevron + monospace summary well),
///   or `.completed` static text without summary.
struct CompactionDividerView: View {
    enum StateKind: Equatable, Sendable {
        case compacting
        case completed
    }

    let state: StateKind
    var summary: String? = nil
    var isExpanded: Bool = false
    var animateEntrance: Bool = false
    var onToggle: (() -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pulseDim = false
    @State private var appeared = false

    private var hasSummary: Bool {
        guard state == .completed, let summary else { return false }
        return !summary.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private var lineZero: Color {
        tokens.line.opacity(0.001)
    }

    var body: some View {
        let shown = appeared || !animateEntrance || reduceMotion

        VStack(alignment: .center, spacing: 8) {
            HStack(spacing: 12) {
                LinearGradient(
                    colors: [lineZero, tokens.line],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .frame(height: 1)
                .scaleEffect(x: shown ? 1.0 : 0.01, y: 1.0, anchor: .trailing)

                centerPill

                LinearGradient(
                    colors: [tokens.line, lineZero],
                    startPoint: .leading,
                    endPoint: .trailing
                )
                .frame(height: 1)
                .scaleEffect(x: shown ? 1.0 : 0.01, y: 1.0, anchor: .leading)
            }
            .opacity(shown ? 1.0 : 0.0)

            if hasSummary && isExpanded, let summary {
                ScrollView {
                    Text(summary)
                        .font(MochyFont.codeSmall)
                        .lineSpacing(4)
                        .foregroundStyle(tokens.ink2)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                .frame(maxWidth: 672, maxHeight: 320)
                .padding(12)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
                .transition(reduceMotion ? .identity : .opacity.combined(with: .scale(scale: 0.98, anchor: .top)))
            }
        }
        .padding(.bottom, 24)
        .onAppear {
            if animateEntrance && !reduceMotion {
                withAnimation(MochyMotion.layout) {
                    appeared = true
                }
            } else {
                appeared = true
            }
            startPulseIfNeeded()
        }
        .onChange(of: state) { _, _ in
            startPulseIfNeeded()
        }
        .accessibilityIdentifier("chat.compactionDivider")
    }

    @ViewBuilder
    private var centerPill: some View {
        switch state {
        case .compacting:
            HStack(spacing: 4) {
                CompactSymbolView(size: 13, working: true)
                Text("正在压缩中")
                    .font(MochyFont.caption)
            }
            .foregroundStyle(tokens.ink3)
            .opacity(pulseDim && !reduceMotion ? 0.5 : 1.0)
            .fixedSize()

        case .completed:
            if hasSummary, let onToggle {
                Button {
                    if reduceMotion {
                        onToggle()
                    } else {
                        withAnimation(MochyMotion.layout) {
                            onToggle()
                        }
                    }
                } label: {
                    HStack(spacing: 4) {
                        CompactSymbolView(size: 13, working: false)
                        Text("上下文已压缩")
                            .font(MochyFont.caption)
                        MochyHugeicon(.chevronRight, size: 12)
                            .rotationEffect(.degrees(isExpanded ? 90 : 0))
                    }
                    .foregroundStyle(isExpanded ? tokens.ink2 : tokens.ink3)
                    .padding(.vertical, 2)
                    .padding(.leading, 10)
                    .padding(.trailing, 8)
                    .background(isExpanded ? tokens.fill2 : tokens.fill1, in: Capsule())
                }
                .buttonStyle(.plain)
                .fixedSize()
                .accessibilityLabel(isExpanded ? "收起上下文压缩摘要" : "展开上下文压缩摘要")
            } else {
                HStack(spacing: 4) {
                    CompactSymbolView(size: 13, working: false)
                    Text("上下文已压缩")
                        .font(MochyFont.caption)
                }
                .foregroundStyle(tokens.ink3)
                .fixedSize()
            }
        }
    }

    private func startPulseIfNeeded() {
        guard state == .compacting, !reduceMotion else {
            pulseDim = false
            return
        }
        pulseDim = false
        withAnimation(.easeInOut(duration: 0.9).repeatForever(autoreverses: true)) {
            pulseDim = true
        }
    }
}
