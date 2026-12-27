import MochyCore
import SwiftUI

/// Action strips, context menu, and button style extracted from `SwipeConversationRowView`.
struct SidebarLeadingSwipeStrip: View {
    let item: ConversationSummary
    let isOneLine: Bool
    let isNested: Bool
    let isBusy: Bool
    let buttonGap: CGFloat
    let height: CGFloat
    let onTogglePin: () -> Void
    let onToggleRead: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: buttonGap) {
            SidebarSwipePillButton(
                title: item.pinned ? "取消置顶" : "置顶",
                icon: item.pinned ? .pinOff : .pin,
                useUprightPin: !item.pinned,
                background: tokens.accent,
                foreground: tokens.onAccent,
                isOneLine: isOneLine,
                isNested: isNested,
                action: onTogglePin
            )

            SidebarSwipePillButton(
                title: item.hasUnread ? "标为已读" : "标为未读",
                icon: item.hasUnread ? .check : .squareUnread,
                useUprightPin: false,
                background: tokens.warn,
                foreground: tokens.onWarn,
                isOneLine: isOneLine,
                isNested: isNested,
                action: onToggleRead
            )
        }
        .frame(height: height)
        .opacity(isBusy ? 0.5 : 1)
        .disabled(isBusy)
    }
}

struct SidebarTrailingSwipeStrip: View {
    let isOneLine: Bool
    let isNested: Bool
    let isBusy: Bool
    let buttonGap: CGFloat
    let height: CGFloat
    let onRename: () -> Void
    let onDelete: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: buttonGap) {
            SidebarSwipePillButton(
                title: "重命名",
                icon: .pencil,
                useUprightPin: false,
                background: tokens.fill2,
                foreground: tokens.ink,
                isOneLine: isOneLine,
                isNested: isNested,
                action: onRename
            )

            SidebarSwipePillButton(
                title: "删除",
                icon: .trash2,
                useUprightPin: false,
                background: tokens.danger,
                foreground: tokens.onDanger,
                isOneLine: isOneLine,
                isNested: isNested,
                action: onDelete
            )
        }
        .frame(height: height)
        .opacity(isBusy ? 0.5 : 1)
        .disabled(isBusy)
    }
}

private struct SidebarSwipePillButton: View {
    let title: String
    let icon: MochyIconName
    let useUprightPin: Bool
    let background: Color
    let foreground: Color
    let isOneLine: Bool
    let isNested: Bool
    let action: () -> Void

    @ViewBuilder
    private func glyph(size: CGFloat) -> some View {
        if useUprightPin {
            MochyPinIcon(size: size)
        } else {
            MochyHugeicon(icon, size: size, strokeWidth: 1.7)
        }
    }

    var body: some View {
        Button(action: action) {
            Group {
                if isOneLine {
                    HStack(spacing: 4) {
                        glyph(size: isNested ? 12 : 13)
                        Text(title)
                            .font(MochyFont.metaMedium)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 4)
                } else {
                    VStack(spacing: 3) {
                        glyph(size: 15)
                        Text(title)
                            .font(MochyFont.metaMedium)
                            .lineLimit(1)
                    }
                }
            }
            .foregroundStyle(foreground)
            .frame(maxWidth: .infinity, maxHeight: .infinity)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(background)
            )
        }
        .buttonStyle(.plain)
    }
}

struct SidebarRowButtonStyle: ButtonStyle {
    let onPinnedPlate: Bool
    let isSelected: Bool
    let suppressHighlight: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    func makeBody(configuration: Configuration) -> some View {
        let highlighted = configuration.isPressed && !suppressHighlight
        let bg: Color = if isSelected {
            tokens.selectedSurface
        } else if highlighted {
            onPinnedPlate ? tokens.fill2 : tokens.fill1
        } else {
            .clear
        }

        configuration.label
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(bg)
            )
            .modifier(SelectedRowElevationModifier(isSelected: isSelected))
            .animation(reduceMotion ? nil : MochyMotion.fade, value: highlighted)
    }
}

private struct SelectedRowElevationModifier: ViewModifier {
    let isSelected: Bool

    @ViewBuilder
    func body(content: Content) -> some View {
        if isSelected {
            content.mochyElevation(.elev0)
        } else {
            content
        }
    }
}
