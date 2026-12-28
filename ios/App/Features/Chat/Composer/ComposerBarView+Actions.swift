import MochyCore
import PhotosUI
import SwiftUI
import UniformTypeIdentifiers

extension ComposerBarView {
    // MARK: - Media Coordinator Queries

    var orderedEntries: [ComposerOrderedAttachment] {
        guard hasValidMediaTarget else { return [] }
        return mediaCoordinator.orderedAttachments(forBranchId: activeMediaBranchId)
    }

    var readyAttachments: [MessageAttachment] {
        guard hasValidMediaTarget else { return [] }
        return mediaCoordinator.readyAttachments(forBranchId: activeMediaBranchId)
    }

    var remainingSlots: Int {
        guard hasValidMediaTarget else { return 0 }
        return mediaCoordinator.remainingSlots(forBranchId: activeMediaBranchId)
    }

    var hasUploadingAttachments: Bool {
        guard hasValidMediaTarget else { return false }
        return mediaCoordinator.hasUploadingAttachments(forBranchId: activeMediaBranchId)
    }

    var hasFailedAttachments: Bool {
        guard hasValidMediaTarget else { return false }
        return mediaCoordinator.hasFailedAttachments(forBranchId: activeMediaBranchId)
    }

    // MARK: - Scope Binding & Attachment Picker Actions

    func setActiveUploadError(_ message: String?) {
        guard hasValidMediaTarget else { return }
        mediaCoordinator.setUploadErrorMessage(message, forBranchId: activeMediaBranchId)
    }

    func beginPickerSession() {
        guard hasValidMediaTarget else {
            pendingPickerScope = nil
            return
        }
        pendingPickerScope = mediaCoordinator.captureUploadScope(branchId: activeMediaBranchId)
    }

    func consumePickerScope() -> ComposerUploadScope? {
        defer { pendingPickerScope = nil }
        guard hasValidMediaTarget,
              let scope = pendingPickerScope,
              mediaCoordinator.isUploadScopeCurrent(scope, currentBranchId: activeMediaBranchId) else {
            return nil
        }
        return scope
    }

    func invalidatePendingMediaScope(markUserBlur: Bool) {
        mediaCoordinator.invalidateUploadScope()
        pendingPickerScope = nil
        if markUserBlur {
            userBlurredDuringSend = true
        }
    }

    func handleActiveBranchChange(from oldBranch: String?, to newBranch: String?) {
        // Draft first-send adopts a real branch (`nil -> adoptedBranchId`) without invalidating
        // uploads or blurring the composer. Only invalidate on genuine branch switches.
        guard oldBranch != newBranch, !(oldBranch == nil && newBranch != nil) else { return }
        invalidatePendingMediaScope(markUserBlur: true)
    }

    func handleAccountKeyChange(from oldKey: String?, to newKey: String?) {
        guard oldKey != nil, oldKey != newKey else { return }
        invalidatePendingMediaScope(markUserBlur: true)
    }

    func handlePickedPhotos(_ picked: [PhotosPickerItem]) {
        guard consumePickerScope() != nil else { return }
        let allowAny = allowAnyFile
        let targetBranch = activeMediaBranchId
        Task {
            await mediaCoordinator.handlePickedPhotos(
                picked,
                allowAnyFile: allowAny,
                branchId: targetBranch
            )
        }
    }

    func handlePickedCamera(data: Data, filename: String, mime: String) {
        guard consumePickerScope() != nil else { return }
        let allowAny = allowAnyFile
        let targetBranch = activeMediaBranchId
        Task {
            await mediaCoordinator.uploadImageBytes(
                data: data,
                filename: filename,
                mimeType: mime,
                utTypeId: UTType.jpeg.identifier,
                allowAnyFile: allowAny,
                branchId: targetBranch
            )
        }
    }

    func handlePickedDocuments(_ files: [ComposerDocumentPayload], readError: String?) {
        guard consumePickerScope() != nil else { return }
        let allowAny = allowAnyFile
        let targetBranch = activeMediaBranchId
        Task {
            await mediaCoordinator.handlePickedDocuments(
                files,
                allowAnyFile: allowAny,
                branchId: targetBranch
            )
            if let readError, mediaCoordinator.uploadErrorMessage(forBranchId: targetBranch) == nil {
                mediaCoordinator.setUploadErrorMessage(readError, forBranchId: targetBranch)
            }
        }
    }

    // MARK: - Send, Paste & Edit Actions (Keeps Keyboard Open On Send)

    func pasteClipboardImage() {
        guard hasValidMediaTarget, !isPastingImage, remainingSlots > 0, !chat.isStreaming else { return }
        let targetBranch = activeMediaBranchId
        let scope = mediaCoordinator.captureUploadScope(branchId: targetBranch)
        let allowAny = allowAnyFile
        isPastingImage = true
        Task {
            defer { isPastingImage = false }
            guard let pasted = await ClipboardImageReader.readFirstImage() else {
                hasClipboardImage = false
                return
            }
            guard hasValidMediaTarget,
                  mediaCoordinator.isUploadScopeCurrent(scope, currentBranchId: activeMediaBranchId),
                  remainingSlots > 0,
                  !chat.isStreaming else {
                return
            }
            tactile.branchSwitchTick()
            await mediaCoordinator.uploadImageBytes(
                data: pasted.data,
                filename: pasted.filename,
                mimeType: pasted.mimeType,
                utTypeId: pasted.utTypeId,
                allowAnyFile: allowAny,
                branchId: targetBranch
            )
        }
    }

    func sendCurrentDraft() {
        guard !isCoveredByOverlayMaster else {
            isFieldFocused = false
            return
        }
        guard !isDraftSubmissionInFlight else { return }
        guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
        let text = chat.draftText
        let attachments = readyAttachments
        let deliveredIds = Set(attachments.compactMap { UUID(uuidString: $0.id) })
        let hasValidContent = isPureImageModel
            ? !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            : (!text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || !attachments.isEmpty)
        guard hasValidContent, !hasUploadingAttachments, !hasFailedAttachments else { return }

        let sendToken = UUID()
        activeSendToken = sendToken
        isSubmittingSend = true
        let keepKeyboardOpen = isFieldFocused
        let originBranchId = chat.activeBranchId
        let capturedNewDraftEpoch = chat.newDraftEpoch
        let sendScope = mediaCoordinator.captureUploadScope(branchId: originBranchId)
        userBlurredDuringSend = false
        tactile.sendLanding()
        sound.playSendPop()
        let overrides = responder.buildSelectionOverrides()
        let presetLocked = originBranchId == nil
            ? coordinator.sessionPanel.presetLockActive(responder: responder, admin: settingsAdminStore)
            : false
        let effectiveDraftLocked = coordinator.sessionPanel.hasUserToggledDraftLock
            ? coordinator.sessionPanel.draftEnvLocked
            : presetLocked
        if originBranchId == nil && !coordinator.sessionPanel.hasUserToggledDraftLock {
            coordinator.sessionPanel.draftEnvLocked = effectiveDraftLocked
        }
        let initialEnv = originBranchId == nil
            ? coordinator.sessionPanel.pendingInitialEnvironment(environments: environmentsStore)
            : nil
        let initialLockEnv: Bool? = originBranchId == nil
            ? (coordinator.sessionPanel.hasUserToggledDraftLock ? coordinator.sessionPanel.draftEnvLocked : (presetLocked ? true : nil))
            : nil
        if keepKeyboardOpen { isFieldFocused = true }

        Task {
            defer {
                if activeSendToken == sendToken {
                    isSubmittingSend = false
                    activeSendToken = nil
                }
            }
            let result = await chat.sendMessageDetailed(
                text: text,
                attachments: attachments,
                selection: overrides,
                initialEnvironment: initialEnv,
                lockEnv: initialLockEnv
            )
            let sameNewDraftEpoch = originBranchId != nil || chat.newDraftEpoch == capturedNewDraftEpoch
            if result.admitted {
                if originBranchId == nil && sameNewDraftEpoch && !result.wasRecalled {
                    if result.appliedToCurrentView, let adoptedBranch = result.branchId, !adoptedBranch.isEmpty {
                        coordinator.sessionPanel.commitDraftEnvironment(
                            branchId: adoptedBranch,
                            treeId: result.treeId ?? "",
                            environments: environmentsStore,
                            initialEnv: initialEnv,
                            locked: effectiveDraftLocked
                        )
                    } else {
                        coordinator.sessionPanel.resetDraftEnvironment()
                    }
                }
                if sameNewDraftEpoch && !result.wasRecalled {
                    mediaCoordinator.clearDelivered(
                        ids: deliveredIds,
                        forBranchId: originBranchId,
                        adoptedBranchId: result.appliedToCurrentView ? result.branchId : nil,
                        clearUploadError: true
                    )
                }
                if result.appliedToCurrentView {
                    responder.clearDraftRouteHint()
                }
            }
            let sameOrAdmittedDraft = mediaCoordinator.currentAccountKey == sendScope.accountKey
                && sameNewDraftEpoch
                && (ComposerMediaCoordinator.normalizedBranchKey(chat.activeBranchId) == sendScope.branchKey
                    || (result.appliedToCurrentView && originBranchId == nil && chat.activeBranchId != nil))
            if keepKeyboardOpen
                && !isCoveredByOverlayMaster
                && !isFieldFocused
                && !userBlurredDuringSend
                && !showingResponderPopover
                && sameOrAdmittedDraft {
                isFieldFocused = true
            }
        }
    }

    func submitEditedMessage() {
        guard !isCoveredByOverlayMaster else {
            isFieldFocused = false
            return
        }
        guard !isDraftSubmissionInFlight else { return }
        guard !MochyInputCompositionGuard.isFirstResponderComposing else { return }
        guard let message = editingMessage,
              let editBranchKey = coordinator.editBranchKey else { return }
        let trimmed = editText.trimmingCharacters(in: .whitespacesAndNewlines)
        let attachments = readyAttachments
        guard !trimmed.isEmpty || !attachments.isEmpty else { return }
        guard !hasUploadingAttachments, !hasFailedAttachments else { return }

        let originBranchId = coordinator.editingOriginBranchId ?? chat.activeBranchId
        guard !chat.isSubmittingFork(forBranchId: originBranchId),
              chat.beginForkSubmission(forBranchId: editBranchKey) else { return }
        isSubmittingSend = true
        tactile.sendLanding()
        sound.playSendPop()

        Task {
            defer {
                chat.endForkSubmission(forBranchId: editBranchKey)
                isSubmittingSend = false
            }
            // Isolated edit submission: never send or clear normal composer draft attachments.
            _ = await onSubmitEdit(message, trimmed, attachments) // Admission result handled inside onSubmitEdit
        }
    }
}
