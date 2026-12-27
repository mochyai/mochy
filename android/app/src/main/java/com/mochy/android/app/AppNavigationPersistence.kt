package com.mochy.android.app

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.layout.AdaptiveLayoutMetrics
import com.mochy.android.shared.navigation.AppDockTab
import com.mochy.android.shared.workspace.FilePreviewSource
import com.mochy.android.shared.workspace.WorkspaceOverlayEntry
import com.mochy.android.shared.workspace.WorkspaceOverlayStack
import java.util.concurrent.atomic.AtomicLong

/**
 * Lightbox launch parameters held at the L4 root so images from chat, file preview, and
 * Cloud Space open in the same Layer-3 [com.mochy.android.shared.media.ImageLightboxOverlay].
 */
data class LightboxLaunchState(
    val images: List<MessagePart.ImageAttachment>,
    val initialIndex: Int = 0,
    val allowUseAsReference: Boolean = true,
)

/**
 * Typed deep-link destination deferred during cold start until session restoration
 * (and, where required, deployment capabilities) complete.
 */
sealed interface PendingDeepLink {
    data class Branch(val branchId: String) : PendingDeepLink
    data object NewDraft : PendingDeepLink
    data class Files(val path: String) : PendingDeepLink
    data object Environments : PendingDeepLink
    data class Settings(val section: String?) : PendingDeepLink
    data class Quote(val text: String?, val paths: List<String>) : PendingDeepLink
}

/**
 * Single authoritative presentation state for workspace overlays, docked trailing inspector,
 * blocking overlay status, and foreground same-branch notification suppression.
 * Shared by `RegularWorkspaceShell`, `MochyRootOverlays`, `AppContainerWiring`, and push routing
 * so docked and full-screen overlays are strictly mutually exclusive with zero 1-frame lag.
 */
data class WorkspaceOverlayPresentation(
    val topVisibleOverlay: WorkspaceOverlayEntry?,
    val visibleFullScreenOverlays: List<WorkspaceOverlayEntry>,
    val isInspectorDocked: Boolean,
    val dockedOverlay: WorkspaceOverlayEntry?,
    val postHingeDetailWidthDp: Float,
    val dockedInspectorWidthDp: Float,
    val hasWorkspaceBlockingOverlay: Boolean,
    val hasBlockingFullScreenOverlay: Boolean,
    val activeForegroundChatBranchId: String?,
)

/**
 * Pure single source of truth resolving post-hinge detail width, docked inspector eligibility,
 * full-screen overlay entries, and foreground chat visibility for notifications.
 */
fun resolveWorkspaceOverlayPresentation(
    metrics: AdaptiveLayoutMetrics,
    navState: AppNavigationSnapshot,
    isMapOpen: Boolean = navState.isChatMapOpen,
): WorkspaceOverlayPresentation {
    val visibleOverlays = navState.workspaceOverlays.entries.filter { entry ->
        entry !is WorkspaceOverlayEntry.ToolSource || navState.selectedTab == AppDockTab.MESSAGES
    }
    val topOverlay = visibleOverlays.lastOrNull()
    val isMasterDocked = metrics.isRegularShell &&
        !metrics.prefersOverlayMasterWhenExpanded &&
        navState.isMasterVisible(navState.selectedTab, prefersOverlayMaster = false)
    val postHingeDetailWidthDp = metrics.postHingeDetailWidthDp(masterDocked = isMasterDocked)
    val canDockForTab = when (navState.selectedTab) {
        AppDockTab.MESSAGES -> topOverlay != null
        AppDockTab.CLOUD_SPACE, AppDockTab.ENVIRONMENTS -> topOverlay is WorkspaceOverlayEntry.FilePreview
        AppDockTab.SETTINGS -> false
    }
    val isInspectorDocked = canDockForTab && metrics.supportsDockedInspector(postHingeDetailWidthDp)
    val dockedOverlay = if (isInspectorDocked) topOverlay else null
    val visibleFullScreenOverlays = if (isInspectorDocked) emptyList() else visibleOverlays
    val dockedWidth = if (isInspectorDocked) metrics.dockedInspectorWidthDp(postHingeDetailWidthDp) else 0f
    val hasWorkspaceBlockingOverlay = visibleFullScreenOverlays.isNotEmpty()
    val hasBlockingFullScreenOverlay = navState.lightboxState != null ||
        navState.isPairingSheetOpen ||
        hasWorkspaceBlockingOverlay ||
        (navState.selectedTab == AppDockTab.MESSAGES && isMapOpen)
    val activeForegroundChatBranchId = if (
        navState.selectedTab == AppDockTab.MESSAGES && !hasBlockingFullScreenOverlay
    ) {
        navState.activeBranchId?.takeIf { it.isNotBlank() }
    } else {
        null
    }
    return WorkspaceOverlayPresentation(
        topVisibleOverlay = topOverlay,
        visibleFullScreenOverlays = visibleFullScreenOverlays,
        isInspectorDocked = isInspectorDocked,
        dockedOverlay = dockedOverlay,
        postHingeDetailWidthDp = postHingeDetailWidthDp,
        dockedInspectorWidthDp = dockedWidth,
        hasWorkspaceBlockingOverlay = hasWorkspaceBlockingOverlay,
        hasBlockingFullScreenOverlay = hasBlockingFullScreenOverlay,
        activeForegroundChatBranchId = activeForegroundChatBranchId,
    )
}

/**
 * Immutable navigation snapshot for the capability-gated 4-tab shell, active chat detail,
 * per-tab adaptive master state, LIFO workspace overlay stack, lightbox, and pairing sheet.
 */
data class AppNavigationSnapshot(
    val selectedTab: AppDockTab = AppDockTab.MESSAGES,
    val activeBranchId: String? = null,
    val isComposingNewDraft: Boolean = false,
    val isExplicitNewDraft: Boolean = false,
    val skipSidebarEnterAnimation: Boolean = false,
    val workspaceOverlaysByTab: Map<AppDockTab, WorkspaceOverlayStack> = emptyMap(),
    val lightboxState: LightboxLaunchState? = null,
    val isPairingSheetOpen: Boolean = false,
    val isChatMapOpen: Boolean = false,
    val pendingDeepLink: PendingDeepLink? = null,
    val rememberedChatBranchId: String? = null,
    val requestedSettingsSection: String? = null,
    val requestedCloudSpacePath: String? = null,
    val collapsedMasterTabs: Set<AppDockTab> = emptySet(),
    val overlayMasterOpenTabs: Set<AppDockTab> = emptySet(),
    val isRegularShellActive: Boolean = false,
    val focusSearchSeq: Long = 0L,
    val consumedFocusSearchSeq: Long = 0L,
    val restoredScope: ServerIdentityScope? = null,
    val hasPendingRestoredSnapshot: Boolean = false,
) {
    val workspaceOverlays: WorkspaceOverlayStack
        get() = workspaceOverlaysByTab[selectedTab] ?: WorkspaceOverlayStack()

    val isInChatDetail: Boolean
        get() = selectedTab == AppDockTab.MESSAGES &&
            (!activeBranchId.isNullOrBlank() || isComposingNewDraft)

    val isMasterSidebarCollapsed: Boolean
        get() = AppDockTab.MESSAGES in collapsedMasterTabs

    val pendingFocusSearchSeq: Long
        get() = if (focusSearchSeq > consumedFocusSearchSeq) focusSearchSeq else 0L

    fun workspaceOverlaysFor(tab: AppDockTab): WorkspaceOverlayStack =
        workspaceOverlaysByTab[tab] ?: WorkspaceOverlayStack()

    fun isMasterVisible(tab: AppDockTab, prefersOverlayMaster: Boolean): Boolean =
        if (prefersOverlayMaster) tab in overlayMasterOpenTabs else tab !in collapsedMasterTabs

    internal fun withTabWorkspaceOverlays(
        tab: AppDockTab,
        stack: WorkspaceOverlayStack,
    ): AppNavigationSnapshot = copy(
        workspaceOverlaysByTab = if (stack.isEmpty) workspaceOverlaysByTab - tab else workspaceOverlaysByTab + (tab to stack),
    )

    internal fun withBranchDeleted(trimmed: String): AppNavigationSnapshot {
        val wasActive = activeBranchId == trimmed
        val nextRemembered = if (rememberedChatBranchId == trimmed) null else rememberedChatBranchId
        return when {
            !wasActive -> copy(rememberedChatBranchId = nextRemembered)
            selectedTab != AppDockTab.MESSAGES -> copy(
                activeBranchId = null,
                rememberedChatBranchId = null,
                isComposingNewDraft = isRegularShellActive,
                isExplicitNewDraft = false,
                isChatMapOpen = false,
                workspaceOverlaysByTab = workspaceOverlaysByTab - AppDockTab.MESSAGES,
            )
            isRegularShellActive -> copy(
                selectedTab = AppDockTab.MESSAGES,
                activeBranchId = null,
                rememberedChatBranchId = null,
                isComposingNewDraft = true,
                isExplicitNewDraft = false,
                isChatMapOpen = false,
                skipSidebarEnterAnimation = false,
                workspaceOverlaysByTab = workspaceOverlaysByTab - AppDockTab.MESSAGES,
            )
            else -> copy(
                selectedTab = AppDockTab.MESSAGES,
                activeBranchId = null,
                rememberedChatBranchId = null,
                isComposingNewDraft = false,
                isExplicitNewDraft = false,
                isChatMapOpen = false,
                skipSidebarEnterAnimation = true,
                workspaceOverlaysByTab = workspaceOverlaysByTab - AppDockTab.MESSAGES,
            )
        }
    }

    internal fun withPrunedEnvironmentOverlays(activeEnvId: String?): Pair<AppNavigationSnapshot, Boolean> {
        val targetEnvId = activeEnvId?.trim()?.takeIf { it.isNotEmpty() }
        var removedAny = false
        val nextMap = buildMap<AppDockTab, WorkspaceOverlayStack> {
            for ((tab, stack) in workspaceOverlaysByTab) {
                val filtered = stack.entries.filterNot { entry ->
                    entry is WorkspaceOverlayEntry.FilePreview &&
                        entry.source == FilePreviewSource.ENVIRONMENT &&
                        (targetEnvId == null || entry.environmentId != targetEnvId)
                }
                if (filtered.size != stack.entries.size) removedAny = true
                if (filtered.isNotEmpty()) put(tab, WorkspaceOverlayStack(filtered))
            }
        }
        return if (removedAny) copy(workspaceOverlaysByTab = nextMap) to true else this to false
    }

    /**
     * Applies a compact <-> regular shell mode transition losslessly: entering regular populates
     * an empty detail pane from an explicit new draft, [rememberedChatBranchId], or a new draft;
     * returning to compact collapses only an implicit empty draft back to the sidebar while
     * preserving active branches, explicit new drafts, and non-empty drafts.
     */
    internal fun withLayoutMode(isRegularShell: Boolean, hasDraftContent: Boolean): AppNavigationSnapshot {
        if (isRegularShellActive == isRegularShell) return this
        return if (isRegularShell) {
            val hasActiveBranch = !activeBranchId.isNullOrBlank()
            val remembered = rememberedChatBranchId?.takeIf { it.isNotBlank() }
            when {
                hasActiveBranch ->
                    copy(isRegularShellActive = true, skipSidebarEnterAnimation = false)
                isComposingNewDraft || isExplicitNewDraft -> copy(
                    isRegularShellActive = true,
                    activeBranchId = null,
                    isComposingNewDraft = true,
                    skipSidebarEnterAnimation = false,
                )
                remembered != null -> copy(
                    isRegularShellActive = true,
                    activeBranchId = remembered,
                    isComposingNewDraft = false,
                    isExplicitNewDraft = false,
                    skipSidebarEnterAnimation = false,
                )
                else -> copy(
                    isRegularShellActive = true,
                    isComposingNewDraft = true,
                    skipSidebarEnterAnimation = false,
                )
            }
        } else {
            val dropEmptyDraft = activeBranchId.isNullOrBlank() &&
                isComposingNewDraft &&
                !isExplicitNewDraft &&
                !hasDraftContent
            copy(
                isRegularShellActive = false,
                isComposingNewDraft = if (dropEmptyDraft) false else isComposingNewDraft,
                isExplicitNewDraft = if (dropEmptyDraft) false else isExplicitNewDraft,
                skipSidebarEnterAnimation = if (dropEmptyDraft) true else skipSidebarEnterAnimation,
            )
        }
    }
}

/**
 * Snapshot serialization helpers for [AppNavigationState], persisting durable route state and
 * owning `(serverId, userSub)` scope across process recreation while leaving transient window
 * metrics and one-shot event counters live.
 */
object AppNavigationPersistence {
    const val KEY_SELECTED_TAB: String = "mochy.nav.selected_tab"
    const val KEY_ACTIVE_BRANCH_ID: String = "mochy.nav.active_branch_id"
    const val KEY_IS_COMPOSING_NEW_DRAFT: String = "mochy.nav.is_composing_new_draft"
    const val KEY_IS_EXPLICIT_NEW_DRAFT: String = "mochy.nav.is_explicit_new_draft"
    const val KEY_REMEMBERED_CHAT_BRANCH_ID: String = "mochy.nav.remembered_chat_branch_id"
    const val KEY_COLLAPSED_MASTER_TABS: String = "mochy.nav.collapsed_master_tabs"
    const val KEY_SCOPE_SERVER_ID: String = "mochy.nav.scope_server_id"
    const val KEY_SCOPE_USER_SUB: String = "mochy.nav.scope_user_sub"

    val PERSISTED_KEYS: Set<String> = setOf(
        KEY_SELECTED_TAB,
        KEY_ACTIVE_BRANCH_ID,
        KEY_IS_COMPOSING_NEW_DRAFT,
        KEY_IS_EXPLICIT_NEW_DRAFT,
        KEY_REMEMBERED_CHAT_BRANCH_ID,
        KEY_COLLAPSED_MASTER_TABS,
        KEY_SCOPE_SERVER_ID,
        KEY_SCOPE_USER_SUB,
    )

    fun saveSnapshotToMap(
        snapshot: AppNavigationSnapshot,
        scope: ServerIdentityScope? = null,
    ): Map<String, String> = buildMap {
        put(KEY_SELECTED_TAB, snapshot.selectedTab.name)
        snapshot.activeBranchId?.takeIf { it.isNotBlank() }?.let { put(KEY_ACTIVE_BRANCH_ID, it) }
        put(KEY_IS_COMPOSING_NEW_DRAFT, snapshot.isComposingNewDraft.toString())
        put(KEY_IS_EXPLICIT_NEW_DRAFT, snapshot.isExplicitNewDraft.toString())
        snapshot.rememberedChatBranchId?.takeIf { it.isNotBlank() }?.let {
            put(KEY_REMEMBERED_CHAT_BRANCH_ID, it)
        }
        if (snapshot.collapsedMasterTabs.isNotEmpty()) {
            put(KEY_COLLAPSED_MASTER_TABS, snapshot.collapsedMasterTabs.joinToString(",") { it.name })
        }
        val effectiveScope = scope ?: snapshot.restoredScope
        if (effectiveScope != null && effectiveScope.serverId.isNotBlank() && effectiveScope.userSub.isNotBlank()) {
            put(KEY_SCOPE_SERVER_ID, effectiveScope.serverId)
            put(KEY_SCOPE_USER_SUB, effectiveScope.userSub)
        }
    }

    fun restoreSnapshotFromMap(
        values: Map<String, String>,
        current: AppNavigationSnapshot,
    ): AppNavigationSnapshot {
        val tab = values[KEY_SELECTED_TAB]
            ?.let { raw -> AppDockTab.entries.firstOrNull { it.name == raw } }
            ?: AppDockTab.MESSAGES
        val branchId = values[KEY_ACTIVE_BRANCH_ID]?.trim()?.takeIf { it.isNotEmpty() }
        val isComposingDraft = branchId == null && values[KEY_IS_COMPOSING_NEW_DRAFT].toBoolean()
        val remembered = values[KEY_REMEMBERED_CHAT_BRANCH_ID]?.trim()?.takeIf { it.isNotEmpty() } ?: branchId
        val isExplicitNewDraft = isComposingDraft && (
            values[KEY_IS_EXPLICIT_NEW_DRAFT]?.toBooleanStrictOrNull() ?: (remembered == null)
            )
        val collapsedTabs = values[KEY_COLLAPSED_MASTER_TABS]
            ?.split(',')
            ?.mapNotNull { name -> AppDockTab.entries.firstOrNull { it.name == name.trim() } }
            ?.toSet()
            .orEmpty()
        val serverId = values[KEY_SCOPE_SERVER_ID]?.trim()?.takeIf { it.isNotEmpty() }
        val userSub = values[KEY_SCOPE_USER_SUB]?.trim()?.takeIf { it.isNotEmpty() }
        val scope = if (serverId != null && userSub != null) {
            ServerIdentityScope(serverId = serverId, userSub = userSub)
        } else {
            null
        }
        return current.copy(
            selectedTab = tab,
            activeBranchId = branchId,
            isComposingNewDraft = isComposingDraft,
            isExplicitNewDraft = isExplicitNewDraft,
            rememberedChatBranchId = remembered,
            collapsedMasterTabs = collapsedTabs,
            overlayMasterOpenTabs = emptySet(),
            skipSidebarEnterAnimation = false,
            restoredScope = scope,
            hasPendingRestoredSnapshot = true,
        )
    }
}

/**
 * Thread-safe priority-ordered Escape handler registry shared by [AppNavigationState].
 * Higher priority runs first; equal priorities unwind in LIFO registration order.
 */
internal class PriorityEscapeRegistry {
    data class Entry(
        val id: Long,
        val priority: Int,
        val tab: AppDockTab?,
        val handler: () -> Boolean,
    )

    private val lock = Any()
    private val seq = AtomicLong(0L)
    private val registrations = mutableListOf<Entry>()

    fun register(priority: Int, tab: AppDockTab?, handler: () -> Boolean): () -> Unit {
        val entry = Entry(id = seq.incrementAndGet(), priority = priority, tab = tab, handler = handler)
        synchronized(lock) { registrations.add(entry) }
        return { synchronized(lock) { registrations.remove(entry) } }
    }

    fun snapshotForTab(activeTab: AppDockTab): List<Entry> = synchronized(lock) {
        registrations
            .filter { it.tab == null || it.tab == activeTab }
            .sortedWith(compareByDescending<Entry> { it.priority }.thenByDescending { it.id })
    }

    fun invokeMatching(entries: List<Entry>, predicate: (Entry) -> Boolean): Boolean {
        for (entry in entries) {
            if (predicate(entry) && entry.handler()) return true
        }
        return false
    }
}

internal fun collectRemovedOverlayIds(
    before: Map<AppDockTab, WorkspaceOverlayStack>,
    after: Map<AppDockTab, WorkspaceOverlayStack>,
): Set<String> {
    if (before == after) return emptySet()
    val afterIds = after.values.asSequence().flatMap { it.entries.asSequence() }.mapTo(HashSet()) { it.entryId }
    val removed = LinkedHashSet<String>()
    for (stack in before.values) {
        for (entry in stack.entries) {
            if (entry.entryId !in afterIds) removed.add(entry.entryId)
        }
    }
    return removed
}
