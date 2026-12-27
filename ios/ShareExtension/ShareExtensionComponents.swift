import MochyCore
import SwiftUI

struct ShareAttachmentStripView: View {
    let images: [ExtractedShareImage]
    let files: [ExtractedShareFile]
    let onRemoveImage: (UUID) -> Void
    let onRemoveFile: (UUID) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 10) {
                ForEach(images) { image in
                    imageCard(image)
                }
                ForEach(files) { file in
                    fileChip(file)
                }
            }
            .padding(.vertical, 2)
        }
    }

    private func imageCard(_ image: ExtractedShareImage) -> some View {
        ZStack(alignment: .topTrailing) {
            Group {
                if let preview = image.previewImage {
                    Image(uiImage: preview)
                        .resizable()
                        .scaledToFill()
                } else {
                    ZStack {
                        tokens.surfaceSubtle
                        MochyHugeicon(.image, size: 22)
                            .foregroundStyle(tokens.ink3)
                    }
                }
            }
            .frame(width: 76, height: 76)
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(tokens.lineStrong, lineWidth: 0.75)
            }

            Button {
                onRemoveImage(image.id)
            } label: {
                MochyHugeicon(.x, size: 11, strokeWidth: 2)
                    .foregroundStyle(tokens.ink)
                    .frame(width: 22, height: 22)
                    .background(tokens.raisedSolid, in: Circle())
                    .overlay {
                        Circle().strokeBorder(tokens.lineStrong, lineWidth: 0.75)
                    }
            }
            .buttonStyle(.plain)
            .offset(x: 5, y: -5)
            .accessibilityLabel("移除图片 \(image.filename)")
        }
        .padding(.top, 5)
        .padding(.trailing, 5)
    }

    private func fileChip(_ file: ExtractedShareFile) -> some View {
        HStack(spacing: 8) {
            MochyHugeicon(.fileText, size: 16)
                .foregroundStyle(tokens.accentInk)
                .frame(width: 28, height: 28)
                .background(tokens.accentFill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))

            VStack(alignment: .leading, spacing: 2) {
                Text(file.filename)
                    .mochyTextStyle(.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                    .frame(maxWidth: 150, alignment: .leading)

                Text(ByteCountFormatter.string(fromByteCount: Int64(file.byteSize), countStyle: .file))
                    .mochyTextStyle(.metaMono)
                    .foregroundStyle(tokens.ink3)
                    .lineLimit(1)
            }

            Button {
                onRemoveFile(file.id)
            } label: {
                MochyHugeicon(.x, size: 13)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 24, height: 24)
                    .background(tokens.fill1, in: Circle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("移除文件 \(file.filename)")
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .background(
            tokens.surface,
            in: RoundedRectangle(cornerRadius: 12, style: .continuous)
        )
        .overlay {
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(tokens.lineStrong, lineWidth: 0.75)
        }
    }
}

struct ShareTargetSectionView: View {
    let recentConversations: [SharedConversationSummary]
    @Binding var selectedBranchId: String?

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Text("送入会话")
                .mochyTextStyle(.captionMedium)
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 4)

            VStack(spacing: 0) {
                targetRow(
                    icon: .plus,
                    title: "新建对话",
                    subtitle: "在主应用中开启新会话",
                    isSelected: selectedBranchId == nil
                ) {
                    selectedBranchId = nil
                }

                ForEach(recentConversations) { conversation in
                    Rectangle()
                        .fill(tokens.line)
                        .frame(height: 0.5)
                        .padding(.leading, 44)

                    targetRow(
                        icon: .messageSquare,
                        title: displayTitle(for: conversation),
                        subtitle: conversation.updatedAt.formatted(.relative(presentation: .named)),
                        isSelected: selectedBranchId == conversation.branchId
                    ) {
                        selectedBranchId = conversation.branchId
                    }
                }
            }
            .background(
                tokens.surface,
                in: RoundedRectangle(cornerRadius: 12, style: .continuous)
            )
            .clipShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .overlay {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .strokeBorder(tokens.line, lineWidth: 0.75)
            }

            if recentConversations.isEmpty {
                Text("打开一次 Mochy 后可在此选择最近会话")
                    .mochyTextStyle(.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 4)
            }
        }
    }

    private func targetRow(
        icon: MochyIconName,
        title: String,
        subtitle: String,
        isSelected: Bool,
        action: @escaping () -> Void
    ) -> some View {
        Button(action: action) {
            HStack(spacing: 12) {
                MochyHugeicon(icon, size: 16)
                    .foregroundStyle(isSelected ? tokens.accentInk : tokens.ink2)
                    .frame(width: 24, height: 24)

                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .mochyTextStyle(isSelected ? .bodyMedium : .body)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    Text(subtitle)
                        .mochyTextStyle(.meta)
                        .foregroundStyle(isSelected ? tokens.ink2 : tokens.ink3)
                        .lineLimit(1)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                if isSelected {
                    MochyHugeicon(.check, size: 16, strokeWidth: 2)
                        .foregroundStyle(tokens.accentInk)
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 11)
            .background(isSelected ? tokens.selectedSurface : Color.clear)
            .contentShape(Rectangle())
        }
        .buttonStyle(.plain)
    }

    private func displayTitle(for conversation: SharedConversationSummary) -> String {
        let trimmed = conversation.title.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "未命名对话" : trimmed
    }
}
