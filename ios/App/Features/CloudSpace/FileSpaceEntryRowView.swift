import MochyCore
import SwiftUI

/// Responsive Cloud Space file/folder row with session-upload title resolution,
/// 44x44pt overflow menu, and long-press context menu (CS-03).
struct FileSpaceEntryRowView: View {
    let entry: CloudFile
    let isSelected: Bool
    let isDownloading: Bool
    let showSize: Bool
    let showDate: Bool
    let sessionTitle: String?
    let onOpen: () -> Void
    let onDownload: () -> Void
    let onCopyPath: () -> Void
    let onQuote: () -> Void
    let onRename: () -> Void
    let onMove: () -> Void
    let onDelete: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var showSessionSubtitle: Bool {
        guard let sessionTitle, !sessionTitle.isEmpty else { return false }
        return sessionTitle != entry.name
    }

    private var isHiddenEntry: Bool {
        CloudSpacePathRules.isHiddenSegment(entry.name)
    }

    private var isUUIDName: Bool {
        CloudSpaceFormatters.isUUID(entry.name)
    }

    private var iconName: MochyIconName {
        if entry.isDir {
            return entry.name == "Uploads" ? .upload : .folder
        }
        if entry.contentType.lowercased().hasPrefix("image/") {
            return .image
        }
        let kind = FilePreviewRules.normalizePreviewKind(
            entry.previewKind,
            name: entry.name,
            contentType: entry.contentType
        )
        switch kind {
        case .markdown: return .fileText
        case .text: return .code2
        default: return .file
        }
    }

    private var iconColor: Color {
        if entry.isDir { return tokens.accentInk }
        if entry.contentType.lowercased().hasPrefix("image/") { return tokens.okInk }
        let kind = FilePreviewRules.normalizePreviewKind(
            entry.previewKind,
            name: entry.name,
            contentType: entry.contentType
        )
        if kind == .text { return tokens.runInk }
        return tokens.ink2
    }

    var body: some View {
        HStack(spacing: 8) {
            Button(action: onOpen) {
                HStack(spacing: 8) {
                    nameColumn
                        .frame(maxWidth: .infinity, alignment: .leading)

                    if !showSessionSubtitle {
                        if showSize {
                            Text(entry.isDir ? "—" : CloudSpaceFormatters.formatSize(entry.size))
                                .font(MochyFont.codeSmall.monospacedDigit())
                                .foregroundStyle(tokens.ink3)
                                .lineLimit(1)
                                .frame(width: 72, alignment: .trailing)
                        }

                        if showDate {
                            Text(CloudSpaceFormatters.formatModifiedDate(entry.createdAt))
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink3)
                                .lineLimit(1)
                                .frame(width: 88, alignment: .leading)
                        }
                    }
                }
                .padding(.leading, 10)
                .padding(.vertical, 6)
                .frame(minHeight: 48, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)

            overflowMenu
                .padding(.trailing, 2)
        }
        .background {
            RoundedRectangle(cornerRadius: 6, style: .continuous)
                .fill(isSelected ? tokens.fill2 : .clear)
                .mochyElevationIf(isSelected, .elev0)
        }
        .opacity(isHiddenEntry ? 0.8 : 1.0)
        .contextMenu {
            rowActionItems
        }
        .accessibilityElement(children: .contain)
    }

    private var nameColumn: some View {
        HStack(spacing: 10) {
            MochyHugeicon(iconName, size: 17)
                .foregroundStyle(iconColor)

            if showSessionSubtitle, let title = sessionTitle {
                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    if isUUIDName {
                        HStack(spacing: 0) {
                            Text(String(entry.name.dropLast(8)))
                                .lineLimit(1)
                                .truncationMode(.tail)
                            Text(String(entry.name.suffix(8)))
                                .fixedSize()
                        }
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)
                    } else {
                        Text(entry.name)
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                    }
                }
                .padding(.vertical, 2)
            } else {
                HStack(spacing: 6) {
                    Text(entry.name)
                        .font(isHiddenEntry ? MochyFont.code : MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    if isHiddenEntry {
                        MochyBadgeView("隐藏", tone: .neutral)
                    }
                }
            }
        }
    }

    private var overflowMenu: some View {
        Menu {
            rowActionItems
        } label: {
            Group {
                if isDownloading {
                    ProgressView()
                        .controlSize(.small)
                        .tint(tokens.ink3)
                } else {
                    MochyHugeicon(.moreVertical, size: 15)
                        .foregroundStyle(tokens.ink3)
                }
            }
            .frame(width: 44, height: 44)
            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .disabled(isDownloading)
        .accessibilityLabel("更多操作 \(sessionTitle ?? entry.name)")
    }

    @ViewBuilder
    private var rowActionItems: some View {
        Button(action: onOpen) {
            Label(entry.isDir ? "打开目录" : "预览", systemImage: entry.isDir ? "folder" : "eye")
        }

        if !entry.isDir {
            Button(action: onDownload) {
                Label("下载/分享", systemImage: "square.and.arrow.up")
            }
        }

        Button(action: onCopyPath) {
            Label("复制路径", systemImage: "doc.on.doc")
        }

        if !entry.isDir {
            Button(action: onQuote) {
                Label("引用到对话", systemImage: "bubble.left")
            }
        }

        Button(action: onRename) {
            Label("重命名", systemImage: "pencil")
        }

        Button(action: onMove) {
            Label("移动", systemImage: "folder")
        }

        Divider()

        Button(role: .destructive, action: onDelete) {
            Label("删除", systemImage: "trash")
        }
    }
}

/// Responsive column header displayed above non-session file rows in Cloud Space.
struct FileSpaceTableHeaderView: View {
    let showSizeColumn: Bool
    let showDateColumn: Bool

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            Text("名称")
                .frame(maxWidth: .infinity, alignment: .leading)
            if showSizeColumn {
                Text("大小")
                    .frame(width: 72, alignment: .trailing)
            }
            if showDateColumn {
                Text("修改时间")
                    .frame(width: 88, alignment: .leading)
            }
            Color.clear.frame(width: 44, height: 1)
        }
        .font(MochyFont.meta)
        .foregroundStyle(tokens.ink3)
        .padding(.horizontal, 10)
        .padding(.bottom, 4)
    }
}
