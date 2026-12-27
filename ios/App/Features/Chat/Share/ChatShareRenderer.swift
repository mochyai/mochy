import MochyCore
import SwiftUI
import UIKit

/// Export card theme override for screenshot sharing (`PNL-11`).
enum ChatShareTheme: String, Equatable, CaseIterable, Sendable {
    case light
    case dark

    var isDark: Bool { self == .dark }
    var label: String { self == .light ? "白天" : "夜间" }
}

/// Renders a clean Mochy-themed conversation screenshot card over `MochyWindowCanvas`
/// using SwiftUI `ImageRenderer` and returns a JPEG `Data` / `UIImage` (`IOS-NATIVE-R2`).
@MainActor
enum ChatShareRenderer {
    static func renderJPEG(
        title: String,
        avatars: [AvatarEntry],
        messages: [ChatMessageItem],
        theme: ChatShareTheme,
        preset: MochyAccentPresetID,
        lightStyle: MochyLightStyle,
        showShadow: Bool,
        includeRetries: Bool,
        imageLoader: ImageSourceLoader? = nil
    ) -> (image: UIImage, jpegData: Data)? {
        let tokens = MochyTokens.derive(
            preset: preset,
            isDark: theme.isDark,
            lightStyle: lightStyle,
            showShadow: showShadow
        )
        let card = ChatShareExportCardView(
            title: title,
            avatars: avatars,
            messages: messages,
            includeRetries: includeRetries,
            imageLoader: imageLoader
        )
        .environment(\.mochyTokens, tokens)
        .environment(\.colorScheme, theme.isDark ? .dark : .light)
        .frame(width: 420)

        let renderer = ImageRenderer(content: card)
        renderer.scale = 2.0
        guard let uiImage = renderer.uiImage,
              let jpegData = uiImage.jpegData(compressionQuality: 0.92),
              let jpegImage = UIImage(data: jpegData) else {
            return nil
        }
        return (jpegImage, jpegData)
    }
}

/// Attachment thumbnails & file chips rendered inside both `ChatSharePreviewView` and exported JPGs.
struct ChatShareAttachmentsStripView: View {
    let attachments: [MessageAttachment]
    let imageLoader: ImageSourceLoader?
    var branchId: String? = nil

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let items = attachments.map(ChatMediaItem.init(attachment:))
        let images = items.filter(\.isImage)
        let files = items.filter { !$0.isImage }

        VStack(alignment: .leading, spacing: 6) {
            if !images.isEmpty {
                HStack(spacing: 6) {
                    ForEach(images.prefix(4)) { item in
                        imageThumb(for: item)
                    }
                }
            }
            if !files.isEmpty {
                ForEach(files.prefix(3)) { file in
                    HStack(spacing: 5) {
                        MochyHugeicon(file.deleted ? .fileQuestion : .fileText, size: 12)
                            .foregroundStyle(tokens.ink2)
                        Text(file.deleted ? "[附件已删除]" : (file.filename ?? "文件"))
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                    .padding(.horizontal, 8)
                    .padding(.vertical, 4)
                    .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
            }
        }
    }

    @ViewBuilder
    private func imageThumb(for item: ChatMediaItem) -> some View {
        let resolved: UIImage? = {
            if item.deleted { return nil }
            if let loaded = imageLoader?.loadedAsset(for: item)?.image { return loaded }
            if let data = item.localData, let img = UIImage(data: data) { return img }
            if let b64 = item.inlineBase64, let raw = Data(base64Encoded: b64), let img = UIImage(data: raw) {
                return img
            }
            return nil
        }()
        let shape = RoundedRectangle(cornerRadius: 8, style: .continuous)

        Group {
            if let resolved {
                Image(uiImage: resolved)
                    .resizable()
                    .scaledToFill()
            } else {
                ZStack {
                    tokens.fill1
                    MochyHugeicon(item.deleted ? .fileQuestion : .image, size: 16)
                        .foregroundStyle(tokens.ink3)
                }
                .onAppear {
                    if !item.deleted {
                        imageLoader?.loadIfNeeded(item: item, branchId: branchId)
                    }
                }
            }
        }
        .frame(width: 64, height: 64)
        .clipShape(shape)
        .overlay(shape.strokeBorder(tokens.edge, lineWidth: 0.75))
    }
}

/// Offscreen card layout rendered by `ImageRenderer` into the exported JPG.
private struct ChatShareExportCardView: View {
    let title: String
    let avatars: [AvatarEntry]
    let messages: [ChatMessageItem]
    let includeRetries: Bool
    let imageLoader: ImageSourceLoader?

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        ZStack {
            MochyWindowCanvas()

            VStack(alignment: .leading, spacing: 14) {
                headerPill

                VStack(alignment: .leading, spacing: 10) {
                    ForEach(messages) { message in
                        messageBubble(message)
                    }
                }

                footerRow
            }
            .padding(20)
        }
    }

    private var headerPill: some View {
        HStack(spacing: 10) {
            ModelAvatarView(entries: avatars, size: .title, agentState: .rest, showRunningHalo: false)
            VStack(alignment: .leading, spacing: 1) {
                Text(title.isEmpty ? "新对话" : title)
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Text("Mochy")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
            }
            Spacer(minLength: 8)
        }
        .padding(.horizontal, 14)
        .padding(.vertical, 10)
        .background(tokens.raisedSolid, in: Capsule())
        .mochyCapsuleSpecularRim(style: .island)
        .mochyElevation(.elev0)
    }

    @ViewBuilder
    private func messageBubble(_ message: ChatMessageItem) -> some View {
        let isUser = message.role == .user
        let shape = UnevenRoundedRectangle(
            topLeadingRadius: isUser ? 12 : 4,
            bottomLeadingRadius: 12,
            bottomTrailingRadius: isUser ? 4 : 12,
            topTrailingRadius: 12,
            style: .continuous
        )

        HStack {
            if isUser { Spacer(minLength: 36) }

            VStack(alignment: .leading, spacing: 6) {
                if !isUser, let sender = message.senderName, !sender.isEmpty {
                    Text(sender)
                        .font(MochyFont.metaMedium)
                        .foregroundStyle(tokens.ink2)
                }

                if !message.toolCalls.isEmpty {
                    HStack(spacing: 5) {
                        MochyHugeicon(.code2, size: 12)
                        Text("调用了 \(message.toolCalls.count) 项工具")
                            .font(MochyFont.meta)
                    }
                    .foregroundStyle(tokens.ink2)
                }

                if !message.attachments.isEmpty {
                    ChatShareAttachmentsStripView(
                        attachments: message.attachments,
                        imageLoader: imageLoader
                    )
                }

                if !message.content.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                    MarkdownTextView(
                        text: message.content,
                        isStreaming: false,
                        onCopyCode: { _ in }
                    )
                }

                if includeRetries, let trouble = message.trouble {
                    Text("\(trouble.title)\(trouble.detail.isEmpty ? "" : " · \(trouble.detail)")")
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.warnInk)
                        .padding(.horizontal, 8)
                        .padding(.vertical, 4)
                        .background(tokens.warnSoft, in: RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
            }
            .padding(.horizontal, 14)
            .padding(.vertical, 10)
            .mochyPromotedQuietInk()
            .background(isUser ? tokens.bubbleUser : tokens.bubbleAssistant, in: shape)
            .mochyElevation(.bubble)

            if !isUser { Spacer(minLength: 20) }
        }
    }

    private var footerRow: some View {
        HStack {
            Text("\(messages.count) 条消息")
                .font(MochyFont.meta.monospacedDigit())
                .foregroundStyle(tokens.ink3)
            Spacer(minLength: 8)
            Text(Self.dateFormatter.string(from: Date()))
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink3)
        }
        .padding(.top, 4)
    }

    private static let dateFormatter: DateFormatter = {
        let df = DateFormatter()
        df.dateFormat = "yyyy-MM-dd HH:mm"
        return df
    }()
}
