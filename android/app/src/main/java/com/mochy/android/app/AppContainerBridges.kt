package com.mochy.android.app

import android.content.Context
import android.content.Intent
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.decodeInlineImageDataUriBytes
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.features.chat.share.ChatShareLongImageRenderer
import com.mochy.android.features.chat.share.ShareImageRenderRequest
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.stores.ShareExportState
import com.mochy.android.stores.inflightNewDraftKey
import com.mochy.android.transport.http.ApiError
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * Slim L4 bridge facade owning navigation/branch actions with synchronous selection-generation
 * fencing, `@space` quoting, and media loading, while delegating send transactions to
 * [AppSendBridge] and inbound routing to [AppInboundRouter].
 */
internal class AppContainerBridges(
    private val container: AppContainer,
    pendingShareQueue: PendingInboundShareQueue,
) {
    private val scope = container.containerScope
    private val branchSelectionGeneration = AtomicLong(0L)
    private val submittingSaveAgentIds: MutableSet<String> = ConcurrentHashMap.newKeySet()
    private val shareRenderJobs = ConcurrentHashMap<String, Job>()
    private val shareExportActionJobs = ConcurrentHashMap<String, Job>()
    private val inFlightShareExportKeys: MutableSet<String> = ConcurrentHashMap.newKeySet()
    private val sendBridge = AppSendBridge(container)
    private val inboundRouter = AppInboundRouter(
        container = container,
        sendBridge = sendBridge,
        openConversation = ::openConversation,
        openNewDraft = ::openNewDraft,
        pendingShareQueue = pendingShareQueue,
    )

    fun onScopeReset() {
        branchSelectionGeneration.incrementAndGet()
        sendBridge.onScopeReset()
        submittingSaveAgentIds.clear()
        shareRenderJobs.values.forEach { it.cancel() }; shareRenderJobs.clear()
        shareExportActionJobs.values.forEach { it.cancel() }; shareExportActionJobs.clear()
        inFlightShareExportKeys.clear()
    }

    fun findBranchSummary(branchId: String): BranchSummary? =
        container.conversationListStore.state.value.conversations.asSequence()
            .flatMap { it.branches.asSequence() }.firstOrNull { it.id == branchId }

    fun openConversation(branchId: String) {
        val trimmed = branchId.trim(); if (trimmed.isEmpty()) return
        val selectionGen = branchSelectionGeneration.incrementAndGet()
        val pinnedEpoch = container.appSessionStore.authEpoch
        val activeScope = container.appSessionStore.state.value.activeScope
        val branchSummary = findBranchSummary(trimmed)
        val branchChanged = container.chatSessionStore.state.value.branchId != trimmed
        container.navigationState.openConversation(trimmed)
        container.conversationMapStore.closeMap()
        if (branchChanged) container.sessionPanelStore.dismissAndClear()
        container.sessionPanelStore.loadBranchEnvironmentAsync(trimmed)
        if (activeScope != null) container.draftStore.loadDraft(activeScope, trimmed)
        scope.launch {
            if (!isSelectionCurrent(selectionGen, activeScope, pinnedEpoch)) return@launch
            val opened = container.chatSessionStore.openBranch(
                branchId = trimmed, branchTitle = branchSummary?.title.orEmpty(),
                treeId = branchSummary?.treeId, isKnownRunning = branchSummary?.isActivelyRunning() == true,
            )
            if (opened && isSelectionCurrent(selectionGen, activeScope, pinnedEpoch)) {
                container.conversationListStore.markRead(trimmed)
            }
        }
    }

    /**
     * Hydrates [ChatSessionStore] and [DraftStore] for [branchId] without switching
     * [AppNavigationState.selectedTab], preserving restored non-Messages tabs and fencing
     * against newer user selections or scope changes before calling `openBranch`.
     */
    fun hydrateConversation(branchId: String) {
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return
        val activeScope = container.appSessionStore.state.value.activeScope ?: return
        val pinnedEpoch = container.appSessionStore.authEpoch
        val selectionGen = branchSelectionGeneration.incrementAndGet()
        val branchSummary = findBranchSummary(trimmed)
        if (container.draftStore.state.value.activeBranchKey != trimmed) {
            container.draftStore.loadDraft(activeScope, trimmed)
        }
        if (container.chatSessionStore.state.value.branchId == trimmed) return
        container.sessionPanelStore.dismissAndClear()
        container.sessionPanelStore.loadBranchEnvironmentAsync(trimmed)
        container.conversationMapStore.closeMap()
        scope.launch {
            if (!isSelectionCurrent(selectionGen, activeScope, pinnedEpoch)) return@launch
            container.chatSessionStore.openBranch(
                branchId = trimmed,
                branchTitle = branchSummary?.title.orEmpty(),
                treeId = branchSummary?.treeId,
                isKnownRunning = branchSummary?.isActivelyRunning() == true,
            )
        }
    }

    internal fun resetToNewDraftDetachingInFlight(
        clearedDeletedBranchId: String? = null,
        advanceVersion: Boolean = false,
        closeMap: Boolean = true,
        bumpSelectionGeneration: Boolean = true,
    ) {
        if (bumpSelectionGeneration) branchSelectionGeneration.incrementAndGet()
        val activeScope = container.appSessionStore.state.value.activeScope
        val detachedEpoch = container.chatSessionStore.openNewDraftDetachingInFlight(clearedDeletedBranchId)
        container.sessionPanelStore.dismissAndClear()
        if (closeMap) container.conversationMapStore.closeMap()
        if (activeScope != null) {
            clearedDeletedBranchId?.let { container.draftStore.clearBranchContinuity(activeScope, it) }
            if (detachedEpoch != null) {
                container.sessionPanelStore.resetDraftEnvironment()
                container.draftStore.detachNewDraftSlot(activeScope, inflightNewDraftKey(detachedEpoch))
            } else if (advanceVersion || clearedDeletedBranchId != null || container.draftStore.state.value.activeBranchKey != NEW_CONVERSATION_DRAFT_KEY) {
                container.draftStore.loadDraft(activeScope, NEW_CONVERSATION_DRAFT_KEY, advanceVersion = advanceVersion)
            }
        }
    }

    fun openNewDraft() {
        resetToNewDraftDetachingInFlight(advanceVersion = true)
        container.navigationState.openNewDraft()
    }

    /**
     * Delegates confirmed deletion to [com.mochy.android.stores.ConversationListStore]'s own
     * scope-fenced coroutine. Cleanup runs solely through the store's epoch-guarded
     * `onBranchDeleted` callback so stale deletes from a previous account never touch the new scope.
     */
    fun deleteBranchAndReturn(branchId: String) {
        container.conversationListStore.deleteBranchAsync(branchId)
    }

    /**
     * Unified L4 cleanup invoked by [com.mochy.android.stores.ConversationListStore]'s epoch-fenced
     * callback whenever [branchId] is deleted from chat or sidebar: clears live notifications,
     * resets active chat/panel/draft stores if bound to [branchId], and reconciles navigation
     * without forcibly kicking the user off Settings or another active tab.
     */
    fun onBranchDeleted(branchId: String) {
        val trimmed = branchId.trim()
        if (trimmed.isEmpty()) return
        container.liveRunNotificationCoordinator.cancelForBranch(trimmed)
        val activeScope = container.appSessionStore.state.value.activeScope
        val nav = container.navigationState.state.value
        val isCurrentChat = container.chatSessionStore.state.value.branchId == trimmed
        val isNavRelated = nav.activeBranchId == trimmed || nav.rememberedChatBranchId == trimmed
        if (isCurrentChat) resetToNewDraftDetachingInFlight(clearedDeletedBranchId = trimmed)
        else if (activeScope != null) container.draftStore.clearBranchContinuity(activeScope, trimmed)
        if (isNavRelated) container.navigationState.onBranchDeleted(trimmed)
    }

    fun quoteSpacePathsToChat(paths: List<String>) {
        if (paths.isEmpty()) return
        val nav = container.navigationState.state.value
        val targetBranch = nav.activeBranchId ?: nav.rememberedChatBranchId
        if (!targetBranch.isNullOrBlank()) openConversation(targetBranch) else openNewDraft()
        paths.forEach { container.draftStore.appendSpaceReference(it) }
    }

    suspend fun loadMediaBytes(pathOrUrl: String): ByteArray? {
        val trimmed = pathOrUrl.trim()
        if (trimmed.isEmpty()) return null
        decodeInlineImageDataUriBytes(trimmed)?.let { return it }
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val serverKey = snapshot.scope?.serverId
            ?: container.appSessionStore.state.value.activeServer?.id
            ?: snapshot.serverUrl.ifBlank { return null }
        val isDirectUrlOrPath = MediaPathRules.isDirectHttpUrl(trimmed) || trimmed.startsWith("/")
        return try {
            container.mediaDataClient.loadBytes(
                serverKey = serverKey,
                pathOrUrl = trimmed,
                urlResolver = if (isDirectUrlOrPath) null else { key ->
                    container.chatAttachmentClient.resolveDownloadUrl(key, authSnapshot = snapshot)
                },
                authSnapshot = snapshot,
                isSnapshotCurrent = { snap ->
                    container.appSessionStore.authEpoch == snap.epoch &&
                        container.appSessionStore.state.value.activeScope == snap.scope
                },
            )
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Failed loading media bytes for $trimmed", e)
            null
        }
    }

    fun sendOrEnqueueDraft(workMode: WorkMode, lockEnv: Boolean, enqueue: Boolean) =
        sendBridge.sendOrEnqueueDraft(workMode, lockEnv, enqueue)

    fun regenerateMessage(message: ChatMessage, workMode: WorkMode) =
        sendBridge.regenerateMessage(message, workMode)

    fun continueBranchRun(workMode: WorkMode, switchChannel: Boolean = false, channelId: String? = null) =
        sendBridge.continueBranchRun(workMode, switchChannel, channelId)

    fun submitPendingFork(workMode: WorkMode): Job = sendBridge.submitPendingFork(workMode)

    fun recallQueuedTurn(turn: QueuedTurn): Job? = sendBridge.recallQueuedTurn(turn)

    /**
     * Renders a branch's share long-image JPEG on [AppContainer.containerScope] and caches the
     * result in [DraftStore], short-circuiting if [renderKey] is already rendering or rendered so
     * compact <-> regular layout remounts never restart rendering.
     */
    fun requestShareExportRender(branchKey: String, renderKey: String, request: ShareImageRenderRequest): Job? {
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val activeScope = snapshot.scope ?: return null
        val authEpoch = snapshot.epoch
        val existing = container.draftStore.shareExportStateFor(activeScope, branchKey)
        if (existing.renderKey == renderKey && (existing.isRendering || existing.exportedJpegBytes != null)) return null
        val slotKey = "${activeScope.serverId}|${activeScope.userSub}|$branchKey"
        shareRenderJobs.remove(slotKey)?.cancel()
        container.draftStore.updateShareExportState(activeScope, branchKey) {
            ShareExportState(renderKey = renderKey, isRendering = true)
        }
        val job = scope.launch {
            val rendered = withContext(Dispatchers.Default) { ChatShareLongImageRenderer.render(request) }
            if (container.appSessionStore.authEpoch != authEpoch || container.appSessionStore.state.value.activeScope != activeScope) {
                return@launch
            }
            rendered.fold(
                onSuccess = { artifact ->
                    container.draftStore.updateShareExportState(activeScope, branchKey) { cur ->
                        if (cur.renderKey != renderKey) cur
                        else cur.copy(
                            exportedJpegBytes = artifact.jpegBytes, widthPx = artifact.widthPx, heightPx = artifact.heightPx,
                            suggestedFileName = artifact.suggestedFileName, isRendering = false, errorMessage = null,
                        )
                    }
                },
                onFailure = {
                    container.draftStore.updateShareExportState(activeScope, branchKey) { cur ->
                        if (cur.renderKey != renderKey) cur
                        else cur.copy(exportedJpegBytes = null, isRendering = false, errorMessage = "生成 JPG 失败，请稍后重试")
                    }
                },
            )
        }
        shareRenderJobs[slotKey] = job
        return job
    }

    /** Executes gallery persistence on [AppContainer.containerScope] with renderKey & single-flight fencing. */
    fun saveShareExportToGallery(branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        executeShareExportAction(branchKey, renderKey, isGallerySave = true, "已保存到系统相册", "保存到相册失败，请重试", triggerHaptic = false) {
            MediaShareSaver.saveImageToGallery(container.appContext, jpegBytes, fileName, "image/jpeg")
        }

    fun copyShareExportImage(branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        executeShareExportAction(branchKey, renderKey, isGallerySave = false, "JPG 已复制到剪贴板", "复制图片失败，请重试", triggerHaptic = true) {
            MediaShareSaver.copyImageToClipboard(container.appContext, jpegBytes, fileName, "image/jpeg")
        }

    fun systemShareExportImage(context: Context, branchKey: String, renderKey: String, jpegBytes: ByteArray, fileName: String): Job? =
        executeShareExportAction(branchKey, renderKey, isGallerySave = false, "已打开系统分享面板", "打开系统分享失败，请重试", triggerHaptic = true) {
            MediaShareSaver.shareImage(context, jpegBytes, fileName, "image/jpeg", "分享对话长图")
        }

    internal fun executeShareExportAction(
        branchKey: String, capturedRenderKey: String, isGallerySave: Boolean,
        successMessage: String, failureMessage: String, triggerHaptic: Boolean, action: () -> Result<*>,
    ): Job? {
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val activeScope = snapshot.scope ?: return null
        val authEpoch = snapshot.epoch
        val actionKey = "${activeScope.serverId}|${activeScope.userSub}|$branchKey|$capturedRenderKey"
        if (!inFlightShareExportKeys.add(actionKey)) return null
        container.draftStore.updateShareExportState(activeScope, branchKey) { cur ->
            if (cur.renderKey != capturedRenderKey) cur
            else cur.copy(
                isExportActionRunning = true, isSavingToGallery = if (isGallerySave) true else cur.isSavingToGallery,
                saveResultMessage = null, errorMessage = null,
            )
        }
        val job = scope.launch {
            try {
                if (!isAuthCurrent(activeScope, authEpoch)) return@launch
                val res = withContext(Dispatchers.IO) { if (!isAuthCurrent(activeScope, authEpoch)) null else action() } ?: return@launch
                if (!isAuthCurrent(activeScope, authEpoch)) return@launch
                if (res.isSuccess && triggerHaptic) container.tactileEngine.trigger(TactileBoundary.SEND_LANDING)
                container.draftStore.updateShareExportState(activeScope, branchKey) { cur ->
                    if (cur.renderKey != capturedRenderKey) cur
                    else cur.copy(
                        isExportActionRunning = false, isSavingToGallery = if (isGallerySave) false else cur.isSavingToGallery,
                        saveResultMessage = if (res.isSuccess) successMessage else null,
                        errorMessage = if (res.isSuccess) null else failureMessage,
                    )
                }
            } finally {
                inFlightShareExportKeys.remove(actionKey)
                if (isAuthCurrent(activeScope, authEpoch)) {
                    container.draftStore.updateShareExportState(activeScope, branchKey) { cur ->
                        if (cur.renderKey != capturedRenderKey || (!cur.isExportActionRunning && (!isGallerySave || !cur.isSavingToGallery))) cur
                        else cur.copy(isExportActionRunning = false, isSavingToGallery = if (isGallerySave) false else cur.isSavingToGallery)
                    }
                }
            }
        }
        shareExportActionJobs[actionKey] = job
        job.invokeOnCompletion { shareExportActionJobs.remove(actionKey, job) }
        return job
    }

    /**
     * Executes Save-As-Agent creation/update on [AppContainer.containerScope] keyed by
     * `PendingSaveAgentDraft.draftInstanceId` so crossing `600dp` mid-save never cancels
     * completion handling or unlocks duplicate POST/PUT submissions.
     */
    fun submitSaveAgent(spec: AgentSpec, id: String?, version: Long?): Job? {
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val activeScope = snapshot.scope ?: return null
        val authEpoch = snapshot.epoch
        val draftState = container.draftStore.state.value
        val currentDraft = draftState.pendingSaveAgentDraft ?: return null
        if (currentDraft.isSubmitting) return null
        val draftInstanceId = currentDraft.draftInstanceId
        if (!submittingSaveAgentIds.add(draftInstanceId)) return null
        val branchKey = draftState.activeBranchKey
        val marked = container.draftStore.updatePendingSaveAgentDraftById(activeScope, branchKey, draftInstanceId) { latest ->
            if (latest.isSubmitting) latest else latest.copy(isSubmitting = true, errorMessage = null)
        }
        if (!marked) { submittingSaveAgentIds.remove(draftInstanceId); return null }
        return scope.launch {
            try {
                val result = container.agentCatalogStore.saveAgentPresetAwait(spec = spec, id = id, version = version)
                if (!isAuthCurrent(activeScope, authEpoch)) return@launch
                result.fold(
                    onSuccess = {
                        container.draftStore.updatePendingSaveAgentDraftById(activeScope, branchKey, draftInstanceId) { null }
                        container.chatSessionStore.showNotice(
                            if (!id.isNullOrBlank() && version != null) "已更新 Agent 配置" else "已保存为新 Agent",
                        )
                    },
                    onFailure = { error ->
                        val msg = error.message?.takeIf { it.isNotBlank() } ?: "保存 Agent 失败，请重试"
                        container.draftStore.updatePendingSaveAgentDraftById(activeScope, branchKey, draftInstanceId) { latest ->
                            latest.copy(isSubmitting = false, errorMessage = msg)
                        }
                    },
                )
            } finally {
                submittingSaveAgentIds.remove(draftInstanceId)
            }
        }
    }

    fun addLocalAttachment(context: Context, attachment: DraftAttachment) = sendBridge.addLocalAttachment(context, attachment)
    fun retryAttachmentUpload(context: Context, attachmentId: String) = sendBridge.retryAttachmentUpload(context, attachmentId)
    fun handleDeepLinkUri(uriString: String) = inboundRouter.handleDeepLinkUri(uriString)
    fun handleInboundShareIntent(appContext: Context, intent: Intent?) = inboundRouter.handleInboundShareIntent(appContext, intent)
    fun handleInboundShare(context: Context, payload: InboundSharePayload) = inboundRouter.handleInboundShare(context, payload)
    fun deliverInboundShareToTarget(context: Context, payload: InboundSharePayload, targetBranchId: String?) =
        inboundRouter.deliverInboundShareToTarget(context, payload, targetBranchId)
    fun handleAuthCallbackUri(uriString: String) = inboundRouter.handleAuthCallbackUri(uriString)
    fun launchAuthorizeUrl(context: Context, authorizeUrl: String) = inboundRouter.launchAuthorizeUrl(context, authorizeUrl)
    fun launchExternalUrl(context: Context, url: String) = inboundRouter.launchExternalUrl(context, url)
    fun reregisterPushBestEffort() = inboundRouter.reregisterPushBestEffort()

    private fun isAuthCurrent(expectedScope: ServerIdentityScope?, expectedEpoch: Long): Boolean =
        container.appSessionStore.authEpoch == expectedEpoch &&
            container.appSessionStore.state.value.activeScope == expectedScope

    private fun isSelectionCurrent(expectedGen: Long, expectedScope: ServerIdentityScope?, expectedEpoch: Long): Boolean =
        branchSelectionGeneration.get() == expectedGen && isAuthCurrent(expectedScope, expectedEpoch)

    private companion object {
        const val TAG = "AppContainerBridges"
    }
}
