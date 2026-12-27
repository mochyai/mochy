import MochyCore
import SwiftUI

/// Root Settings destination (`SettingsList` Web parity) over `MochyWindowCanvas()`.
/// Presents a single-column `NavigationStack` on compact widths and a Web-parity two-column
/// master-detail split on regular widths while preserving section and sub-route state across transitions.
struct SettingsView: View {
    let initialSection: SettingsSection?

    @Environment(AppSessionStore.self) private var sessionStore
    @Environment(CapabilitiesStore.self) private var capabilitiesStore
    @Environment(SettingsAdminStore.self) private var settingsAdminStore
    @Environment(AppDeviceController.self) private var deviceController
    @Environment(TactileEngine.self) private var tactile
    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var didApplyInitialSection = false

    init(initialSection: SettingsSection? = nil) {
        self.initialSection = initialSection
    }

    private var isAdmin: Bool {
        sessionStore.state.user?.isAdmin == true
    }

    private var visibleSections: [SettingsSection] {
        var sections: [SettingsSection] = [
            .account,
            .features,
            .display,
            .channels,
            .models,
            .agents,
        ]
        if capabilitiesStore.webSearch {
            sections.append(.search)
        }
        if capabilitiesStore.machinesEnabled {
            sections.append(.devices)
        }
        if isAdmin {
            sections.append(.usage)
        }
        return sections
    }

    private var pathBinding: Binding<[SettingsRoute]> {
        Binding(
            get: { router.settingsPath },
            set: { router.settingsPath = $0 }
        )
    }

    private var selectedSection: SettingsSection {
        let candidate = router.selectedSettingsSection
        return visibleSections.contains(candidate) ? candidate : .account
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas()
                .ignoresSafeArea()

            if adaptiveMetrics.isRegularShell {
                regularSplitView
            } else {
                compactNavigationView
            }
        }
        .onAppear {
            applyInitialSectionIfNeeded()
            consumePendingRouterSection()
        }
        .onChange(of: router.pendingSettingsSection) { _, _ in
            consumePendingRouterSection()
        }
        .onChange(of: router.activeTab) { _, newTab in
            if newTab == .settings {
                consumePendingRouterSection()
            }
        }
        .task {
            await deviceController.refreshNotificationStatus()
            if settingsAdminStore.officialChannels.isEmpty {
                await settingsAdminStore.loadChannelsBundle()
            }
        }
    }

    // MARK: - Compact & Regular Layouts

    private var compactNavigationView: some View {
        NavigationStack(path: pathBinding) {
            ZStack {
                MochyWindowCanvas()
                    .ignoresSafeArea()

                VStack(spacing: 0) {
                    MochyPageHeader("设置")
                    sectionListScroll(isSplitMaster: false)
                }
            }
            .toolbar(.hidden, for: .navigationBar)
            .navigationDestination(for: SettingsRoute.self) { route in
                SettingsDestinationView(route: route, path: pathBinding)
            }
        }
    }

    private var regularSplitView: some View {
        RegularMasterDetailContainer(
            isMasterCollapsed: router.isMasterCollapsed(for: .settings),
            overlayDismissLabel: "收起设置目录",
            onCollapseMaster: {
                router.collapseRegularMaster(for: .settings, reduceMotion: reduceMotion)
            }
        ) { _ in
            sectionListScroll(isSplitMaster: true)
                .padding(.top, 4)
        } detail: { showMasterToggle in
            NavigationStack(path: pathBinding) {
                SettingsDestinationView(
                    route: .section(selectedSection),
                    path: pathBinding
                )
                .environment(\.mochySettingsHideBackButton, true)
                .toolbar(.hidden, for: .navigationBar)
                .navigationDestination(for: SettingsRoute.self) { route in
                    SettingsDestinationView(route: route, path: pathBinding)
                        .environment(\.mochySettingsHideBackButton, false)
                }
            }
            .environment(\.mochySettingsShowMasterToggle, showMasterToggle)
        }
    }

    private func sectionListScroll(isSplitMaster: Bool) -> some View {
        SettingsSectionListView(
            visibleSections: visibleSections,
            selectedSection: selectedSection,
            isSplitMaster: isSplitMaster,
            onSelectSection: selectSection
        )
    }

    // MARK: - Section Selection & Deep Links

    private func selectSection(_ section: SettingsSection) {
        if adaptiveMetrics.isRegularShell,
           section == selectedSection,
           router.settingsPath.isEmpty {
            if adaptiveMetrics.prefersOverlayMasterWhenExpanded {
                router.collapseRegularMaster(for: .settings, reduceMotion: reduceMotion)
            }
            return
        }
        let perform = {
            if adaptiveMetrics.prefersOverlayMasterWhenExpanded {
                router.collapseRegularMaster(for: .settings, reduceMotion: reduceMotion)
            }
            tactile.branchSwitchTick()
            navigateToSection(section, appendOnCompact: true)
        }
        if adaptiveMetrics.isRegularShell {
            router.performLeavingSettingsIfNeeded(perform)
        } else {
            perform()
        }
    }

    private func applyInitialSectionIfNeeded() {
        guard !didApplyInitialSection, let initialSection else { return }
        didApplyInitialSection = true
        navigateToSection(initialSection, appendOnCompact: false)
    }

    private func consumePendingRouterSection() {
        guard router.activeTab == .settings, let target = router.pendingSettingsSection else { return }
        router.pendingSettingsSection = nil
        guard visibleSections.contains(target) else { return }
        navigateToSection(target, appendOnCompact: false)
    }

    private func navigateToSection(_ section: SettingsSection, appendOnCompact: Bool) {
        let nextPath: [SettingsRoute] = adaptiveMetrics.isRegularShell ? [] : [.section(section)]
        router.selectSettingsSection(section)
        if !adaptiveMetrics.isRegularShell && appendOnCompact {
            router.settingsPath.append(.section(section))
        } else {
            router.settingsPath = nextPath
        }
    }
}
