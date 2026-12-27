import Foundation
import Observation

/// Unified slot-keyed Settings editor draft, revision, discard, and submission-state store.
///
/// Survives Compact<->Regular shell transitions and nested pushes (such as entering Manage Models
/// from a dirty Channel editor), and supports optimistic revision-checked cleanup and in-place
/// `baseVersion` advancement so concurrent edits made during in-flight saves or toggles are never lost.
@Observable
@MainActor
public final class SettingsEditorDraftStore {
    public private(set) var slots: [SettingsDraftKey: SettingsDraftSlot] = [:]
    public private(set) var discardRevision: Int = 0

    public init() {}

    public var hasAnyDirtyDraft: Bool {
        slots.values.contains(where: \.isDirty)
    }

    // MARK: - Unified Slot Accessors

    public func slot(for key: SettingsDraftKey) -> SettingsDraftSlot {
        slots[key] ?? SettingsDraftSlot()
    }

    public func draft(for key: SettingsDraftKey) -> SettingsEditorDraft? {
        slots[key]?.draft
    }

    public func isDirty(for key: SettingsDraftKey) -> Bool {
        slots[key]?.isDirty ?? false
    }

    public func revision(for key: SettingsDraftKey) -> Int {
        slots[key]?.revision ?? 0
    }

    public func discardRevision(for key: SettingsDraftKey) -> Int {
        slots[key]?.discardRevision ?? 0
    }

    public func isSubmitting(for key: SettingsDraftKey) -> Bool {
        slots[key]?.isSubmitting ?? false
    }

    @discardableResult
    public func beginSubmitting(for key: SettingsDraftKey) -> UUID {
        let token = UUID()
        var current = slots[key] ?? SettingsDraftSlot()
        current.submittingToken = token; current.bindingMutationCompleted = false
        slots[key] = current
        return token
    }

    public func endSubmitting(_ token: UUID, for key: SettingsDraftKey) {
        guard var current = slots[key], current.submittingToken == token else { return }
        current.submittingToken = nil
        slots[key] = current
    }

    @discardableResult
    public func setDraft(
        _ draft: SettingsEditorDraft,
        for key: SettingsDraftKey,
        isDirty: Bool
    ) -> Int {
        var current = slots[key] ?? SettingsDraftSlot()
        current.draft = draft
        current.isDirty = isDirty
        current.revision &+= 1
        slots[key] = current
        return current.revision
    }

    public func setDirty(_ isDirty: Bool, for key: SettingsDraftKey) {
        var current = slots[key] ?? SettingsDraftSlot()
        guard current.isDirty != isDirty else { return }
        current.isDirty = isDirty
        slots[key] = current
    }

    /// Clears the draft for `key` only when no newer edits have incremented its revision.
    @discardableResult
    public func clearDraftIfUnchanged(for key: SettingsDraftKey, expectedRevision: Int) -> Bool {
        guard revision(for: key) == expectedRevision else { return false }
        var current = slots[key] ?? SettingsDraftSlot()
        current.draft = nil; current.isDirty = false
        current.submittingToken = nil; current.bindingMutationCompleted = false
        current.revision &+= 1
        slots[key] = current
        return true
    }

    /// Explicitly discards or resets a single slot's draft and bumps its discard revision.
    public func clearDraft(for key: SettingsDraftKey) {
        var current = slots[key] ?? SettingsDraftSlot()
        current.draft = nil; current.isDirty = false
        current.submittingToken = nil; current.bindingMutationCompleted = false
        current.revision &+= 1; current.discardRevision &+= 1
        slots[key] = current
        discardRevision &+= 1
    }

    // MARK: - Route Convenience Accessors

    public func isDirty(for route: SettingsRoute) -> Bool { isDirty(for: .route(route)) }
    public func revision(for route: SettingsRoute) -> Int { revision(for: .route(route)) }
    public func discardRevision(for route: SettingsRoute) -> Int { discardRevision(for: .route(route)) }
    public func isSubmitting(for route: SettingsRoute) -> Bool { isSubmitting(for: .route(route)) }
    @discardableResult public func beginSubmitting(for route: SettingsRoute) -> UUID { beginSubmitting(for: .route(route)) }
    public func endSubmitting(_ token: UUID, for route: SettingsRoute) { endSubmitting(token, for: .route(route)) }
    public func draft(for route: SettingsRoute) -> SettingsEditorDraft? { draft(for: .route(route)) }

    public func channelNewDraft(for route: SettingsRoute) -> SettingsChannelNewDraft? {
        if case .channelNew(let draft) = draft(for: .route(route)) { return draft }
        return nil
    }
    public func channelEditDraft(for route: SettingsRoute) -> SettingsChannelEditDraft? {
        if case .channelDetail(let draft) = draft(for: .route(route)) { return draft }
        return nil
    }
    public func modelEditDraft(for route: SettingsRoute) -> SettingsModelEditDraft? {
        if case .model(let draft) = draft(for: .route(route)) { return draft }
        return nil
    }
    public func agentEditDraft(for route: SettingsRoute) -> SettingsAgentEditDraft? {
        if case .agent(let draft) = draft(for: .route(route)) { return draft }
        return nil
    }

    @discardableResult
    public func setDraft(_ draft: SettingsEditorDraft, for route: SettingsRoute, isDirty: Bool) -> Int {
        setDraft(draft, for: .route(route), isDirty: isDirty)
    }
    public func setDirty(_ isDirty: Bool, for route: SettingsRoute) { setDirty(isDirty, for: .route(route)) }
    @discardableResult
    public func clearDraftIfUnchanged(for route: SettingsRoute, expectedRevision: Int) -> Bool {
        clearDraftIfUnchanged(for: .route(route), expectedRevision: expectedRevision)
    }
    public func clearDraft(for route: SettingsRoute) { clearDraft(for: .route(route)) }

    // MARK: - Channel Binding Convenience Accessors

    public func channelBindingDraft(for key: SettingsChannelBindingKey) -> SettingsChannelBindingDraft? {
        if case .channelBinding(let draft) = draft(for: .channelBinding(key)) { return draft }
        return nil
    }

    public func isChannelBindingDirty(for key: SettingsChannelBindingKey) -> Bool { isDirty(for: .channelBinding(key)) }
    public func channelBindingRevision(for key: SettingsChannelBindingKey) -> Int { revision(for: .channelBinding(key)) }
    public func channelBindingDiscardRevision(for key: SettingsChannelBindingKey) -> Int { discardRevision(for: .channelBinding(key)) }
    public func isSubmittingChannelBinding(for key: SettingsChannelBindingKey) -> Bool { isSubmitting(for: .channelBinding(key)) }
    @discardableResult public func beginSubmittingChannelBinding(for key: SettingsChannelBindingKey) -> UUID { beginSubmitting(for: .channelBinding(key)) }
    public func endSubmittingChannelBinding(_ token: UUID, for key: SettingsChannelBindingKey) { endSubmitting(token, for: .channelBinding(key)) }

    public func markBindingMutationCompleted(for key: SettingsChannelBindingKey) {
        let draftKey = SettingsDraftKey.channelBinding(key)
        var current = slots[draftKey] ?? SettingsDraftSlot()
        current.bindingMutationCompleted = true
        slots[draftKey] = current
    }

    @discardableResult
    public func consumeBindingMutationCompleted(for key: SettingsChannelBindingKey) -> Bool {
        let draftKey = SettingsDraftKey.channelBinding(key)
        guard var current = slots[draftKey], current.bindingMutationCompleted else { return false }
        current.bindingMutationCompleted = false
        slots[draftKey] = current
        return true
    }

    @discardableResult
    public func setChannelBindingDraft(
        _ draft: SettingsChannelBindingDraft,
        for key: SettingsChannelBindingKey,
        isDirty: Bool
    ) -> Int {
        setDraft(.channelBinding(draft), for: .channelBinding(key), isDirty: isDirty)
    }

    @discardableResult
    public func clearChannelBindingDraftIfUnchanged(
        for key: SettingsChannelBindingKey,
        expectedRevision: Int
    ) -> Bool {
        clearDraftIfUnchanged(for: .channelBinding(key), expectedRevision: expectedRevision)
    }

    public func clearChannelBindingDraft(for key: SettingsChannelBindingKey) {
        clearDraft(for: .channelBinding(key))
    }

    // MARK: - Web Search Per-Provider Key Drafts

    public var webSearchKeyDraft: SettingsWebSearchKeyDraft {
        if case .webSearch(let draft) = draft(for: .webSearch) { return draft }
        return SettingsWebSearchKeyDraft()
    }

    public func webSearchKey(for provider: String) -> String {
        webSearchKeyDraft.keysByProvider[provider] ?? ""
    }

    @discardableResult
    public func setWebSearchKey(_ value: String, for provider: String) -> Int {
        var next = webSearchKeyDraft
        if value.isEmpty {
            next.keysByProvider.removeValue(forKey: provider)
        } else {
            next.keysByProvider[provider] = value
        }
        let dirty = next.keysByProvider.values.contains { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
        return setDraft(.webSearch(next), for: .webSearch, isDirty: dirty)
    }

    public func clearWebSearchKey(for provider: String) {
        var next = webSearchKeyDraft
        guard next.keysByProvider.removeValue(forKey: provider) != nil else { return }
        let dirty = next.keysByProvider.values.contains { !$0.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty }
        _ = setDraft(.webSearch(next), for: .webSearch, isDirty: dirty) // revision return unused for single-key clear
    }

    public func clearWebSearchKeyIfUnchanged(for provider: String, expectedValue: String) {
        guard webSearchKey(for: provider) == expectedValue else { return }
        clearWebSearchKey(for: provider)
    }

    public func clearWebSearchKeys() {
        clearDraft(for: .webSearch)
    }

    // MARK: - In-Place Version & Created Channel Reconciliation

    /// Advances `baseVersion` on an active channel detail draft and matching binding drafts
    /// for `channelId`. When `onlyIfMatching` is supplied, updates only drafts still at that exact
    /// version so unlinked binding mutations never overwrite concurrent channel edits.
    public func advanceChannelVersion(
        channelId: String,
        to version: Int,
        onlyIfMatching expectedVersion: Int? = nil
    ) {
        if let expectedVersion, version <= expectedVersion { return }
        let routeKey = SettingsDraftKey.route(.channelDetail(channelId: channelId))
        if var slot = slots[routeKey], case .channelDetail(var draft) = slot.draft {
            let ok = expectedVersion.map { draft.baseVersion == $0 } ?? (draft.baseVersion.map { version > $0 } ?? true)
            if ok {
                draft.baseVersion = version; slot.draft = .channelDetail(draft); slots[routeKey] = slot
            }
        }
        for (key, var slot) in slots {
            guard case .channelBinding(let bindingKey) = key,
                  bindingKey.channelId == channelId,
                  case .channelBinding(var draft) = slot.draft else { continue }
            let ok = expectedVersion.map { draft.baseChannelVersion == $0 } ?? (draft.baseChannelVersion.map { version > $0 } ?? true)
            if ok {
                draft.baseChannelVersion = version; slot.draft = .channelBinding(draft); slots[key] = slot
            }
        }
    }

    /// Advances `baseVersion` on an active model detail draft and matching binding drafts
    /// for `modelId` without discarding newer edits.
    public func advanceModelVersion(modelId: String, to version: Int) {
        let routeKey = SettingsDraftKey.route(.modelDetail(modelId: modelId))
        if var slot = slots[routeKey], case .model(var draft) = slot.draft {
            if draft.baseVersion.map({ version > $0 }) ?? true {
                draft.baseVersion = version
                slot.draft = .model(draft)
                slots[routeKey] = slot
            }
        }
        for (key, var slot) in slots {
            guard case .channelBinding(let bindingKey) = key,
                  case .channelBinding(var draft) = slot.draft,
                  bindingKey.modelId == modelId || draft.targetModelID == modelId else { continue }
            if draft.baseModelVersion.map({ version > $0 }) ?? true {
                draft.baseModelVersion = version
                slot.draft = .channelBinding(draft)
                slots[key] = slot
            }
        }
    }

    /// Advances `baseVersion` on an active agent detail draft for `agentId` without discarding newer edits.
    public func advanceAgentVersion(agentId: String, to version: Int) {
        let routeKey = SettingsDraftKey.route(.agentDetail(agentId: agentId))
        if var slot = slots[routeKey], case .agent(var draft) = slot.draft {
            if draft.baseVersion.map({ version > $0 }) ?? true {
                draft.baseVersion = version
                slot.draft = .agent(draft)
                slots[routeKey] = slot
            }
        }
    }

    /// Records the server-created channel onto an active `.channelNew` draft only when
    /// `wizardSessionId` (if supplied) still matches the active wizard instance, preventing an
    /// abandoned create from writing into a discarded/reopened wizard.
    @discardableResult
    public func recordCreatedChannel(
        _ channel: AdminChannel,
        for route: SettingsRoute,
        expectedRevision: Int,
        wizardSessionId: UUID? = nil
    ) -> Int {
        let key = SettingsDraftKey.route(route)
        guard var slot = slots[key], case .channelNew(var draft) = slot.draft else {
            return expectedRevision
        }
        if let wizardSessionId, draft.wizardSessionId != wizardSessionId {
            return expectedRevision
        }
        draft.createdChannel = channel
        slot.draft = .channelNew(draft)
        if slot.revision == expectedRevision {
            slot.isDirty = true
            slot.revision &+= 1
            slots[key] = slot
            return slot.revision
        }
        slots[key] = slot
        return expectedRevision
    }

    /// Applies a probe response onto an active `.channelNew` draft only when the slot is not
    /// currently submitting and BOTH `wizardSessionId` and `probeGeneration` match, ignoring
    /// stale, superseded, or mid-submit background probes so `slot.revision` is never bumped
    /// during create completion.
    @discardableResult
    public func recordProbeOutcome(
        result: ChannelProbeResult?,
        error: String?,
        signature: String?,
        for route: SettingsRoute,
        wizardSessionId: UUID,
        probeGeneration: UInt64,
        importedModels: [CatalogModel]? = nil
    ) -> Bool {
        let key = SettingsDraftKey.route(route)
        guard var slot = slots[key],
              !slot.isSubmitting,
              case .channelNew(var draft) = slot.draft,
              draft.wizardSessionId == wizardSessionId,
              draft.probeGeneration == probeGeneration else {
            return false
        }
        draft.applyProbeOutcome(result: result, error: error, signature: signature, importedModels: importedModels)
        slot.draft = .channelNew(draft)
        slot.revision &+= 1
        slots[key] = slot
        return true
    }

    // MARK: - Pruning & Whole-Store Clear

    /// Removes drafts and dirty flags for routes that are no longer retained on the navigation stack.
    public func prune(keeping retainedRoutes: Set<SettingsRoute>, keepWebSearch: Bool = true) {
        var retainedChannelIDs = Set<String>()
        for route in retainedRoutes {
            switch route {
            case .channelModels(let channelId), .channelDetail(let channelId):
                retainedChannelIDs.insert(channelId)
            default:
                break
            }
        }
        for (key, var slot) in slots {
            let keep: Bool
            switch key {
            case .route(let route):
                keep = retainedRoutes.contains(route)
            case .channelBinding(let bindingKey):
                keep = retainedChannelIDs.contains(bindingKey.channelId)
            case .webSearch:
                keep = keepWebSearch || retainedRoutes.contains(.section(.search))
            }
            if !keep {
                slot.draft = nil; slot.isDirty = false
                slot.submittingToken = nil; slot.bindingMutationCompleted = false
                slots[key] = slot
            }
        }
    }

    public func clearAll() {
        discardRevision &+= 1
        for (key, var slot) in slots {
            guard slot.draft != nil || slot.isDirty || slot.isSubmitting || slot.bindingMutationCompleted else { continue }
            slot.draft = nil; slot.isDirty = false
            slot.submittingToken = nil; slot.bindingMutationCompleted = false
            slot.revision &+= 1; slot.discardRevision &+= 1
            slots[key] = slot
        }
    }
}
