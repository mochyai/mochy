package com.mochy.android.app

import android.content.Context
import android.content.Intent
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.session.ExternalLinkOpenMode
import com.mochy.android.stores.AuthStatus
import java.util.UUID
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch

/**
 * Thread-safe arrival-order FIFO queue of pending inbound share payloads. Supports synchronous
 * arrival-slot reservation before async URI staging so a fast text share can never overtake a
 * slower file share that arrived first.
 */
internal class PendingInboundShareQueue {
    private data class ArrivalSlot(val seq: Long, var payload: InboundSharePayload? = null)

    private val lock = Any()
    private val nextSeq = AtomicLong(0L)
    private val slots = ArrayList<ArrivalSlot>()
    private val _queue = MutableStateFlow<List<InboundSharePayload>>(emptyList())
    val queue: StateFlow<List<InboundSharePayload>> = _queue.asStateFlow()
    private val _head = MutableStateFlow<InboundSharePayload?>(null)
    val head: StateFlow<InboundSharePayload?> = _head.asStateFlow()

    fun reserveArrivalSlot(): Long = synchronized(lock) {
        val seq = nextSeq.incrementAndGet()
        slots.add(ArrivalSlot(seq))
        seq
    }

    fun completeArrivalSlot(seq: Long, payload: InboundSharePayload) = synchronized(lock) {
        val slot = slots.firstOrNull { it.seq == seq } ?: return@synchronized
        slot.payload = payload
        publishLocked()
    }

    fun cancelArrivalSlot(seq: Long) = synchronized(lock) {
        if (slots.removeAll { it.seq == seq }) publishLocked()
    }

    fun allStagedUris(): List<String> = synchronized(lock) {
        slots.asSequence().mapNotNull { it.payload }.flatMap { it.items.asSequence() }.map { it.uriString }.toList()
    }

    fun enqueue(payload: InboundSharePayload) = synchronized(lock) {
        slots.add(ArrivalSlot(nextSeq.incrementAndGet(), payload))
        publishLocked()
    }

    fun consume(payload: InboundSharePayload) = synchronized(lock) {
        val idx = slots.indexOfFirst { it.payload === payload }.takeIf { it >= 0 }
            ?: slots.indexOfFirst { it.payload == payload }
        if (idx < 0) return@synchronized
        slots.removeAt(idx)
        publishLocked()
    }

    fun dismissHead() = synchronized(lock) {
        if (slots.firstOrNull()?.payload == null) return@synchronized
        slots.removeAt(0)
        publishLocked()
    }

    fun clear() = synchronized(lock) {
        slots.clear()
        _queue.value = emptyList(); _head.value = null
    }

    private fun publishLocked() {
        val readyPrefix = slots.takeWhile { it.payload != null }.mapNotNull { it.payload }
        _queue.value = readyPrefix
        _head.value = readyPrefix.firstOrNull()
    }
}

/**
 * Shared deep-link side-effect dispatcher used by both live `mochy://` routing and
 * cold-start pending deep-link replay once session and capabilities load.
 */
internal fun applyDeepLinkRouteResult(
    container: AppContainer,
    result: DeepLinkRouteResult,
    openConversation: (String) -> Unit,
    openNewDraft: () -> Unit,
) {
    val scope = container.containerScope
    when (result) {
        is DeepLinkRouteResult.BranchOpened -> openConversation(result.branchId)
        DeepLinkRouteResult.NewDraftOpened -> openNewDraft()
        is DeepLinkRouteResult.FilesOpened -> {
            val targetPath = container.navigationState.consumeRequestedCloudSpacePath() ?: result.path
            val snap = container.appSessionStore.currentAuthSnapshot()
            val pinnedScope = snap.scope ?: return
            val pinnedEpoch = snap.epoch
            scope.launch {
                if (container.appSessionStore.authEpoch != pinnedEpoch ||
                    container.appSessionStore.state.value.activeScope != pinnedScope
                ) return@launch
                container.cloudSpaceStore.loadDirectory(targetPath)
            }
        }
        DeepLinkRouteResult.EnvironmentsOpened -> container.environmentsStore.refreshCatalog()
        is DeepLinkRouteResult.SettingsOpened -> Unit
        is DeepLinkRouteResult.QuoteRequested -> {
            val nav = container.navigationState.state.value
            val target = nav.activeBranchId ?: nav.rememberedChatBranchId
            if (!target.isNullOrBlank()) openConversation(target) else openNewDraft()
            result.paths.forEach { container.draftStore.appendSpaceReference(it) }
            if (!result.text.isNullOrBlank()) {
                val existing = container.draftStore.state.value.text
                val merged = if (existing.isBlank()) result.text else "$existing\n${result.text}"
                container.draftStore.updateText(merged)
            }
        }
        DeepLinkRouteResult.ShareRequested,
        is DeepLinkRouteResult.AuthCallback,
        is DeepLinkRouteResult.BranchDeferred,
        DeepLinkRouteResult.Ignored,
        -> Unit
    }
}

/**
 * Routes inbound `mochy://` deep-links, OAuth callbacks, `ACTION_SEND` / `ACTION_SEND_MULTIPLE`
 * share intents (with published-shortcut verification and eager IO stream staging), external links,
 * and push token re-registration.
 */
internal class AppInboundRouter(
    private val container: AppContainer,
    private val sendBridge: AppSendBridge,
    private val openConversation: (String) -> Unit,
    private val openNewDraft: () -> Unit,
    private val pendingShareQueue: PendingInboundShareQueue,
) {
    private val scope = container.containerScope

    fun handleDeepLinkUri(uriString: String) {
        val trimmed = uriString.trim()
        if (trimmed.isEmpty()) return
        if (AppDeepLinkRouter.isAuthCallbackUri(trimmed)) {
            handleAuthCallbackUri(trimmed)
            return
        }
        val isAuthenticated = isSessionAuthenticated()
        val caps = container.capabilitiesStore.state.value.capabilities
        if (isAuthenticated && isDestinationChangingDeepLink(trimmed, caps)) {
            container.requestProtectedNavigation { executeDeepLinkUri(trimmed) }
        } else {
            executeDeepLinkUri(trimmed)
        }
    }

    private fun executeDeepLinkUri(uriString: String) {
        val isAuthenticated = isSessionAuthenticated()
        val caps = container.capabilitiesStore.state.value.capabilities
        when (val result = container.navigationState.handleDeepLinkUri(uriString, isAuthenticated, caps)) {
            is DeepLinkRouteResult.AuthCallback -> handleAuthCallbackUri(result.uriString)
            else -> applyDeepLinkRouteResult(container, result, openConversation, openNewDraft)
        }
    }

    internal companion object {
        fun isDestinationChangingDeepLink(
            uriString: String,
            capabilities: DeploymentCapabilities? = null,
        ): Boolean {
            val parsed = AppDeepLinkRouter.parse(uriString) ?: return false
            return when (parsed.host) {
                DeepLinkHost.BRANCH -> !parsed.branchId.isNullOrBlank()
                DeepLinkHost.CHAT -> parsed.pathSegment.isEmpty() || parsed.pathSegment.equals("new", ignoreCase = true)
                DeepLinkHost.FILES -> capabilities?.showCloudSpaceTab ?: true
                DeepLinkHost.ENVIRONMENTS -> capabilities?.showEnvironmentsTab ?: true
                DeepLinkHost.QUOTE -> true
                DeepLinkHost.SETTINGS -> {
                    val section = parsed.pathSegment.takeIf { it.isNotBlank() }
                        ?: parsed.query["section"]?.takeIf { it.isNotBlank() }
                    section != null && resolveSettingsSectionSlug(section) != null
                }
                DeepLinkHost.SHARE -> false
            }
        }
    }

    fun handleInboundShareIntent(appContext: Context, intent: Intent?) {
        val raw = InboundShareParser.extractRawIntent(intent, appContext.packageName) ?: return
        val pinnedEpoch = container.appSessionStore.authEpoch
        val pinnedScope = container.appSessionStore.state.value.activeScope
        val arrivalSlotSeq = pendingShareQueue.reserveArrivalSlot()
        scope.launch {
            var slotSettled = false
            val inFlightPaths = LinkedHashSet<String>()
            try {
                val resolved = InboundShareParser.resolveRawIntent(appContext, raw) ?: return@launch
                // Stage content:// streams eagerly on IO while the incoming Intent read grant is active.
                val stagedItems = if (resolved.items.isNotEmpty()) {
                    InboundShareParser.stageItemsToCache(appContext, pinnedScope, resolved.items, outInFlightPaths = inFlightPaths)
                } else {
                    emptyList()
                }
                if (resolved.formattedText.isBlank() && resolved.items.isNotEmpty() && stagedItems.isEmpty()) {
                    container.chatSessionStore.showNotice("无法读取分享的附件")
                    return@launch
                }
                val currentScope = container.appSessionStore.state.value.activeScope
                val currentEpoch = container.appSessionStore.authEpoch
                if (pinnedScope != null && (currentScope != pinnedScope || currentEpoch != pinnedEpoch)) {
                    InboundShareParser.unmarkInFlight(inFlightPaths)
                    inFlightPaths.clear()
                    val queuedUris = pendingShareQueue.allStagedUris()
                    InboundShareParser.purgeOrphanShareCache(
                        container.cacheDirRoot,
                        currentScope?.let { container.draftStore.referencedAttachmentUris(it) }.orEmpty() + queuedUris,
                    )
                    return@launch
                }
                handleInboundShare(appContext, resolved.copy(items = stagedItems), arrivalSlotSeq = arrivalSlotSeq)
                slotSettled = true
            } finally {
                if (!slotSettled) pendingShareQueue.cancelArrivalSlot(arrivalSlotSeq)
                InboundShareParser.unmarkInFlight(inFlightPaths)
            }
        }
    }

    fun handleInboundShare(context: Context, payload: InboundSharePayload, arrivalSlotSeq: Long? = null) {
        val activeScope = container.appSessionStore.state.value.activeScope
        val isAuthenticated = isSessionAuthenticated() && activeScope != null
        val verifiedShortcutBranch = if (isAuthenticated) {
            val shortcutCandidate = payload.directShareShortcutId
                ?: payload.directShareBranchId?.let { ShortcutPublisher.shortcutIdForBranch(it) }
            container.shortcutPublisher.verifiedBranchIdForShortcut(shortcutCandidate, activeScope)
        } else {
            null
        }
        if (verifiedShortcutBranch != null) {
            if (arrivalSlotSeq != null) pendingShareQueue.cancelArrivalSlot(arrivalSlotSeq)
            deliverInboundShareToTarget(context, payload.copy(directShareBranchId = verifiedShortcutBranch), verifiedShortcutBranch)
        } else {
            val sanitized = payload.copy(directShareBranchId = null)
            if (arrivalSlotSeq != null) pendingShareQueue.completeArrivalSlot(arrivalSlotSeq, sanitized)
            else pendingShareQueue.enqueue(sanitized)
        }
    }

    fun deliverInboundShareToTarget(
        context: Context,
        payload: InboundSharePayload,
        targetBranchId: String?,
    ) {
        val appContext = context.applicationContext
        val snapshot = container.appSessionStore.currentAuthSnapshot()
        val activeScope = snapshot.scope
        val pinnedEpoch = snapshot.epoch
        val inFlightPaths = InboundShareParser.markInFlight(payload.items, container.cacheDirRoot)
        pendingShareQueue.consume(payload)
        scope.launch {
            try {
                if (!isScopeEpochCurrent(activeScope, pinnedEpoch)) return@launch
                val stagedItems = if (activeScope != null && payload.items.isNotEmpty()) {
                    InboundShareParser.stageItemsToCache(appContext, activeScope, payload.items, outInFlightPaths = inFlightPaths)
                } else {
                    emptyList()
                }
                if (!isScopeEpochCurrent(activeScope, pinnedEpoch)) return@launch
                val sharedText = payload.formattedText
                if (sharedText.isBlank() && payload.items.isNotEmpty() && stagedItems.isEmpty()) {
                    container.chatSessionStore.showNotice("无法读取分享的附件")
                    return@launch
                }
                if (!targetBranchId.isNullOrBlank()) {
                    openConversation(targetBranchId)
                } else {
                    openNewDraft()
                }
                if (sharedText.isNotBlank()) {
                    val existing = container.draftStore.state.value.text
                    val merged = if (existing.isBlank()) sharedText else "$existing\n$sharedText"
                    container.draftStore.updateText(merged)
                }
                for (item in stagedItems) {
                    sendBridge.addLocalAttachment(
                        context = appContext,
                        attachment = DraftAttachment(
                            id = "share_${UUID.randomUUID()}",
                            name = item.displayName,
                            mimeType = item.mimeType,
                            sizeBytes = item.sizeBytes,
                            localUri = item.uriString,
                        ),
                    )
                }
            } finally {
                InboundShareParser.unmarkInFlight(inFlightPaths)
            }
        }
    }

    fun handleAuthCallbackUri(uriString: String) {
        scope.launch { container.appSessionStore.handleAuthCallbackUri(uriString) }
    }

    fun launchAuthorizeUrl(context: Context, authorizeUrl: String) {
        container.customTabsAuthLauncher.launchAuthorizeUrl(context, authorizeUrl)
    }

    fun launchExternalUrl(context: Context, url: String) {
        val openInCustomTab = container.preferencesStore.state.value.display.externalLinkOpenMode ==
            ExternalLinkOpenMode.IN_APP_CUSTOM_TAB
        container.customTabsAuthLauncher.launchExternalUrl(context, url, openInCustomTab)
    }

    fun reregisterPushBestEffort() {
        val pushState = container.pushRegistrationStore.state.value
        val deviceId = pushState.deviceId.takeIf { it.isNotBlank() } ?: return
        val token = pushState.registeredToken?.takeIf { it.isNotBlank() } ?: return
        container.pushRegistrationStore.registerToken(deviceId = deviceId, token = token)
    }

    private fun isScopeEpochCurrent(expectedScope: ServerIdentityScope?, expectedEpoch: Long): Boolean =
        container.appSessionStore.authEpoch == expectedEpoch &&
            container.appSessionStore.state.value.activeScope == expectedScope

    private fun isSessionAuthenticated(): Boolean =
        container.appSessionStore.state.value.authStatus == AuthStatus.Authenticated &&
            container.appSessionStore.state.value.activeScope != null
}
