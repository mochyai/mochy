import MochyCore
import SwiftUI

/// Subtle banner displayed when viewing a read-only mid-tree historical node (`EntryView`, `MAP-08`).
/// Leaving the conversation or tapping "返回当前分支" clears `EntryView` without modifying the original branch.
struct ChatEntryViewBanner: View {
    let previewText: String
    let onReturnToCurrentBranch: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 10) {
            MochyHugeicon(.gitBranch, size: 14)
                .foregroundStyle(tokens.accentInk)

            VStack(alignment: .leading, spacing: 2) {
                Text("正在查看历史节点")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                if !previewText.isEmpty {
                    Text(previewText)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button("返回当前分支", action: onReturnToCurrentBranch)
                .font(MochyFont.metaMedium)
                .foregroundStyle(tokens.accentInk)
                .padding(.horizontal, 10)
                .frame(height: 28)
                .background(tokens.accentFill1, in: Capsule())
                .buttonStyle(.plain)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(tokens.raised, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .mochySpecularRim(cornerRadius: 12, style: .raised)
        .mochyElevation(.elev0)
        .padding(.horizontal, 12)
        .padding(.bottom, 6)
    }
}

/// Resolves parent branch metadata for `SubagentParentLinkView` (`HDR-03`).
enum SubagentParentResolver {
    static func resolve(
        summary: ConversationSummary?,
        allConversations: [ConversationSummary]
    ) -> (branchId: String, label: String)? {
        guard let origin = summary?.branch.origin,
              let parentId = origin.parentBranchId,
              !parentId.isEmpty else {
            return nil
        }
        if let parent = allConversations.first(where: { $0.branchId == parentId }),
           !parent.title.isEmpty {
            return (parentId, parent.title)
        }
        if let spawnedBy = origin.spawnedByAgentName, !spawnedBy.isEmpty {
            return (parentId, spawnedBy)
        }
        return (parentId, "父会话")
    }
}
