import MochyCore
import SwiftUI

/// Section 8 — 我的设备 (`SET-08`):
/// Paired machines with `DeviceOsTagView`, `StatusLampView`, set default computer,
/// inline rename, inline revoke confirmation, and `+ 配对新电脑` reusing `PairDeviceModalView`.
struct DevicesView: View {
    @Environment(EnvironmentsStore.self) private var envStore
    @Environment(TerminalSessionRegistry.self) private var terminalRegistry
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @State private var showPairingModal = false
    @State private var recentlyPairedName: String?
    @State private var renamingID: String?
    @State private var renameDraft = ""
    @State private var revokingID: String?
    @State private var busyID: String?
    @State private var actionError: String?

    private var hostMachine: MachineInfo? { envStore.hostMachine }
    private var pairedMachines: [MachineInfo] { envStore.pairedMachines }
    private var pairingSupported: Bool { envStore.pairingSupported }

    var body: some View {
        SettingsSubPageShell("我的设备") {
            headerTrailingActions
        } content: {
            bodyScroll
        }
        .sheet(isPresented: $showPairingModal) {
            PairDeviceModalView(
                initialToken: "",
                onClose: { showPairingModal = false },
                onPaired: { machine in
                    let name = machine.name.isEmpty ? machine.hostname : machine.name
                    withAnimation(MochyMotion.layout) {
                        recentlyPairedName = name
                    }
                    Task { await refreshAll() }
                }
            )
            .presentationDetents([.medium, .large])
            .presentationDragIndicator(.visible)
        }
        .task {
            await refreshAll()
        }
    }

    private var headerTrailingActions: some View {
        HStack(spacing: 8) {
            if pairingSupported {
                Button {
                    tactile.modeToggle()
                    recentlyPairedName = nil
                    showPairingModal = true
                } label: {
                    HStack(spacing: 4) {
                        MochyHugeicon(.plus, size: 14)
                        Text("配对新电脑")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
            }

            Button {
                tactile.modeToggle()
                Task { await refreshAll() }
            } label: {
                Group {
                    if envStore.isLoading {
                        ProgressView().controlSize(.small)
                    } else {
                        MochyHugeicon(.refreshCw, size: 15)
                            .foregroundStyle(tokens.ink2)
                    }
                }
                .frame(width: 36, height: 36)
                .contentShape(Circle())
            }
            .buttonStyle(.plain)
            .disabled(envStore.isLoading)
            .accessibilityLabel("刷新设备列表")
        }
    }

    private var bodyScroll: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) {
                Text(
                    pairingSupported
                        ? "配对后的电脑可在会话中挂载给 Agent 使用。"
                        : "本机可以在会话中挂载给 Agent 使用。这里只有本机能连接，不能配对其他电脑。"
                )
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .padding(.horizontal, 8)

                if let recentlyPairedName {
                    SettingsBannerView(text: "已添加 \(recentlyPairedName)", tone: .ok)
                }

                if let errorText = actionError ?? envStore.globalError, !errorText.isEmpty {
                    SettingsBannerView(text: errorText, tone: .danger)
                }

                if envStore.isLoading && hostMachine == nil && pairedMachines.isEmpty {
                    HStack { Spacer(); ProgressView().tint(tokens.ink3); Spacer() }
                        .padding(.vertical, 40)
                } else {
                    contentSections
                }
            }
            .frame(maxWidth: 672, alignment: .leading)
            .padding(.horizontal, 16)
            .padding(.top, 4)
            .padding(.bottom, 40)
            .frame(maxWidth: .infinity)
        }
        .refreshable {
            await refreshAll()
        }
    }

    @ViewBuilder
    private var contentSections: some View {
        if let host = hostMachine {
            MochySettingsGroup(title: "本机") {
                rowView(host, isHost: true)
            }
        }

        if pairedMachines.isEmpty {
            emptyPairedState
        } else {
            MochySettingsGroup(title: "已配对电脑") {
                ForEach(pairedMachines) { machine in
                    rowView(machine, isHost: false)
                }
            }
        }
    }

    private func rowView(_ machine: MachineInfo, isHost: Bool) -> some View {
        let displayName = machine.name.isEmpty ? machine.hostname : machine.name
        return DeviceMachineRowView(
            machine: machine,
            isHost: isHost,
            isDefault: !isHost && envStore.defaultMachineId == machine.id,
            isRenaming: renamingID == machine.id,
            isRevoking: revokingID == machine.id,
            isRowBusy: busyID == machine.id,
            renameDraft: $renameDraft,
            onSetDefault: { Task { await setDefault(machine.id) } },
            onStartRename: {
                revokingID = nil
                renameDraft = displayName
                renamingID = machine.id
                tactile.modeToggle()
            },
            onCommitRename: { Task { await commitRename(machine.id) } },
            onCancelRename: { renamingID = nil },
            onToggleRevoke: {
                renamingID = nil
                withAnimation(MochyMotion.layout) {
                    revokingID = revokingID == machine.id ? nil : machine.id
                }
                tactile.modeToggle()
            },
            onConfirmRevoke: { Task { await revoke(machine.id) } }
        )
    }

    private var emptyPairedState: some View {
        VStack(spacing: 0) {
            MochyHugeicon(.laptop, size: 32)
                .foregroundStyle(tokens.ink3)
                .padding(.bottom, 12)

            Text("还没有配对的设备")
                .font(MochyFont.bodyMedium)
                .foregroundStyle(tokens.ink2)

            Text("添加你的电脑后，可以在会话中挂载给 Agent 使用。")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
                .multilineTextAlignment(.center)
                .padding(.top, 4)

            if pairingSupported {
                Button {
                    tactile.modeToggle()
                    showPairingModal = true
                } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.plus, size: 14)
                        Text("配对新电脑")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .md))
                .padding(.top, 16)
            }
        }
        .frame(maxWidth: .infinity)
        .padding(.vertical, 36)
        .padding(.horizontal, 16)
    }

    private func refreshAll() async {
        actionError = nil
        await envStore.loadMachinesAndDefault()
    }

    private func setDefault(_ id: String) async {
        actionError = nil
        busyID = id
        defer { busyID = nil }
        do {
            try await envStore.setDefaultMachine(machineId: id)
            tactile.branchSwitchTick()
        } catch {
            actionError = error.localizedDescription
        }
    }

    private func commitRename(_ id: String) async {
        let trimmed = renameDraft.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        actionError = nil
        busyID = id
        defer { busyID = nil }
        do {
            try await envStore.renameMachine(id: id, name: trimmed)
            renamingID = nil
            tactile.runEnded(succeeded: true)
        } catch {
            actionError = error.localizedDescription
        }
    }

    private func revoke(_ id: String) async {
        actionError = nil
        busyID = id
        defer { busyID = nil }
        let matchedContainerId = envStore.containers
            .first(where: { $0.id == id || $0.worldId == id })?
            .id
        do {
            try await envStore.revokeMachine(id: id)
            terminalRegistry.disconnectIfMatching(containerId: id)
            terminalRegistry.clearCommandDraft(for: id)
            if let matchedContainerId, matchedContainerId != id {
                terminalRegistry.disconnectIfMatching(containerId: matchedContainerId)
                terminalRegistry.clearCommandDraft(for: matchedContainerId)
            }
            withAnimation(MochyMotion.layout) { revokingID = nil }
            tactile.swipeThresholdSnap()
        } catch {
            actionError = error.localizedDescription
        }
    }
}
