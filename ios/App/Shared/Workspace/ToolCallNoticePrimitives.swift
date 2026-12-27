import SwiftUI

// MARK: - Unified Tool Failure Bar (`ToolCallFailureBar.vue`)

/// Single-instance failure banner that toggles in place between collapsed single-line summary
/// (`11pt mono`, `4×10pt`, `AlertCircle 12pt`) and expanded/framed full multi-line wrap
/// (`12pt mono`, `6×10pt` or `8×12pt`, `AlertCircle 14pt`).
struct ToolCallFailureBarView: View {
    let message: String
    var expanded: Bool = false
    var framed: Bool = false

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let hPad: CGFloat = framed ? 12 : 10
        let vPad: CGFloat = framed ? 8 : (expanded ? 6 : 4)
        let radius: CGFloat = framed ? 12 : 8
        let iconSize: CGFloat = (expanded || framed) ? 14 : 12
        let spacing: CGFloat = (expanded || framed) ? 8 : 6

        HStack(alignment: (expanded || framed) ? .top : .center, spacing: spacing) {
            MochyHugeicon(.alertCircle, size: iconSize)
                .padding(.top, (expanded || framed) ? 2 : 0)

            if expanded || framed {
                Text(message)
                    .font(MochyFont.codeSmall)
                    .lineSpacing(3)
                    .textSelection(.enabled)
                    .fixedSize(horizontal: false, vertical: true)
                    .frame(maxWidth: .infinity, alignment: .leading)
            } else {
                Text(message)
                    .font(MochyFont.metaMono)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .foregroundStyle(tokens.dangerInk)
        .padding(.horizontal, hPad)
        .padding(.vertical, vPad)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(tokens.dangerSoft, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
        .accessibilityElement(children: .combine)
        .accessibilityLabel("错误：\(message)")
    }
}

// MARK: - Tool Output Spillover Notice (`ToolOutputNotice.vue`)

struct ToolOutputNoticeInfo: Equatable, Sendable {
    let path: String?
    let environmentId: String?
    let error: String?
    let savedBytes: Int64?

    var isFailure: Bool {
        if let error, !error.isEmpty { return true }
        return false
    }

    var collapsedBadgeText: String {
        isFailure ? "转存失败" : "已转存"
    }
}

/// Collapsed header badge (`已转存` / `转存失败`) hidden when details are expanded.
struct ToolOutputBadgeView: View {
    let notice: ToolOutputNoticeInfo

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Text(notice.collapsedBadgeText)
            .font(MochyFont.metaMedium)
            .foregroundStyle(notice.isFailure ? tokens.warnInk : tokens.ink3)
            .padding(.horizontal, 6)
            .padding(.vertical, 2)
            .background(
                notice.isFailure ? tokens.warnSoft : tokens.fill1,
                in: RoundedRectangle(cornerRadius: 4, style: .continuous)
            )
            .fixedSize()
    }
}

/// Expanded detail footer explaining where large tool output was spilled or why spilling failed.
struct ToolOutputNoticeView: View {
    let notice: ToolOutputNoticeInfo
    var framed: Bool = false

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let radius: CGFloat = framed ? 10 : 8
        let bg = notice.isFailure ? tokens.warnSoft : tokens.fill1
        let fg = notice.isFailure ? tokens.warnInk : tokens.ink2

        HStack(alignment: .top, spacing: 6) {
            MochyHugeicon(notice.isFailure ? .alertCircle : .fileText, size: 12)
                .padding(.top, 2)

            VStack(alignment: .leading, spacing: 2) {
                if let error = notice.error, !error.isEmpty {
                    Text("完整输出转存失败：\(error)")
                        .font(MochyFont.meta)
                        .fixedSize(horizontal: false, vertical: true)
                } else if let path = notice.path, !path.isEmpty {
                    Text("完整输出已转存至：")
                        .font(MochyFont.meta)
                    Text(path)
                        .font(MochyFont.metaMono)
                        .textSelection(.enabled)
                        .fixedSize(horizontal: false, vertical: true)
                } else {
                    Text("完整输出已转存至文件")
                        .font(MochyFont.meta)
                }
            }
            Spacer(minLength: 0)
        }
        .foregroundStyle(fg)
        .padding(.horizontal, framed ? 12 : 10)
        .padding(.vertical, framed ? 8 : 6)
        .background(bg, in: RoundedRectangle(cornerRadius: radius, style: .continuous))
    }
}
