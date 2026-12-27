import MochyCore
import SwiftUI

/// Edit-message fork banner (`编辑消息 · 发送后将从此分叉`), error notice bar, and native `+`
/// attachment menu button for `ComposerBarView` (`T-33`, `T-40`).
struct ComposerEditForkBannerView: View {
    let message: ChatMessageItem
    let onCancel: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            MochyHugeicon(.pencil, size: 13)
                .foregroundStyle(tokens.accentInk)

            VStack(alignment: .leading, spacing: 1) {
                Text("编辑消息 · 发送后将从此分叉")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink2)

                let snippet = message.content.trimmingCharacters(in: .whitespacesAndNewlines)
                if !snippet.isEmpty {
                    Text(snippet)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button(action: onCancel) {
                MochyHugeicon(.x, size: 14)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.vertical, -8)
            .padding(.trailing, -8)
            .accessibilityLabel("取消编辑")
            .accessibilityIdentifier("composer.cancelEditButton")
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

struct ComposerErrorNoticeView: View {
    let message: String
    let onDismiss: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 6) {
            MochyHugeicon(.alertCircle, size: 13)
            Text(message)
                .font(MochyFont.caption)
                .lineLimit(2)
            Spacer(minLength: 4)
            Button(action: onDismiss) {
                MochyHugeicon(.x, size: 12)
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .padding(.vertical, -10)
            .padding(.trailing, -10)
            .accessibilityLabel("关闭提示")
        }
        .foregroundStyle(tokens.dangerInk)
        .padding(.horizontal, 10)
        .padding(.vertical, 6)
        .background(tokens.dangerSoft, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
    }
}

struct ComposerAttachmentMenuButton: View {
    let canAttach: Bool
    let allowAnyFile: Bool
    let onPickCamera: () -> Void
    let onPickPhotos: () -> Void
    let onPickFiles: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Menu {
            Button(action: onPickCamera) {
                Label("拍照", systemImage: "camera")
            }

            Button(action: onPickPhotos) {
                Label("照片图库", systemImage: "photo.on.rectangle")
            }

            if allowAnyFile {
                Button(action: onPickFiles) {
                    Label("选取文件", systemImage: "doc")
                }
            }
        } label: {
            MochyHugeicon(.plus, size: 16)
                .foregroundStyle(canAttach ? tokens.ink2 : tokens.ink3)
                .frame(width: 28, height: 28)
                .background(
                    RoundedRectangle(cornerRadius: 8, style: .continuous)
                        .fill(canAttach ? tokens.fill1 : Color.clear)
                )
                .frame(width: 44, height: 44)
                .contentShape(Rectangle())
        }
        .padding(-8)
        .disabled(!canAttach)
        .accessibilityLabel(allowAnyFile ? "添加附件" : "添加图片")
        .accessibilityIdentifier("composer.photosButton")
    }
}

/// `.workspace-raised` composer card surface (no blur) with specular rim / focused mark ring.
struct ComposerRaisedCardModifier: ViewModifier {
    let isFocused: Bool
    var isCompact: Bool = false

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    func body(content: Content) -> some View {
        content
            .padding(
                isCompact
                    ? EdgeInsets(top: 6, leading: 12, bottom: 6, trailing: 8)
                    : EdgeInsets(top: 10, leading: 14, bottom: 8, trailing: 10)
            )
            .background(
                RoundedRectangle(cornerRadius: 16, style: .continuous)
                    .fill(reduceTransparency ? tokens.raisedSolid : tokens.raised)
            )
            .mochyElevation(.elev1)
            .overlay {
                if isFocused {
                    ZStack {
                        RoundedRectangle(cornerRadius: 19, style: .continuous)
                            .stroke(tokens.fill1, lineWidth: 3)
                            .padding(-1.5)
                        RoundedRectangle(cornerRadius: 16, style: .continuous)
                            .strokeBorder(tokens.mark, lineWidth: 1)
                    }
                    .allowsHitTesting(false)
                } else if reduceTransparency && tokens.isDark {
                    RoundedRectangle(cornerRadius: 16, style: .continuous)
                        .strokeBorder(tokens.lineStrong, lineWidth: 0.5)
                        .allowsHitTesting(false)
                } else {
                    Color.clear
                        .mochySpecularRim(cornerRadius: 16, style: .raised)
                        .allowsHitTesting(false)
                }
            }
            .animation(reduceMotion ? nil : MochyMotion.fade, value: isFocused)
    }
}
