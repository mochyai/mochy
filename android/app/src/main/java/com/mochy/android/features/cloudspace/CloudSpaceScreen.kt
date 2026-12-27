package com.mochy.android.features.cloudspace

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.MochyRegularSplitLayout
import com.mochy.android.shared.navigation.MochyStackHost
import com.mochy.android.stores.CloudSpaceStore
import com.mochy.android.stores.state.CloudSpaceModalDraft
import kotlinx.coroutines.delay

private const val SEARCH_DEBOUNCE_MS = 260L
private val FloatingDockClearanceDp = 88.dp
private val RegularBottomClearanceDp = 16.dp
private val BatchBarExtraClearanceDp = 96.dp

/**
 * Isolated Cloud Space file manager destination.
 * - On compact viewports: per-directory [MochyStackHost] push/pop (`/` -> `/dir` -> `/dir/sub`)
 *   with animated breadcrumbs and a quick-jump folder-tree sheet button.
 * - On regular tablet/foldable/desktop shells: 2-pane [CloudSpaceTreeBranchPanel] + directory list split.
 */
@Composable
fun CloudSpaceScreen(
    store: CloudSpaceStore,
    onOpenFilePreview: (CloudSpaceEntry) -> Unit,
    onQuotePathsToChat: (List<String>) -> Unit,
    onOpenBranch: (String) -> Unit,
    modifier: Modifier = Modifier,
    isMasterVisible: Boolean = !LocalMochyAdaptiveMetrics.current.prefersOverlayMasterWhenExpanded,
    onToggleMaster: () -> Unit = {},
    onDismissOverlayMaster: () -> Unit = {},
) {
    val state by store.state.collectAsStateWithLifecycle()
    val directorySnapshots by store.directorySnapshots.collectAsStateWithLifecycle()
    val metrics = LocalMochyAdaptiveMetrics.current
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val currentIsImeComposing by rememberUpdatedState(LocalMochyIsImeComposing.current)
    val isWide = metrics.isRegularShell
    val useOverlayMaster = isWide && metrics.prefersOverlayMasterWhenExpanded
    val showMasterToggle = isWide && (!isMasterVisible || useOverlayMaster)

    var searchInput by remember { mutableStateOf(state.searchQuery) }
    var isSearchVisible by remember { mutableStateOf(state.searchQuery.isNotEmpty()) }
    var sortMode by remember { mutableStateOf(CloudSpaceSortMode.DEFAULT) }
    var showQuickJumpSheet by remember { mutableStateOf(false) }
    var selectionModeOverride by remember { mutableStateOf(false) }
    var inspectedReferenceEntryName by remember { mutableStateOf<String?>(null) }
    var modals by remember { mutableStateOf(CloudSpaceModalState()) }
    val showHidden = state.showHidden
    val toggleShowHidden: () -> Unit = { store.setShowHidden(!store.state.value.showHidden) }
    val openUploadSheet: () -> Unit = {
        val current = store.state.value
        val existing = current.pendingModalDraft as? CloudSpaceModalDraft.Upload
        store.setPendingModalDraft(
            existing ?: CloudSpaceModalDraft.Upload(targetDirectory = current.currentPath),
        )
    }

    val rootSnapshot = directorySnapshots[""]
    val rootDirs = remember(rootSnapshot, state.currentPath, state.entries) {
        val rootEntries = rootSnapshot?.entries
            ?: if (state.currentPath.isEmpty()) state.entries else emptyList()
        CloudSpacePathRules.sortEntries(
            entries = rootEntries.filter { it.isDir },
            isRootDirectory = true,
        )
    }

    LaunchedEffect(store) {
        if (state.entries.isEmpty() && !state.isLoading) store.loadDirectory(state.currentPath)
    }
    LaunchedEffect(searchInput) {
        if (searchInput == state.searchQuery) return@LaunchedEffect
        delay(SEARCH_DEBOUNCE_MS)
        store.setSearchQuery(searchInput)
    }
    LaunchedEffect(state.currentPath) { selectionModeOverride = false }

    val effectiveSelectionMode = state.isSelectionMode || selectionModeOverride
    val isSearchActive = isSearchVisible || searchInput.isNotEmpty() || state.searchQuery.isNotEmpty()
    val pathStack = remember(state.currentPath) { buildDirectoryStack(state.currentPath) }

    DisposableEffect(escapeRegistrar, effectiveSelectionMode, isSearchActive) {
        if (escapeRegistrar == null || (!effectiveSelectionMode && !isSearchActive)) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.SEARCH_OR_SELECTION) {
                if (currentIsImeComposing) {
                    false
                } else if (effectiveSelectionMode) {
                    selectionModeOverride = false
                    store.clearSelection()
                    true
                } else if (isSearchActive) {
                    searchInput = ""
                    isSearchVisible = false
                    if (store.state.value.searchQuery.isNotEmpty()) store.setSearchQuery("")
                    true
                } else {
                    false
                }
            }
            onDispose { unregister() }
        }
    }

    MochyPredictiveBackHandler(
        enabled = effectiveSelectionMode || showQuickJumpSheet,
        onBackCompleted = {
            if (showQuickJumpSheet) {
                showQuickJumpSheet = false
            } else {
                selectionModeOverride = false
                store.clearSelection()
            }
        },
    )

    val hiddenEntryCount = remember(state.entries) { state.entries.count { it.isHidden } }
    val visibleEntries = remember(state.entries, state.currentPath, showHidden, sortMode) {
        val filtered = if (showHidden) state.entries else state.entries.filterNot { it.isHidden }
        sortCloudSpaceEntries(entries = filtered, isRootDirectory = state.currentPath.isEmpty(), sortMode = sortMode)
    }
    val selectedEntries = remember(state.entries, state.selectedEntryIds) {
        state.entries.filter { it.id in state.selectedEntryIds }
    }
    val selectedSpacePaths = remember(selectedEntries) {
        selectedEntries.map { CloudSpacePathRules.toSpaceColonReference(it.path) ?: it.path }
    }
    val allVisibleSelected = visibleEntries.isNotEmpty() && visibleEntries.all { it.id in state.selectedEntryIds }
    val navBottomPadding = if (isWide) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val baseBottomClearance = if (isWide) RegularBottomClearanceDp else FloatingDockClearanceDp
    val listBottomClearance = navBottomPadding + baseBottomClearance +
        if (effectiveSelectionMode) BatchBarExtraClearanceDp else 0.dp
    val inspectEntryReferences: (CloudSpaceEntry) -> Unit = { entry ->
        inspectedReferenceEntryName = entry.name
        store.loadSessionReferences(entry.id)
    }

    val renderDirectoryBody: @Composable (dirPath: String, isCompact: Boolean) -> Unit = { dirPath, isCompact ->
        DirectoryPaneContent(
            dirPath = dirPath, isCompact = isCompact, state = state,
            cachedSnapshot = directorySnapshots[dirPath],
            visibleEntries = visibleEntries, hiddenEntryCount = hiddenEntryCount,
            searchInput = searchInput, isSearchVisible = isSearchVisible,
            sortMode = sortMode, showHidden = showHidden,
            effectiveSelectionMode = effectiveSelectionMode,
            inspectedReferenceEntryName = inspectedReferenceEntryName,
            listBottomClearance = listBottomClearance, modals = modals,
            showMasterToggle = showMasterToggle,
            isMasterVisible = isMasterVisible,
            onToggleMaster = onToggleMaster,
            onOpenQuickJump = { showQuickJumpSheet = true },
            onNavigateToPath = { target -> store.loadDirectory(target) },
            onNavigateUp = { store.navigateUp() },
            onSearchQueryChange = { searchInput = it },
            onToggleSearch = {
                isSearchVisible = !isSearchVisible
                if (!isSearchVisible && searchInput.isNotEmpty()) searchInput = ""
            },
            onCycleSortMode = { sortMode = sortMode.next() },
            onToggleShowHidden = toggleShowHidden,
            onToggleSelectionMode = {
                if (effectiveSelectionMode) {
                    selectionModeOverride = false
                    store.clearSelection()
                } else {
                    selectionModeOverride = true
                }
            },
            onToggleSelectEntry = { id -> store.toggleSelection(id) },
            onInspectReferences = inspectEntryReferences,
            onOpenFilePreview = onOpenFilePreview,
            onOpenBranch = onOpenBranch,
            onRequestCreateFolder = { store.setPendingModalDraft(CloudSpaceModalDraft.NewFolder()) },
            onRequestOpenUpload = openUploadSheet,
            onUpdateModals = { update -> modals = update(modals) },
        )
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .onPreviewKeyEvent { event ->
                if (currentIsImeComposing) return@onPreviewKeyEvent false
                if (event.type != KeyEventType.KeyDown || event.nativeKeyEvent.repeatCount > 0) return@onPreviewKeyEvent false
                if ((event.isCtrlPressed || event.isMetaPressed) &&
                    event.isShiftPressed &&
                    event.key == Key.Period
                ) {
                    toggleShowHidden()
                    true
                } else {
                    false
                }
            },
    ) {
        if (isWide) {
            MochyRegularSplitLayout(
                metrics = metrics,
                isMasterVisible = isMasterVisible,
                onDismissOverlayMaster = onDismissOverlayMaster,
                useOverlayMaster = useOverlayMaster,
                masterPane = { colModifier ->
                    Column(modifier = colModifier) {
                        CloudSpaceTreeBranchPanel(
                            currentPath = state.currentPath,
                            activeSection = resolveCloudSpaceMasterSection(state.currentPath),
                            visibleRootDirs = rootDirs.filterNot { it.isHidden },
                            hiddenRootDirs = rootDirs.filter { it.isHidden },
                            showHidden = showHidden,
                            onSelectPath = { path ->
                                store.loadDirectory(path)
                                if (useOverlayMaster) onDismissOverlayMaster()
                            },
                            onToggleShowHidden = toggleShowHidden,
                            modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp),
                        )
                    }
                },
            ) {
                renderDirectoryBody(state.currentPath, false)
            }
        } else {
            MochyStackHost(
                entries = pathStack,
                keyOf = { "cs_dir:$it" },
                onPop = { store.navigateUp() },
                backEnabled = !effectiveSelectionMode && !showQuickJumpSheet && pathStack.size > 1,
            ) { dirPath, _ ->
                renderDirectoryBody(dirPath, true)
            }
        }

        CloudSpaceBatchBar(
            visible = effectiveSelectionMode,
            selectedCount = state.selectedEntryIds.size,
            allVisibleSelected = allVisibleSelected,
            selectedPaths = selectedSpacePaths,
            enabled = !state.isLoading && !state.isUploading,
            onToggleSelectAll = {
                if (allVisibleSelected) {
                    store.clearSelection()
                    selectionModeOverride = true
                } else {
                    visibleEntries.forEach { entry ->
                        if (entry.id !in state.selectedEntryIds) store.toggleSelection(entry.id)
                    }
                }
            },
            onQuotePathsToChat = { paths ->
                selectionModeOverride = false
                store.clearSelection()
                onQuotePathsToChat(paths)
            },
            onRequestBatchMove = {
                store.setPendingModalDraft(
                    CloudSpaceModalDraft.Move(
                        entryIds = state.selectedEntryIds,
                        destDirInput = state.currentPath,
                    ),
                )
            },
            onRequestBatchDelete = {
                if (selectedEntries.size == 1) {
                    store.requestDelete(selectedEntries.first())
                } else if (selectedEntries.isNotEmpty()) {
                    store.setPendingModalDraft(
                        CloudSpaceModalDraft.Delete(batchEntryIds = state.selectedEntryIds),
                    )
                }
            },
            onClearSelection = {
                selectionModeOverride = false
                store.clearSelection()
            },
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .padding(start = 12.dp, end = 12.dp, bottom = navBottomPadding + baseBottomClearance),
        )

        CloudSpaceQuickJumpSheet(
            visible = showQuickJumpSheet,
            currentPath = state.currentPath,
            cachedRootDirs = rootDirs,
            showHidden = showHidden,
            onSelectPath = { store.loadDirectory(it) },
            onToggleShowHidden = toggleShowHidden,
            onDismiss = { showQuickJumpSheet = false },
        )

        CloudSpaceScreenOverlays(
            state = state, modals = modals, store = store,
            onUpdateModals = { update -> modals = update(modals) },
            onEnterSelectionMode = { selectionModeOverride = true },
            onExitSelectionMode = { selectionModeOverride = false },
            onInspectEntryReferences = inspectEntryReferences,
            onOpenFilePreview = onOpenFilePreview,
            onQuotePathsToChat = onQuotePathsToChat,
            onSubmitUploadDraft = { byteReader -> store.submitUploadDraft(byteReader) },
        )
    }
}
