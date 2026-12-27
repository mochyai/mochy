import MochyCore
import SwiftUI

/// Mochy day group rule matching `ChatSidebar.vue` `.sidebar-day-rule`:
/// 32pt height (`pt: 12, pb: 4, px: 8`), `MochyFont.caption` `ink3` label, and a 1pt horizontal
/// hairline stopping 4pt short of a 7pt vertical 1pt end-tick.
struct SidebarDayRuleView: View {
    let label: String

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            Text(label)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
                .fixedSize()

            HStack(spacing: 4) {
                Rectangle()
                    .fill(tokens.lineStrong)
                    .frame(height: 1)

                Rectangle()
                    .fill(tokens.lineStrong)
                    .frame(width: 1, height: 7)
            }
            .frame(height: 7)
            .accessibilityHidden(true)
        }
        .padding(.top, 12)
        .padding(.bottom, 4)
        .padding(.horizontal, 8)
        .frame(height: 32)
        .accessibilityHidden(true)
    }
}

/// Branch fold pill matching `web/src/components/chat/LineToggleChip.vue`:
/// `16pt` capsule, `1pt tokens.line`, `N枝` (`10pt`, `tabular-nums`) + rotating `10pt` chevron.
struct LineToggleChipView: View {
    let branchCount: Int
    let expanded: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        HStack(spacing: 2) {
            Text("\(branchCount + 1)枝")
                .font(MochyFont.custom(size: 10, weight: .regular))
                .monospacedDigit()

            MochyHugeicon(.chevronDown, size: 10, strokeWidth: 1.6)
                .rotationEffect(.degrees(expanded ? 180 : 0))
                .animation(reduceMotion ? nil : .easeInOut(duration: 0.2), value: expanded)
        }
        .foregroundStyle(tokens.ink2)
        .padding(.leading, 6)
        .padding(.trailing, 4)
        .frame(height: 16)
        .background(
            Capsule()
                .fill(expanded ? tokens.fill1 : .clear)
        )
        .overlay {
            Capsule()
                .strokeBorder(tokens.line, lineWidth: 1)
                .allowsHitTesting(false)
        }
        .fixedSize()
    }
}

/// Clean empty, search loading, search error, and no-match states over `MochyWindowCanvas`.
struct SidebarEmptyStateView: View {
    let isSearching: Bool
    let isSearchLoading: Bool
    let searchError: ActivitySearchErrorKind?
    let onNewChat: () -> Void
    let onClearSearch: () -> Void
    let onRetrySearch: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(spacing: 12) {
            if isSearching && isSearchLoading {
                HStack(spacing: 6) {
                    SidebarSpinnerView(size: 12)
                        .foregroundStyle(tokens.ink3)
                    Text("正在搜索")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }
                .padding(.top, 24)
            } else if isSearching, let searchError {
                VStack(spacing: 10) {
                    Text(searchError.message)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                        .multilineTextAlignment(.center)

                    Button("重试", action: onRetrySearch)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                }
                .padding(.top, 24)
            } else {
                ZStack {
                    Circle()
                        .fill(tokens.fill1)
                        .frame(width: 56, height: 56)

                    if isSearching {
                        MochyHugeicon(.search, size: 22)
                            .foregroundStyle(tokens.ink3)
                    } else {
                        MochyConversationIcon(size: 28)
                            .foregroundStyle(tokens.ink3)
                    }
                }
                .accessibilityHidden(true)

                VStack(spacing: 4) {
                    Text(isSearching ? "没有找到对话" : "还没有对话")
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink2)

                    Text(isSearching ? "换个关键词试试" : "点右上角 + 开始新对话")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }

                if isSearching {
                    Button("清除搜索", action: onClearSearch)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                        .padding(.top, 4)
                } else {
                    Button("新建对话", action: onNewChat)
                        .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                        .padding(.top, 4)
                }
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.horizontal, 24)
        .padding(.vertical, 56)
    }
}

/// Floating error toast capsule matching Mochy `noticeGlass` + `dangerSoft` + `elev-notice`.
struct SidebarToastBannerView: View {
    let message: String

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Text(message)
            .font(MochyFont.captionMedium)
            .foregroundStyle(tokens.dangerInk)
            .padding(.horizontal, 14)
            .padding(.vertical, 8)
            .background(tokens.dangerSoft, in: Capsule())
            .mochyGlassSurface(.island, in: Capsule(), interactive: false)
            .mochyCapsuleSpecularRim(style: .notice)
            .mochyElevation(.notice)
            .accessibilityLabel(message)
    }
}

/// Pinned conversations backing plate (`10pt` radius, `2pt` inset -> concentric with `8pt` rows).
struct SidebarPinnedBackingPlate<Content: View>: View {
    @ViewBuilder let content: () -> Content

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            content()
        }
        .padding(2)
        .background(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(tokens.fill1)
        )
        .mochyPromotedQuietInk()
        .padding(.bottom, 4)
    }
}
