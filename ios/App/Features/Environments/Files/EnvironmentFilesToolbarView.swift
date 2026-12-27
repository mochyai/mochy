import SwiftUI

/// Breadcrumbs, search toggle, upload button, and refresh button for `EnvironmentFilesTabView`.
struct EnvironmentFilesToolbarView: View {
    let currentPath: String
    let isLoading: Bool
    let isUploading: Bool
    let pathCopied: Bool
    let searchExpanded: Bool
    let onNavigate: (String) -> Void
    let onCopyCurrentPath: () -> Void
    let onToggleSearch: () -> Void
    let onTapUpload: () -> Void
    let onTapRefresh: () -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    private var breadcrumbs: [(name: String, path: String)] {
        let cur = currentPath.isEmpty ? "/" : currentPath
        let parts = cur.split(separator: "/").map(String.init)
        return parts.enumerated().map { idx, name in
            let path = "/" + parts[0...idx].joined(separator: "/")
            return (name: name, path: path)
        }
    }

    var body: some View {
        HStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 2) {
                    breadcrumbButton(title: "/", isCurrent: breadcrumbs.isEmpty) {
                        onNavigate("/")
                    }

                    ForEach(Array(breadcrumbs.enumerated()), id: \.element.path) { idx, crumb in
                        Text("/")
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink3)
                        breadcrumbButton(
                            title: crumb.name,
                            isCurrent: idx == breadcrumbs.count - 1
                        ) {
                            onNavigate(crumb.path)
                        }
                    }

                    Button(action: onCopyCurrentPath) {
                        Group {
                            if pathCopied {
                                MochyHugeicon(.check, size: 12)
                                    .foregroundStyle(tokens.okInk)
                            } else {
                                MochyHugeicon(.copy, size: 12)
                                    .foregroundStyle(tokens.ink3)
                            }
                        }
                        .frame(width: 44, height: 44)
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .accessibilityLabel("复制当前路径")
                }
            }

            HStack(spacing: 2) {
                Button(action: onToggleSearch) {
                    MochyHugeicon(.search, size: 15)
                        .foregroundStyle(searchExpanded ? tokens.accentInk : tokens.ink2)
                        .frame(width: 40, height: 40)
                        .background(
                            RoundedRectangle(cornerRadius: 6, style: .continuous)
                                .fill(searchExpanded ? tokens.accentFill1 : tokens.fill1)
                        )
                        .frame(width: 44, height: 44)
                        .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("筛选文件")

                Button(action: onTapUpload) {
                    HStack(spacing: 4) {
                        MochyHugeicon(.upload, size: 14)
                        Text("上传")
                            .font(MochyFont.captionMedium)
                    }
                    .foregroundStyle(tokens.ink2)
                    .padding(.horizontal, 10)
                    .frame(minHeight: 40)
                    .background(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .fill(tokens.fill1)
                    )
                    .frame(minWidth: 44, minHeight: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .disabled(isUploading)

                Button(action: onTapRefresh) {
                    Group {
                        if isLoading {
                            ProgressView()
                                .controlSize(.small)
                        } else {
                            MochyHugeicon(.refreshCw, size: 14)
                                .foregroundStyle(tokens.ink2)
                        }
                    }
                    .frame(width: 40, height: 40)
                    .background(
                        RoundedRectangle(cornerRadius: 6, style: .continuous)
                            .fill(tokens.fill1)
                    )
                    .frame(width: 44, height: 44)
                    .contentShape(Rectangle())
                }
                .buttonStyle(.plain)
                .accessibilityLabel("刷新文件列表")
            }
        }
        .padding(.horizontal, 16)
        .padding(.bottom, 8)
    }

    private func breadcrumbButton(title: String, isCurrent: Bool, action: @escaping () -> Void) -> some View {
        Button {
            tactile.branchSwitchTick()
            action()
        } label: {
            Text(title)
                .font(isCurrent ? MochyFont.captionMedium : MochyFont.caption)
                .foregroundStyle(isCurrent ? tokens.ink : tokens.ink2)
                .padding(.horizontal, 6)
                .frame(minWidth: 44, minHeight: 44)
                .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
        }
        .buttonStyle(.plain)
    }
}

/// Inline upload status banner displayed beneath `EnvironmentFilesToolbarView`.
struct EnvironmentFilesUploadingBannerView: View {
    let filename: String

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            ProgressView()
                .controlSize(.small)
                .tint(tokens.accentInk)
            Text("正在上传 \(filename)…")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink)
                .lineLimit(1)
            Spacer(minLength: 0)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(tokens.fill1)
        )
        .padding(.horizontal, 16)
        .padding(.bottom, 8)
    }
}
