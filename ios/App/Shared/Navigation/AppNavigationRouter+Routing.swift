import Foundation
import MochyCore
import SwiftUI

/// Cross-shell layout synchronization, deep-link routing, Settings destination routing,
/// and preview-destination navigation on `AppNavigationRouter`.
extension AppNavigationRouter {
    /// Keeps chat, settings, and file-space navigation stacks coherent across compact/regular transitions.
    func syncLayoutMode(isRegularShell: Bool, lastOpenedBranchId: String?) {
        let previousIsRegular = lastSyncedIsRegularShell
        lastSyncedIsRegularShell = isRegularShell

        if isRegularShell {
            if chatPath.isEmpty {
                let candidate = [lastOpenedBranchId, chatSessionStore.activeBranchId]
                    .compactMap { $0?.trimmingCharacters(in: .whitespacesAndNewlines) }
                    .first { !$0.isEmpty }
                isExplicitNewDraft = false
                setSilentChatPath(candidate.map { [.branch($0)] } ?? [.newDraft])
            }
            if case .section(let section) = settingsPath.first {
                selectedSettingsSection = section
                settingsPath.removeFirst()
            }
            if case .directory(let path) = cloudSpacePath.last {
                let norm = CloudSpacePathRules.normalize(path)
                lastCloudDirectory = norm
                if CloudSpacePathRules.normalize(cloudSpaceStore.currentPath) != norm {
                    cloudSpaceStore.activatePath(norm)
                }
            }
            return
        }

        if chatPath == [.newDraft],
           !isExplicitNewDraft,
           chatSessionStore.draftText.isEmpty,
           chatSessionStore.pendingUploads(forBranchId: nil).isEmpty,
           chatSessionStore.pendingFileUploads(forBranchId: nil).isEmpty,
           chatSessionStore.activeBranchId == nil {
            setSilentChatPath([])
        }

        if !settingsPath.isEmpty {
            if case .section = settingsPath.first {
                // Already rooted with a section push route.
            } else {
                settingsPath.insert(.section(selectedSettingsSection), at: 0)
            }
        } else if hasExplicitSettingsSelection {
            settingsPath = [.section(selectedSettingsSection)]
        }

        if previousIsRegular == true {
            let norm = CloudSpacePathRules.normalize(cloudSpaceStore.currentPath)
            lastCloudDirectory = norm
            cloudSpacePath = Self.cloudSpaceRouteStack(for: norm)
        }
    }

    /// Returns true when `section` is enabled by server capabilities and current user permissions.
    func isSettingsSectionVisible(_ section: SettingsSection) -> Bool {
        switch section {
        case .usage:
            return sessionStore.isCurrentUserAdmin
        case .search:
            return capabilitiesStore.webSearch
        case .devices:
            return capabilitiesStore.machinesEnabled
        case .account, .features, .display, .channels, .models, .agents:
            return true
        }
    }

    /// Navigates to the `设置` tab and optionally records a target settings section.
    /// Rejects unauthorized or unavailable sections before mutating selection state.
    func openSettings(section: SettingsSection? = nil) {
        if let section, !isSettingsSectionVisible(section) {
            return
        }
        let apply = { [weak self] in
            guard let self else { return }
            if let section, !self.isSettingsSectionVisible(section) {
                return
            }
            self.pendingDeepLinkBranchId = nil
            self.hasAcceptedExplicitNavigation = true
            self.activeTab = .settings
            if let section {
                self.selectedSettingsSection = section
                self.pendingSettingsSection = section
            }
        }
        if section != nil {
            performLeavingSettingsIfNeeded(apply)
        } else {
            apply()
        }
    }

    static func cloudSpaceRouteStack(for rawPath: String) -> [CloudSpaceRoute] {
        let segments = CloudSpacePathRules.split(rawPath)
        var routes: [CloudSpaceRoute] = [.directory("")]
        routes.append(contentsOf: segments.indices.map { idx in
            .directory(segments[0...idx].joined(separator: "/"))
        })
        return routes
    }

    func openPreviewDestination(_ target: PreviewDestinationTarget) {
        switch target {
        case .cloudSpace(let path):
            guard capabilitiesStore.showCloudSpace else { return }
            performLeavingSettingsIfNeeded { [weak self] in
                guard let self else { return }
                self.pendingDeepLinkBranchId = nil
                self.hasAcceptedExplicitNavigation = true
                let norm = CloudSpacePathRules.normalize(path)
                self.lastCloudDirectory = norm
                self.cloudSpaceStore.navigateTo(norm)
                self.cloudSpacePath = Self.cloudSpaceRouteStack(for: norm)
                self.activeTab = .cloudSpace
            }
        case .environment:
            guard capabilitiesStore.showEnvironments else { return }
            performLeavingSettingsIfNeeded { [weak self] in
                guard let self else { return }
                self.pendingDeepLinkBranchId = nil
                self.hasAcceptedExplicitNavigation = true
                self.activeTab = .environments
            }
        }
    }

    func enforceCapabilities(_ capabilities: CapabilitiesStore) {
        if activeTab == .cloudSpace && !capabilities.showCloudSpace {
            activeTab = .chat
        } else if activeTab == .environments && !capabilities.showEnvironments {
            activeTab = .chat
        }
    }

    /// Handles `mochy://` deep links across all 4 tabs and cross-tab actions.
    func handleDeepLink(_ url: URL) {
        guard url.scheme?.lowercased() == "mochy" else { return }
        let host = url.host?.lowercased() ?? ""
        let pathComponent = url.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        let queryItems = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems ?? []

        switch host {
        case "branch":
            if !pathComponent.isEmpty { openConversation(pathComponent) }
        case "chat":
            if pathComponent == "new" {
                performLeavingSettingsIfNeeded { [weak self] in self?.openNewDraft() }
            } else if !pathComponent.isEmpty {
                openConversation(pathComponent)
            } else {
                performLeavingSettingsIfNeeded { [weak self] in self?.selectDestinationTab(.chat) }
            }
        case "quote":
            if let text = queryItems.first(where: { $0.name == "text" })?.value {
                let branch = queryItems.first(where: { $0.name == "branch" })?.value
                quoteToComposer(text, targetBranchId: branch)
            }
        case "share":
            let itemID = queryItems.first(where: { $0.name == "id" })?.value
            performLeavingSettingsIfNeeded { [weak self] in
                guard let self else { return }
                self.selectDestinationTab(.chat)
                self.onConsumeInboundShare?(itemID)
            }
        case "files", "cloud-space":
            guard capabilitiesStore.showCloudSpace else { return }
            let dir = queryItems.first(where: { $0.name == "path" })?.value
            performLeavingSettingsIfNeeded { [weak self] in
                guard let self else { return }
                self.selectDestinationTab(.cloudSpace)
                if let dir {
                    self.closeFileSpacePreview()
                    let norm = CloudSpacePathRules.normalize(dir)
                    self.lastCloudDirectory = norm
                    self.cloudSpaceStore.navigateTo(norm)
                    self.cloudSpacePath = Self.cloudSpaceRouteStack(for: norm)
                }
            }
        case "environments", "devices":
            guard capabilitiesStore.showEnvironments else { return }
            performLeavingSettingsIfNeeded { [weak self] in self?.selectDestinationTab(.environments) }
        case "settings":
            openSettings(section: SettingsSection.from(sectionName: pathComponent))
        default:
            break
        }
    }
}
