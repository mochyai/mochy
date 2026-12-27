import Foundation
import MochyCore

/// Owner-filtered attachment queries, slot accounting, and draft-adoption ownership transfer
/// on `ComposerMediaCoordinator`.
extension ComposerMediaCoordinator {
    // MARK: - Ownership Filtering & Slot Counting

    func quotedItems(forBranchId branchId: String?) -> [ComposerQuotedItem] {
        let target = currentOwner(forBranchId: branchId)
        return quotedItems.filter { item in
            guard let owner = ownerByItemId[item.id] else { return false }
            return owner == target
        }
    }

    func reservedSlots(forBranchId branchId: String?) -> [ReservedAttachmentSlot] {
        let target = currentOwner(forBranchId: branchId)
        return reservedSlots.filter { $0.owner == target }
    }

    func ownedPendingUploads(forBranchId branchId: String?) -> [PendingUploadItem] {
        guard let chatStore else { return [] }
        let target = currentOwner(forBranchId: branchId)
        let storeKey = Self.storeOwnerKey(for: target)
        return chatStore.pendingUploads.filter { item in
            if let tagged = ownerByItemId[item.id] {
                return tagged == target
            }
            return item.ownerKey == storeKey && currentAccountKey == target.accountKey
        }
    }

    func ownedPendingFileUploads(forBranchId branchId: String?) -> [PendingFileUploadItem] {
        guard let chatStore else { return [] }
        let target = currentOwner(forBranchId: branchId)
        let storeKey = Self.storeOwnerKey(for: target)
        return chatStore.pendingFileUploads.filter { item in
            if let tagged = ownerByItemId[item.id] {
                return tagged == target
            }
            return item.ownerKey == storeKey && currentAccountKey == target.accountKey
        }
    }

    func orderedAttachments(forBranchId branchId: String?) -> [ComposerOrderedAttachment] {
        let images = ownedPendingUploads(forBranchId: branchId)
        let files = ownedPendingFileUploads(forBranchId: branchId)
        let quotes = quotedItems(forBranchId: branchId)
        let loading = reservedSlots(forBranchId: branchId)

        var byId: [UUID: ComposerOrderedAttachment] = [:]
        for item in images {
            byId[item.id] = ComposerOrderedAttachment(id: item.id, kind: .imageUpload(item))
        }
        for item in files {
            byId[item.id] = ComposerOrderedAttachment(id: item.id, kind: .fileUpload(item))
        }
        for item in quotes {
            byId[item.id] = ComposerOrderedAttachment(id: item.id, kind: .quoted(item))
        }
        for slot in loading where byId[slot.id] == nil {
            byId[slot.id] = ComposerOrderedAttachment(id: slot.id, kind: .loadingPhoto(slot))
        }

        var result: [ComposerOrderedAttachment] = []
        var seen = Set<UUID>()
        for id in trayOrder(forBranchId: branchId) {
            if let entry = byId[id] {
                result.append(entry)
                seen.insert(id)
            }
        }
        let orderedCandidates: [ComposerOrderedAttachment] =
            images.map { ComposerOrderedAttachment(id: $0.id, kind: .imageUpload($0)) }
            + files.map { ComposerOrderedAttachment(id: $0.id, kind: .fileUpload($0)) }
            + quotes.map { ComposerOrderedAttachment(id: $0.id, kind: .quoted($0)) }
            + loading.map { ComposerOrderedAttachment(id: $0.id, kind: .loadingPhoto($0)) }
        for entry in orderedCandidates where seen.insert(entry.id).inserted {
            result.append(entry)
        }
        return result
    }

    func readyAttachments(forBranchId branchId: String?) -> [MessageAttachment] {
        orderedAttachments(forBranchId: branchId).compactMap { entry -> MessageAttachment? in
            switch entry.kind {
            case .imageUpload(let item):
                guard let key = item.s3Key else { return nil }
                return MessageAttachment(
                    id: item.id.uuidString,
                    kind: "image",
                    key: key,
                    mimeType: item.mimeType,
                    filename: item.filename,
                    size: Int64(item.data.count)
                )
            case .fileUpload(let item):
                return item.toMessageAttachment()
            case .quoted(let item):
                return item.toMessageAttachment()
            case .loadingPhoto:
                return nil
            }
        }
    }

    func pendingCount(forBranchId branchId: String?) -> Int { orderedAttachments(forBranchId: branchId).count }
    func remainingSlots(forBranchId branchId: String?) -> Int { max(0, ChatSessionStore.maxAttachments - pendingCount(forBranchId: branchId)) }
    func hasUploadingAttachments(forBranchId branchId: String?) -> Bool { orderedAttachments(forBranchId: branchId).contains(where: \.isUploading) }
    func hasFailedAttachments(forBranchId branchId: String?) -> Bool { orderedAttachments(forBranchId: branchId).contains(where: \.isFailed) }

    // MARK: - Draft Adoption Ownership Transfer

    /// Transfers all pending uploads, quoted items, pre-transferable photo reservations,
    /// branch error state, and tray ordering from the new-draft slot to `branchId`.
    func transferDraftOwnership(toBranchId branchId: String) {
        let normalizedTarget = Self.normalizedBranchKey(branchId)
        guard normalizedTarget != Self.draftBranchKey else { return }
        let account = currentAccountKey
        let oldOwner = ComposerUploadOwner(accountKey: account, branchKey: Self.draftBranchKey)
        let newOwner = ComposerUploadOwner(accountKey: account, branchKey: normalizedTarget)

        for (id, owner) in ownerByItemId where owner == oldOwner {
            assignOwner(newOwner, for: id)
        }
        for idx in reservedSlots.indices where reservedSlots[idx].owner == oldOwner {
            reservedSlots[idx].owner = newOwner
        }
        if let draftOrder = trayOrderByBranchKey.removeValue(forKey: Self.draftBranchKey), !draftOrder.isEmpty {
            var merged = trayOrderByBranchKey[normalizedTarget] ?? []
            for id in draftOrder where !merged.contains(id) {
                merged.append(id)
            }
            trayOrderByBranchKey[normalizedTarget] = merged
        }
        if let draftError = uploadErrorMessageByBranchKey.removeValue(forKey: Self.draftBranchKey) {
            uploadErrorMessageByBranchKey[normalizedTarget] = draftError
        }
        chatStore?.transferPendingAttachmentOwnership(
            from: ChatSessionStore.draftKeyNew,
            to: normalizedTarget
        )
    }

    private func uniqueRestorableAttachments(
        _ attachments: [MessageAttachment],
        forBranchKey branchKey: String
    ) -> [MessageAttachment] {
        let existingUploads = ownedPendingUploads(forBranchId: branchKey)
        let existingFiles = ownedPendingFileUploads(forBranchId: branchKey)
        let existingQuotes = quotedItems(forBranchId: branchKey)
        let existingReserved = reservedSlots(forBranchId: branchKey)

        var seenIds = Set(existingUploads.map { $0.id.uuidString.lowercased() })
        seenIds.formUnion(existingFiles.map { $0.id.uuidString.lowercased() })
        seenIds.formUnion(existingQuotes.map { $0.id.uuidString.lowercased() })
        seenIds.formUnion(existingReserved.map { $0.id.uuidString.lowercased() })
        seenIds.formUnion(existingQuotes.compactMap {
            $0.seededAttachment?.id.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        }.filter { !$0.isEmpty })

        var seenKeys = Set(existingUploads.compactMap { $0.s3Key?.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })
        seenKeys.formUnion(existingFiles.compactMap { $0.s3Key?.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })
        seenKeys.formUnion(existingQuotes.compactMap { $0.seededAttachment?.key?.trimmingCharacters(in: .whitespacesAndNewlines) }.filter { !$0.isEmpty })

        let seenQuotedRefs = Set(existingQuotes.compactMap { item -> String? in
            let ref = item.seededAttachment != nil ? item.seededAttachment?.quotedRef : item.quotedRef
            let trimmed = ref?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return trimmed.isEmpty ? nil : trimmed
        })
        return ChatSessionStore.uniqueRestorableAttachments(
            attachments, existingIds: seenIds, existingKeys: seenKeys, existingQuotedRefs: seenQuotedRefs
        )
    }

    /// Single source of truth for full-tray recall capacity & dedupe (`pendingUploads` +
    /// `pendingFileUploads` + `quotedItems` + `reservedSlots`, deduped by `id`, `s3Key`, `quotedRef`).
    func canFitRestoredAttachments(_ attachments: [MessageAttachment], forBranchId branchId: String?) -> Bool {
        let branchKey = currentOwner(forBranchId: branchId).branchKey
        return uniqueRestorableAttachments(attachments, forBranchKey: branchKey).count <= remainingSlots(forBranchId: branchKey)
    }

    /// Restores recalled queued-turn attachments into `branchId`'s composer tray while
    /// keeping any existing draft attachments intact and deduplicating against existing uploads/items.
    func restoreQueuedAttachments(_ attachments: [MessageAttachment], forBranchId branchId: String?) {
        guard !attachments.isEmpty else { return }
        let owner = currentOwner(forBranchId: branchId)
        let branchKey = owner.branchKey
        let netNew = uniqueRestorableAttachments(attachments, forBranchKey: branchKey)
        guard !netNew.isEmpty else { return }

        var usedIds = Set(quotedItems.map(\.id))
        usedIds.formUnion(ownerByItemId.keys)
        usedIds.formUnion(reservedSlots.map(\.id))
        var restoredIds: [UUID] = []

        for attachment in netNew {
            guard remainingSlots(forBranchId: branchKey) > 0 else { break }
            let slotId: UUID
            if let existingId = UUID(uuidString: attachment.id), usedIds.insert(existingId).inserted {
                slotId = existingId
            } else {
                let fresh = UUID()
                usedIds.insert(fresh)
                slotId = fresh
            }
            var normalized = attachment
            normalized.id = slotId.uuidString
            let isFile = normalized.kind == "file"
            let previewData = normalized.inlineBase64.flatMap { Data(base64Encoded: $0) }
            let item = ComposerQuotedItem(
                id: slotId,
                quotedRef: normalized.quotedRef ?? normalized.ref ?? normalized.key ?? "",
                previewURL: normalized.url,
                previewData: previewData,
                mimeType: normalized.mimeType,
                filename: normalized.filename ?? (isFile ? "文件" : "图片"),
                seededAttachment: normalized
            )
            assignOwner(owner, for: slotId)
            quotedItems.append(item)
            restoredIds.append(slotId)
        }

        if !restoredIds.isEmpty {
            let existingOrder = trayOrder(forBranchId: branchKey)
            let merged = restoredIds + existingOrder.filter { !restoredIds.contains($0) }
            setTrayOrder(merged, forBranchId: branchKey)
            focusTrigger &+= 1
        }
    }

    // MARK: - Edit-Session Scoped Attachments

    static func editBranchKey(for editToken: UUID) -> String {
        "\(editBranchKeyPrefix)\(editToken.uuidString)"
    }

    /// Seeds existing message attachments under an isolated edit owner key (`__edit__:<token>`).
    /// Idempotent across Compact<->Regular view rebuilds unless `replaceExisting` is true.
    func seedEditAttachments(
        _ existing: [MessageAttachment],
        forEditBranchKey editBranchKey: String,
        replaceExisting: Bool = false
    ) {
        let key = Self.normalizedBranchKey(editBranchKey)
        guard key != Self.draftBranchKey else { return }
        if replaceExisting {
            clearEditOwner(forEditBranchKey: key)
        } else if seededEditBranchKeys.contains(key) {
            return
        }
        seededEditBranchKeys.insert(key)
        let owner = ComposerUploadOwner(accountKey: currentAccountKey, branchKey: key)
        var usedIds = Set(quotedItems.map(\.id))
        for attachment in existing.prefix(ChatSessionStore.maxAttachments) {
            let candidateId = UUID(uuidString: attachment.id)
            let slotId: UUID
            if let candidateId, usedIds.insert(candidateId).inserted {
                slotId = candidateId
            } else {
                let fresh = UUID()
                usedIds.insert(fresh)
                slotId = fresh
            }
            let isFile = attachment.kind == "file"
            let previewData = attachment.inlineBase64.flatMap { Data(base64Encoded: $0) }
            let item = ComposerQuotedItem(
                id: slotId,
                quotedRef: attachment.quotedRef ?? attachment.ref ?? attachment.key ?? "",
                previewURL: attachment.url,
                previewData: previewData,
                mimeType: attachment.mimeType,
                filename: attachment.filename ?? (isFile ? "文件" : "图片"),
                seededAttachment: attachment
            )
            assignOwner(owner, for: slotId)
            quotedItems.append(item)
            appendToTrayOrder(slotId, forBranchId: key)
        }
    }

    /// Restores a failed detached new-draft slot's media items back into the active new-draft
    /// slot (respecting `maxAttachments`) and releases the ephemeral slot so zero items leak.
    func restoreDetachedDraftOwnership(fromBranchKey sourceKey: String, errorMessage: String?) {
        let normalizedSource = Self.normalizedBranchKey(sourceKey)
        guard normalizedSource != Self.draftBranchKey else { return }
        let account = currentAccountKey
        let sourceOwner = ComposerUploadOwner(accountKey: account, branchKey: normalizedSource)
        let draftOwner = ComposerUploadOwner(accountKey: account, branchKey: Self.draftBranchKey)

        let sourceOrder = trayOrderByBranchKey[normalizedSource] ?? []
        let sourceOwnedSet = Set(
            ownerByItemId.compactMap { id, owner in owner == sourceOwner ? id : nil }
            + reservedSlots.compactMap { $0.owner == sourceOwner ? $0.id : nil }
        )
        var orderedSourceIds: [UUID] = []
        var seen = Set<UUID>()
        for id in sourceOrder where sourceOwnedSet.contains(id) && seen.insert(id).inserted {
            orderedSourceIds.append(id)
        }
        for id in sourceOwnedSet where seen.insert(id).inserted {
            orderedSourceIds.append(id)
        }

        let migratedStoreIds = Set(
            (chatStore?.pendingUploads(forBranchId: nil).map(\.id) ?? [])
            + (chatStore?.pendingFileUploads(forBranchId: nil).map(\.id) ?? [])
        )
        var restoredIds: [UUID] = []
        for id in orderedSourceIds where migratedStoreIds.contains(id) {
            assignOwner(draftOwner, for: id)
            restoredIds.append(id)
        }
        var remaining = max(0, ChatSessionStore.maxAttachments - pendingCount(forBranchId: Self.draftBranchKey))
        for id in orderedSourceIds where !migratedStoreIds.contains(id) && remaining > 0 {
            assignOwner(draftOwner, for: id)
            if let idx = reservedSlots.firstIndex(where: { $0.id == id && $0.owner == sourceOwner }) {
                reservedSlots[idx].owner = draftOwner
            }
            restoredIds.append(id)
            remaining -= 1
        }
        if !restoredIds.isEmpty {
            let existingOrder = trayOrderByBranchKey[Self.draftBranchKey] ?? []
            trayOrderByBranchKey[Self.draftBranchKey] = restoredIds + existingOrder.filter { !restoredIds.contains($0) }
        }
        if let errorMessage, !errorMessage.isEmpty {
            setUploadErrorMessage(errorMessage, forBranchId: Self.draftBranchKey)
        }
    }

    /// Releases all seeded attachments, pending uploads, reserved photo loads, errors, and
    /// tray ordering owned by `branchKey`. Any store uploads already transferred to another
    /// owner key (e.g. post-submit attachments adopted onto a newly admitted branch) are
    /// re-tagged to that branch instead of deleted.
    func releaseOwner(forBranchKey branchKey: String) {
        let key = Self.normalizedBranchKey(branchKey)
        guard key != Self.draftBranchKey else { return }
        let ownedEntries = ownerByItemId.compactMap { id, owner -> (UUID, ComposerUploadOwner)? in
            owner.branchKey == key ? (id, owner) : nil
        }
        for (id, owner) in ownedEntries {
            if let transferredOwnerKey = transferredStoreOwnerKey(for: id, awayFrom: key) {
                let nextBranchKey = transferredOwnerKey == ChatSessionStore.draftKeyNew
                    ? Self.draftBranchKey : transferredOwnerKey
                assignOwner(ComposerUploadOwner(accountKey: owner.accountKey, branchKey: nextBranchKey), for: id)
                appendToTrayOrder(id, forBranchId: nextBranchKey)
                continue
            }
            reservedSlots.removeAll(where: { $0.id == id })
            quotedItems.removeAll(where: { $0.id == id })
            chatStore?.removePendingUpload(id: id)
            chatStore?.removePendingFileUpload(id: id)
            clearOwner(for: id)
        }
        reservedSlots.removeAll(where: { $0.owner.branchKey == key })
        if let chatStore {
            let danglingImageIds = chatStore.pendingUploads.filter { $0.ownerKey == key }.map(\.id)
            for id in danglingImageIds { chatStore.removePendingUpload(id: id) }
            let danglingFileIds = chatStore.pendingFileUploads.filter { $0.ownerKey == key }.map(\.id)
            for id in danglingFileIds { chatStore.removePendingFileUpload(id: id) }
        }
        clearTrayOrder(forBranchId: key)
        clearUploadErrorMessage(forBranchId: key)
        seededEditBranchKeys.remove(key)
    }

    private func transferredStoreOwnerKey(for id: UUID, awayFrom releasedKey: String) -> String? {
        guard let chatStore else { return nil }
        if let imgOwner = chatStore.pendingUploads.first(where: { $0.id == id })?.ownerKey,
           imgOwner != releasedKey {
            return imgOwner
        }
        if let fileOwner = chatStore.pendingFileUploads.first(where: { $0.id == id })?.ownerKey,
           fileOwner != releasedKey {
            return fileOwner
        }
        return nil
    }

    func clearEditOwner(forEditBranchKey editBranchKey: String) {
        releaseOwner(forBranchKey: editBranchKey)
    }
}
