import Foundation
import os

private let draftSlotsLogger = Logger(subsystem: "ai.mochy.ios", category: "ChatSessionStore")

extension ChatSessionStore {
    struct PersistedQueuedFilesEntry: Codable, Equatable {
        var branchId: String?
        var files: [MessageAttachment]
    }

    // MARK: - Draft Text & Persistence

    func setDraft(_ value: String, forKey key: String) {
        var slot = draftSlotsByKey[key] ?? DraftSlot()
        slot.text = value; slot.version &+= 1; slot.pendingAmbiguousAdmit = nil
        draftSlotsByKey[key] = slot.isEmpty ? nil : slot
        persistDrafts()
    }

    func prependToDraft(_ restored: String, forKey key: String) {
        guard !restored.isEmpty else { return }
        let current = draftSlotsByKey[key]?.text ?? ""
        setDraft(current.isEmpty ? restored : "\(restored)\n\(current)", forKey: key)
    }

    func prependToDraft(_ restored: String, forBranchId branchId: String? = nil) {
        prependToDraft(restored, forKey: branchId.map { Self.draftKey(for: $0) } ?? currentDraftKey)
    }

    /// Appends text to a specific branch's composer draft (or the new-draft slot when `branchId` is nil/empty)
    /// without mutating whichever branch is currently active.
    public func appendDraftText(_ text: String, forBranchId branchId: String?) {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return }
        let key = (branchId.flatMap { $0.isEmpty ? nil : $0 }) ?? Self.draftKeyNew
        let existing = draftSlotsByKey[key]?.text ?? ""
        if existing.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            setDraft(trimmed, forKey: key)
        } else if !existing.contains(trimmed) {
            setDraft("\(existing)\n\n\(trimmed)", forKey: key)
        }
    }

    private static func draftsStorageKey(for accountKey: String) -> String { "mochy.ios.composerDrafts.\(accountKey).v1" }

    func restoreDrafts(forAccountKey accountKey: String) {
        guard let dict = userDefaults.dictionary(forKey: Self.draftsStorageKey(for: accountKey)) as? [String: String] else { return }
        for (key, value) in dict where !key.hasPrefix(Self.detachedDraftKeyPrefix) && !value.isEmpty {
            draftSlotsByKey[key] = DraftSlot(text: value)
        }
    }

    func persistDrafts() {
        guard let accountKey = currentAccountKey else { return }
        var persistent: [String: String] = [:]
        for (key, slot) in draftSlotsByKey where !slot.isEphemeral && !slot.text.isEmpty { persistent[key] = slot.text }
        userDefaults.set(persistent, forKey: Self.draftsStorageKey(for: accountKey))
    }

    // MARK: - Ownership, Reconciliation & Submission Admission Guards

    public static func draftKey(for branchId: String?) -> String {
        let trimmed = branchId?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return trimmed.isEmpty ? draftKeyNew : trimmed
    }

    public func isBranchReconciled(_ branchId: String) -> Bool { reconciledBranchId == branchId }
    public func isSubmittingBranch(branchId: String? = nil) -> Bool {
        (draftSlotsByKey[Self.draftKey(for: branchId)]?.inFlightSubmissionCount ?? 0) > 0
    }
    public func isSubmittingCurrentDraft(forBranchId branchId: String? = nil) -> Bool {
        let key = Self.draftKey(for: branchId)
        guard let slot = draftSlotsByKey[key], slot.inFlightSubmissionCount > 0 else { return false }
        return slot.inFlightDraftVersions.isEmpty ? true : slot.inFlightDraftVersions.contains(slot.version)
    }
    public func pendingUploads(forBranchId branchId: String?) -> [PendingUploadItem] { draftSlotsByKey[Self.draftKey(for: branchId)]?.pendingUploads ?? [] }
    public func pendingFileUploads(forBranchId branchId: String?) -> [PendingFileUploadItem] { draftSlotsByKey[Self.draftKey(for: branchId)]?.pendingFileUploads ?? [] }
    public func pendingAttachmentsCount(forOwnerKey ownerKey: String) -> Int {
        guard let slot = draftSlotsByKey[ownerKey] else { return 0 }
        return slot.pendingUploads.count + slot.pendingFileUploads.count
    }

    public func transferPendingAttachmentOwnership(from oldOwnerKey: String, to newOwnerKey: String) {
        guard oldOwnerKey != newOwnerKey, var source = draftSlotsByKey[oldOwnerKey],
              !source.pendingUploads.isEmpty || !source.pendingFileUploads.isEmpty else { return }
        var dest = draftSlotsByKey[newOwnerKey] ?? DraftSlot()
        dest.pendingUploads.append(contentsOf: source.pendingUploads.map { var u = $0; u.ownerKey = newOwnerKey; return u })
        dest.pendingFileUploads.append(contentsOf: source.pendingFileUploads.map { var f = $0; f.ownerKey = newOwnerKey; return f })
        source.pendingUploads = []; source.pendingFileUploads = []
        draftSlotsByKey[newOwnerKey] = dest
        draftSlotsByKey[oldOwnerKey] = source.isEmpty ? nil : source
    }

    func cachedAmbiguousAdmitKey(
        forDraftKey key: String, version: UInt64, text: String, attachments: [MessageAttachment],
        initialEnvironment: InitialBranchEnvironmentRequest? = nil, envPolicy: String? = nil, lockEnv: Bool? = nil
    ) -> String? {
        guard let cached = draftSlotsByKey[key]?.pendingAmbiguousAdmit,
              cached.draftVersion == version, cached.text == text,
              cached.attachments == attachments,
              cached.initialEnvironment == initialEnvironment,
              cached.envPolicy == envPolicy,
              cached.lockEnv == lockEnv,
              !recalledAdmitKeys.contains(cached.admitKey) else { return nil }
        return cached.admitKey
    }

    func setPendingAmbiguousAdmit(
        _ retry: PendingAmbiguousAdmit?, forDraftKey key: String, expectedVersion: UInt64? = nil
    ) {
        var slot = draftSlotsByKey[key] ?? DraftSlot()
        if let expectedVersion, slot.version != expectedVersion { return }
        slot.pendingAmbiguousAdmit = retry
        draftSlotsByKey[key] = slot.isEmpty ? nil : slot
    }

    func clearAdmittedDraft(
        originDraftKey: String, wasDraft: Bool, admittedBranch: String, submittedText: String,
        capturedDraftVersion: UInt64, deliveredImageIds: Set<String>, deliveredFileIds: Set<String>
    ) {
        let current = draftSlotsByKey[originDraftKey]?.text ?? ""
        let currentVersion = draftSlotsByKey[originDraftKey]?.version ?? 0
        let nextKey = (wasDraft && !admittedBranch.isEmpty) ? admittedBranch : originDraftKey
        if wasDraft && !admittedBranch.isEmpty, var originSlot = draftSlotsByKey[originDraftKey] {
            originSlot.text = ""; originSlot.version = 0; originSlot.pendingAmbiguousAdmit = nil
            draftSlotsByKey[originDraftKey] = originSlot.isEmpty ? nil : originSlot
        }
        let unchanged = (currentVersion == capturedDraftVersion) && (current == submittedText)
        setDraft(unchanged ? "" : current, forKey: nextKey)
        removeDeliveredUploads(imageIds: deliveredImageIds, fileIds: deliveredFileIds, inSlotKey: originDraftKey)
    }

    func recoverOrReleaseDetachedNewDraft(
        capturedNewDraftEpoch: UInt64, text: String, shouldRecover: Bool, errorMessage failureNotice: String,
        ambiguousAdmitKey: String? = nil, attachments: [MessageAttachment] = []
    ) {
        guard shouldRecover else { return }
        let ephemeralKey = detachedInFlightDraftKeysByEpoch[capturedNewDraftEpoch]
        let latestSlotText = ephemeralKey.flatMap { draftSlotsByKey[$0]?.text } ?? ""
        let textToRestore = !latestSlotText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            ? latestSlotText
            : text
        let newDraftEmpty = (draftSlotsByKey[Self.draftKeyNew]?.text ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        if !textToRestore.isEmpty {
            if newDraftEmpty { setDraft(textToRestore, forKey: Self.draftKeyNew) }
            else { prependToDraft(textToRestore, forKey: Self.draftKeyNew) }
        }
        var finalNotice = failureNotice
        var droppedCount = 0
        if let ephemeralKey {
            droppedCount = mergePendingAttachmentsIntoNewDraft(from: ephemeralKey)
            if droppedCount > 0 {
                let overflowNote = "因新草稿已达 \(Self.maxAttachments) 个附件上限，\(droppedCount) 个附件未能恢复"
                finalNotice = finalNotice.isEmpty ? overflowNote : "\(finalNotice)（\(overflowNote)）"
            }
            errorMessage = finalNotice
            onDetachedDraftRestored?(ephemeralKey, finalNotice)
        } else {
            errorMessage = finalNotice
        }
        if let ambiguousAdmitKey, newDraftEmpty, textToRestore == text, droppedCount == 0 {
            let newVersion = draftSlotsByKey[Self.draftKeyNew]?.version ?? 0
            setPendingAmbiguousAdmit(
                PendingAmbiguousAdmit(admitKey: ambiguousAdmitKey, draftVersion: newVersion, text: text, attachments: attachments),
                forDraftKey: Self.draftKeyNew, expectedVersion: newVersion
            )
        }
    }

    @discardableResult
    func mergePendingAttachmentsIntoNewDraft(from sourceKey: String) -> Int {
        guard sourceKey != Self.draftKeyNew, var source = draftSlotsByKey[sourceKey] else { return 0 }
        var dest = draftSlotsByKey[Self.draftKeyNew] ?? DraftSlot()
        let sourceTotal = source.pendingUploads.count + source.pendingFileUploads.count
        let storeRemaining = max(0, Self.maxAttachments - (dest.pendingUploads.count + dest.pendingFileUploads.count))
        var remaining = max(0, min(storeRemaining, availableNewDraftAttachmentSlots?() ?? storeRemaining))
        let imgs = source.pendingUploads.prefix(remaining).map { var u = $0; u.ownerKey = Self.draftKeyNew; return u }
        remaining -= imgs.count
        let files = source.pendingFileUploads.prefix(remaining).map { var f = $0; f.ownerKey = Self.draftKeyNew; return f }
        let droppedCount = max(0, sourceTotal - (imgs.count + files.count))
        dest.pendingUploads.insert(contentsOf: imgs, at: 0)
        dest.pendingFileUploads.insert(contentsOf: files, at: 0)
        source.pendingUploads = []; source.pendingFileUploads = []
        draftSlotsByKey[Self.draftKeyNew] = dest.isEmpty ? nil : dest
        draftSlotsByKey[sourceKey] = source.isEmpty ? nil : source
        return droppedCount
    }

    func fallbackCanFitRestoredAttachments(_ attachments: [MessageAttachment], intoBranchId branchId: String?) -> Bool {
        let images = pendingUploads(forBranchId: branchId), files = pendingFileUploads(forBranchId: branchId)
        var seenIds = Set(images.map { $0.id.uuidString.lowercased() })
        seenIds.formUnion(files.map { $0.id.uuidString.lowercased() })
        var seenKeys = Set(images.compactMap { $0.s3Key?.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })
        seenKeys.formUnion(files.compactMap { $0.s3Key?.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })
        let netNew = Self.uniqueRestorableAttachments(attachments, existingIds: seenIds, existingKeys: seenKeys)
        return (images.count + files.count) + netNew.count <= Self.maxAttachments
    }

    func removeDeliveredUploads(imageIds: Set<String>, fileIds: Set<String>, inSlotKey: String? = nil) {
        for key in (inSlotKey.map { [$0] } ?? Array(draftSlotsByKey.keys)) {
            guard var slot = draftSlotsByKey[key] else { continue }
            slot.pendingUploads.removeAll(where: { $0.s3Key != nil && imageIds.contains($0.id.uuidString) })
            slot.pendingFileUploads.removeAll(where: { $0.s3Key != nil && fileIds.contains($0.id.uuidString) })
            draftSlotsByKey[key] = slot.isEmpty ? nil : slot
        }
    }

    func beginSubmissionAdmission(draftKey: String, draftVersion: UInt64) -> Bool {
        var slot = draftSlotsByKey[draftKey] ?? DraftSlot()
        if slot.inFlightDraftVersions.contains(draftVersion) { return false }
        slot.inFlightSubmissionCount += 1
        slot.inFlightDraftVersions.insert(draftVersion)
        draftSlotsByKey[draftKey] = slot
        return true
    }

    func endSubmissionAdmission(draftKey: String, draftVersion: UInt64) {
        guard var slot = draftSlotsByKey[draftKey] else { return }
        slot.inFlightSubmissionCount = max(0, slot.inFlightSubmissionCount - 1)
        slot.inFlightDraftVersions.remove(draftVersion)
        draftSlotsByKey[draftKey] = slot.isEmpty ? nil : slot
    }

    func updateUploadStatus(id: UUID, status: PendingUploadStatus) {
        for key in draftSlotsByKey.keys {
            if let idx = draftSlotsByKey[key]?.pendingUploads.firstIndex(where: { $0.id == id }) {
                draftSlotsByKey[key]?.pendingUploads[idx].status = status; return
            }
        }
    }

    func updateFileUploadStatus(id: UUID, status: PendingUploadStatus) {
        for key in draftSlotsByKey.keys {
            if let idx = draftSlotsByKey[key]?.pendingFileUploads.firstIndex(where: { $0.id == id }) {
                draftSlotsByKey[key]?.pendingFileUploads[idx].status = status; return
            }
        }
    }

    // MARK: - Queued File Attachment Cache & Cold-Start Persistence

    static func queuedFilesStorageKey(for accountKey: String) -> String {
        "mochy.ios.queuedFiles.\(accountKey).v1"
    }

    func isSettledInboxItem(_ item: InboxQueuedItem) -> Bool {
        isItemRecalled(item.item)
            || deliveredInboxItemIds.contains(item.item)
            || (item.key.map { recalledAdmitKeys.contains($0) } ?? false)
    }

    private func nextQueuedFileCacheMutationSeq() -> UInt64 {
        queuedFileCacheMutationSeq &+= 1
        return queuedFileCacheMutationSeq
    }

    func restoreQueuedFileAttachments(forAccountKey accountKey: String) {
        guard let data = userDefaults.data(forKey: Self.queuedFilesStorageKey(for: accountKey)) else { return }
        do {
            let decoded = try MochyJSON.makeDecoder().decode([String: PersistedQueuedFilesEntry].self, from: data)
            for (admitKey, entry) in decoded where !admitKey.isEmpty && !entry.files.isEmpty {
                let seq = nextQueuedFileCacheMutationSeq()
                cachedQueuedFileAttachmentsByAdmitKey[admitKey] = entry.files
                cachedQueuedFileMutationSeqByAdmitKey[admitKey] = seq
                if let branchId = entry.branchId, !branchId.isEmpty {
                    cachedQueuedFileBranchByAdmitKey[admitKey] = branchId
                }
            }
        } catch {
            draftSlotsLogger.error("Failed to decode persisted queued file cache: \(error.localizedDescription, privacy: .public)")
        }
    }

    func persistQueuedFileAttachments() {
        guard let accountKey = currentAccountKey else { return }
        let storageKey = Self.queuedFilesStorageKey(for: accountKey)
        var payload: [String: PersistedQueuedFilesEntry] = [:]
        for (admitKey, files) in cachedQueuedFileAttachmentsByAdmitKey where !admitKey.isEmpty && !files.isEmpty {
            payload[admitKey] = PersistedQueuedFilesEntry(branchId: cachedQueuedFileBranchByAdmitKey[admitKey], files: files)
        }
        guard !payload.isEmpty else { userDefaults.removeObject(forKey: storageKey); return }
        do {
            userDefaults.set(try MochyJSON.makeEncoder().encode(payload), forKey: storageKey)
        } catch {
            draftSlotsLogger.error("Failed to persist queued file cache: \(error.localizedDescription, privacy: .public)")
        }
    }

    func cacheQueuedFileAttachments(_ files: [MessageAttachment], itemId: String?, admitKey: String?, branchId: String? = nil) {
        guard !files.isEmpty else { return }
        let seq = nextQueuedFileCacheMutationSeq()
        if let itemId, !itemId.isEmpty {
            cachedQueuedFileAttachmentsByItemId[itemId] = files
            cachedQueuedFileMutationSeqByItemId[itemId] = seq
            if let admitKey, !admitKey.isEmpty { queuedAdmitKeyByItemId[itemId] = admitKey }
        }
        if let admitKey, !admitKey.isEmpty {
            cachedQueuedFileAttachmentsByAdmitKey[admitKey] = files
            cachedQueuedFileMutationSeqByAdmitKey[admitKey] = seq
            if let branchId, !branchId.isEmpty { cachedQueuedFileBranchByAdmitKey[admitKey] = branchId }
            persistQueuedFileAttachments()
        }
    }

    func markCachedQueuedFileUncertain(admitKey: String) {
        guard !admitKey.isEmpty, cachedQueuedFileAttachmentsByAdmitKey[admitKey] != nil else { return }
        cachedQueuedFileMutationSeqByAdmitKey[admitKey] = nextQueuedFileCacheMutationSeq()
    }

    func attachCachedQueuedFiles(to item: InboxQueuedItem) -> InboxQueuedItem {
        let cached = cachedQueuedFileAttachmentsByItemId[item.item]
            ?? item.key.flatMap { cachedQueuedFileAttachmentsByAdmitKey[$0] }
            ?? []
        guard !cached.isEmpty else { return item }
        var enriched = item
        for file in cached where !enriched.images.contains(where: { ($0.key != nil && $0.key == file.key) || $0.id == file.id }) {
            enriched.images.append(file)
        }
        return enriched
    }

    func attachCachedQueuedFiles(to items: [InboxQueuedItem]) -> [InboxQueuedItem] {
        items.map { attachCachedQueuedFiles(to: $0) }
    }

    @discardableResult
    func removeCachedQueuedFileEntry(itemId: String?, admitKey: String?) -> Bool {
        var resolvedKey = admitKey?.isEmpty == false ? admitKey : nil
        if let itemId, !itemId.isEmpty {
            cachedQueuedFileAttachmentsByItemId.removeValue(forKey: itemId)
            cachedQueuedFileMutationSeqByItemId.removeValue(forKey: itemId)
            if let mapped = queuedAdmitKeyByItemId.removeValue(forKey: itemId), resolvedKey == nil {
                resolvedKey = mapped
            }
        }
        guard let key = resolvedKey else { return false }
        cachedQueuedFileBranchByAdmitKey.removeValue(forKey: key)
        cachedQueuedFileMutationSeqByAdmitKey.removeValue(forKey: key)
        return cachedQueuedFileAttachmentsByAdmitKey.removeValue(forKey: key) != nil
    }

    func clearCachedQueuedFileAttachments(forItemId itemId: String?, admitKey: String?) {
        if removeCachedQueuedFileEntry(itemId: itemId, admitKey: admitKey) { persistQueuedFileAttachments() }
    }

    func pruneCachedQueuedFileAttachments(for settledIds: Set<String>) {
        var mutated = false
        for item in inboxItems where settledIds.contains(item.item) {
            if removeCachedQueuedFileEntry(itemId: item.item, admitKey: item.key) { mutated = true }
        }
        for id in settledIds where removeCachedQueuedFileEntry(itemId: id, admitKey: nil) { mutated = true }
        if mutated { persistQueuedFileAttachments() }
    }

    func pruneCachedQueuedFilesAfterReconcile(
        branchId: String, previousItems: [InboxQueuedItem],
        fetchedInbox: [InboxQueuedItem], mergedInbox: [InboxQueuedItem],
        fetchStartCacheSeq: UInt64
    ) {
        let activeIds = Set(mergedInbox.map(\.item))
        let activeKeys = Set(mergedInbox.compactMap(\.key).filter { !$0.isEmpty })
        var mutated = false

        for item in fetchedInbox where item.status != "queued" {
            if removeCachedQueuedFileEntry(itemId: item.item, admitKey: item.key) { mutated = true }
        }
        for prev in previousItems where !activeIds.contains(prev.item) {
            if isSettledInboxItem(prev) {
                if removeCachedQueuedFileEntry(itemId: prev.item, admitKey: prev.key) { mutated = true }
                continue
            }
            if let key = prev.key, inFlightQueuedSubmissions[key] != nil || inFlightBranchFileAdmitKeys.contains(key) { continue }
            let entrySeq = prev.key.flatMap { cachedQueuedFileMutationSeqByAdmitKey[$0] }
                ?? cachedQueuedFileMutationSeqByItemId[prev.item] ?? 0
            guard entrySeq <= fetchStartCacheSeq else { continue }
            if removeCachedQueuedFileEntry(itemId: prev.item, admitKey: prev.key) { mutated = true }
        }
        let staleKeys = cachedQueuedFileBranchByAdmitKey.compactMap { key, branch -> String? in
            guard branch == branchId, !activeKeys.contains(key),
                  inFlightQueuedSubmissions[key] == nil, !inFlightBranchFileAdmitKeys.contains(key) else { return nil }
            let entrySeq = cachedQueuedFileMutationSeqByAdmitKey[key] ?? 0
            return (recalledAdmitKeys.contains(key) || entrySeq <= fetchStartCacheSeq) ? key : nil
        }
        for key in staleKeys where removeCachedQueuedFileEntry(itemId: nil, admitKey: key) { mutated = true }
        for item in mergedInbox {
            if let key = item.key, !key.isEmpty, let files = cachedQueuedFileAttachmentsByAdmitKey[key] {
                queuedAdmitKeyByItemId[item.item] = key
                cachedQueuedFileAttachmentsByItemId[item.item] = files
                if let seq = cachedQueuedFileMutationSeqByAdmitKey[key] { cachedQueuedFileMutationSeqByItemId[item.item] = seq }
            }
        }
        if mutated { persistQueuedFileAttachments() }
    }
}
