import SwiftUI

// MARK: - Mechanical Flip Counter (`ToolCallFlipCount.vue`)

/// Rolling digit counter matching `ToolCallFlipCount.vue`:
/// - Uses tabular numerals, bidirectional vertical flip (`300ms`), and smooth `+` suffix reveal when > cap.
/// - Reused by `BackToBottomButtonView` (`99+`) and file tool `+N` / `-N` diff badges.
struct ToolCallFlipCountView: View {
    let value: Int
    var prefix: String = ""
    var cap: Int? = nil
    var font: Font = MochyFont.metaMono
    var color: Color? = nil

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var cappedValue: Int {
        if let cap { return min(value, cap) }
        return value
    }

    private var isOverflow: Bool {
        if let cap { return value > cap }
        return false
    }

    var body: some View {
        HStack(spacing: 0) {
            if !prefix.isEmpty {
                Text(prefix)
            }
            Text("\(cappedValue)")
                .contentTransition(reduceMotion ? .identity : .numericText(value: Double(cappedValue)))
            if isOverflow {
                Text("+")
                    .transition(reduceMotion ? .identity : .scale(scale: 0.7).combined(with: .opacity))
            }
        }
        .font(font)
        .monospacedDigit()
        .foregroundStyle(color ?? tokens.ink2)
        .animation(reduceMotion ? nil : .easeInOut(duration: 0.30), value: cappedValue)
        .animation(reduceMotion ? nil : MochyMotion.layout, value: isOverflow)
    }
}

// MARK: - Inner Long-Content Fold (`ToolInnerFold.vue`)

/// Inner collapsible well clipping tall code/file/search previews to ~2.75 lines (`54pt`)
/// with edge fade and a single expand/collapse button. Supports `pinBottom` for streaming `Write` tails.
struct ToolInnerFoldView<Content: View>: View {
    let shouldFold: Bool
    let isExpanded: Bool
    var pinBottom: Bool = false
    var collapsedHeight: CGFloat = 56
    var expandLabel: String = "展开全部"
    var collapseLabel: String = "收起"
    let onToggle: () -> Void
    @ViewBuilder let content: () -> Content

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        if !shouldFold {
            content()
        } else {
            VStack(alignment: .leading, spacing: 4) {
                if pinBottom {
                    HStack {
                        Spacer(minLength: 0)
                        toggleButton
                    }
                }

                ZStack(alignment: pinBottom ? .bottomLeading : .topLeading) {
                    content()
                        .frame(
                            maxWidth: .infinity,
                            maxHeight: isExpanded ? .infinity : collapsedHeight,
                            alignment: pinBottom ? .bottomLeading : .topLeading
                        )
                        .clipped()
                        .mask {
                            if isExpanded {
                                Color.black
                            } else {
                                LinearGradient(
                                    colors: pinBottom
                                        ? [.clear, .black.opacity(0.65), .black]
                                        : [.black, .black.opacity(0.65), .clear],
                                    startPoint: .top,
                                    endPoint: .bottom
                                )
                            }
                        }
                }
                .animation(reduceMotion ? nil : MochyMotion.layout, value: isExpanded)

                if !pinBottom {
                    toggleButton
                }
            }
        }
    }

    private var toggleButton: some View {
        Button(action: onToggle) {
            HStack(spacing: 4) {
                MochyHugeicon(isExpanded ? .chevronUp : .chevronDown, size: 11)
                Text(isExpanded ? collapseLabel : expandLabel)
                    .font(MochyFont.meta)
            }
            .foregroundStyle(tokens.ink2)
            .padding(.horizontal, 8)
            .padding(.vertical, 3)
            .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .buttonStyle(.plain)
    }
}
