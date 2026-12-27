import SwiftUI

/// Shared 52pt page header matching `web/src/components/settings/ui/PageHeader.vue`.
struct MochyPageHeader<Trailing: View>: View {
    let title: String
    private let trailing: Trailing

    @Environment(\.mochyTokens) private var tokens

    init(_ title: String, @ViewBuilder trailing: () -> Trailing) {
        self.title = title
        self.trailing = trailing()
    }

    init(_ title: String) where Trailing == EmptyView {
        self.title = title
        self.trailing = EmptyView()
    }

    var body: some View {
        HStack(spacing: 8) {
            Text(title)
                .font(MochyFont.pageTitle)
                .foregroundStyle(tokens.ink)
                .lineLimit(1)
                .padding(.leading, 8)

            Spacer(minLength: 8)

            trailing
        }
        .frame(maxWidth: 672, minHeight: 52, alignment: .leading)
        .padding(.horizontal, 16)
        .frame(maxWidth: .infinity)
    }
}

/// Flat `.ms-group` section matching `web/src/components/settings/ui/settings.css`:
/// quiet 12pt `ink3` caption 4pt above a 2pt-spaced stack of borderless rows.
struct MochySettingsGroup<Content: View>: View {
    let title: String?
    let note: String?
    private let content: Content

    @Environment(\.mochyTokens) private var tokens

    init(
        title: String? = nil,
        note: String? = nil,
        @ViewBuilder content: () -> Content
    ) {
        self.title = title
        self.note = note
        self.content = content()
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            if let title, !title.isEmpty {
                Text(title)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 8)
                    .padding(.bottom, 4)
            }

            VStack(alignment: .leading, spacing: 2) {
                content
            }

            if let note, !note.isEmpty {
                Text(note)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 8)
                    .padding(.top, 6)
            }
        }
    }
}

/// Flat `.ms-row` pressable button style with optional `.nav-selected` surface (`fill2` + `elev0`).
struct MochyFlatRowButtonStyle: ButtonStyle {
    var isSelected: Bool = false
    var cornerRadius: CGFloat = 8

    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        let shape = RoundedRectangle(cornerRadius: cornerRadius, style: .continuous)
        configuration.label
            .background(
                shape.fill(backgroundColor(isPressed: configuration.isPressed))
            )
            .mochyElevationIf(isSelected, .elev0)
            .contentShape(shape)
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }

    private func backgroundColor(isPressed: Bool) -> Color {
        if isPressed {
            return tokens.fill2
        }
        return isSelected ? tokens.fill2 : .clear
    }
}

/// Borderless `surface-input` field matching `custom-utilities.css`:
/// quiet `fill1` at rest, lifting to `field` with a 1.5pt `mark` border when focused.
struct MochySurfaceInputWell<Field: View>: View {
    let isFocused: Bool
    var isInvalid: Bool = false
    private let field: Field

    @Environment(\.mochyTokens) private var tokens

    init(
        isFocused: Bool,
        isInvalid: Bool = false,
        @ViewBuilder field: () -> Field
    ) {
        self.isFocused = isFocused
        self.isInvalid = isInvalid
        self.field = field()
    }

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)
        field
            .font(MochyFont.body)
            .foregroundStyle(tokens.ink)
            .padding(.horizontal, 12)
            .frame(minHeight: 40)
            .background(shape.fill(isFocused ? tokens.field : tokens.fill1))
            .overlay {
                if isFocused {
                    shape.strokeBorder(tokens.mark, lineWidth: 1.5)
                } else if isInvalid {
                    shape.strokeBorder(tokens.danger, lineWidth: 1)
                }
            }
            .animation(MochyMotion.fade, value: isFocused)
    }
}

extension View {
    @ViewBuilder
    func mochyElevationIf(_ condition: Bool, _ elevation: MochyElevation) -> some View {
        if condition {
            self.mochyElevation(elevation)
        } else {
            self
        }
    }
}

/// 1pt gradient hairline matching Web's CSS pseudo-element rules (`transparent -> line -> transparent`).
struct MochyGradientHairline: View {
    enum Axis {
        case horizontal
        case vertical
    }

    let axis: Axis
    var inset: CGFloat = 0

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        Group {
            if reduceTransparency {
                Rectangle().fill(tokens.line)
            } else {
                LinearGradient(
                    stops: [
                        .init(color: .clear, location: 0.0),
                        .init(color: tokens.line, location: axis == .horizontal ? 0.12 : 0.18),
                        .init(color: tokens.line, location: axis == .horizontal ? 0.88 : 0.82),
                        .init(color: .clear, location: 1.0),
                    ],
                    startPoint: axis == .horizontal ? .leading : .top,
                    endPoint: axis == .horizontal ? .trailing : .bottom
                )
            }
        }
        .frame(
            width: axis == .vertical ? 1 : nil,
            height: axis == .horizontal ? 1 : nil
        )
        .padding(axis == .horizontal ? .horizontal : .vertical, inset)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}

/// Lightweight wrapping flow layout for reference chips and quick-directory pills.
struct MochyFlowLayout: Layout {
    var spacing: CGFloat = 6

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxWidth = proposal.width ?? .infinity
        var x: CGFloat = 0
        var y: CGFloat = 0
        var lineHeight: CGFloat = 0
        var measuredWidth: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > 0 && x + size.width > maxWidth {
                y += lineHeight + spacing
                x = 0
                lineHeight = 0
            }
            measuredWidth = max(measuredWidth, x + size.width)
            x += size.width + spacing
            lineHeight = max(lineHeight, size.height)
        }
        return CGSize(width: measuredWidth, height: y + lineHeight)
    }

    func placeSubviews(
        in bounds: CGRect,
        proposal: ProposedViewSize,
        subviews: Subviews,
        cache: inout ()
    ) {
        var x = bounds.minX
        var y = bounds.minY
        var lineHeight: CGFloat = 0

        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > bounds.minX && x + size.width > bounds.maxX {
                y += lineHeight + spacing
                x = bounds.minX
                lineHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + spacing
            lineHeight = max(lineHeight, size.height)
        }
    }
}
