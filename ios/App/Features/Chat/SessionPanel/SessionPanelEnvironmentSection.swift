import MochyCore
import SwiftUI

/// Execution environment & computer mount/focus/remove section matching `SessionPanelSections.vue` (`PNL-03`).
struct SessionPanelEnvironmentSection: View {
    @Bindable var controller: SessionPanelController
    let branchId: String?

    @Environment(ChatSessionStore.self) private var chatSessionStore
    @Environment(EnvironmentsStore.self) private var environmentsStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    private var envLocked: Bool { controller.isEnvLocked(branchId: branchId) }
    private var mountedRows: [SessionMountedEnvRow] {
        controller.mountedEnvRows(
            environments: environmentsStore,
            capabilities: capabilitiesStore,
            branchId: branchId
        )
    }
    private var addableRows: [SessionAddableEnvRow] {
        controller.addableEnvRows(environments: environmentsStore, branchId: branchId)
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 6) {
            if envLocked {
                HStack(alignment: .top, spacing: 8) {
                    MochyHugeicon(.lock, size: 14)
                        .foregroundStyle(tokens.accentInk)
                        .padding(.top, 1)
                    Text("已锁定环境：Agent 仅可在已挂载环境间切换或新建临时沙箱，不可申请外部环境，文件空间只读；你仍可在此手动挂载或移除。")
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink2)
                        .fixedSize(horizontal: false, vertical: true)
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 10, style: .continuous))
            }

            subhead(title: "本会话已挂载", count: mountedRows.count)

            if mountedRows.isEmpty {
                Text("暂未挂载环境，可从下方添加。")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink3)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)
            } else {
                ForEach(mountedRows) { row in
                    mountedRowView(row)
                }
            }

            if !addableRows.isEmpty {
                Rectangle()
                    .fill(tokens.line)
                    .frame(height: 1)
                    .padding(.horizontal, 10)
                    .padding(.vertical, 4)

                subhead(title: "可添加到本会话", count: nil)

                ForEach(addableRows) { row in
                    addableRowView(row)
                }
            }

            if let error = controller.mountError, !error.isEmpty {
                Text(error)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.dangerInk)
                    .padding(.horizontal, 10)
                    .padding(.top, 2)
            }

            Text(
                branchId == nil
                    ? "新会话的选择会保存为默认电脑，以后的新会话也会挂上它。"
                    : "在已挂载环境间点击即可切换焦点；移出后 Agent 立即失去访问权。"
            )
            .font(MochyFont.meta)
            .foregroundStyle(tokens.ink3)
            .padding(.horizontal, 10)
            .padding(.top, 4)
        }
        .accessibilityElement(children: .contain)
        .accessibilityLabel("环境与电脑")
    }

    private func subhead(title: String, count: Int?) -> some View {
        HStack(spacing: 6) {
            Text(title)
                .font(MochyFont.metaMedium)
                .foregroundStyle(tokens.ink2)
            Spacer(minLength: 4)
            if let count {
                Text("\(count)")
                    .font(MochyFont.meta.monospacedDigit())
                    .foregroundStyle(tokens.ink3)
            }
        }
        .padding(.horizontal, 10)
        .padding(.top, 2)
    }

    private func mountedRowView(_ row: SessionMountedEnvRow) -> some View {
        let offlineDisabled = row.kind == .machine && row.online == false
        return HStack(spacing: 4) {
            Button {
                tactile.branchSwitchTick()
                Task {
                    await controller.focusRow(
                        row,
                        chat: chatSessionStore,
                        environments: environmentsStore,
                        branchId: branchId
                    )
                }
            } label: {
                HStack(spacing: 10) {
                    if row.kind == .machine {
                        StatusLampView(kind: row.online == true ? .ok : .idle, size: 6)
                            .frame(width: 14)
                    } else {
                        MochyHugeicon(.server, size: 14)
                            .foregroundStyle(row.focused ? tokens.accentInk : tokens.ink3)
                    }

                    VStack(alignment: .leading, spacing: 2) {
                        Text(row.name)
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(tokens.ink)
                            .lineLimit(1)
                        Text(row.focused ? "当前焦点 · \(row.subtitle)" : row.subtitle)
                            .font(MochyFont.meta)
                            .foregroundStyle(tokens.ink2)
                            .lineLimit(1)
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)

                    if row.focused {
                        MochyHugeicon(.check, size: 14)
                            .foregroundStyle(tokens.accentInk)
                    }
                }
                .padding(.horizontal, 10)
                .padding(.vertical, 8)
                .frame(minHeight: 40)
                .contentShape(RoundedRectangle(cornerRadius: 10, style: .continuous))
            }
            .buttonStyle(.plain)
            .disabled(controller.mountBusy || offlineDisabled)
            .opacity(offlineDisabled ? 0.5 : 1.0)

            if row.removable {
                Button {
                    tactile.branchSwitchTick()
                    Task {
                        await controller.removeRow(
                            row,
                            chat: chatSessionStore,
                            environments: environmentsStore,
                            branchId: branchId
                        )
                    }
                } label: {
                    MochyHugeicon(.x, size: 12)
                        .foregroundStyle(tokens.ink2)
                        .frame(width: 32, height: 28)
                        .background(tokens.fill1, in: Capsule())
                        .contentShape(Capsule())
                }
                .buttonStyle(.plain)
                .disabled(controller.mountBusy)
                .padding(.trailing, 6)
                .accessibilityLabel("移除 \(row.name)")
            }
        }
        .frame(minHeight: 44)
        .background(
            RoundedRectangle(cornerRadius: 10, style: .continuous)
                .fill(row.focused ? tokens.accentFill1 : Color.clear)
        )
    }

    private func addableRowView(_ row: SessionAddableEnvRow) -> some View {
        HStack(spacing: 10) {
            MochyHugeicon(row.kind == .world ? .server : .laptop, size: 14)
                .foregroundStyle(tokens.ink3)

            VStack(alignment: .leading, spacing: 2) {
                Text(row.name)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Text(row.subtitle)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button {
                tactile.branchSwitchTick()
                Task {
                    await controller.mountAddable(
                        row,
                        chat: chatSessionStore,
                        environments: environmentsStore,
                        branchId: branchId
                    )
                }
            } label: {
                HStack(spacing: 3) {
                    MochyHugeicon(.plus, size: 12)
                    Text("挂载")
                        .font(MochyFont.metaMedium)
                }
                .foregroundStyle(tokens.accentInk)
                .padding(.horizontal, 10)
                .frame(height: 28)
                .background(tokens.accentFill1, in: Capsule())
                .contentShape(Capsule())
            }
            .buttonStyle(.plain)
            .disabled(controller.mountBusy || !row.online)
            .opacity(row.online ? 1.0 : 0.35)
            .accessibilityLabel("挂载 \(row.name)")
        }
        .padding(.horizontal, 10)
        .padding(.vertical, 8)
        .frame(minHeight: 44)
    }
}
