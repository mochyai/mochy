import MochyCore
import SwiftUI

/// Master list for Environments matching `web/src/components/environments/EnvironmentsMasterList.vue`
/// and `EnvironmentMasterRow.vue`. Renders over `MochyWindowCanvas()` with zero `.insetGrouped` lists.
struct EnvironmentsMasterListView: View {
    let activeId: String
    let nowMs: Double
    let isCompact: Bool
    var actionError: String? = nil
    let onSelect: (String) -> Void
    let onOpenPairModal: () -> Void
    var onContextAction: (EnvironmentMasterContextAction) -> Void = { _ in }

    @Environment(EnvironmentsStore.self) private var store
    @Environment(CapabilitiesStore.self) private var capabilities
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.mochyRegularBottomSafeInset) private var regularBottomSafeInset
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var tempExpanded = false

    private var canPair: Bool {
        store.pairingSupported && capabilities.machinesEnabled
    }

    private var sandboxesEnabled: Bool {
        !capabilities.sandboxes.isEmpty
    }

    private var computers: [(machine: MachineInfo, isHost: Bool)] {
        var list: [(MachineInfo, Bool)] = []
        if let host = store.hostMachine {
            list.append((host, true))
        }
        for machine in store.pairedMachines {
            if let host = store.hostMachine, machine.id == host.id { continue }
            list.append((machine, false))
        }
        return list
    }

    private var workspaces: [ContainerDetail] { store.persistentWorkspaces }
    private var ephemerals: [ContainerDetail] { store.ephemeralSandboxes }
    private var showVirtualSection: Bool { sandboxesEnabled || !workspaces.isEmpty }

    private var effectiveSelectedId: String {
        if !activeId.isEmpty { return activeId }
        return EnvironmentDisplay.resolveDefaultEnvSelection(
            host: store.hostMachine,
            machines: store.pairedMachines,
            workspaces: workspaces,
            ephemerals: ephemerals,
            sandboxesEnabled: sandboxesEnabled
        ) ?? ""
    }

    var body: some View {
        VStack(spacing: 0) {
            if !adaptiveMetrics.isRegularShell {
                MochyPageHeader("环境") { refreshButton }
            }

            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    if let error = actionError ?? store.globalError, !error.isEmpty {
                        errorBanner(error)
                    }

                    if store.isLoading && workspaces.isEmpty && computers.isEmpty && ephemerals.isEmpty {
                        if adaptiveMetrics.isRegularShell {
                            HStack { Spacer(); refreshButton }.padding(.horizontal, 4)
                        }
                        ProgressView().tint(tokens.ink3).frame(maxWidth: .infinity).padding(.vertical, 40)
                    } else {
                        masterSections
                    }
                }
                .frame(maxWidth: 672, alignment: .leading)
                .padding(.horizontal, 8)
                .padding(.top, adaptiveMetrics.isRegularShell ? 6 : 4)
                .padding(.bottom, (computers.isEmpty && canPair) ? 16 : 88)
                .frame(maxWidth: .infinity)
            }
            .refreshable {
                await store.loadAll()
            }
            .safeAreaPadding(.bottom, (computers.isEmpty && canPair) ? 0 : regularBottomSafeInset)

            if computers.isEmpty && canPair {
                bottomAddDeviceFooter
                    .padding(.bottom, regularBottomSafeInset)
            }
        }
        .onChange(of: activeId) { _, newId in
            autoExpandEphemeralsIfNeeded(for: newId)
        }
        .onChange(of: ephemerals.count) { _, _ in
            autoExpandEphemeralsIfNeeded(for: activeId)
        }
        .onAppear {
            autoExpandEphemeralsIfNeeded(for: activeId)
        }
    }

    private var refreshButton: some View {
        Button { tactile.modeToggle(); Task { await store.loadAll() } } label: {
            Group {
                if store.isLoading { ProgressView().controlSize(.small) }
                else { MochyHugeicon(.refreshCw, size: 15).foregroundStyle(tokens.ink2) }
            }
            .frame(width: 28, height: 28)
        }
        .buttonStyle(.plain)
        .frame(width: 44, height: 44)
        .contentShape(Circle())
        .disabled(store.isLoading)
        .accessibilityLabel("刷新环境列表")
    }

    @ViewBuilder
    private var masterSections: some View {
        let regularTopRefresh = adaptiveMetrics.isRegularShell
        if regularTopRefresh && computers.isEmpty && !showVirtualSection {
            HStack { Spacer(); refreshButton }.padding(.horizontal, 4)
        }

        // Section 1: 我的电脑 (hidden when 0 computers)
        if !computers.isEmpty {
            VStack(alignment: .leading, spacing: 2) {
                sectionHeader("我的电脑", showRefresh: regularTopRefresh)

                ForEach(computers, id: \.machine.id) { item in
                    let chip: String? = item.isHost
                        ? "本机"
                        : (store.defaultMachineId == item.machine.id ? "默认" : nil)
                    EnvironmentMasterRowView(
                        icon: .laptop,
                        iconSize: 18,
                        name: item.machine.name.isEmpty ? item.machine.hostname : item.machine.name,
                        chip: chip,
                        lampKind: item.machine.online ? .ok : .idle,
                        isSelected: !isCompact && effectiveSelectedId == item.machine.id,
                        onSelect: {
                            tactile.branchSwitchTick()
                            onSelect(item.machine.id)
                        },
                        sublineContent: {
                            DeviceOsTagView(os: item.machine.os, arch: item.machine.arch)
                        },
                        contextMenuContent: {
                            EnvironmentMasterContextMenus.computer(
                                machine: item.machine,
                                isHost: item.isHost,
                                isDefault: store.defaultMachineId == item.machine.id,
                                onAction: onContextAction
                            )
                        }
                    )
                }

                if canPair {
                    addDeviceButton
                        .padding(.top, 4)
                }
            }
        }

        // Section 2: 虚拟环境 (shown when sandboxes enabled or workspaces exist)
        if showVirtualSection {
            VStack(alignment: .leading, spacing: 2) {
                sectionHeader("虚拟环境", showRefresh: regularTopRefresh && computers.isEmpty)

                if workspaces.isEmpty {
                    virtualEmptyInviteCard
                } else {
                    ForEach(workspaces) { env in
                        let status = EnvironmentDisplay.environmentStatus(env, nowMs: nowMs)
                        let chip: String? = (workspaces.count > 1 && env.isDefault == true) ? "默认" : nil
                        EnvironmentMasterRowView(
                            icon: .server,
                            iconSize: 18,
                            name: env.displayName,
                            chip: chip,
                            lampKind: status.lamp,
                            isSelected: !isCompact && effectiveSelectedId == env.targetId,
                            onSelect: {
                                tactile.branchSwitchTick()
                                onSelect(env.targetId)
                            },
                            sublineContent: {
                                Text(status.text)
                                    .font(MochyFont.caption)
                                    .foregroundStyle(tokens.ink3)
                                    .lineLimit(1)
                            },
                            contextMenuContent: {
                                EnvironmentMasterContextMenus.workspace(
                                    env: env,
                                    busy: store.busyOps[env.targetId] != nil,
                                    onAction: onContextAction
                                )
                            }
                        )
                    }
                }
            }
        }

        // Section 3: ▸ 临时环境 (N) (hidden when 0, collapsed by default)
        if !ephemerals.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                EnvironmentTaperedHairline(color: tokens.line, horizontalInset: 8)
                    .padding(.bottom, 8)

                Button {
                    tactile.branchSwitchTick()
                    if reduceMotion {
                        tempExpanded.toggle()
                    } else {
                        withAnimation(MochyMotion.layout) {
                            tempExpanded.toggle()
                        }
                    }
                } label: {
                    HStack(spacing: 6) {
                        MochyHugeicon(.chevronRight, size: 14)
                            .foregroundStyle(tokens.ink3)
                            .rotationEffect(.degrees(tempExpanded ? 90 : 0))
                        Text("临时环境 (\(ephemerals.count))")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink3)
                        Spacer(minLength: 0)
                    }
                    .padding(.horizontal, 10)
                    .frame(minHeight: 44)
                    .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(MochyFlatRowButtonStyle(isSelected: false, cornerRadius: 6))

                if tempExpanded {
                    VStack(alignment: .leading, spacing: 2) {
                        ForEach(ephemerals) { tmp in
                            let status = EnvironmentDisplay.environmentStatus(tmp, nowMs: nowMs)
                            EnvironmentMasterRowView(
                                icon: .server,
                                iconSize: 17,
                                name: tmp.displayName,
                                chip: nil,
                                lampKind: status.lamp,
                                isSelected: !isCompact && effectiveSelectedId == tmp.targetId,
                                onSelect: {
                                    tactile.branchSwitchTick()
                                    onSelect(tmp.targetId)
                                },
                                sublineContent: {
                                    Text(status.text)
                                        .font(MochyFont.caption)
                                        .foregroundStyle(tokens.ink3)
                                        .lineLimit(1)
                                },
                                contextMenuContent: {
                                    EnvironmentMasterContextMenus.ephemeral(
                                        env: tmp,
                                        busy: store.busyOps[tmp.targetId] != nil,
                                        onAction: onContextAction
                                    )
                                }
                            )
                        }
                    }
                    .transition(.opacity)
                }
            }
        }

        if computers.isEmpty && !showVirtualSection && ephemerals.isEmpty {
            VStack(spacing: 10) {
                MochyHugeicon(.server, size: 28)
                    .foregroundStyle(tokens.ink3)
                Text("暂无可用环境")
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink2)
            }
            .frame(maxWidth: .infinity)
            .padding(.vertical, 44)
        }
    }

    private func sectionHeader(_ title: String, showRefresh: Bool = false) -> some View {
        HStack {
            Text(title)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
            Spacer(minLength: 8)
            if showRefresh {
                refreshButton.padding(.vertical, -10).padding(.trailing, -6)
            }
        }
        .padding(.horizontal, 10)
        .padding(.bottom, 4)
    }

    private var virtualEmptyInviteCard: some View {
        let selected = !isCompact && effectiveSelectedId == EnvironmentConstants.virtualEmptyId
        let shape = RoundedRectangle(cornerRadius: 6, style: .continuous)
        return Button {
            tactile.branchSwitchTick()
            onSelect(EnvironmentConstants.virtualEmptyId)
        } label: {
            HStack(spacing: 10) {
                MochyHugeicon(.plus, size: 16)
                    .foregroundStyle(tokens.accentInk)
                    .frame(width: 20, height: 20)
                Text("新建工作区")
                    .font(MochyFont.bodyMedium)
                    .foregroundStyle(tokens.ink)
                    .lineLimit(1)
                Spacer(minLength: 0)
            }
            .padding(10)
            .frame(minHeight: 44, alignment: .leading)
            .background(shape.fill(selected ? tokens.fill2 : .clear))
            .overlay {
                if selected {
                    shape.strokeBorder(tokens.lineStrong, lineWidth: 1)
                } else {
                    shape.strokeBorder(
                        tokens.lineStrong,
                        style: StrokeStyle(lineWidth: 1, dash: [4, 3])
                    )
                }
            }
            .mochyElevationIf(selected, .elev0)
            .contentShape(shape)
        }
        .buttonStyle(.plain)
    }

    private var addDeviceButton: some View {
        Button {
            tactile.modeToggle()
            onOpenPairModal()
        } label: {
            HStack(spacing: 8) {
                MochyHugeicon(.plus, size: 15)
                Text("添加设备")
                    .font(MochyFont.captionMedium)
                Spacer(minLength: 0)
            }
            .foregroundStyle(tokens.accentInk)
            .padding(.horizontal, 10)
            .frame(minHeight: 44, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(isSelected: false, cornerRadius: 6))
    }

    private var bottomAddDeviceFooter: some View {
        VStack(spacing: 0) {
            Rectangle()
                .fill(tokens.line)
                .frame(height: 1)
            addDeviceButton
                .padding(.horizontal, 8)
                .padding(.top, 8)
                .padding(.bottom, 12)
        }
    }

    private func errorBanner(_ message: String) -> some View {
        Text(message)
            .font(MochyFont.caption)
            .foregroundStyle(tokens.dangerInk)
            .padding(.horizontal, 12)
            .padding(.vertical, 8)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(tokens.dangerSoft)
            )
            .padding(.horizontal, 8)
    }

    private func autoExpandEphemeralsIfNeeded(for id: String) {
        guard !id.isEmpty else { return }
        if ephemerals.contains(where: { EnvironmentDisplay.isEnvMatch($0, id: id) }) {
            tempExpanded = true
        }
    }
}
