import Foundation
import MochyCore
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

/// Pre-transferable slot reservation and upload orchestration on `ComposerMediaCoordinator`.
extension ComposerMediaCoordinator {
    // MARK: - Direct Upload Orchestration

    /// Reserves slots before `loadTransferable` starts so iCloud photo loads survive draft
    /// adoption, skip cancelled reservations, and cannot exceed `ChatSessionStore.maxAttachments`.
    func handlePickedPhotos(
        _ items: [PhotosPickerItem],
        allowAnyFile: Bool,
        branchId: String? = nil
    ) async {
        let initialOwner = currentOwner(forBranchId: branchId)
        let slotsAvailable = remainingSlots(forBranchId: branchId)
        guard slotsAvailable > 0 else { return }

        let targetBranchParam = Self.branchParam(for: initialOwner)
        clearUploadErrorMessage(forBranchId: targetBranchParam)
        let selected = Array(items.prefix(slotsAvailable))
        var reservations: [(slot: ReservedAttachmentSlot, item: PhotosPickerItem)] = []
        reservations.reserveCapacity(selected.count)

        for (idx, item) in selected.enumerated() {
            let ext = item.supportedContentTypes.first?.preferredFilenameExtension ?? "jpg"
            let slot = ReservedAttachmentSlot(owner: initialOwner, filename: "photo-\(idx + 1).\(ext)")
            assignOwner(initialOwner, for: slot.id)
            reservedSlots.append(slot)
            appendToTrayOrder(slot.id, forBranchId: targetBranchParam)
            reservations.append((slot, item))
        }

        for (slot, item) in reservations {
            guard reservedSlots.contains(where: { $0.id == slot.id }),
                  let preLoadOwner = owner(for: slot.id),
                  preLoadOwner.accountKey == currentAccountKey else {
                reservedSlots.removeAll(where: { $0.id == slot.id })
                releaseAbandonedSlot(slot.id, fallbackOwner: initialOwner)
                continue
            }
            do {
                let rawData = try await item.loadTransferable(type: Data.self)
                let stillReserved = reservedSlots.contains(where: { $0.id == slot.id })
                reservedSlots.removeAll(where: { $0.id == slot.id })
                guard stillReserved,
                      let rawData,
                      let resolvedOwner = owner(for: slot.id),
                      resolvedOwner.accountKey == currentAccountKey else {
                    releaseAbandonedSlot(slot.id, fallbackOwner: preLoadOwner)
                    continue
                }
                let contentType = item.supportedContentTypes.first
                let mimeType = contentType?.preferredMIMEType
                let ext = contentType?.preferredFilenameExtension ?? "jpg"
                await uploadOwnedImageBytes(
                    slotId: slot.id, owner: resolvedOwner, data: rawData,
                    filename: "photo.\(ext)", mimeType: mimeType,
                    utTypeId: contentType?.identifier, allowAnyFile: allowAnyFile
                )
            } catch {
                reservedSlots.removeAll(where: { $0.id == slot.id })
                let resolvedOwner = owner(for: slot.id)
                releaseAbandonedSlot(slot.id, fallbackOwner: resolvedOwner ?? preLoadOwner)
                if let resolvedOwner, resolvedOwner.accountKey == currentAccountKey {
                    setUploadErrorMessage(error.localizedDescription, forBranchId: Self.branchParam(for: resolvedOwner))
                }
            }
        }
    }

    func handlePickedDocuments(
        _ files: [ComposerDocumentPayload],
        allowAnyFile: Bool,
        branchId: String? = nil
    ) async {
        let initialOwner = currentOwner(forBranchId: branchId)
        let slotsAvailable = remainingSlots(forBranchId: branchId)
        guard slotsAvailable > 0 else { return }

        let targetBranchParam = Self.branchParam(for: initialOwner)
        clearUploadErrorMessage(forBranchId: targetBranchParam)
        var reservations: [(slot: ReservedAttachmentSlot, file: ComposerDocumentPayload, isImage: Bool)] = []
        for file in files where reservations.count < slotsAvailable {
            let isImage = ComposerMediaAttachmentValidator.isSupportedChatImage(
                mimeType: file.mimeType,
                filename: file.filename
            )
            if !isImage && !allowAnyFile {
                setUploadErrorMessage(ComposerMediaAttachmentValidator.unsupportedImageMessage, forBranchId: targetBranchParam)
                continue
            }
            let slot = ReservedAttachmentSlot(owner: initialOwner, filename: file.filename)
            assignOwner(initialOwner, for: slot.id)
            reservedSlots.append(slot)
            appendToTrayOrder(slot.id, forBranchId: targetBranchParam)
            reservations.append((slot, file, isImage))
        }

        for (slot, file, isImage) in reservations {
            let stillReserved = reservedSlots.contains(where: { $0.id == slot.id })
            reservedSlots.removeAll(where: { $0.id == slot.id })
            guard stillReserved,
                  let resolvedOwner = owner(for: slot.id),
                  resolvedOwner.accountKey == currentAccountKey else {
                releaseAbandonedSlot(slot.id, fallbackOwner: initialOwner)
                continue
            }
            if isImage {
                await uploadOwnedImageBytes(
                    slotId: slot.id, owner: resolvedOwner, data: file.data,
                    filename: file.filename, mimeType: file.mimeType,
                    utTypeId: file.utTypeIdentifier, allowAnyFile: allowAnyFile
                )
            } else {
                await uploadOwnedGenericFile(slotId: slot.id, owner: resolvedOwner, file: file)
            }
        }
    }

    func uploadImageBytes(
        data: Data,
        filename: String,
        mimeType: String?,
        utTypeId: String?,
        allowAnyFile: Bool,
        branchId: String? = nil
    ) async {
        let owner = currentOwner(forBranchId: branchId)
        guard remainingSlots(forBranchId: branchId) > 0 else { return }
        let slotId = UUID()
        assignOwner(owner, for: slotId)
        appendToTrayOrder(slotId, forBranchId: owner.branchKey == Self.draftBranchKey ? nil : owner.branchKey)
        await uploadOwnedImageBytes(
            slotId: slotId,
            owner: owner,
            data: data,
            filename: filename,
            mimeType: mimeType,
            utTypeId: utTypeId,
            allowAnyFile: allowAnyFile
        )
    }

    func removeAttachment(id: UUID, branchId: String? = nil) {
        let ownerBranch = owner(for: id)?.branchKey ?? Self.normalizedBranchKey(branchId)
        let branchParam: String? = ownerBranch == Self.draftBranchKey ? nil : ownerBranch
        reservedSlots.removeAll(where: { $0.id == id })
        chatStore?.removePendingUpload(id: id)
        chatStore?.removePendingFileUpload(id: id)
        removeQuoted(id: id)
        removeFromTrayOrder(id, forBranchId: branchParam)
        clearOwner(for: id)
        clearUploadErrorMessage(forBranchId: branchParam)
    }

    func retryAttachment(id: UUID, branchId: String? = nil) async {
        guard let chatStore else { return }
        let expectedOwner = currentOwner(forBranchId: branchId)
        if let tagged = owner(for: id), tagged != expectedOwner {
            return
        }
        let targetBranchParam = Self.branchParam(for: expectedOwner)
        clearUploadErrorMessage(forBranchId: targetBranchParam)
        if chatStore.pendingUploads.contains(where: { $0.id == id }) {
            let res = await chatStore.retryPendingUpload(id: id)
            if res == nil, let err = chatStore.errorMessage,
               let resolvedOwner = owner(for: id), resolvedOwner.accountKey == currentAccountKey {
                setUploadErrorMessage(err, forBranchId: Self.branchParam(for: resolvedOwner))
            }
        } else if chatStore.pendingFileUploads.contains(where: { $0.id == id }) {
            let res = await chatStore.retryPendingFileUpload(id: id)
            if res == nil, let err = chatStore.errorMessage,
               let resolvedOwner = owner(for: id), resolvedOwner.accountKey == currentAccountKey {
                setUploadErrorMessage(err, forBranchId: Self.branchParam(for: resolvedOwner))
            }
        }
    }

    func moveAttachment(id: UUID, delta: Int, branchId: String? = nil) {
        var ids = orderedAttachments(forBranchId: branchId).map(\.id)
        guard let idx = ids.firstIndex(of: id) else { return }
        let target = idx + delta
        guard ids.indices.contains(target) else { return }
        ids.swapAt(idx, target)
        setTrayOrder(ids, forBranchId: branchId)
    }

    func clearDelivered(
        ids: Set<UUID>,
        forBranchId originBranchId: String?,
        adoptedBranchId: String? = nil,
        clearUploadError: Bool = true
    ) {
        for id in ids {
            removeQuoted(id: id)
            removeFromTrayOrder(id, forBranchId: originBranchId)
            if let adoptedBranchId, adoptedBranchId != originBranchId {
                removeFromTrayOrder(id, forBranchId: adoptedBranchId)
            }
            clearOwner(for: id)
        }
        if clearUploadError {
            clearUploadErrorMessage(forBranchId: originBranchId)
            if let adoptedBranchId, adoptedBranchId != originBranchId {
                clearUploadErrorMessage(forBranchId: adoptedBranchId)
            }
        }
    }

    // MARK: - Private Helpers

    private static func branchParam(for owner: ComposerUploadOwner) -> String? {
        owner.branchKey == draftBranchKey ? nil : owner.branchKey
    }

    private func uploadOwnedImageBytes(
        slotId: UUID,
        owner initialOwner: ComposerUploadOwner,
        data: Data,
        filename: String,
        mimeType: String?,
        utTypeId: String?,
        allowAnyFile: Bool
    ) async {
        guard let chatStore else { releaseAbandonedSlot(slotId, fallbackOwner: initialOwner); return }
        if !allowAnyFile && !ComposerMediaAttachmentValidator.isSupportedChatImage(mimeType: mimeType, filename: filename) {
            releaseAbandonedSlot(slotId, fallbackOwner: initialOwner)
            if initialOwner.accountKey == currentAccountKey {
                setUploadErrorMessage(ComposerMediaAttachmentValidator.unsupportedImageMessage, forBranchId: Self.branchParam(for: initialOwner))
            }
            return
        }
        let resolvedOwner = owner(for: slotId) ?? initialOwner
        let result = await chatStore.uploadAttachment(
            data: data, filename: filename, mimeType: mimeType,
            utTypeIdentifier: utTypeId, ownerKey: Self.storeOwnerKey(for: resolvedOwner), preferredId: slotId
        )
        finalizeUpload(slotId: slotId, isImage: true, result: result, fallbackOwner: resolvedOwner, chatStore: chatStore)
    }

    private func uploadOwnedGenericFile(
        slotId: UUID,
        owner initialOwner: ComposerUploadOwner,
        file: ComposerDocumentPayload
    ) async {
        guard let chatStore else { releaseAbandonedSlot(slotId, fallbackOwner: initialOwner); return }
        let resolvedOwner = owner(for: slotId) ?? initialOwner
        let result = await chatStore.uploadFileAttachment(
            data: file.data, filename: file.filename, mimeType: file.mimeType,
            ownerKey: Self.storeOwnerKey(for: resolvedOwner), preferredId: slotId
        )
        finalizeUpload(slotId: slotId, isImage: false, result: result, fallbackOwner: resolvedOwner, chatStore: chatStore)
    }

    private func finalizeUpload(
        slotId: UUID,
        isImage: Bool,
        result: MessageAttachment?,
        fallbackOwner: ComposerUploadOwner,
        chatStore: ChatSessionStore
    ) {
        guard let activeOwner = owner(for: slotId), activeOwner.accountKey == currentAccountKey else {
            if isImage { chatStore.removePendingUpload(id: slotId) } else { chatStore.removePendingFileUpload(id: slotId) }
            releaseAbandonedSlot(slotId, fallbackOwner: fallbackOwner)
            return
        }
        let stillTracked = isImage
            ? chatStore.pendingUploads.contains(where: { $0.id == slotId })
            : chatStore.pendingFileUploads.contains(where: { $0.id == slotId })
        if result == nil, !stillTracked {
            releaseAbandonedSlot(slotId, fallbackOwner: activeOwner)
        }
        if result == nil, let err = chatStore.errorMessage {
            setUploadErrorMessage(err, forBranchId: Self.branchParam(for: activeOwner))
        }
    }

    private func releaseAbandonedSlot(_ slotId: UUID, fallbackOwner: ComposerUploadOwner) {
        let branchParam: String? = fallbackOwner.branchKey == Self.draftBranchKey ? nil : fallbackOwner.branchKey
        removeFromTrayOrder(slotId, forBranchId: branchParam)
        clearOwner(for: slotId)
    }
}
