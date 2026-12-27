package com.mochy.android.features.cloudspace

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.CloudSpaceDirectorySnapshot
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.CloudSpaceUiState

@Composable
internal fun DirectoryPaneContent(
    dirPath: String,
    isCompact: Boolean,
    state: CloudSpaceUiState,
    cachedSnapshot: CloudSpaceDirectorySnapshot?,
    visibleEntries: List<CloudSpaceEntry>,
    hiddenEntryCount: Int,
    searchInput: String,
    isSearchVisible: Boolean,
    sortMode: CloudSpaceSortMode,
    showHidden: Boolean,
    effectiveSelectionMode: Boolean,
    inspectedReferenceEntryName: String?,
    listBottomClearance: Dp,
    modals: CloudSpaceModalState,
    showMasterToggle: Boolean = false,
    isMasterVisible: Boolean = true,
    onToggleMaster: (() -> Unit)? = null,
    onOpenQuickJump: () -> Unit,
    onNavigateToPath: (String) -> Unit,
    onNavigateUp: () -> Unit,
    onSearchQueryChange: (String) -> Unit,
    onToggleSearch: () -> Unit,
    onCycleSortMode: () -> Unit,
    onToggleShowHidden: () -> Unit,
    onToggleSelectionMode: () -> Unit,
    onToggleSelectEntry: (String) -> Unit,
    onInspectReferences: (CloudSpaceEntry) -> Unit,
    onOpenFilePreview: (CloudSpaceEntry) -> Unit,
    onOpenBranch: (String) -> Unit,
    onRequestCreateFolder: () -> Unit,
    onRequestOpenUpload: () -> Unit,
    onUpdateModals: ((CloudSpaceModalState) -> CloudSpaceModalState) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val headerTitle = dirPath.substringAfterLast('/').ifBlank { "文件空间" }
    val isCurrentDir = dirPath == state.currentPath
    val paneBreadcrumbs = if (isCurrentDir) {
        state.breadcrumbItems
    } else {
        cachedSnapshot?.breadcrumbs
            ?: CloudSpacePathRules.buildBreadcrumbs(dirPath).orEmpty()
    }
    val paneEntriesRaw = if (isCurrentDir) visibleEntries else cachedSnapshot?.entries.orEmpty()
    val paneEntries = remember(isCurrentDir, paneEntriesRaw, dirPath, showHidden, sortMode) {
        if (isCurrentDir) {
            paneEntriesRaw
        } else {
            val filtered = if (showHidden) paneEntriesRaw else paneEntriesRaw.filterNot { it.isHidden }
            sortCloudSpaceEntries(entries = filtered, isRootDirectory = dirPath.isEmpty(), sortMode = sortMode)
        }
    }
    val paneHiddenCount = if (isCurrentDir) hiddenEntryCount else paneEntriesRaw.count { it.isHidden }
    val paneErrorMessage = if (isCurrentDir) state.errorMessage else cachedSnapshot?.errorMessage
    val paneIsLoading = if (isCurrentDir) state.isLoading else cachedSnapshot?.isLoading == true

    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = if (isCompact) headerTitle else if (dirPath.isEmpty()) "根目录" else headerTitle,
            onBack = if (isCompact && dirPath.isNotEmpty()) onNavigateUp else null,
            applyStatusBarPadding = isCompact,
            leadingContent = if (!isCompact && showMasterToggle) {
                {
                    RegularCollapsedGlassNavCapsule()
                }
            } else {
                null
            },
            actions = {
                if (isCompact) {
                    MochyIconButton(
                        onClick = onOpenQuickJump,
                        contentDescription = "快速跳转目录",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.FolderTree, tint = tokens.ink2, size = 18.dp)
                    }
                }
                MochyIconButton(
                    onClick = onRequestCreateFolder,
                    contentDescription = "新建文件夹",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.FolderPlus, tint = tokens.ink, size = 18.dp)
                }
                MochyIconButton(
                    onClick = onRequestOpenUpload,
                    contentDescription = "上传文件",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.Upload, tint = tokens.ink, size = 18.dp)
                }
                MochyIconButton(
                    onClick = { onNavigateToPath(dirPath) },
                    contentDescription = "刷新目录",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 17.dp)
                }
            },
        )

        CloudSpaceBreadcrumbsBar(
            currentPath = dirPath,
            breadcrumbItems = paneBreadcrumbs,
            searchQuery = searchInput,
            isSearchVisible = isSearchVisible,
            sortMode = sortMode,
            showHidden = showHidden,
            isSelectionMode = effectiveSelectionMode,
            onNavigateToPath = onNavigateToPath,
            onSearchQueryChange = onSearchQueryChange,
            onToggleSearch = onToggleSearch,
            onCycleSortMode = onCycleSortMode,
            onToggleShowHidden = onToggleShowHidden,
            onToggleSelectionMode = onToggleSelectionMode,
        )

        if (state.isUploading && state.pendingModalDraft !is CloudSpaceModalDraft.Upload) {
            UploadProgressCard(
                isReadingLocalBytes = false,
                uploadProgressText = state.uploadProgressText,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp),
            )
        }
        if (!paneErrorMessage.isNullOrBlank()) {
            CloudSpaceErrorBanner(
                message = paneErrorMessage.orEmpty(),
                onRetry = { onNavigateToPath(dirPath) },
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp),
            )
        }
        CloudSpaceReferencesBar(
            sessionReferences = state.sessionReferences,
            inspectedEntryName = inspectedReferenceEntryName,
            onOpenBranch = onOpenBranch,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 4.dp),
        )

        Box(modifier = Modifier.weight(1f).fillMaxWidth()) {
            when {
                paneIsLoading && paneEntries.isEmpty() -> Box(
                    modifier = Modifier.fillMaxSize(),
                    contentAlignment = Alignment.Center,
                ) {
                    MochyRunningSpinnerArc(
                        isDark = tokens.isDark,
                        size = 24.dp,
                        reducedMotion = MochyTheme.reducedMotion,
                        arcColor = tokens.accentInk,
                        trackColor = tokens.fill2,
                    )
                }
                paneEntries.isEmpty() && paneErrorMessage.isNullOrBlank() && (isCurrentDir || cachedSnapshot != null) -> CloudSpaceEmptyState(
                    isSearching = isCurrentDir && state.searchQuery.isNotBlank(),
                    onCreateFolder = onRequestCreateFolder,
                    onOpenUpload = onRequestOpenUpload,
                    modifier = Modifier.fillMaxSize().padding(bottom = listBottomClearance),
                )
                else -> LazyColumn(
                    modifier = Modifier.fillMaxSize(),
                    contentPadding = PaddingValues(start = 8.dp, end = 8.dp, top = 4.dp, bottom = listBottomClearance),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    items(items = paneEntries, key = { it.id }) { entry ->
                        CloudSpaceEntryRow(
                            entry = entry,
                            isSelectionMode = effectiveSelectionMode,
                            isSelected = entry.id in state.selectedEntryIds,
                            onOpenDirectory = { dir -> onNavigateToPath(dir.path) },
                            onOpenFilePreview = { file ->
                                onInspectReferences(file)
                                onOpenFilePreview(file)
                            },
                            onToggleSelect = onToggleSelectEntry,
                            onOpenActions = { target -> onUpdateModals { it.copy(actionMenuEntry = target) } },
                        )
                    }
                    item(key = "directory_footer") {
                        val hiddenSuffix = if (!showHidden && paneHiddenCount > 0) " · $paneHiddenCount 项已隐藏" else ""
                        val summary = if (isCurrentDir && state.searchQuery.isNotBlank()) "匹配 ${paneEntries.size} 项$hiddenSuffix"
                        else "共 ${paneEntries.size} 项$hiddenSuffix"
                        MochyText(
                            text = summary,
                            style = typography.meta,
                            color = tokens.ink3,
                            tabularNums = true,
                            modifier = Modifier.padding(horizontal = 12.dp, vertical = 10.dp),
                        )
                    }
                }
            }
        }
    }
}

internal fun buildDirectoryStack(currentPath: String): List<String> {
    val clean = currentPath.trim().trim('/')
    if (clean.isEmpty()) return listOf("")
    val segments = clean.split('/').filter { it.isNotBlank() }
    val stack = mutableListOf("")
    var acc = ""
    for (seg in segments) {
        acc = if (acc.isEmpty()) seg else "$acc/$seg"
        stack.add(acc)
    }
    return stack
}
