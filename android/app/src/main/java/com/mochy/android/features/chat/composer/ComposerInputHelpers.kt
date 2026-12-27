package com.mochy.android.features.chat.composer

import android.content.Context
import android.net.Uri
import android.util.Log
import android.webkit.MimeTypeMap
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.content.MediaType
import androidx.compose.foundation.content.ReceiveContentListener
import androidx.compose.foundation.content.consume
import androidx.compose.foundation.content.hasMediaType
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.platform.LocalContext
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.shared.media.PASTE_CACHE_DIR_NAME
import com.mochy.android.shared.media.PickedLocalAttachment
import com.mochy.android.shared.media.STALE_PASTE_MAX_AGE_MS as SHARED_STALE_PASTE_MAX_AGE_MS
import com.mochy.android.shared.media.extractPastedCacheFileName as sharedExtractPastedCacheFileName
import com.mochy.android.shared.media.pruneStalePastedImages as sharedPruneStalePastedImages
import com.mochy.android.shared.media.resolveLocalAttachment
import com.mochy.android.stores.DraftUiState
import java.io.File
import java.io.IOException
import java.util.Locale
import java.util.UUID
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private const val TAG = "ComposerPaste"
internal const val STALE_PASTE_MAX_AGE_MS: Long = SHARED_STALE_PASTE_MAX_AGE_MS

internal fun isAllowedPastedImageUri(
    scheme: String?,
    authority: String?,
    path: String?,
    packageName: String,
): Boolean = MediaPathRules.isAllowedExternalContentUri(scheme, authority, path, packageName)

internal fun extractPastedCacheFileName(localUri: String?): String? =
    sharedExtractPastedCacheFileName(localUri)

/**
 * Tracks the active composer branch across async paste IO using a monotonic epoch so even an
 * `A -> B -> A` switch never commits Branch A's earlier paste into the reopened branch.
 */
internal class PasteBranchToken(initialKey: String?) {
    data class Ticket(val branchKey: String?, val epoch: Long)

    private val lock = Any()
    private var currentKey: String? = initialKey
    private var epoch: Long = 0L

    fun onBranchChanged(nextKey: String?) = synchronized(lock) {
        if (currentKey != nextKey) {
            currentKey = nextKey
            epoch++
        }
    }

    fun capture(): Ticket = synchronized(lock) { Ticket(currentKey, epoch) }

    fun isCurrent(ticket: Ticket): Boolean = synchronized(lock) {
        currentKey == ticket.branchKey && epoch == ticket.epoch
    }
}

internal fun pruneStalePastedImages(
    cacheDir: File,
    activeFileNames: Set<String> = emptySet(),
    allDraftReferencedUris: Set<String>? = null,
    maxAgeMs: Long = STALE_PASTE_MAX_AGE_MS,
    nowMs: Long = System.currentTimeMillis(),
): Int = sharedPruneStalePastedImages(cacheDir, activeFileNames, allDraftReferencedUris, maxAgeMs, nowMs)

@Immutable
internal data class ComposerModelLimits(
    val activeAgent: AgentPreset?,
    val activeModel: ModelCatalogEntry?,
    val effectiveModelId: String?,
    val maxImages: Int,
    val remainingImages: Int,
    val effectiveThinkingTier: String? = null,
)

internal fun resolveComposerModelLimits(
    draft: DraftUiState,
    models: List<ModelCatalogEntry>,
    agentPresets: List<AgentPreset>,
    activeSelection: BranchAgentSelection? = null,
): ComposerModelLimits {
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draft.selectedAgentId,
        selectedModelId = draft.selectedModelId,
        selectedThinkingTier = draft.thinkingLevel,
        activeSelection = activeSelection,
        agentPresets = agentPresets,
        models = models,
        fallbackToFirstEnabledModel = false,
    )
    val activeAgent = resolved.preset
    val effectiveModelId = resolved.resolvedModelId
    val activeModel = models.firstOrNull { it.id == effectiveModelId } ?: models.firstOrNull { it.enabled }
    val maxImages = (activeModel?.maxImages ?: COMPOSER_MAX_DRAFT_IMAGES).coerceAtMost(COMPOSER_MAX_DRAFT_IMAGES)
    val remainingImages = (maxImages - draft.attachments.count { it.isImage }).coerceAtLeast(0)
    return ComposerModelLimits(
        activeAgent = activeAgent,
        activeModel = activeModel,
        effectiveModelId = effectiveModelId,
        maxImages = maxImages,
        remainingImages = remainingImages,
        effectiveThinkingTier = resolved.resolvedThinkingTier,
    )
}

private sealed interface PasteImageResult {
    data class Accepted(val attachment: PickedLocalAttachment) : PasteImageResult
    data object UnsupportedUri : PasteImageResult
    data object UnsupportedMime : PasteImageResult
    data class TooLarge(val maxBytes: Long) : PasteImageResult
    data object ReadFailed : PasteImageResult
}

/**
 * Receives clipboard and keyboard image URIs via Compose Foundation `contentReceiver`.
 * Rejects disallowed URIs, atomically reserves image slots before async copy, prunes stale
 * pasted temp files off-main, and copies accepted streams into scoped app cache on `Dispatchers.IO`.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun rememberImagePasteListener(
    remainingImages: Int,
    onAddAttachment: (DraftAttachment) -> Unit,
    onError: (String) -> Unit,
    branchKey: String? = null,
    draftAttachments: List<DraftAttachment> = emptyList(),
    allDraftReferencedUris: Set<String>? = null,
): ReceiveContentListener {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val slotTracker = remember(context, scope) { PasteImageSlotTracker() }
    val branchToken = remember(context, scope) { PasteBranchToken(branchKey) }
    val currentRemaining by rememberUpdatedState(remainingImages)
    val currentOnAdd by rememberUpdatedState(onAddAttachment)
    val currentOnError by rememberUpdatedState(onError)
    val draftAttachmentIds = remember(draftAttachments) { draftAttachments.mapTo(HashSet()) { it.id } }
    val currentActivePasteFiles by rememberUpdatedState(
        draftAttachments.mapNotNullTo(HashSet()) { sharedExtractPastedCacheFileName(it.localUri) },
    )

    SideEffect {
        branchToken.onBranchChanged(branchKey)
    }
    LaunchedEffect(draftAttachmentIds) {
        slotTracker.reconcile(draftAttachmentIds)
    }
    LaunchedEffect(branchKey) {
        slotTracker.clearPendingCommits()
    }
    LaunchedEffect(context, allDraftReferencedUris) {
        if (allDraftReferencedUris == null) return@LaunchedEffect
        withContext(Dispatchers.IO) {
            sharedPruneStalePastedImages(context.cacheDir, currentActivePasteFiles, allDraftReferencedUris)
        }
    }

    return remember(context, scope, slotTracker, branchToken) {
        ReceiveContentListener { transferableContent ->
            if (!transferableContent.hasMediaType(MediaType.Image)) {
                return@ReceiveContentListener transferableContent
            }
            val pinnedBranch = branchToken.capture()
            var hitLimit = false
            var hitDisallowedUri = false
            val candidateUris = ArrayList<Uri>()

            val leftover = transferableContent.consume { item ->
                val uri = item.uri ?: return@consume false
                if (!MediaPathRules.isAllowedExternalContentUri(uri.scheme, uri.authority, uri.path, context.packageName)) {
                    hitDisallowedUri = true
                    return@consume true
                }
                if (!slotTracker.tryReserve(currentRemaining)) {
                    hitLimit = true
                    return@consume true
                }
                candidateUris.add(uri)
                true
            }

            if (hitDisallowedUri) {
                currentOnError("暂不支持粘贴该格式的文件")
            }
            if (hitLimit) {
                currentOnError("当前已达图片数量上限")
            }
            if (candidateUris.isNotEmpty()) {
                var unconsumedReservations = candidateUris.size
                scope.launch {
                    try {
                        for (uri in candidateUris) {
                            if (!branchToken.isCurrent(pinnedBranch)) break
                            val result = withContext(Dispatchers.IO) {
                                copyPastedImageToCache(context, uri, COMPOSER_MAX_PASTE_IMAGE_BYTES)
                            }
                            if (!branchToken.isCurrent(pinnedBranch)) {
                                if (result is PasteImageResult.Accepted) {
                                    withContext(NonCancellable + Dispatchers.IO) {
                                        deleteTempFileInPasteCache(context.cacheDir, result.attachment.uriString)
                                    }
                                }
                                break
                            }
                            when (result) {
                                is PasteImageResult.Accepted -> {
                                    val attachment = result.attachment.toDraftAttachment()
                                    slotTracker.markCommitted(attachment.id)
                                    unconsumedReservations--
                                    currentOnAdd(attachment)
                                }
                                PasteImageResult.UnsupportedUri,
                                PasteImageResult.UnsupportedMime,
                                -> {
                                    slotTracker.release()
                                    unconsumedReservations--
                                    currentOnError("暂不支持粘贴该格式的文件")
                                }
                                is PasteImageResult.TooLarge -> {
                                    slotTracker.release()
                                    unconsumedReservations--
                                    val capMb = result.maxBytes / (1024L * 1024L)
                                    currentOnError("粘贴的图片超过 ${capMb}MB 上限")
                                }
                                PasteImageResult.ReadFailed -> {
                                    slotTracker.release()
                                    unconsumedReservations--
                                    currentOnError("无法读取粘贴的图片")
                                }
                            }
                        }
                    } finally {
                        if (unconsumedReservations > 0) {
                            slotTracker.release(unconsumedReservations)
                        }
                    }
                }
            }
            leftover
        }
    }
}

private fun copyPastedImageToCache(
    context: Context,
    uri: Uri,
    maxBytes: Long,
): PasteImageResult {
    if (!MediaPathRules.isAllowedExternalContentUri(uri.scheme, uri.authority, uri.path, context.packageName)) {
        Log.w(TAG, "Rejected disallowed pasted image URI scheme/authority/path")
        return PasteImageResult.UnsupportedUri
    }
    val resolved = resolveLocalAttachment(context, uri, fallbackName = "pasted-image")
        .getOrElse {
            Log.w(TAG, "Failed to resolve pasted image metadata", it)
            return PasteImageResult.ReadFailed
        }
    if (!resolved.mimeType.startsWith("image/", ignoreCase = true)) {
        return PasteImageResult.UnsupportedMime
    }
    if (resolved.sizeBytes > maxBytes) {
        return PasteImageResult.TooLarge(maxBytes)
    }

    val cacheDir = File(context.cacheDir, PASTE_CACHE_DIR_NAME)
    if (!cacheDir.exists() && !cacheDir.mkdirs()) {
        Log.w(TAG, "Unable to create pasted image cache directory")
        return PasteImageResult.ReadFailed
    }

    val ext = MimeTypeMap.getSingleton()
        .getExtensionFromMimeType(resolved.mimeType.lowercase(Locale.ROOT))
        ?.takeIf { it.isNotBlank() }
        ?: "img"
    val destFile = File(cacheDir, "paste-${UUID.randomUUID()}.$ext")

    return try {
        val stream = context.contentResolver.openInputStream(uri)
            ?: return PasteImageResult.ReadFailed
        val copiedBytes = stream.use { input ->
            destFile.outputStream().use { output ->
                copyStreamWithLimit(input, output, maxBytes)
            }
        }
        if (copiedBytes <= 0L) {
            deleteTempQuietly(destFile)
            return PasteImageResult.ReadFailed
        }
        PasteImageResult.Accepted(
            PickedLocalAttachment(
                uriString = Uri.fromFile(destFile).toString(),
                displayName = resolved.displayName,
                mimeType = resolved.mimeType,
                sizeBytes = copiedBytes,
            ),
        )
    } catch (e: PasteSizeLimitExceededException) {
        deleteTempQuietly(destFile)
        Log.w(TAG, "Pasted image exceeded byte cap", e)
        PasteImageResult.TooLarge(e.maxBytes)
    } catch (e: IOException) {
        deleteTempQuietly(destFile)
        Log.w(TAG, "I/O error caching pasted image", e)
        PasteImageResult.ReadFailed
    } catch (e: SecurityException) {
        deleteTempQuietly(destFile)
        Log.w(TAG, "Permission denied reading pasted image", e)
        PasteImageResult.ReadFailed
    } catch (e: RuntimeException) {
        deleteTempQuietly(destFile)
        Log.w(TAG, "Unexpected error caching pasted image", e)
        PasteImageResult.ReadFailed
    }
}

private fun deleteTempFileInPasteCache(cacheDir: File, uriString: String) {
    val fileName = sharedExtractPastedCacheFileName(uriString) ?: return
    deleteTempQuietly(File(File(cacheDir, PASTE_CACHE_DIR_NAME), fileName))
}

private fun deleteTempQuietly(file: File) {
    if (file.exists() && !file.delete()) {
        Log.w(TAG, "Could not delete temporary paste file ${file.name}")
    }
}
