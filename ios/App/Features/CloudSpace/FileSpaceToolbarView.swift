import MochyCore
import SwiftUI

/// Folder detail toolbar with back button, scrollable URI breadcrumbs, copy feedback,
/// collapsible search well, New Folder trigger, and Photos/Files upload menu (CS-02).
struct FileSpaceToolbarView: View {
    let breadcrumbs: [CloudSpaceBreadcrumb]
    let currentURI: String
    let pathCopied: Bool
    let agentKind: CloudSpaceAgentKind?
    let inHiddenPath: Bool
    var showBackButton: Bool = true
    var showMasterToggle: Bool = false
    @Binding var searchText: String
    @Binding var isSearchExpanded: Bool
    let isUploading: Bool
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    let onNavigate: (String) -> Void
    let onCopyURI: () -> Void
    let onNewFolder: () -> Void
    let onUploadFromFiles: () -> Void
    let onUploadFromPhotos: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @FocusState private var isSearchFocused: Bool

    private var searchPlaceholder: String {
        switch agentKind {
        case .memories: "搜索记忆…"
        case .skills: "搜索技能…"
        case nil: "筛选文件…"
        }
    }

    var body: some View {
        VStack(spacing: 6) {
            HStack(spacing: 4) {
                if showBackButton {
                    Button(action: onBack) {
                        MochyHugeicon(.chevronLeft, size: 20)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(Circle())
                    }
                    .buttonStyle(ToolbarCircleButtonStyle())
                    .accessibilityLabel("返回文件空间目录")
                } else if showMasterToggle {
                    RegularCollapsedGlassNavCapsuleView(onToggleMaster: onToggleMaster)
                        .padding(.leading, 4)
                        .padding(.trailing, 4)
                }

                breadcrumbScroller
                    .frame(maxWidth: .infinity, alignment: .leading)

                if let agentKind {
                    MochyBadgeView(agentKind == .memories ? "记忆" : "技能", tone: .accent)
                } else if inHiddenPath {
                    MochyBadgeView("隐藏", tone: .neutral)
                }

                HStack(spacing: 0) {
                    Button {
                        toggleSearch()
                    } label: {
                        MochyHugeicon(.search, size: 18)
                            .foregroundStyle(
                                (isSearchExpanded || !searchText.isEmpty)
                                    ? tokens.accentInk
                                    : tokens.ink2
                            )
                            .frame(width: 44, height: 44)
                            .contentShape(Circle())
                    }
                    .buttonStyle(
                        ToolbarCircleButtonStyle(
                            isActive: isSearchExpanded || !searchText.isEmpty
                        )
                    )
                    .accessibilityLabel("筛选文件")

                    Button(action: onNewFolder) {
                        MochyHugeicon(.folderPlus, size: 18)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(Circle())
                    }
                    .buttonStyle(ToolbarCircleButtonStyle())
                    .accessibilityLabel("新建文件夹")

                    Menu {
                        Button(action: onUploadFromFiles) {
                            Label("选择文件", systemImage: "doc")
                        }
                        Button(action: onUploadFromPhotos) {
                            Label("选择照片与视频", systemImage: "photo.on.rectangle")
                        }
                    } label: {
                        MochyHugeicon(.upload, size: 18)
                            .foregroundStyle(isUploading ? tokens.accentInk : tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(Circle())
                    }
                    .disabled(isUploading)
                    .accessibilityLabel("上传文件")
                }
            }
            .frame(minHeight: 44)

            if isSearchExpanded || !searchText.isEmpty {
                searchWell
                    .transition(reduceMotion ? .opacity : .opacity.combined(with: .move(edge: .top)))
            }
        }
        .padding(.horizontal, 8)
        .padding(.top, showMasterToggle ? 4 : 0)
        .padding(.bottom, 6)
        .onChange(of: isSearchExpanded) { _, expanded in
            if !expanded {
                isSearchFocused = false
            }
        }
    }

    private var breadcrumbScroller: some View {
        ScrollViewReader { proxy in
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 2) {
                    Button {
                        onNavigate("")
                    } label: {
                        Text("~")
                            .font(breadcrumbs.isEmpty ? MochyFont.captionMedium : MochyFont.caption)
                            .foregroundStyle(breadcrumbs.isEmpty ? tokens.ink : tokens.ink2)
                            .padding(.horizontal, 6)
                            .frame(minWidth: 44, minHeight: 44)
                            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)

                    ForEach(Array(breadcrumbs.enumerated()), id: \.element.id) { idx, crumb in
                        let isLast = idx == breadcrumbs.count - 1
                        HStack(spacing: 2) {
                            Text("/")
                                .font(MochyFont.meta)
                                .foregroundStyle(tokens.ink3)

                            Button {
                                onNavigate(crumb.path)
                            } label: {
                                Text(crumb.name)
                                    .font(isLast ? MochyFont.captionMedium : MochyFont.caption)
                                    .foregroundStyle(isLast ? tokens.ink : tokens.ink2)
                                    .lineLimit(1)
                                    .padding(.horizontal, 6)
                                    .frame(minWidth: 44, minHeight: 44)
                                    .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                            }
                            .buttonStyle(.plain)
                        }
                        .id(crumb.id)
                    }

                    Button(action: onCopyURI) {
                        HStack(spacing: 4) {
                            MochyHugeicon(pathCopied ? .check : .copy, size: 12)
                                .foregroundStyle(pathCopied ? tokens.okInk : tokens.ink3)
                            if pathCopied {
                                Text("已复制")
                                    .font(MochyFont.metaMedium)
                                    .foregroundStyle(tokens.okInk)
                            }
                        }
                        .padding(.horizontal, pathCopied ? 6 : 0)
                        .frame(minWidth: 44, minHeight: 44)
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .id("copy-uri-end")
                    .accessibilityLabel(pathCopied ? "已复制路径" : "复制路径 \(currentURI)")
                }
            }
            .onChange(of: currentURI) { _, _ in
                withAnimation(reduceMotion ? nil : MochyMotion.fade) {
                    proxy.scrollTo("copy-uri-end", anchor: .trailing)
                }
            }
        }
    }

    private var searchWell: some View {
        MochySurfaceInputWell(isFocused: isSearchFocused) {
            HStack(spacing: 8) {
                MochyHugeicon(.search, size: 14)
                    .foregroundStyle(tokens.ink3)

                TextField(searchPlaceholder, text: $searchText)
                    .font(MochyFont.body)
                    .foregroundStyle(tokens.ink)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .submitLabel(.search)
                    .focused($isSearchFocused)

                if !searchText.isEmpty {
                    Button {
                        searchText = ""
                    } label: {
                        MochyHugeicon(.x, size: 14)
                            .foregroundStyle(tokens.ink3)
                            .frame(width: 44, height: 44)
                            .contentShape(Rectangle())
                    }
                    .buttonStyle(.plain)
                    .padding(.trailing, -10)
                    .accessibilityLabel("清除筛选")
                }
            }
            .frame(minHeight: 44)
        }
        .padding(.horizontal, 4)
    }

    private func toggleSearch() {
        let next = !isSearchExpanded
        let apply = {
            isSearchExpanded = next
            if !next {
                searchText = ""
                isSearchFocused = false
            } else {
                isSearchFocused = true
            }
        }
        if reduceMotion {
            apply()
        } else {
            withAnimation(MochyMotion.layout, apply)
        }
    }
}

private struct ToolbarCircleButtonStyle: ButtonStyle {
    var isActive: Bool = false
    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .background {
                if isActive {
                    Circle().fill(tokens.accentFill1)
                } else if configuration.isPressed {
                    Circle().fill(tokens.fill2)
                }
            }
            .animation(MochyMotion.fade, value: configuration.isPressed)
    }
}

/// Upload progress card displayed below the detail toolbar while uploading files (CS-02).
struct FileSpaceUploadProgressCard: View {
    let done: Int
    let total: Int

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    private var percent: Int {
        guard total > 0 else { return 0 }
        return Int((Double(done) / Double(total) * 100.0).rounded())
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack {
                Text("正在上传 \(done)/\(total)")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
                Spacer()
                Text("\(percent)%")
                    .font(MochyFont.caption.monospacedDigit())
                    .foregroundStyle(tokens.ink2)
            }

            GeometryReader { geo in
                ZStack(alignment: .leading) {
                    Capsule().fill(tokens.fill2)
                    Capsule()
                        .fill(tokens.accent)
                        .frame(width: geo.size.width * CGFloat(percent) / 100.0)
                        .animation(reduceMotion ? nil : MochyMotion.layout, value: percent)
                }
            }
            .frame(height: 4)
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(tokens.fill1)
        )
    }
}

/// Bottom count and pagination footer for Cloud Space folder detail (CS-02).
struct FileSpacePaginationFooterView: View {
    let summaryText: String
    let page: Int
    let totalPages: Int
    let showPagination: Bool
    let onGoToPage: (Int) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            Text(summaryText)
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink3)
                .lineLimit(1)

            Spacer(minLength: 8)

            if showPagination {
                HStack(spacing: 4) {
                    Button {
                        onGoToPage(page - 1)
                    } label: {
                        MochyHugeicon(.chevronLeft, size: 13)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(page <= 1)
                    .opacity(page <= 1 ? 0.4 : 1.0)
                    .accessibilityLabel("上一页")

                    Text("\(page)/\(totalPages)")
                        .font(MochyFont.metaMono)
                        .foregroundStyle(tokens.ink3)

                    Button {
                        onGoToPage(page + 1)
                    } label: {
                        MochyHugeicon(.chevronRight, size: 13)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                    }
                    .buttonStyle(.plain)
                    .disabled(page >= totalPages)
                    .opacity(page >= totalPages ? 0.4 : 1.0)
                    .accessibilityLabel("下一页")
                }
            }
        }
        .padding(.horizontal, 16)
        .frame(minHeight: 32)
        .padding(.bottom, 4)
    }
}
