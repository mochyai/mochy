import MochyCore
import SwiftUI

/// Single file/directory row inside `EnvironmentFilesTabView` with type-colored icon,
/// file size, overflow menu, and context menu (`打开目录`/`预览`, `复制路径`, `下载`).
struct EnvironmentFileRowView: View {
    let entry: ContainerFileEntry
    let isSelected: Bool
    let onOpen: () -> Void
    let onCopyPath: () -> Void
    let onDownload: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            Button(action: onOpen) {
                HStack(spacing: 10) {
                    MochyHugeicon(iconName, size: 17)
                        .foregroundStyle(iconColor)

                    Text(entry.name)
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    Text(entry.isDir ? "—" : EnvironmentDisplay.formatFileSize(entry.size))
                        .font(MochyFont.codeSmall.monospacedDigit())
                        .foregroundStyle(tokens.ink3)
                        .frame(width: 72, alignment: .trailing)
                }
                .padding(.leading, 10)
                .frame(minHeight: 44)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            Menu {
                rowActions
            } label: {
                MochyHugeicon(.moreVertical, size: 15)
                    .foregroundStyle(tokens.ink3)
                    .frame(width: 40, height: 44)
                    .contentShape(Rectangle())
            }
            .accessibilityLabel("操作 \(entry.name)")
        }
        .background(
            RoundedRectangle(cornerRadius: 6, style: .continuous)
                .fill(isSelected ? tokens.fill2 : .clear)
        )
        .mochyElevationIf(isSelected, .elev0)
        .contextMenu {
            rowActions
        }
    }

    @ViewBuilder
    private var rowActions: some View {
        Button(action: onOpen) {
            Label(entry.isDir ? "打开目录" : "预览", systemImage: entry.isDir ? "folder" : "eye")
        }

        Button(action: onCopyPath) {
            Label("复制路径", systemImage: "doc.on.doc")
        }

        if !entry.isDir {
            Button(action: onDownload) {
                Label("下载", systemImage: "arrow.down.circle")
            }
        }
    }

    private var resolvedKind: PreviewKind {
        FilePreviewRules.normalizePreviewKind(
            entry.previewKind.isEmpty ? nil : entry.previewKind,
            name: entry.name,
            contentType: entry.contentType
        )
    }

    private var iconName: MochyIconName {
        if entry.isDir { return .folder }
        if entry.contentType.lowercased().hasPrefix("image/") { return .image }
        switch resolvedKind {
        case .markdown: return .fileText
        case .text: return .code2
        case .image: return .image
        default: return .file
        }
    }

    private var iconColor: Color {
        if entry.isDir { return tokens.accentInk }
        if entry.contentType.lowercased().hasPrefix("image/") { return tokens.okInk }
        if resolvedKind == .text { return tokens.runInk }
        return tokens.ink2
    }
}
