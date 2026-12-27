import MochyCore
import SwiftUI

enum EnvironmentMasterContextAction {
    case open(String)
    case refresh
    case setDefaultMachine(MachineInfo)
    case renameMachine(MachineInfo)
    case revokeMachine(MachineInfo)
    case toggleSleep(ContainerDetail)
    case renameWorkspace(ContainerDetail)
    case deleteEnvironment(ContainerDetail)
    case openConversation(String)
}

/// Individual row inside `EnvironmentsMasterListView` matching `EnvironmentMasterRow.vue`.
struct EnvironmentMasterRowView<Subline: View, MenuContent: View>: View {
    let icon: MochyIconName
    let iconSize: CGFloat
    let name: String
    let chip: String?
    let lampKind: StatusLampView.Kind
    let isSelected: Bool
    let onSelect: () -> Void
    @ViewBuilder let sublineContent: () -> Subline
    @ViewBuilder let contextMenuContent: () -> MenuContent

    @Environment(\.mochyTokens) private var tokens

    init(
        icon: MochyIconName,
        iconSize: CGFloat,
        name: String,
        chip: String?,
        lampKind: StatusLampView.Kind,
        isSelected: Bool,
        onSelect: @escaping () -> Void,
        @ViewBuilder sublineContent: @escaping () -> Subline,
        @ViewBuilder contextMenuContent: @escaping () -> MenuContent = { EmptyView() }
    ) {
        self.icon = icon
        self.iconSize = iconSize
        self.name = name
        self.chip = chip
        self.lampKind = lampKind
        self.isSelected = isSelected
        self.onSelect = onSelect
        self.sublineContent = sublineContent
        self.contextMenuContent = contextMenuContent
    }

    var body: some View {
        Button(action: onSelect) {
            HStack(alignment: .top, spacing: 10) {
                MochyHugeicon(icon, size: iconSize)
                    .foregroundStyle(tokens.ink3)
                    .frame(width: 20, height: 20)
                    .padding(.top, 2)

                VStack(alignment: .leading, spacing: 3) {
                    HStack(spacing: 6) {
                        Text(name)
                            .font(MochyFont.body)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)

                        if let chip, !chip.isEmpty {
                            MochyBadgeView(chip, tone: .neutral)
                        }
                    }

                    HStack(spacing: 6) {
                        StatusLampView(kind: lampKind, size: 6)
                        sublineContent()
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 8)
            .frame(minHeight: 44, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(isSelected: isSelected, cornerRadius: 6))
        .mochyPromotedQuietInk()
        .contextMenu {
            contextMenuContent()
        }
    }
}

/// Shared right-click / long-press context menus for master environment rows.
@MainActor
enum EnvironmentMasterContextMenus {
    @ViewBuilder
    static func computer(
        machine: MachineInfo,
        isHost: Bool,
        isDefault: Bool,
        onAction: @escaping (EnvironmentMasterContextAction) -> Void
    ) -> some View {
        Button {
            onAction(.open(machine.id))
        } label: {
            Label("打开", systemImage: "arrow.up.right.square")
        }

        if !isHost && !isDefault {
            Button {
                onAction(.setDefaultMachine(machine))
            } label: {
                Label("设为默认电脑", systemImage: "checkmark.circle")
            }
        }

        if !isHost {
            Button {
                onAction(.renameMachine(machine))
            } label: {
                Label("重命名", systemImage: "pencil")
            }
        }

        Button {
            onAction(.refresh)
        } label: {
            Label("刷新状态", systemImage: "arrow.clockwise")
        }

        if !isHost {
            Divider()
            Button(role: .destructive) {
                onAction(.revokeMachine(machine))
            } label: {
                Label("断开并解绑", systemImage: "trash")
            }
        }
    }

    @ViewBuilder
    static func workspace(
        env: ContainerDetail,
        busy: Bool,
        onAction: @escaping (EnvironmentMasterContextAction) -> Void
    ) -> some View {
        Button {
            onAction(.open(env.targetId))
        } label: {
            Label("打开", systemImage: "arrow.up.right.square")
        }

        Button {
            onAction(.toggleSleep(env))
        } label: {
            Label(env.isRunning ? "休眠" : "唤醒", systemImage: env.isRunning ? "moon" : "play")
        }
        .disabled(busy)

        Button {
            onAction(.renameWorkspace(env))
        } label: {
            Label("重命名", systemImage: "pencil")
        }

        Divider()

        Button(role: .destructive) {
            onAction(.deleteEnvironment(env))
        } label: {
            Label("销毁环境…", systemImage: "trash")
        }
        .disabled(busy)
    }

    @ViewBuilder
    static func ephemeral(
        env: ContainerDetail,
        busy: Bool,
        onAction: @escaping (EnvironmentMasterContextAction) -> Void
    ) -> some View {
        Button {
            onAction(.open(env.targetId))
        } label: {
            Label("打开", systemImage: "arrow.up.right.square")
        }

        let sourceBranchId = env.sourceBranchId ?? env.treeId ?? ""
        if !sourceBranchId.isEmpty {
            Button {
                onAction(.openConversation(sourceBranchId))
            } label: {
                Label("回到所属对话", systemImage: "bubble.left")
            }
        }

        Divider()

        Button(role: .destructive) {
            onAction(.deleteEnvironment(env))
        } label: {
            Label("立刻销毁", systemImage: "trash")
        }
        .disabled(busy)
    }
}
