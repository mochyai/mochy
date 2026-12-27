import MochyCore
import SwiftUI

enum WorkspaceMenuAction: Sendable {
    case rename
    case spec
    case startup
    case create
    case delete
}

/// Workspace and ephemeral sandbox header bar matching `web/src/components/environments/WorkspaceHeaderBar.vue`.
struct WorkspaceHeaderBarView: View {
    let name: String
    let isEphemeral: Bool
    let isRunning: Bool
    let showDefaultChip: Bool
    let showSpecItem: Bool
    let status: EnvStatusSummary
    let specs: String
    let sourceBranchId: String
    let busy: Bool
    let showBackButton: Bool
    var showMasterToggle: Bool = false
    let onBack: () -> Void
    var onToggleMaster: () -> Void = {}
    let onToggleSleep: () -> Void
    let onOpenConversation: (String) -> Void
    let onMenuAction: (WorkspaceMenuAction) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(alignment: .top, spacing: 10) {
            HStack(alignment: .top, spacing: 6) {
                if showBackButton {
                    Button(action: onBack) {
                        MochyHugeicon(.chevronLeft, size: 20)
                            .foregroundStyle(tokens.ink2)
                            .frame(width: 44, height: 44)
                            .contentShape(Circle())
                    }
                    .buttonStyle(.plain)
                    .padding(.leading, -10)
                    .accessibilityLabel("返回环境列表")
                } else if showMasterToggle {
                    RegularCollapsedGlassNavCapsuleView(onToggleMaster: onToggleMaster)
                        .padding(.leading, -4)
                        .padding(.trailing, 4)
                }

                VStack(alignment: .leading, spacing: 5) {
                    HStack(spacing: 6) {
                        Text(name)
                            .font(MochyFont.pageTitle)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)

                        if showDefaultChip {
                            MochyBadgeView("默认", tone: .neutral)
                        }

                        if isEphemeral {
                            MochyBadgeView("临时环境", tone: .neutral)
                        }
                    }

                    HStack(spacing: 6) {
                        StatusLampView(kind: status.lamp, size: 6)
                        Text(status.text)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }

                    if !specs.isEmpty {
                        Text(specs)
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                }
                .padding(.top, (showBackButton || showMasterToggle) ? 6 : 0)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            trailingActions
        }
        .padding(.horizontal, 16)
        .padding(.top, 12)
        .padding(.bottom, 12)
    }

    @ViewBuilder
    private var trailingActions: some View {
        if isEphemeral {
            HStack(spacing: 8) {
                if !sourceBranchId.isEmpty {
                    Button {
                        onOpenConversation(sourceBranchId)
                    } label: {
                        HStack(spacing: 5) {
                            MochyHugeicon(.messageSquare, size: 14)
                            Text("所属对话")
                                .font(MochyFont.captionMedium)
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    .accessibilityLabel("回到所属对话")
                }

                Button {
                    onMenuAction(.delete)
                } label: {
                    HStack(spacing: 5) {
                        if busy {
                            ProgressView()
                                .controlSize(.small)
                        } else {
                            MochyHugeicon(.trash2, size: 14)
                        }
                        Text("立刻销毁")
                            .font(MochyFont.captionMedium)
                    }
                }
                .buttonStyle(MochyButtonStyle(.danger, size: .sm))
                .disabled(busy)
            }
        } else {
            HStack(spacing: 8) {
                Button(action: onToggleSleep) {
                    HStack(spacing: 6) {
                        if busy {
                            ProgressView()
                                .controlSize(.small)
                                .tint(tokens.primaryButtonFg)
                        } else if isRunning {
                            MochyHugeicon(.moon, size: 15)
                        } else {
                            MochyHugeicon(.play, size: 15)
                        }
                        Text(isRunning ? "休眠" : "唤醒")
                    }
                }
                .buttonStyle(MochyButtonStyle(.primary, size: .sm))
                .disabled(busy)

                Menu {
                    Button {
                        onMenuAction(.rename)
                    } label: {
                        Label("重命名", systemImage: "pencil")
                    }

                    if showSpecItem {
                        Button {
                            onMenuAction(.spec)
                        } label: {
                            Label("配置与规格…", systemImage: "slider.horizontal.3")
                        }
                    }

                    Button {
                        onMenuAction(.startup)
                    } label: {
                        Label("启动脚本设置…", systemImage: "terminal")
                    }

                    Button {
                        onMenuAction(.create)
                    } label: {
                        Label("新建另一个工作区…", systemImage: "plus")
                    }

                    Divider()

                    Button(role: .destructive) {
                        onMenuAction(.delete)
                    } label: {
                        Label("销毁环境…", systemImage: "trash")
                    }
                } label: {
                    MochyHugeicon(.moreVertical, size: 16)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 44, height: 44)
                        .background(
                            RoundedRectangle(cornerRadius: 8, style: .continuous)
                                .fill(tokens.fill1)
                        )
                        .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
                }
                .accessibilityLabel("环境更多设置")
            }
        }
    }
}
