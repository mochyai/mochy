import Foundation

extension ChatSessionStore {
    // MARK: - Message Admission & Sending

    @discardableResult
    public func sendMessage(
        text: String, attachments: [MessageAttachment] = [], selection: RunOverrides? = nil,
        clearComposerDraft: Bool = true, restoreDraftOnFailure: Bool? = nil, admitKey: String? = nil,
        initialEnvironment: InitialBranchEnvironmentRequest? = nil, envPolicy: String? = nil, lockEnv: Bool? = nil
    ) async -> Bool {
        await sendMessageDetailed(
            text: text, attachments: attachments, selection: selection,
            clearComposerDraft: clearComposerDraft, restoreDraftOnFailure: restoreDraftOnFailure, admitKey: admitKey,
            initialEnvironment: initialEnvironment, envPolicy: envPolicy, lockEnv: lockEnv
        ).admitted
    }

    /// Sends or queues a message and returns an explicit `SendMessageResult` separating
    /// server admission success from whether the originating view generation is still active.
    public func sendMessageDetailed(
        text: String, attachments: [MessageAttachment] = [], selection: RunOverrides? = nil,
        clearComposerDraft: Bool = true, restoreDraftOnFailure: Bool? = nil, admitKey: String? = nil,
        initialEnvironment: InitialBranchEnvironmentRequest? = nil, envPolicy: String? = nil, lockEnv: Bool? = nil
    ) async -> SendMessageResult {
        let trimmed = text.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty || !attachments.isEmpty else {
            return SendMessageResult(admitted: false, appliedToCurrentView: false)
        }
        errorMessage = nil
        lastSendWasDefinitiveRejection = false

        let wasDraft = (activeBranchId == nil)
        let targetBranchId = activeBranchId
        let originDraftKey = currentDraftKey
        let capturedDraftVersion = draftSlotsByKey[originDraftKey]?.version ?? 0
        let normalizedAdmitKey = admitKey?.trimmingCharacters(in: .whitespacesAndNewlines)
        let cachedRetryKey = clearComposerDraft
            ? cachedAmbiguousAdmitKey(
                forDraftKey: originDraftKey, version: capturedDraftVersion, text: text, attachments: attachments,
                initialEnvironment: initialEnvironment, envPolicy: envPolicy, lockEnv: lockEnv
            )
            : nil
        let resolvedAdmitKey = (normalizedAdmitKey?.isEmpty == false)
            ? normalizedAdmitKey!
            : (cachedRetryKey ?? UUID().uuidString.lowercased())
        let clientID = "ios-\(resolvedAdmitKey)"
        let capturedScopeEpoch = accountScopeEpoch
        let capturedAccount = currentAccountKey
        let capturedGen = openGeneration
        let capturedNewDraftEpoch = newDraftEpoch
        let messageBody = ChatAPIClient.buildMessagePayload(text: text, attachments: attachments)
        let deliveredImageIds = Set(attachments.compactMap { $0.kind == "image" ? $0.id : nil })
        let deliveredFileIds = Set(attachments.compactMap { $0.kind == "file" ? $0.id : nil })
        let fileAttachments = attachments.filter { $0.kind == "file" }

        if clearComposerDraft {
            guard beginSubmissionAdmission(draftKey: originDraftKey, draftVersion: capturedDraftVersion) else {
                return SendMessageResult(admitted: false, appliedToCurrentView: false)
            }
        }

        let queuing = isStreaming && targetBranchId != nil
        let shouldPreCacheBranchFiles = (targetBranchId != nil && !fileAttachments.isEmpty)
        if targetBranchId != nil {
            inFlightQueuedSubmissions[resolvedAdmitKey] = InFlightQueuedSubmission(
                draftKey: originDraftKey, draftVersion: capturedDraftVersion, text: text,
                clearComposerDraft: clearComposerDraft
            )
        }
        if shouldPreCacheBranchFiles {
            inFlightBranchFileAdmitKeys.insert(resolvedAdmitKey)
            cacheQueuedFileAttachments(fileAttachments, itemId: nil, admitKey: resolvedAdmitKey, branchId: targetBranchId)
        }

        defer {
            if accountScopeEpoch == capturedScopeEpoch {
                inFlightQueuedSubmissions.removeValue(forKey: resolvedAdmitKey)
                inFlightBranchFileAdmitKeys.remove(resolvedAdmitKey)
                if clearComposerDraft {
                    let resolvedOriginKey = (wasDraft ? detachedInFlightDraftKeysByEpoch[capturedNewDraftEpoch] : nil) ?? originDraftKey
                    endSubmissionAdmission(draftKey: resolvedOriginKey, draftVersion: capturedDraftVersion)
                    if wasDraft, resolvedOriginKey != originDraftKey,
                       (draftSlotsByKey[resolvedOriginKey]?.inFlightSubmissionCount ?? 0) == 0 {
                        detachedInFlightDraftKeysByEpoch.removeValue(forKey: capturedNewDraftEpoch)
                        draftSlotsByKey.removeValue(forKey: resolvedOriginKey)
                        onDraftSlotReleased?(resolvedOriginKey)
                    }
                }
            }
        }

        if !queuing {
            messages.append(ChatMessageItem(id: clientID, branchId: targetBranchId, role: .user, content: text, attachments: attachments))
            activeAdmitKey = resolvedAdmitKey; isStreaming = true; isStopping = false; runStartedAt = Date()
        }

        return await withBackgroundTask("mochy.sendMessage") {
            do {
                let admitted: ChatAPIClient.AdmitResponse
                if let branchId = targetBranchId {
                    admitted = try await api.sendToBranch(
                        branchId: branchId, key: resolvedAdmitKey, clientId: clientID,
                        message: messageBody, agent: selection, queue: queuing
                    )
                } else {
                    admitted = try await api.admitNewTree(
                        key: resolvedAdmitKey, clientId: clientID, message: messageBody, agent: selection,
                        environment: initialEnvironment, envPolicy: envPolicy, lockEnv: lockEnv
                    )
                }

                let sameAccountEpoch = accountScopeEpoch == capturedScopeEpoch && currentAccountKey == capturedAccount
                let admittedItemId = admitted.item ?? resolvedAdmitKey
                let admittedAdmitKey = admitted.key ?? resolvedAdmitKey
                let admittedStatus = admitted.status ?? "queued"
                let isAdmittedQueuedActive = admitted.queued && admittedStatus == "queued"
                let wasRecalled = sameAccountEpoch && (
                    isItemRecalled(admittedItemId)
                    || recalledAdmitKeys.contains(resolvedAdmitKey)
                    || recalledAdmitKeys.contains(admittedAdmitKey)
                )
                let wasDelivered = sameAccountEpoch && deliveredInboxItemIds.contains(admittedItemId)

                if sameAccountEpoch {
                    if !admitted.queued { inFlightQueuedSubmissions.removeValue(forKey: resolvedAdmitKey) }
                    if draftSlotsByKey[originDraftKey]?.pendingAmbiguousAdmit?.admitKey == resolvedAdmitKey {
                        setPendingAmbiguousAdmit(nil, forDraftKey: originDraftKey)
                    }
                    if admitted.queued && !isAdmittedQueuedActive {
                        if admittedStatus == "delivered" { deliveredInboxItemIds.insert(admittedItemId) }
                        else if admittedStatus == "withdrawn" || admittedStatus == "cancelled" { markItemRecalled(admittedItemId) }
                    }
                    if isAdmittedQueuedActive && !wasRecalled && !wasDelivered {
                        if !fileAttachments.isEmpty {
                            cacheQueuedFileAttachments(
                                fileAttachments, itemId: admittedItemId, admitKey: admittedAdmitKey,
                                branchId: admitted.branch.isEmpty ? targetBranchId : admitted.branch
                            )
                            if admittedAdmitKey != resolvedAdmitKey {
                                clearCachedQueuedFileAttachments(forItemId: nil, admitKey: resolvedAdmitKey)
                            }
                        }
                    } else if shouldPreCacheBranchFiles {
                        clearCachedQueuedFileAttachments(forItemId: admittedItemId, admitKey: resolvedAdmitKey)
                        if admittedAdmitKey != resolvedAdmitKey {
                            clearCachedQueuedFileAttachments(forItemId: nil, admitKey: admittedAdmitKey)
                        }
                    }
                }

                // Clear draft and delivered uploads when still on the same account epoch and not
                // already recalled. If ⌘N detached this new-draft send into an ephemeral slot,
                // apply the same delta-clear & post-submit transfer semantics from that slot.
                if clearComposerDraft && sameAccountEpoch && !wasRecalled {
                    if !wasDraft || newDraftEpoch == capturedNewDraftEpoch {
                        clearAdmittedDraft(
                            originDraftKey: originDraftKey, wasDraft: wasDraft, admittedBranch: admitted.branch,
                            submittedText: text, capturedDraftVersion: capturedDraftVersion,
                            deliveredImageIds: deliveredImageIds, deliveredFileIds: deliveredFileIds
                        )
                    } else if let ephemeralKey = detachedInFlightDraftKeysByEpoch[capturedNewDraftEpoch] {
                        clearAdmittedDraft(
                            originDraftKey: ephemeralKey, wasDraft: true, admittedBranch: admitted.branch,
                            submittedText: text, capturedDraftVersion: capturedDraftVersion,
                            deliveredImageIds: deliveredImageIds, deliveredFileIds: deliveredFileIds
                        )
                        if !admitted.branch.isEmpty {
                            transferPendingAttachmentOwnership(from: ephemeralKey, to: admitted.branch)
                        }
                    }
                }

                guard sameAccountEpoch, openGeneration == capturedGen else {
                    return SendMessageResult(
                        admitted: true, appliedToCurrentView: false, branchId: admitted.branch,
                        treeId: admitted.tree, runId: admitted.run, queued: admitted.queued, wasRecalled: wasRecalled
                    )
                }

                activeTreeId = admitted.tree
                if wasDraft && !admitted.branch.isEmpty {
                    if clearComposerDraft { transferPendingAttachmentOwnership(from: Self.draftKeyNew, to: admitted.branch) }
                    activeBranchId = admitted.branch; loadedBranchId = admitted.branch; reconciledBranchId = admitted.branch
                    if clearComposerDraft { onDraftAdopted?(admitted.branch) }
                    onBranchOpened?(admitted.branch)
                }

                if admitted.queued {
                    if !queuing { clearProvisionalOptimisticSend(clientID: clientID, admitKey: resolvedAdmitKey) }
                    if isAdmittedQueuedActive {
                        let queuedItem = InboxQueuedItem(
                            item: admittedItemId, branchId: admitted.branch.isEmpty ? (targetBranchId ?? "") : admitted.branch,
                            seq: admitted.seq ?? 0, deliver: admitted.deliver ?? "next_call", status: admittedStatus,
                            key: admittedAdmitKey, messageId: admitted.messageId, text: admitted.message?.text ?? text,
                            images: attachments, queuedAt: admitted.queuedAt ?? Date(), isolated: admitted.isolated ?? false
                        )
                        if !wasRecalled && !wasDelivered && !isItemRecalled(queuedItem.item)
                            && !deliveredInboxItemIds.contains(queuedItem.item)
                            && !inboxItems.contains(where: { $0.item == queuedItem.item }) {
                            inboxMutationSeq &+= 1
                            inboxItemAddedSeqById[queuedItem.item] = inboxMutationSeq
                            inboxItems.append(queuedItem)
                        }
                    } else {
                        let before = inboxItems.count
                        inboxItems.removeAll(where: { $0.item == admittedItemId })
                        inboxItemAddedSeqById.removeValue(forKey: admittedItemId)
                        if inboxItems.count != before { inboxMutationSeq &+= 1 }
                    }
                } else {
                    startStream(branchId: admitted.branch, fromRound: false, cursor: nil, runId: admitted.run)
                }

                return SendMessageResult(
                    admitted: true, appliedToCurrentView: true, branchId: admitted.branch,
                    treeId: admitted.tree, runId: admitted.run, queued: admitted.queued, wasRecalled: wasRecalled
                )
            } catch {
                let sameAccountEpoch = accountScopeEpoch == capturedScopeEpoch && currentAccountKey == capturedAccount
                let isDefinitiveRejection = Self.isDefinitiveNonAdmittedError(error)
                if sameAccountEpoch {
                    lastSendWasDefinitiveRejection = isDefinitiveRejection
                    if shouldPreCacheBranchFiles {
                        if isDefinitiveRejection { clearCachedQueuedFileAttachments(forItemId: nil, admitKey: resolvedAdmitKey) }
                        else { markCachedQueuedFileUncertain(admitKey: resolvedAdmitKey) }
                    }
                    if clearComposerDraft {
                        if isDefinitiveRejection {
                            if draftSlotsByKey[originDraftKey]?.pendingAmbiguousAdmit?.admitKey == resolvedAdmitKey {
                                setPendingAmbiguousAdmit(nil, forDraftKey: originDraftKey)
                            }
                        } else if !wasDraft || newDraftEpoch == capturedNewDraftEpoch {
                            setPendingAmbiguousAdmit(
                                PendingAmbiguousAdmit(
                                    admitKey: resolvedAdmitKey, draftVersion: capturedDraftVersion,
                                    text: text, attachments: attachments,
                                    initialEnvironment: initialEnvironment, envPolicy: envPolicy, lockEnv: lockEnv
                                ),
                                forDraftKey: originDraftKey, expectedVersion: capturedDraftVersion
                            )
                        }
                    }
                }
                if clearComposerDraft && wasDraft && newDraftEpoch != capturedNewDraftEpoch && sameAccountEpoch {
                    recoverOrReleaseDetachedNewDraft(
                        capturedNewDraftEpoch: capturedNewDraftEpoch, text: text,
                        shouldRecover: restoreDraftOnFailure ?? clearComposerDraft,
                        errorMessage: error.localizedDescription,
                        ambiguousAdmitKey: isDefinitiveRejection ? nil : resolvedAdmitKey,
                        attachments: attachments
                    )
                    return SendMessageResult(admitted: false, appliedToCurrentView: false)
                }
                guard sameAccountEpoch, openGeneration == capturedGen else {
                    return SendMessageResult(admitted: false, appliedToCurrentView: false)
                }
                if !queuing { clearProvisionalOptimisticSend(clientID: clientID, admitKey: resolvedAdmitKey) }
                if restoreDraftOnFailure ?? !clearComposerDraft {
                    appendDraftText(text, forBranchId: targetBranchId)
                }
                errorMessage = error.localizedDescription
                return SendMessageResult(admitted: false, appliedToCurrentView: false)
            }
        }
    }

    // MARK: - Queued Inbox Actions

    static func isDefinitiveNonAdmittedError(_ error: Error) -> Bool {
        guard let apiError = error as? MochyAPIError else { return false }
        switch apiError {
        case .notAuthenticated, .invalidRequest: return true
        case .httpStatus(let code, _, _): return (400..<500).contains(code) && code != 408 && code != 429
        case .transport, .decodingFailed: return false
        }
    }

    public static func isRestorableQueuedAttachment(_ attachment: MessageAttachment) -> Bool {
        let hasKey = !(attachment.key?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        if attachment.kind == "file" { return hasKey }
        let hasInline = !(attachment.inlineBase64?.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty ?? true)
        return hasKey || hasInline || ChatAPIClient.isEncodableQuotedAttachmentRef(attachment.quotedRef)
    }

    public static func uniqueRestorableAttachments(
        _ attachments: [MessageAttachment],
        existingIds: Set<String>,
        existingKeys: Set<String>,
        existingQuotedRefs: Set<String> = []
    ) -> [MessageAttachment] {
        var seenIds = existingIds, seenKeys = existingKeys, seenQuotedRefs = existingQuotedRefs
        var unique: [MessageAttachment] = []
        for attachment in attachments where isRestorableQueuedAttachment(attachment) {
            let normId = attachment.id.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let normKey = attachment.key?.trimmingCharacters(in: .whitespacesAndNewlines)
            let normQuotedRef = attachment.quotedRef?.trimmingCharacters(in: .whitespacesAndNewlines)
            if (!normId.isEmpty && seenIds.contains(normId))
                || (normKey.map { !$0.isEmpty && seenKeys.contains($0) } ?? false)
                || (normQuotedRef.map { !$0.isEmpty && seenQuotedRefs.contains($0) } ?? false) {
                continue
            }
            if !normId.isEmpty { seenIds.insert(normId) }
            if let normKey, !normKey.isEmpty { seenKeys.insert(normKey) }
            if let normQuotedRef, !normQuotedRef.isEmpty { seenQuotedRefs.insert(normQuotedRef) }
            unique.append(attachment)
        }
        return unique
    }

    public func sendQueuedNow(itemId: String) async {
        do {
            try await api.setInboxDelivery(itemId: itemId, deliver: "now")
            if let idx = inboxItems.firstIndex(where: { $0.item == itemId }) {
                inboxItems[idx].deliver = "now"
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    public func toggleQueuedItemDelivery(itemId: String, runEnd: Bool? = nil) async {
        guard let idx = inboxItems.firstIndex(where: { $0.item == itemId }) else { return }
        let targetRunEnd = runEnd ?? (inboxItems[idx].deliver != "run_end")
        let nextDeliver = targetRunEnd ? "run_end" : "next_call"
        do {
            try await api.setInboxDelivery(itemId: itemId, deliver: nextDeliver)
            if let currentIdx = inboxItems.firstIndex(where: { $0.item == itemId }) {
                inboxItems[currentIdx].deliver = nextDeliver
            }
        } catch {
            errorMessage = error.localizedDescription
        }
    }

    /// Withdraws a queued turn from the server with single-flight, tombstone, and auth-epoch fencing,
    /// verifying restorable content BEFORE issuing destructive `DELETE /api/inbox/{id}`.
    @discardableResult
    public func withdrawQueued(itemId: String) async -> InboxQueuedItem? {
        guard !isItemRecalled(itemId),
              let rawExisting = inboxItems.first(where: { $0.item == itemId }) else { return nil }
        let existing = attachCachedQueuedFiles(to: rawExisting)
        let hasUnrestorable = existing.images.contains(where: { !Self.isRestorableQueuedAttachment($0) })
        let hasText = !existing.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
        let hasRestorableAttachments = existing.images.contains(where: Self.isRestorableQueuedAttachment)
        guard !hasUnrestorable && (hasText || hasRestorableAttachments) else {
            errorMessage = "该排队消息包含无法取回的附件，已取消撤回"
            return nil
        }
        let targetBranch = existing.branchId.isEmpty ? activeBranchId : existing.branchId
        let targetDraftKey = Self.draftKey(for: targetBranch)
        guard beginRecall(itemId: itemId, branchKey: targetDraftKey) else { return nil }
        let capturedEpoch = accountScopeEpoch
        let capturedAccountKey = currentAccountKey
        defer { if accountScopeEpoch == capturedEpoch { endRecall(itemId: itemId, branchKey: targetDraftKey) } }

        let fitsAttachments = canFitRestoredAttachments?(existing.images, targetBranch)
            ?? fallbackCanFitRestoredAttachments(existing.images, intoBranchId: targetBranch)
        guard fitsAttachments else {
            errorMessage = "当前草稿附件数量将超过 \(Self.maxAttachments) 个上限，请先移除部分附件后再撤回"
            return nil
        }

        do {
            try await api.withdrawInboxItem(itemId: itemId)
            guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccountKey else { return nil }
            markItemRecalled(itemId)
            if let admitKey = existing.key, !admitKey.isEmpty {
                recalledAdmitKeys.insert(admitKey)
                if draftSlotsByKey[targetDraftKey]?.pendingAmbiguousAdmit?.admitKey == admitKey {
                    setPendingAmbiguousAdmit(nil, forDraftKey: targetDraftKey)
                }
            }
            inboxMutationSeq &+= 1
            inboxItemAddedSeqById.removeValue(forKey: itemId)
            inboxItems.removeAll(where: { $0.item == itemId })
            clearCachedQueuedFileAttachments(forItemId: itemId, admitKey: existing.key)

            let matchesUnsettledInFlightDraft: Bool = {
                guard let admitKey = existing.key, !admitKey.isEmpty,
                      let inFlight = inFlightQueuedSubmissions[admitKey],
                      inFlight.clearComposerDraft,
                      inFlight.draftKey == targetDraftKey,
                      let slot = draftSlotsByKey[targetDraftKey] else { return false }
                return slot.version == inFlight.draftVersion && slot.text == inFlight.text
            }()
            let currentDraftTrimmed = (draftSlotsByKey[targetDraftKey]?.text ?? "")
                .trimmingCharacters(in: .whitespacesAndNewlines)
            let existingTrimmed = existing.text.trimmingCharacters(in: .whitespacesAndNewlines)
            let draftAlreadyMatchesExisting = !existingTrimmed.isEmpty && currentDraftTrimmed == existingTrimmed
            if !existing.text.isEmpty && !matchesUnsettledInFlightDraft && !draftAlreadyMatchesExisting {
                prependToDraft(existing.text, forKey: targetDraftKey)
            }
            return existing
        } catch {
            guard accountScopeEpoch == capturedEpoch, currentAccountKey == capturedAccountKey else { return nil }
            errorMessage = error.localizedDescription
            return nil
        }
    }
}
