package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.CloudSpaceBreadcrumb
import com.mochy.android.domain.workspace.CloudSpaceEntry
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.CloudSpaceUiState
import com.mochy.android.stores.state.formatCloudSpaceUploadError
import com.mochy.android.stores.state.prepareCloudSpaceUploadBatch
import com.mochy.android.stores.state.sanitizeCloudSpaceUploadName
import com.mochy.android.transport.api.CloudSpaceClient
import com.mochy.android.transport.api.CloudSpaceDeleteResult
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Cached directory snapshot keyed by normalized path so predictive-back previews display
 * real parent contents and failed loads never leave a prior folder's list under a new path.
 */
data class CloudSpaceDirectorySnapshot(
    val path: String,
    val breadcrumbs: List<CloudSpaceBreadcrumb>,
    val entries: List<CloudSpaceEntry>,
    val totalEntries: Int,
    val errorMessage: String? = null,
    val isLoading: Boolean = false,
)

/**
 * Domain store for Cloud Space browsing, search, multi-select batch operations, presigned
 * uploads, impact-checked deletion (including HTTP 409 impact drift refreshes), and byte loads.
 */
class CloudSpaceStore(
    private val cloudSpaceClient: CloudSpaceClient,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val directoryGeneration = AtomicLong(0L)
    private val directoryJob = AtomicReference<Job?>(null)
    @Volatile
    private var activeScope: ServerIdentityScope? = null

    private val _state = MutableStateFlow(CloudSpaceUiState())
    val state: StateFlow<CloudSpaceUiState> = _state.asStateFlow()

    private val _directorySnapshots = MutableStateFlow<Map<String, CloudSpaceDirectorySnapshot>>(emptyMap())
    val directorySnapshots: StateFlow<Map<String, CloudSpaceDirectorySnapshot>> = _directorySnapshots.asStateFlow()

    fun snapshotForPath(path: String): CloudSpaceDirectorySnapshot? {
        val normalized = CloudSpacePathRules.normalizePath(path) ?: return null
        return _directorySnapshots.value[normalized]
    }

    fun loadDirectory(
        path: String = _state.value.currentPath,
        limit: Int = 100,
        offset: Int = 0,
    ): Job {
        val normalized = CloudSpacePathRules.normalizePath(path) ?: run {
            _state.update { it.copy(errorMessage = "Invalid Cloud Space path") }
            return completedJob()
        }
        val dirGen = directoryGeneration.incrementAndGet()
        directoryJob.getAndSet(null)?.cancel()
        val job = scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent()) return@launchGuarded
            val pathChanged = normalized != _state.value.currentPath
            val query = _state.value.searchQuery.trim().takeIf { it.isNotEmpty() }
            val cached = if (query == null) _directorySnapshots.value[normalized] else null
            val crumbs = cached?.breadcrumbs
                ?: CloudSpacePathRules.buildBreadcrumbs(normalized)
                ?: listOf(CloudSpaceBreadcrumb(label = "~", normalizedPath = ""))
            val initialEntries = cached?.entries ?: if (pathChanged) emptyList() else _state.value.entries
            val initialTotal = cached?.totalEntries ?: if (pathChanged) 0 else _state.value.totalEntries

            _state.update {
                it.copy(
                    currentPath = normalized, breadcrumbs = crumbs.map { item -> item.label },
                    breadcrumbItems = crumbs, entries = initialEntries, totalEntries = initialTotal,
                    selectedEntryIds = if (pathChanged) emptySet() else it.selectedEntryIds,
                    isSelectionMode = if (pathChanged) false else it.isSelectionMode,
                    isLoading = true, errorMessage = null,
                )
            }
            if (query == null) putSnapshot(normalized, crumbs, initialEntries, initialTotal, errorMessage = null, isLoading = true)
            try {
                val page = cloudSpaceClient.listDirectory(normalized, query, limit, offset)
                if (!isCurrent() || directoryGeneration.get() != dirGen) return@launchGuarded
                val sorted = CloudSpacePathRules.sortEntries(page.entries, normalized.isEmpty())
                _state.update { it.copy(entries = sorted, totalEntries = page.total, isLoading = false, errorMessage = null) }
                if (query == null) putSnapshot(normalized, crumbs, sorted, page.total, errorMessage = null, isLoading = false)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent() || directoryGeneration.get() != dirGen) return@launchGuarded
                val errMsg = e.message ?: "Failed to load directory"
                val fallbackEntries = cached?.entries ?: if (pathChanged) emptyList() else _state.value.entries
                val fallbackTotal = cached?.totalEntries ?: if (pathChanged) 0 else _state.value.totalEntries
                _state.update { it.copy(entries = fallbackEntries, totalEntries = fallbackTotal, isLoading = false, errorMessage = errMsg) }
                if (query == null) putSnapshot(normalized, crumbs, fallbackEntries, fallbackTotal, errorMessage = errMsg, isLoading = false)
            }
        }
        directoryJob.set(job)
        return job
    }

    fun navigateUp(): Job = _state.value.currentPath.let { cur ->
        if (cur.isEmpty()) completedJob() else loadDirectory(cur.substringBeforeLast('/', missingDelimiterValue = ""))
    }

    fun setSearchQuery(query: String): Job { _state.update { it.copy(searchQuery = query) }; return loadDirectory(_state.value.currentPath) }
    fun setShowHidden(showHidden: Boolean) = _state.update { it.withShowHidden(showHidden) }
    fun setPendingModalDraft(draft: CloudSpaceModalDraft?) = _state.update { if (it.pendingModalDraft == draft) it else it.copy(pendingModalDraft = draft) }
    fun clearPendingModalDraft() = setPendingModalDraft(null)

    fun createFolder(name: String): Job {
        val clean = validSingleName(name) ?: run {
            _state.update { it.withModalFailure("Invalid folder name").copy(errorMessage = "Invalid folder name") }
            return completedJob()
        }
        val base = _state.value.currentPath
        val targetPath = if (base.isEmpty()) clean else "$base/$clean"
        return launchMutation("Failed to create folder", { cloudSpaceClient.createFolder(targetPath) }, markModalSubmitting = true) { s, created ->
            s.withSortedEntries(s.entries.filterNot { it.id == created.id } + created, s.totalEntries + 1)
                .withClearedModalIfMatches { it is CloudSpaceModalDraft.NewFolder }
        }
    }

    fun renameEntry(entry: CloudSpaceEntry, newName: String): Job {
        val clean = validSingleName(newName) ?: run {
            _state.update { it.withModalFailure("Invalid entry name").copy(errorMessage = "Invalid entry name") }
            return completedJob()
        }
        val parent = CloudSpacePathRules.normalizePath(entry.path).orEmpty()
            .substringBeforeLast('/', missingDelimiterValue = "")
        val destPath = if (parent.isEmpty()) clean else "$parent/$clean"
        return launchMutation("Failed to rename entry", { cloudSpaceClient.renameOrMove(entry.id, destPath, entry.isDir) }, markModalSubmitting = true) { s, moved ->
            s.withSortedEntries(s.entries.map { if (it.id == entry.id) moved else it })
                .withClearedModalIfMatches { it is CloudSpaceModalDraft.Rename }
        }
    }

    fun requestDelete(entry: CloudSpaceEntry): Job {
        _state.update { it.withDeleteDialogCleared().copy(pendingDeleteTarget = entry, errorMessage = null) }
        return launchMutation("Failed to inspect delete impact", { cloudSpaceClient.fetchDeleteImpact(entry.id, entry.isDir) }) { s, impact ->
            s.copy(pendingDeleteImpact = impact)
        }
    }

    fun confirmDelete(force: Boolean = true): Job {
        val target = _state.value.pendingDeleteTarget ?: return completedJob()
        val impact = _state.value.pendingDeleteImpact
        return launchMutation(
            defaultError = "Failed to delete entry",
            fetch = { cloudSpaceClient.deleteEntry(target.id, target.isDir, force, impact?.impactToken) },
        ) { s, result ->
            when (result) {
                is CloudSpaceDeleteResult.Deleted -> s.withRemovedEntryIds(setOf(target.id)).withDeleteDialogCleared()
                is CloudSpaceDeleteResult.ConflictImpactChanged -> s.withDeleteConflict(target, result.impact)
            }
        }
    }

    fun dismissDeleteDialog() = _state.update { it.withDeleteDialogCleared() }

    fun toggleSelection(entryId: String) = _state.update { s ->
        val next = if (entryId in s.selectedEntryIds) s.selectedEntryIds - entryId else s.selectedEntryIds + entryId
        s.copy(selectedEntryIds = next, isSelectionMode = next.isNotEmpty())
    }

    fun clearSelection() = _state.update { it.copy(selectedEntryIds = emptySet(), isSelectionMode = false) }

    fun batchMoveSelected(destDir: String): Job {
        val normalizedDest = CloudSpacePathRules.normalizePath(destDir) ?: run {
            _state.update { it.copy(errorMessage = "Invalid destination directory") }
            return completedJob()
        }
        val selected = _state.value.entries.filter { it.id in _state.value.selectedEntryIds }
        if (selected.isEmpty()) return completedJob()
        val moves = selected.map { e -> e to if (normalizedDest.isEmpty()) e.name else "$normalizedDest/${e.name}" }
        val movedIds = selected.map { it.id }.toSet()
        return launchMutation("Failed to move selected entries", { cloudSpaceClient.batchMove(moves) }, markModalSubmitting = true) { s, _ ->
            val stayed = normalizedDest == s.currentPath
            val remaining = if (stayed) s.entries else s.entries.filterNot { it.id in movedIds }
            s.copy(
                entries = remaining,
                totalEntries = if (stayed) s.totalEntries else remaining.size,
                selectedEntryIds = emptySet(),
                isSelectionMode = false,
            ).withClearedModalIfMatches { it is CloudSpaceModalDraft.Move }
        }
    }

    fun batchDeleteSelected(force: Boolean = true): Job {
        val selected = _state.value.entries.filter { it.id in _state.value.selectedEntryIds }
        if (selected.isEmpty()) return completedJob()
        return launchMutation("Failed to delete selected entries", { executeBatchDelete(selected, force) }, markModalSubmitting = true) { s, outcome ->
            val conflict = outcome.conflict
            if (conflict != null) {
                s.withRemovedEntryIds(outcome.deletedIds).withDeleteConflict(conflict.first, conflict.second.impact)
            } else {
                s.withRemovedEntryIds(outcome.deletedIds, clearAllSelection = true)
                    .withClearedModalIfMatches { it is CloudSpaceModalDraft.Delete }
            }
        }
    }

    fun submitUploadDraft(byteReader: suspend (uriString: String) -> Result<ByteArray>): Job {
        val draft = _state.value.pendingModalDraft as? CloudSpaceModalDraft.Upload ?: return completedJob()
        if (draft.files.isEmpty() || _state.value.isUploading || draft.isSubmitting) return completedJob()
        val resolvedTarget = CloudSpacePathRules.normalizePath(draft.targetDirectory) ?: run {
            _state.update { it.withUploadFailed("Invalid Cloud Space path") }; return completedJob()
        }
        val queued = draft.files
        return scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent()) return@launchGuarded
            _state.update { it.withUploadStarted(queued.size, isReadingLocalBytes = true) }
            val batch = prepareCloudSpaceUploadBatch(queued, isCurrent, byteReader)
            if (!isCurrent()) return@launchGuarded
            if (batch.prepared.isEmpty()) {
                val msg = formatCloudSpaceUploadError(batch.readFailed.size, 0) ?: "无法读取所选文件"
                _state.update { it.withUploadFailed(msg, remainingFiles = batch.readFailed) }
                return@launchGuarded
            }
            _state.update { it.copy(isReadingUploadBytes = false, uploadProgressText = "0/${batch.prepared.size}") }
            try {
                val outcome = cloudSpaceClient.uploadBatch(resolvedTarget, batch.prepared.map { it.second })
                if (!isCurrent()) return@launchGuarded
                val rejectedItems = batch.prepared.filter { it.second.relativePath in outcome.rejectedErrors }.map { it.first }
                val allFailed = batch.readFailed + rejectedItems
                val errorMsg = formatCloudSpaceUploadError(batch.readFailed.size, rejectedItems.size)
                _state.update { s ->
                    s.withUploadCompleted(resolvedTarget, outcome.uploadedEntries, batch.prepared.size, errorMsg, allFailed)
                        .also(::syncCurrentSnapshot)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent()) return@launchGuarded
                _state.update { it.withUploadFailed(e.message ?: "Upload failed", remainingFiles = queued) }
            }
        }
    }

    fun uploadFiles(inputs: List<CloudSpaceUploadInput>, targetPath: String? = null): Job {
        if (inputs.isEmpty()) return completedJob()
        val resolvedTarget = CloudSpacePathRules.normalizePath(
            targetPath ?: (_state.value.pendingModalDraft as? CloudSpaceModalDraft.Upload)?.targetDirectory ?: _state.value.currentPath,
        ) ?: run { _state.update { it.withUploadFailed("Invalid Cloud Space path") }; return completedJob() }
        return scopeOwner.launchGuarded { isCurrent ->
            if (!isCurrent()) return@launchGuarded
            _state.update { it.withUploadStarted(inputs.size) }
            try {
                val outcome = cloudSpaceClient.uploadBatch(resolvedTarget, inputs)
                if (!isCurrent()) return@launchGuarded
                val rejectedMsg = outcome.rejectedErrors.takeIf { it.isNotEmpty() }?.let { "${it.size} file(s) rejected" }
                val rejectedDraftFiles = if (outcome.rejectedErrors.isNotEmpty()) {
                    (_state.value.pendingModalDraft as? CloudSpaceModalDraft.Upload)?.files?.filter {
                        sanitizeCloudSpaceUploadName(it.displayName) in outcome.rejectedErrors || it.displayName in outcome.rejectedErrors
                    }?.takeIf { it.isNotEmpty() }
                } else null
                _state.update { s ->
                    s.withUploadCompleted(resolvedTarget, outcome.uploadedEntries, inputs.size, rejectedMsg, rejectedDraftFiles)
                        .also(::syncCurrentSnapshot)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent()) return@launchGuarded
                _state.update { it.withUploadFailed(e.message ?: "Upload failed") }
            }
        }
    }

    /**
     * Downloads raw bytes directly in the caller's coroutine context so cancellation propagates
     * cleanly and large previews are never retained inside [CloudSpaceUiState].
     */
    suspend fun loadFileBytes(entryId: String): ByteArray? {
        val gen = scopeOwner.currentGeneration
        return try {
            val bytes = cloudSpaceClient.downloadFileBytes(entryId)
            if (scopeOwner.isCurrent(gen)) _state.update { it.copy(errorMessage = null) }
            bytes
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (scopeOwner.isCurrent(gen)) _state.update { it.copy(errorMessage = e.message ?: "Failed to load file preview") }
            null
        }
    }

    fun loadSessionReferences(path: String): Job {
        val trimmed = path.trim()
        val resolvedId = _state.value.entries.firstOrNull { it.path == trimmed || it.id == trimmed }?.id ?: trimmed
        return launchMutation(
            defaultError = "Failed to load session references",
            fetch = { cloudSpaceClient.fetchSessionReferences(resolvedId) },
        ) { s, refs -> s.copy(sessionReferences = refs) }
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        tearDown(nextScope = scope, closeScope = false)
        _state.value = CloudSpaceUiState()
    }

    fun close() = tearDown(nextScope = null, closeScope = true)

    private fun tearDown(nextScope: ServerIdentityScope?, closeScope: Boolean) {
        directoryGeneration.incrementAndGet()
        directoryJob.getAndSet(null)?.cancel()
        activeScope = nextScope
        if (closeScope) scopeOwner.close() else scopeOwner.reset()
        _directorySnapshots.value = emptyMap()
    }

    private fun putSnapshot(
        path: String,
        breadcrumbs: List<CloudSpaceBreadcrumb>,
        entries: List<CloudSpaceEntry>,
        totalEntries: Int,
        errorMessage: String?,
        isLoading: Boolean,
    ) {
        val snapshot = CloudSpaceDirectorySnapshot(path, breadcrumbs, entries, totalEntries, errorMessage, isLoading)
        _directorySnapshots.update { it + (path to snapshot) }
    }

    private fun syncCurrentSnapshot(uiState: CloudSpaceUiState) {
        if (uiState.searchQuery.isNotBlank()) return
        putSnapshot(
            uiState.currentPath, uiState.breadcrumbItems, uiState.entries,
            uiState.totalEntries, uiState.errorMessage, uiState.isLoading,
        )
    }

    private suspend fun executeBatchDelete(
        selected: List<CloudSpaceEntry>,
        force: Boolean,
    ): BatchDeleteOutcome {
        val deletedIds = mutableSetOf<String>()
        for (entry in selected) {
            val impact = cloudSpaceClient.fetchDeleteImpact(entry.id, entry.isDir)
            when (val res = cloudSpaceClient.deleteEntry(entry.id, entry.isDir, force, impact.impactToken)) {
                is CloudSpaceDeleteResult.Deleted -> deletedIds += entry.id
                is CloudSpaceDeleteResult.ConflictImpactChanged -> {
                    return BatchDeleteOutcome(deletedIds = deletedIds, conflict = entry to res)
                }
            }
        }
        return BatchDeleteOutcome(deletedIds = deletedIds, conflict = null)
    }

    private data class BatchDeleteOutcome(
        val deletedIds: Set<String>,
        val conflict: Pair<CloudSpaceEntry, CloudSpaceDeleteResult.ConflictImpactChanged>?,
    )

    private fun <T> launchMutation(
        defaultError: String,
        fetch: suspend () -> T,
        markModalSubmitting: Boolean = false,
        reduce: (CloudSpaceUiState, T) -> CloudSpaceUiState,
    ): Job = scopeOwner.launchGuarded { isCurrent ->
        if (!isCurrent()) return@launchGuarded
        _state.update { s ->
            val modal = if (markModalSubmitting) s.pendingModalDraft?.withSubmissionState(true, null) else s.pendingModalDraft
            s.copy(isLoading = true, errorMessage = null, pendingModalDraft = modal)
        }
        try {
            val result = fetch()
            if (!isCurrent()) return@launchGuarded
            _state.update { reduce(it, result).copy(isLoading = false).also(::syncCurrentSnapshot) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!isCurrent()) return@launchGuarded
            val message = e.message ?: defaultError
            _state.update { it.withModalFailure(message).copy(isLoading = false, errorMessage = message) }
        }
    }

    private fun validSingleName(raw: String): String? =
        raw.trim().takeIf { it.isNotEmpty() && !it.contains('/') && it != "." && it != ".." }

    private fun completedJob(): Job = Job().apply { complete() }
}
