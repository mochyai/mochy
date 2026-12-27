package com.mochy.android.features.sidebar

import android.util.Log
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyInputDialog
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.EphemeralDraftCandidate
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.interactiveImeDismissOnScroll
import com.mochy.android.stores.AppSessionStore
import com.mochy.android.stores.ConversationListStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.PreferencesStore
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

private const val SIDEBAR_LOG_TAG = "SidebarScreen"
private val PullRefreshTriggerDp = 64.dp
private val DockBottomClearanceDp = 88.dp
private val RegularBottomClearanceDp = 16.dp
private const val NEW_DRAFT_KEY = NEW_CONVERSATION_DRAFT_KEY

/**
 * Primary `"消息"` conversation sidebar screen composing [SidebarTopBar], [SidebarSearchBar],
 * a `64.dp`-threshold pull-to-refresh gesture, [PinnedConversationsPlate], day-bucketed folded
 * conversation lines, text-gated ephemeral drafts, `interactiveImeDismissOnScroll()`, bottom
 * `FloatingGlassDock` clearance (`navigationBars + 88.dp`), and `skipEnterAnimation` support for
 * `instantBack` returns (`ANDROID-NATIVE-R1-04`).
 */
@Composable
fun SidebarScreen(
    conversationListStore: ConversationListStore,
    sessionStore: AppSessionStore,
    preferencesStore: PreferencesStore,
    activeBranchId: String?,
    onSelectConversation: (branchId: String) -> Unit,
    onNewConversation: () -> Unit,
    modifier: Modifier = Modifier,
    draftStore: DraftStore? = null,
    onSelectDraft: (() -> Unit)? = null,
    onSwitchServer: ((serverId: String) -> Unit)? = null,
    onAddServer: (() -> Unit)? = null,
    onOpenServerSwitcher: (() -> Unit)? = null,
    isExternalServerSheetOpen: Boolean = false,
    skipEnterAnimation: Boolean = false,
    listState: LazyListState = rememberLazyListState(),
    focusSearchSeq: Long = 0L,
    onConsumeFocusSearch: ((Long) -> Unit)? = null,
    isRegularShell: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val adaptiveMetrics = LocalMochyAdaptiveMetrics.current
    val tactile = LocalTactileEngine.current
    val focusManager = LocalFocusManager.current
    val searchFocusRequester = remember { FocusRequester() }
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current

    val listUiState by conversationListStore.state.collectAsStateWithLifecycle()
    val sessionState by sessionStore.state.collectAsStateWithLifecycle()
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()
    val draftUiState = draftStore?.state?.collectAsStateWithLifecycle()?.value
    val displayPrefs = prefsState.display

    var openSwipeRowId by remember { mutableStateOf<String?>(null) }
    var isServerSheetOpen by remember { mutableStateOf(false) }
    var contextMenuBranch by remember { mutableStateOf<BranchSummary?>(null) }
    var renameTarget by remember { mutableStateOf<BranchSummary?>(null) }
    var renameText by remember { mutableStateOf("") }
    var deleteTarget by remember { mutableStateOf<BranchSummary?>(null) }
    var manualSyncing by remember { mutableStateOf(false) }
    var isSearchFieldAttached by remember { mutableStateOf(false) }
    val currentOnConsumeFocusSearch by rememberUpdatedState(onConsumeFocusSearch)

    val enterAlpha = remember(skipEnterAnimation) {
        Animatable(if (skipEnterAnimation || reducedMotion) 1f else 0f)
    }
    LaunchedEffect(skipEnterAnimation, reducedMotion) {
        if (skipEnterAnimation || reducedMotion) {
            enterAlpha.snapTo(1f)
        } else if (enterAlpha.value < 1f) {
            enterAlpha.animateTo(1f, animationSpec = MochyMotion.fadeSpec(reducedMotion))
        }
    }

    LaunchedEffect(focusSearchSeq, isSearchFieldAttached) {
        if (focusSearchSeq > 0L && isSearchFieldAttached) {
            currentOnConsumeFocusSearch?.invoke(focusSearchSeq)
            try {
                searchFocusRequester.requestFocus()
            } catch (e: CancellationException) {
                throw e
            } catch (e: IllegalStateException) {
                Log.w(SIDEBAR_LOG_TAG, "Search field failed to acquire focus for seq=$focusSearchSeq", e)
            }
        }
    }

    LaunchedEffect(activeBranchId, displayPrefs.hideSubagentConversations) {
        conversationListStore.setDisplayOptions(
            activeBranchId = activeBranchId,
            hideSubagents = displayPrefs.hideSubagentConversations,
        )
    }

    LaunchedEffect(listState.isScrollInProgress) {
        if (listState.isScrollInProgress && openSwipeRowId != null) {
            openSwipeRowId = null
        }
    }

    val pullTriggerPx = with(density) { PullRefreshTriggerDp.toPx() }
    val pullOffsetPx = remember { Animatable(0f) }
    val pullConnection = remember(listState, pullTriggerPx, manualSyncing) {
        SidebarPullToRefreshConnection(
            listState = listState,
            triggerPx = pullTriggerPx,
            isRefreshing = { manualSyncing || listUiState.isRefreshing },
            currentPull = { pullOffsetPx.value },
            onPullDelta = { next -> scope.launch { pullOffsetPx.snapTo(next) } },
            onRelease = { triggered ->
                if (triggered) {
                    openSwipeRowId = null
                    manualSyncing = true
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    scope.launch {
                        conversationListStore.refresh()
                        conversationListStore.startActivityStream()
                        manualSyncing = false
                        pullOffsetPx.animateTo(0f, MochyMotion.layoutSpec(reducedMotion))
                    }
                } else {
                    scope.launch { pullOffsetPx.animateTo(0f, MochyMotion.layoutSpec(reducedMotion)) }
                }
            },
        )
    }

    val ephemeralDraft = remember(draftUiState) {
        if (draftUiState != null && draftUiState.activeBranchKey == NEW_DRAFT_KEY) {
            val candidate = EphemeralDraftCandidate(
                draftKey = NEW_DRAFT_KEY,
                text = draftUiState.text,
                hasAttachments = draftUiState.attachments.isNotEmpty(),
            )
            candidate.takeIf { ConversationLabelRules.shouldListDraftInSidebar(it) }
        } else {
            null
        }
    }
    val draftPreviewsByBranchId = remember(draftUiState) {
        if (draftUiState != null &&
            draftUiState.activeBranchKey != NEW_DRAFT_KEY &&
            draftUiState.text.trim().isNotEmpty()
        ) {
            mapOf(draftUiState.activeBranchKey to draftUiState.text.trim())
        } else {
            emptyMap()
        }
    }

    val rowActions = remember(conversationListStore, onSelectConversation) {
        ConversationRowActions(
            onSelect = onSelectConversation,
            onToggleBranches = { lineKey -> conversationListStore.toggleTreeExpanded(lineKey) },
            onSwipeOpenChange = { id -> openSwipeRowId = id },
            onRequestContextMenu = { branch -> contextMenuBranch = branch },
            onTogglePin = { branch -> scope.launch { conversationListStore.setPinned(branch.id, !branch.pinned) } },
            onToggleRead = { branch ->
                scope.launch {
                    if (branch.hasUnread) conversationListStore.markRead(branch.id) else conversationListStore.markUnread(branch.id)
                }
            },
            onRequestDelete = { branch -> deleteTarget = branch },
        )
    }

    val nowEpochMs = remember(listUiState.conversations, listUiState.searchResults) { System.currentTimeMillis() }
    val navBarBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val listBottomClearance = navBarBottom + if (isRegularShell) RegularBottomClearanceDp else DockBottomClearanceDp
    val isSearchMode = listUiState.searchQuery.trim().isNotEmpty()

    Box(modifier = modifier.fillMaxSize().graphicsLayer { alpha = enterAlpha.value }.testTag("sidebar.screen")) {
        Column(modifier = Modifier.fillMaxSize()) {
            SidebarHeaderSection(
                isRegularShell = isRegularShell,
                servers = sessionState.savedServers,
                activeServer = sessionState.activeServer,
                isStreamConnected = listUiState.isStreamConnected,
                isRefreshing = manualSyncing || listUiState.isRefreshing,
                streamErrorMessage = listUiState.errorMessage,
                isServerSheetOpen = if (onOpenServerSwitcher != null) isExternalServerSheetOpen else isServerSheetOpen,
                searchQuery = listUiState.searchQuery,
                isSearching = listUiState.isSearching,
                searchFocusRequester = searchFocusRequester,
                searchEscapePriority = if (isRegularShell && adaptiveMetrics.prefersOverlayMasterWhenExpanded) {
                    EscapePriority.OVERLAY_MASTER_SEARCH
                } else {
                    EscapePriority.SEARCH_OR_SELECTION
                },
                onOpenServerSwitcher = {
                    if (onOpenServerSwitcher != null) onOpenServerSwitcher() else isServerSheetOpen = true
                },
                onRetryStream = {
                    scope.launch {
                        conversationListStore.refresh()
                        conversationListStore.startActivityStream()
                    }
                },
                onNewConversation = {
                    openSwipeRowId = null
                    focusManager.clearFocus()
                    onNewConversation()
                },
                onSearchQueryChange = { openSwipeRowId = null; conversationListStore.setSearchQuery(it) },
                onClearSearch = { openSwipeRowId = null; conversationListStore.setSearchQuery("") },
                onFocusTargetAttachedChange = { isSearchFieldAttached = it },
            )

            AnimatedVisibility(
                visible = manualSyncing || listUiState.isRefreshing || pullOffsetPx.value > 4f,
                enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
                exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
            ) {
                Box(modifier = Modifier.fillMaxWidth().height(36.dp), contentAlignment = Alignment.Center) {
                    MochyRunningSpinnerArc(
                        isDark = tokens.isDark,
                        size = 16.dp,
                        strokeWidth = 1.8.dp,
                        reducedMotion = reducedMotion,
                        arcColor = tokens.accentInk,
                        trackColor = tokens.fill2,
                    )
                }
            }

            LazyColumn(
                state = listState,
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .nestedScroll(pullConnection)
                    .interactiveImeDismissOnScroll(),
                contentPadding = PaddingValues(start = 12.dp, end = 12.dp, top = 10.dp, bottom = listBottomClearance),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                if (isSearchMode) {
                    sidebarSearchItems(
                        listUiState = listUiState,
                        activeBranchId = activeBranchId,
                        displayPrefs = displayPrefs,
                        openSwipeRowId = openSwipeRowId,
                        sunkRowId = contextMenuBranch?.id,
                        nowEpochMs = nowEpochMs,
                        draftPreviewsByBranchId = draftPreviewsByBranchId,
                        rowActions = rowActions,
                    )
                } else {
                    sidebarBucketedItems(
                        listUiState = listUiState,
                        ephemeralDraft = ephemeralDraft,
                        activeBranchId = activeBranchId,
                        displayPrefs = displayPrefs,
                        openSwipeRowId = openSwipeRowId,
                        sunkRowId = contextMenuBranch?.id,
                        nowEpochMs = nowEpochMs,
                        draftPreviewsByBranchId = draftPreviewsByBranchId,
                        rowActions = rowActions,
                        onSelectDraft = { (onSelectDraft ?: onNewConversation).invoke() },
                    )
                }
            }
        }

        if (onOpenServerSwitcher == null) {
            ServerSwitcherSheet(
                visible = isServerSheetOpen,
                servers = sessionState.savedServers,
                activeServerId = sessionState.activeServer?.id,
                onSelectServer = { profile -> if (onSwitchServer != null) onSwitchServer(profile.id) else sessionStore.switchServer(profile.id) },
                onAddServer = onAddServer,
                onDismissRequest = { isServerSheetOpen = false },
            )
        }

        val liveContextMenuBranch = remember(contextMenuBranch, listUiState.conversations, listUiState.searchResults) {
            val snapshot = contextMenuBranch ?: return@remember null
            listUiState.conversations.asSequence()
                .flatMap { it.branches.asSequence() }
                .firstOrNull { it.id == snapshot.id }
                ?: listUiState.searchResults.firstOrNull { it.id == snapshot.id }
                ?: snapshot
        }

        ConversationContextMenuOverlay(
            branch = liveContextMenuBranch,
            onDismissRequest = { contextMenuBranch = null },
            onTogglePin = rowActions.onTogglePin,
            onToggleRead = rowActions.onToggleRead,
            onRequestRename = { target ->
                renameText = target.title
                renameTarget = target
            },
            onRequestDelete = rowActions.onRequestDelete,
        )

        MochyInputDialog(
            visible = renameTarget != null,
            title = "重命名对话",
            value = renameText,
            onValueChange = { renameText = it },
            placeholder = "对话标题",
            confirmLabel = "保存",
            confirmEnabled = renameText.trim().isNotEmpty(),
            onConfirm = {
                val target = renameTarget
                val nextTitle = renameText.trim()
                renameTarget = null
                if (target != null && nextTitle.isNotEmpty()) {
                    scope.launch { conversationListStore.renameBranch(target.id, nextTitle) }
                }
            },
            onDismissRequest = { renameTarget = null },
        )

        MochyConfirmDialog(
            visible = deleteTarget != null,
            title = "删除对话？",
            body = deleteTarget?.let { "将永久删除「${it.title.ifBlank { "新对话" }}」及其分支记录。" },
            confirmLabel = "删除",
            isDanger = true,
            onConfirm = {
                val target = deleteTarget
                deleteTarget = null
                if (target != null) {
                    conversationListStore.deleteBranchAsync(target.id)
                }
            },
            onDismissRequest = { deleteTarget = null },
        )
    }
}
