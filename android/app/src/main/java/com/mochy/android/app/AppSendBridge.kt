package com.mochy.android.app

import android.content.Context
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.DraftSlotHandle
import com.mochy.android.stores.RunAdmissionOutcome
import com.mochy.android.stores.formatDraftOutboundText
import com.mochy.android.transport.http.AuthSnapshot
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.launch

/**
 * Handles scope-, epoch-, and branch-generation-pinned draft submission transactions,
 * complete-payload idempotency keys, atomic first-send branch adoption, fork takeover,
 * recall fencing, and slot-handle attachment uploads pinned to the original [AuthSnapshot].
 */
internal class AppSendBridge(private val container: AppContainer) {
    private data class PinnedActionContext(
        val authSnapshot: AuthSnapshot, val scope: ServerIdentityScope,
        val targetPin: ChatSessionStore.BranchTargetPin, val slotHandle: DraftSlotHandle,
    ) { val authEpoch: Long get() = authSnapshot.epoch }

    private val scope = container.containerScope
    private val accountScopeEpoch = AtomicLong(0L)
    private val queuedSettlementLock = Any()
    private val submitKeyTracker = SubmitIdempotencyTracker()
    private val recallingQueuedTurnIds: MutableSet<String> = ConcurrentHashMap.newKeySet()
    private val recallingBranchKeys: MutableSet<String> = ConcurrentHashMap.newKeySet()
    private val recallJobs = ConcurrentHashMap<String, Job>()
    private val inFlightQueuedSubmissions = ConcurrentHashMap<String, InFlightQueuedSubmission>()

    val sendCompletionSeq: StateFlow<Long> get() = container.chatSessionStore.sendCompletionSeq
    val sendFailureSeq: StateFlow<Long> get() = container.chatSessionStore.sendFailureSeq

    fun onScopeReset() {
        accountScopeEpoch.incrementAndGet()
        val jobs = recallJobs.values.toList()
        recallJobs.clear(); jobs.forEach { it.cancel() }
        recallingQueuedTurnIds.clear(); recallingBranchKeys.clear()
        synchronized(queuedSettlementLock) { inFlightQueuedSubmissions.clear() }
    }

    fun sendOrEnqueueDraft(workMode: WorkMode, lockEnv: Boolean, enqueue: Boolean) {
        val pinned = capturePinnedAction() ?: run { container.chatSessionStore.recordSendSettled(); return }
        val draft = container.draftStore.state.value
        if (!draft.hasSendableContent) { container.chatSessionStore.recordSendSettled(); return }
        validateDraftAttachmentsForSend(draft)?.let { err ->
            container.chatSessionStore.showNotice(err); container.chatSessionStore.recordSendFailure(); return
        }
        val snapshot = container.draftStore.captureSubmissionSnapshot(pinned.scope)
        val content = formatDraftOutboundText(snapshot.text, snapshot.quotedMessagePreview, snapshot.quotedSpaceRefs)
        val selectedAttachments = draft.attachments.filter { it.id in snapshot.attachmentIds }
        val nonImageFiles = selectedAttachments.filterNot { it.isImage }
        val parts = buildOutboundParts(content, selectedAttachments)
        val selection = buildAgentSelectionPayload(workMode)
        val deliverMode = if (enqueue) QueuedDeliveryMode.RUN_END else null
        val existingBranchId = pinned.targetPin.branchId
        val onlineIds = container.environmentsStore.state.value.pairedMachines.filter { it.online }.mapTo(HashSet()) { it.id }
        val initialEnv = if (existingBranchId == null) container.sessionPanelStore.buildInitialEnvironmentForNewTree(lockEnv, onlineIds) else null
        val mountId: String? = null
        val newDraftIdentity = if (existingBranchId == null) "${pinned.targetPin.newDraftEpoch}:${snapshot.slotInstanceId}" else null
        val fingerprint = LogicalSubmitFingerprint(
            pinned.scope, pinned.authEpoch, pinned.targetPin.branchKey, workMode,
            content, parts, selection, mountId, initialEnv, enqueue, deliverMode, lockEnv, newDraftIdentity,
        )
        val acquired = submitKeyTracker.acquire(fingerprint)
        val sendEpoch = accountScopeEpoch.get()
        val inFlightEntry = if (existingBranchId != null) InFlightQueuedSubmission(
            pinned.scope, pinned.authEpoch, snapshot.branchKey, snapshot.version, content, snapshot,
        ) else null
        val didRegister = inFlightEntry != null && inFlightQueuedSubmissions.putIfAbsent(acquired.idemKey, inFlightEntry) == null
        val preCachedFiles = existingBranchId != null && nonImageFiles.isNotEmpty() && didRegister
        if (preCachedFiles) container.chatSessionStore.cacheQueuedFileAttachments(acquired.idemKey, null, nonImageFiles, existingBranchId)
        val newDraftHandoffId = if (existingBranchId == null) container.chatSessionStore.beginNewDraftHandoff() else null

        scope.launch {
            var handoffReleased = false
            fun releaseNewDraftHandoff() {
                if (!handoffReleased && newDraftHandoffId != null) {
                    handoffReleased = true; container.chatSessionStore.endNewDraftHandoff(newDraftHandoffId)
                }
            }
            fun recoverDetachedIfNeeded() {
                if (snapshot.branchKey == NEW_CONVERSATION_DRAFT_KEY) container.draftStore.recoverDetachedNewDraftIfNeeded(pinned.slotHandle)
            }
            try {
                if (existingBranchId != null) {
                    container.sessionPanelStore.awaitPendingEnvironmentMutation()
                }
                if (!isDispatchCurrent(pinned)) {
                    if (isSendCurrent(pinned, sendEpoch)) {
                        if (preCachedFiles) container.chatSessionStore.clearQueuedFileAttachments(acquired.idemKey)
                        recoverDetachedIfNeeded()
                    }
                    submitKeyTracker.release(fingerprint, acquired.idemKey, RunAdmissionOutcome.Aborted, acquired.isIdenticalRetry)
                    container.chatSessionStore.recordSendSettled()
                    return@launch
                }
                val outcome = container.chatSessionStore.sendMessageWithOutcome(
                    content = content, parts = parts, agent = selection, mount = mountId, environment = initialEnv,
                    queue = enqueue, deliver = deliverMode, lockEnv = if (lockEnv) true else null,
                    idempotencyKey = acquired.idemKey, shouldDispatch = { isDispatchCurrent(pinned) },
                    expectedBranch = pinned.targetPin, authSnapshot = pinned.authSnapshot,
                )
                submitKeyTracker.release(fingerprint, acquired.idemKey, outcome, acquired.isIdenticalRetry)
                if (outcome is RunAdmissionOutcome.Duplicate) {
                    if (preCachedFiles && isSendCurrent(pinned, sendEpoch)) container.chatSessionStore.clearQueuedFileAttachments(acquired.idemKey)
                    return@launch
                }
                val admittedResult = when (outcome) {
                    is RunAdmissionOutcome.Accepted -> outcome.result
                    is RunAdmissionOutcome.Stale -> if (outcome.admitted) outcome.result else null
                    else -> null
                }
                if (admittedResult == null || !isSendCurrent(pinned, sendEpoch)) {
                    if (isSendCurrent(pinned, sendEpoch)) {
                        if (preCachedFiles) when {
                            outcome is RunAdmissionOutcome.Aborted || (outcome is RunAdmissionOutcome.Failed && outcome.definitiveRejection) ->
                                container.chatSessionStore.clearQueuedFileAttachments(acquired.idemKey)
                            outcome is RunAdmissionOutcome.Failed -> container.chatSessionStore.markQueuedFileAttachmentsUncertain(acquired.idemKey)
                        }
                        recoverDetachedIfNeeded()
                    }
                    return@launch
                }
                var adoptedBranch: String? = null
                synchronized(queuedSettlementLock) {
                    if (!isSendCurrent(pinned, sendEpoch)) return@launch
                    if (container.chatSessionStore.isQueuedTurnRecalled(admittedResult.itemId, acquired.idemKey)) {
                        container.chatSessionStore.clearQueuedFileAttachments(acquired.idemKey, admittedResult.itemId)
                        if (didRegister) inFlightQueuedSubmissions.remove(acquired.idemKey, inFlightEntry)
                        return@launch
                    }
                    if (admittedResult.queued && nonImageFiles.isNotEmpty()) {
                        val resolvedBranch = admittedResult.branchId.takeIf { it.isNotBlank() } ?: existingBranchId
                        container.chatSessionStore.cacheQueuedFileAttachments(acquired.idemKey, admittedResult.itemId, nonImageFiles, resolvedBranch)
                    } else container.chatSessionStore.clearQueuedFileAttachments(acquired.idemKey, admittedResult.itemId)
                    val createdBranch = admittedResult.branchId.takeIf { it.isNotBlank() && snapshot.branchKey == NEW_CONVERSATION_DRAFT_KEY }
                    val settlement = container.draftStore.settleSubmittedDraft(
                        snapshot, pinned.slotHandle, adoptedBranchId = createdBranch, adoptIfChanged = createdBranch != null,
                    )
                    adoptedBranch = createdBranch?.takeIf {
                        !settlement.wasDetached && settlement.adoptedActiveSlot && outcome is RunAdmissionOutcome.Accepted
                    }
                    if (adoptedBranch != null) {
                        container.sessionPanelStore.commitNewTreeEnvironment(adoptedBranch!!, admittedResult.treeId, lockEnv, initialEnv)
                    } else if (createdBranch != null && !settlement.wasDetached) {
                        container.sessionPanelStore.resetDraftEnvironment()
                    }
                    releaseNewDraftHandoff()
                    if (didRegister) inFlightQueuedSubmissions.remove(acquired.idemKey, inFlightEntry)
                }
                adoptedBranch?.let { branchId ->
                    val nav = container.navigationState.state.value
                    if (nav.activeBranchId == null && (nav.isComposingNewDraft || nav.isRegularShellActive) &&
                        container.chatSessionStore.state.value.branchId == branchId &&
                        container.draftStore.state.value.activeBranchKey == branchId
                    ) container.navigationState.adoptDraftToBranch(branchId)
                }
            } finally {
                releaseNewDraftHandoff()
                if (didRegister) synchronized(queuedSettlementLock) { inFlightQueuedSubmissions.remove(acquired.idemKey, inFlightEntry) }
            }
        }
    }

    fun regenerateMessage(message: ChatMessage, workMode: WorkMode) {
        val pinned = capturePinnedAction() ?: return
        val selection = buildAgentSelectionPayload(workMode)
        scope.launch {
            if (!isDispatchCurrent(pinned)) return@launch
            val newBranchId = container.chatSessionStore.regenerate(
                atNo = message.seqNo.takeIf { it > 0L }, agent = selection, mount = null,
                shouldDispatch = { isDispatchCurrent(pinned) }, expectedBranch = pinned.targetPin, authSnapshot = pinned.authSnapshot,
            )
            if (!newBranchId.isNullOrBlank() && newBranchId != pinned.targetPin.branchKey &&
                isAuthCurrent(pinned) && container.chatSessionStore.state.value.branchId == newBranchId &&
                activeNavBranchKey() == pinned.targetPin.branchKey
            ) {
                container.draftStore.loadDraft(pinned.scope, newBranchId)
                container.sessionPanelStore.loadBranchEnvironmentAsync(newBranchId)
                container.navigationState.openConversation(newBranchId)
            }
        }
    }

    fun continueBranchRun(workMode: WorkMode, switchChannel: Boolean = false, channelId: String? = null) {
        val pinned = capturePinnedAction() ?: return
        val selection = buildAgentSelectionPayload(workMode)
        scope.launch {
            if (!isDispatchCurrent(pinned)) return@launch
            container.chatSessionStore.continueRun(
                agent = selection, mount = null, switchChannel = switchChannel,
                channel = channelId?.takeIf { it.isNotBlank() }, shouldDispatch = { isDispatchCurrent(pinned) },
                expectedBranch = pinned.targetPin, authSnapshot = pinned.authSnapshot,
            )
        }
    }

    /**
     * Executes queued-turn recall (`DELETE /api/inbox/{id}` + draft restore) on
     * [AppContainer.containerScope], fenced by [accountScopeEpoch] and in-flight queued tracking
     * so account switches cancel stale recalls and pre-POST recalls never duplicate draft text.
     */
    fun recallQueuedTurn(turn: QueuedTurn): Job? {
        val itemId = turn.id.trim()
        if (itemId.isEmpty()) return null
        val reconciled = container.chatSessionStore.reconcileQueuedTurn(turn) ?: return null
        if (reconciled.hasUnrestorableAttachments || (reconciled.text.isBlank() && reconciled.attachments.isEmpty())) {
            container.chatSessionStore.showNotice("该排队消息含无法恢复的附件或空内容，已保留原记录")
            return null
        }
        val recallEpoch = accountScopeEpoch.get()
        val pinned = capturePinnedUploadAction() ?: return null
        val targetBranchKey = reconciled.branchId.takeIf { it.isNotBlank() } ?: pinned.targetPin.branchKey
        if (!recallingBranchKeys.add(targetBranchKey)) return null
        if (!recallingQueuedTurnIds.add(itemId)) { recallingBranchKeys.remove(targetBranchKey); return null }
        val submissionKey = reconciled.submissionKey?.trim()?.takeIf { it.isNotEmpty() }
        val jobRef = AtomicReference<Job?>(null)
        val job = scope.launch {
            try {
                if (accountScopeEpoch.get() != recallEpoch || !isAuthCurrent(pinned)) return@launch
                if (reconciled.attachments.any { it.isImage }) {
                    val maxImages = resolveRecallMaxImages(
                        container.draftStore.state.value, container.agentCatalogStore.state.value, container.chatSessionStore.state.value.activeSelection,
                    )
                    if (container.draftStore.mergedRecalledImageCount(pinned.scope, targetBranchKey, reconciled.attachments) > maxImages) {
                        container.chatSessionStore.showNotice("草稿图片已达上限（最多 $maxImages 张），请先移除部分图片再撤回")
                        return@launch
                    }
                }
                val inFlightBeforeRecall = submissionKey?.let { inFlightQueuedSubmissions[it] }
                val withdrawn = container.chatSessionStore.withdrawQueuedTurn(itemId, submissionKey = submissionKey)
                if (!withdrawn) return@launch
                synchronized(queuedSettlementLock) {
                    if (accountScopeEpoch.get() != recallEpoch || !isAuthCurrent(pinned)) return@launch
                    submissionKey?.let { submitKeyTracker.retireKey(pinned.scope, pinned.authEpoch, it) }
                    val inFlight = submissionKey?.let { inFlightQueuedSubmissions[it] } ?: inFlightBeforeRecall
                    container.chatSessionStore.clearQueuedFileAttachments(submissionKey.orEmpty(), itemId)
                    val sameOrigin = inFlight != null && inFlight.scope == pinned.scope && inFlight.branchKey == targetBranchKey
                    val originStillIntact = sameOrigin && container.draftStore.matchesUnchangedSubmission(inFlight!!.snapshot)
                    if (!originStillIntact) {
                        container.draftStore.restoreQueuedInputForBranch(
                            scope = pinned.scope, branchKey = targetBranchKey,
                            text = reconciled.text, attachments = reconciled.attachments,
                            skipTextIfTrimmedEquals = if (sameOrigin) inFlight!!.content else null,
                        )
                    }
                }
            } finally {
                if (accountScopeEpoch.get() == recallEpoch) {
                    recallingQueuedTurnIds.remove(itemId); recallingBranchKeys.remove(targetBranchKey)
                }
                jobRef.get()?.let { recallJobs.remove(itemId, it) }
            }
        }
        jobRef.set(job)
        if (accountScopeEpoch.get() != recallEpoch) job.cancel() else recallJobs[itemId] = job
        return job
    }

    /** Launches store-scoped submission of [DraftUiState.pendingFork] on [AppContainer.containerScope]. */
    fun submitPendingFork(workMode: WorkMode): Job = scope.launch {
        val pf = container.draftStore.state.value.pendingFork ?: return@launch
        forkAndSendMessageAwait(
            fromNodeId = pf.parentNodeId, fromNo = pf.parentNo, content = pf.text,
            attachments = pf.attachments, workMode = workMode, fromRoot = pf.fromRoot,
            expectedDraftId = pf.draftInstanceId, expectedDraftRevision = pf.revision,
        )
    }

    /** Submits a fork with strictly mutually exclusive `(from, from_no, from_root)` coordinates. */
    internal suspend fun forkAndSendMessageAwait(
        fromNodeId: String?, fromNo: Long?, content: String, workMode: WorkMode,
        fromRoot: Boolean = false, idempotencyKey: String? = null,
        attachments: List<DraftAttachment> = emptyList(),
        expectedDraftId: String? = null, expectedDraftRevision: Long? = null,
    ): Boolean {
        val trimmed = content.trim()
        if (trimmed.isEmpty() && attachments.isEmpty()) return false
        val pinned = capturePinnedAction() ?: return false
        if (container.chatSessionStore.isForkSubmitting(pinned.targetPin.branchKey)) return false
        val resolvedTarget = resolveForkTarget(fromNodeId, fromNo, fromRoot, container.chatSessionStore.state.value.messages)
            ?: run { container.chatSessionStore.showNotice("无法识别分叉目标节点，请刷新后重试"); return false }
        val selection = buildAgentSelectionPayload(workMode)
        val mountId: String? = null
        val parts = buildOutboundParts(trimmed, attachments)
        val fingerprint = ForkSubmitFingerprint(
            pinned.scope, pinned.authEpoch, pinned.targetPin.branchKey,
            resolvedTarget.fromNodeId, resolvedTarget.fromNo, resolvedTarget.fromRoot,
            trimmed, parts, selection, mountId,
        )
        val explicitKey = idempotencyKey?.takeIf { it.isNotBlank() }
        val acquired = if (explicitKey == null) submitKeyTracker.acquire(fingerprint) else null
        val effectiveKey = explicitKey ?: acquired!!.idemKey
        if (!isDispatchCurrent(pinned)) {
            if (acquired != null) submitKeyTracker.release(fingerprint, effectiveKey, RunAdmissionOutcome.Aborted, acquired.isIdenticalRetry)
            return false
        }
        val outcome = container.chatSessionStore.forkAndSendWithOutcome(
            content = trimmed, parts = parts, fromNodeId = resolvedTarget.fromNodeId,
            fromNo = resolvedTarget.fromNo, fromRoot = resolvedTarget.fromRoot,
            agent = selection, mount = mountId, idempotencyKey = effectiveKey,
            shouldDispatch = { isDispatchCurrent(pinned) }, expectedBranch = pinned.targetPin, authSnapshot = pinned.authSnapshot,
        )
        if (acquired != null) submitKeyTracker.release(fingerprint, effectiveKey, outcome, acquired.isIdenticalRetry)
        if (!isAuthCurrent(pinned)) return false
        if (outcome is RunAdmissionOutcome.Stale) {
            if (outcome.admitted && expectedDraftId != null && expectedDraftRevision != null) {
                container.draftStore.clearPendingForkIfMatching(pinned.scope, pinned.targetPin.branchKey, expectedDraftId, expectedDraftRevision)
            }
            return false
        }
        if (outcome !is RunAdmissionOutcome.Accepted) return false
        val newBranch = outcome.result.branchId.takeIf { it.isNotBlank() } ?: return false
        if (container.chatSessionStore.state.value.branchId != newBranch) return false
        if (expectedDraftId != null && expectedDraftRevision != null) {
            container.draftStore.clearPendingForkIfMatching(pinned.scope, pinned.targetPin.branchKey, expectedDraftId, expectedDraftRevision)
        } else container.draftStore.clearPendingFork()
        container.draftStore.loadDraft(pinned.scope, newBranch)
        container.sessionPanelStore.loadBranchEnvironmentAsync(newBranch)
        container.navigationState.openConversation(newBranch)
        return true
    }

    fun addLocalAttachment(context: Context, attachment: DraftAttachment) {
        val pinned = capturePinnedUploadAction() ?: return
        if (!attachment.remoteRef.isNullOrBlank() || !attachment.cloudSpacePath.isNullOrBlank()) {
            container.draftStore.addAttachmentToActiveSlot(pinned.scope, attachment); return
        }
        val localUri = attachment.localUri?.takeIf { it.isNotBlank() } ?: run {
            container.draftStore.addAttachmentToActiveSlot(pinned.scope, attachment.copy(uploadProgress = null, uploadError = "无法读取本地附件"))
            return
        }
        val uploadHandle = container.draftStore.addAttachmentToActiveSlot(pinned.scope, attachment.copy(uploadProgress = 0.1f, uploadError = null))
        uploadAttachmentAsync(context.applicationContext, pinned.copy(slotHandle = uploadHandle), attachment.id, localUri, attachment.name, attachment.mimeType)
    }

    fun retryAttachmentUpload(context: Context, attachmentId: String) {
        val pinned = capturePinnedUploadAction() ?: return
        val target = container.draftStore.state.value.attachments.firstOrNull { it.id == attachmentId } ?: return
        val localUri = target.localUri?.takeIf { it.isNotBlank() } ?: return
        container.draftStore.updateAttachment(pinned.slotHandle, attachmentId) { it.copy(uploadProgress = 0.1f, uploadError = null) }
        uploadAttachmentAsync(context.applicationContext, pinned, target.id, localUri, target.name, target.mimeType)
    }

    private fun uploadAttachmentAsync(
        appContext: Context, pinned: PinnedActionContext, attachmentId: String,
        localUri: String, fileName: String, mimeType: String,
    ) {
        scope.launch {
            uploadPinnedDraftAttachment(
                appContext, container.chatAttachmentClient, container.draftStore, pinned.slotHandle,
                pinned.authSnapshot, attachmentId, localUri, fileName, mimeType, isAuthCurrent = { isAuthCurrent(pinned) },
            )
        }
    }

    private fun capturePinnedUploadAction(): PinnedActionContext? {
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val activeScope = snapshot.scope ?: return null
        return PinnedActionContext(snapshot, activeScope, container.chatSessionStore.captureBranchTarget(), container.draftStore.captureSlotHandle(activeScope))
    }

    private fun capturePinnedAction(): PinnedActionContext? {
        val pinned = capturePinnedUploadAction() ?: return null
        val navKey = activeNavBranchKey()
        if (navKey != pinned.targetPin.branchKey || navKey != pinned.slotHandle.branchKey) {
            Log.w(TAG, "Refusing dispatch: target mismatch nav=$navKey chat=${pinned.targetPin.branchKey} draft=${pinned.slotHandle.branchKey}")
            return null
        }
        return pinned
    }

    private fun activeNavBranchKey(): String = container.navigationState.state.value.activeBranchId?.takeIf { it.isNotBlank() } ?: NEW_CONVERSATION_DRAFT_KEY
    private fun isAuthCurrent(pinned: PinnedActionContext): Boolean = container.appSessionStore.authEpoch == pinned.authEpoch && container.appSessionStore.state.value.activeScope == pinned.scope
    private fun isSendCurrent(pinned: PinnedActionContext, sendEpoch: Long): Boolean = isAuthCurrent(pinned) && accountScopeEpoch.get() == sendEpoch
    private fun isDispatchCurrent(pinned: PinnedActionContext): Boolean = isAuthCurrent(pinned) && container.chatSessionStore.isBranchTargetCurrent(pinned.targetPin) && activeNavBranchKey() == pinned.targetPin.branchKey && container.draftStore.state.value.activeBranchKey == pinned.targetPin.branchKey
    private fun buildAgentSelectionPayload(workMode: WorkMode): AgentSelectionPayload = buildAgentSelectionPayload(container.draftStore.state.value, container.agentCatalogStore.state.value, workMode, container.chatSessionStore.state.value.activeSelection)

    private companion object { const val TAG = "AppSendBridge" }
}
