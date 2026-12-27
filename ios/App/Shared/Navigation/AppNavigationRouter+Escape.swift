import Foundation
import MochyCore
import SwiftUI

extension AppNavigationRouter {
    struct EscapeHandlerEntry {
        let id: UUID
        let priority: Int
        let tab: AppDockTab?
        let registrationOrder: UInt64
        let handler: () -> Bool
    }

    var isOverlayMasterOpenOnActiveTab: Bool {
        prefersOverlayMaster && !isMasterCollapsed(for: effectiveActiveTab)
    }

    var isGlobalSearchSuppressed: Bool {
        let currentTab = effectiveActiveTab
        return modalInputOwners.values.contains { scope in
            switch scope {
            case .global: true
            case .tab(let tab): tab == currentTab
            }
        }
    }

    func setModalInputActive(_ active: Bool, id: UUID, tab: AppDockTab? = nil) {
        if active {
            modalInputOwners[id] = tab.map(ModalInputScope.tab) ?? .global
        } else {
            modalInputOwners.removeValue(forKey: id)
        }
    }

    // MARK: - Single Ordered Escape Responder Registry

    /// Registers an Escape key responder at the given priority band (higher executes first).
    /// Entries with a non-nil `tab` execute only when `tab == effectiveActiveTab`.
    /// Re-registering an existing `id` replaces its priority, tab scope, and closure in place.
    func registerEscapeHandler(
        id: UUID,
        priority: Int,
        tab: AppDockTab? = nil,
        handler: @escaping () -> Bool
    ) {
        escapeHandlers.removeAll(where: { $0.id == id })
        escapeRegistrationSeq &+= 1
        escapeHandlers.append(
            EscapeHandlerEntry(
                id: id,
                priority: priority,
                tab: tab,
                registrationOrder: escapeRegistrationSeq,
                handler: handler
            )
        )
        escapeHandlers.sort { lhs, rhs in
            if lhs.priority != rhs.priority {
                return lhs.priority > rhs.priority
            }
            return lhs.registrationOrder > rhs.registrationOrder
        }
    }

    func unregisterEscapeHandler(id: UUID) {
        escapeHandlers.removeAll(where: { $0.id == id })
    }

    /// Dispatches a single Escape press to the highest-priority eligible handler that consumes it.
    /// While the `<700pt` overlay master covers the detail pane on the active tab, allow global
    /// handlers (`tab == nil`), topmost modals/menus (`priority >= .modalDialog`), and overlay
    /// master handlers (`overlayMaster` / `overlayMasterSearch`), while suppressing covered
    /// detail-pane layers until the overlay master collapses.
    @discardableResult
    func dispatchEscape() -> Bool {
        let currentTab = effectiveActiveTab
        let overlayMasterOpen = isOverlayMasterOpenOnActiveTab
        let snapshot = escapeHandlers
        for entry in snapshot {
            if let tab = entry.tab, tab != currentTab {
                continue
            }
            if overlayMasterOpen {
                let isAllowedAboveOverlayMaster = entry.tab == nil
                    || entry.priority >= EscapeHandlerPriority.modalDialog
                    || entry.priority == EscapeHandlerPriority.overlayMaster
                    || entry.priority == EscapeHandlerPriority.overlayMasterSearch
                if !isAllowedAboveOverlayMaster {
                    continue
                }
            }
            if entry.handler() {
                return true
            }
        }
        return false
    }

    // MARK: - Settings Unsaved Discard & Create Completion

    var isShowingSettingsDiscardPrompt: Bool {
        pendingSettingsDiscard != nil
    }

    /// Prompts to discard ONLY a single Settings draft slot without disturbing sibling slots.
    func requestDiscardSettingsSlot(
        _ key: SettingsDraftKey,
        onDiscarded: @escaping () -> Void
    ) {
        pendingSettingsDiscard = .slot(key, onDiscarded)
    }

    /// Prompts to discard ONLY `route`'s draft without disturbing parent Settings drafts.
    func requestDiscardSettingsRoute(
        _ route: SettingsRoute,
        onDiscarded: @escaping () -> Void
    ) {
        requestDiscardSettingsSlot(.route(route), onDiscarded: onDiscarded)
    }

    /// Prompts to discard ONLY a single channel binding sheet draft without disturbing parent drafts.
    func requestDiscardSettingsBinding(
        _ key: SettingsChannelBindingKey,
        onDiscarded: @escaping () -> Void
    ) {
        requestDiscardSettingsSlot(.channelBinding(key), onDiscarded: onDiscarded)
    }

    func confirmDiscardSettingsDrafts() {
        guard let pending = pendingSettingsDiscard else { return }
        pendingSettingsDiscard = nil
        switch pending {
        case .slot(let key, let next):
            settingsDrafts.clearDraft(for: key)
            next()
        case .all(let next):
            settingsDrafts.clearAll()
            settingsPath = []
            next()
        }
    }

    func cancelDiscardSettingsDrafts() {
        pendingSettingsDiscard = nil
    }

    /// Completes an in-flight Settings create flow safely through the router even if the originating
    /// view was recreated during a resize, clearing the draft only when its revision is unchanged.
    @discardableResult
    func completeSettingsCreate(
        from route: SettingsRoute,
        expectedRevision: Int,
        submitToken: UUID,
        popIfStillAtTop: Bool = true
    ) -> Bool {
        settingsDrafts.endSubmitting(submitToken, for: route)
        let cleared = settingsDrafts.clearDraftIfUnchanged(for: route, expectedRevision: expectedRevision)
        guard popIfStillAtTop, cleared, settingsPath.last == route else {
            return cleared
        }
        if case .channelNew = route,
           settingsPath.count >= 2,
           settingsPath[settingsPath.count - 2] == .channelPresets {
            settingsPath.removeLast(2)
        } else {
            settingsPath.removeLast()
        }
        return cleared
    }

    // MARK: - Per-Tab Regular Master Sidebar Helpers

    func isMasterCollapsed(for tab: AppDockTab) -> Bool {
        collapsedMasterTabs.contains(tab)
    }

    func setMasterCollapsed(_ collapsed: Bool, for tab: AppDockTab) {
        if collapsed {
            collapsedMasterTabs.insert(tab)
        } else {
            collapsedMasterTabs.remove(tab)
        }
    }

    func toggleRegularMaster(for tab: AppDockTab? = nil, reduceMotion: Bool) {
        let target = tab ?? effectiveActiveTab
        let nextCollapsed = !collapsedMasterTabs.contains(target)
        if reduceMotion {
            setMasterCollapsed(nextCollapsed, for: target)
        } else {
            withAnimation(MochyMotion.layout) {
                setMasterCollapsed(nextCollapsed, for: target)
            }
        }
    }

    func collapseRegularMaster(for tab: AppDockTab? = nil, reduceMotion: Bool) {
        let target = tab ?? effectiveActiveTab
        guard !collapsedMasterTabs.contains(target) else { return }
        if reduceMotion {
            setMasterCollapsed(true, for: target)
        } else {
            withAnimation(MochyMotion.layout) {
                setMasterCollapsed(true, for: target)
            }
        }
    }

    func expandRegularMaster(for tab: AppDockTab? = nil, reduceMotion: Bool) {
        let target = tab ?? effectiveActiveTab
        guard collapsedMasterTabs.contains(target) else { return }
        if reduceMotion {
            setMasterCollapsed(false, for: target)
        } else {
            withAnimation(MochyMotion.layout) {
                setMasterCollapsed(false, for: target)
            }
        }
    }
}
