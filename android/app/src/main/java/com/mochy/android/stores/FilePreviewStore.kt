package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.FilePreviewKind
import com.mochy.android.domain.workspace.MediaPathRules
import java.nio.charset.StandardCharsets
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import java.util.concurrent.atomic.AtomicReference
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext

/**
 * Backing source for a file preview opened via [FilePreviewStore].
 */
enum class FilePreviewOrigin {
    CLOUD_SPACE,
    ENVIRONMENT,
    ATTACHMENT,
}

/**
 * Immutable input describing the file preview to fetch and classify.
 */
data class FilePreviewRequest(
    val entryId: String,
    val fileName: String,
    val path: String,
    val origin: FilePreviewOrigin,
    val mimeType: String = "",
    val sizeBytes: Long = 0L,
    val cloudEntryId: String? = null,
    val environmentId: String? = null,
)

/**
 * Per-entry UI viewport continuity snapshot retained across docked <-> full-screen preview
 * transitions (`760dp` boundary) without causing StateFlow recomposition on every scroll pixel.
 */
data class FilePreviewViewportState(
    val scrollOffsetPx: Int = 0,
    val showRawSource: Boolean = false,
    val imageScale: Float = 1f,
    val imageOffsetXPx: Float = 0f,
    val imageOffsetYPx: Float = 0f,
    val pdfPageIndex: Int = 0,
    val pdfScale: Float = 1f,
    val pdfOffsetXPx: Float = 0f,
    val pdfOffsetYPx: Float = 0f,
    val viewportWidthPx: Float = 0f,
    val viewportHeightPx: Float = 0f,
)

/**
 * Pure UI-agnostic file preview state produced by [FilePreviewStore].
 */
data class FilePreviewUiState(
    val entryId: String? = null,
    val fileName: String = "",
    val path: String = "",
    val origin: FilePreviewOrigin = FilePreviewOrigin.CLOUD_SPACE,
    val kind: FilePreviewKind = FilePreviewKind.BINARY,
    val mimeType: String = "",
    val sizeBytes: Long = 0L,
    val isLoading: Boolean = false,
    val isTruncated: Boolean = false,
    val encoding: String? = null,
    val textContent: String? = null,
    val binaryBytes: ByteArray? = null,
    val errorMessage: String? = null,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is FilePreviewUiState) return false
        val bytesEqual = when {
            binaryBytes == null && other.binaryBytes == null -> true
            binaryBytes != null && other.binaryBytes != null -> binaryBytes.contentEquals(other.binaryBytes)
            else -> false
        }
        return entryId == other.entryId &&
            fileName == other.fileName &&
            path == other.path &&
            origin == other.origin &&
            kind == other.kind &&
            mimeType == other.mimeType &&
            sizeBytes == other.sizeBytes &&
            isLoading == other.isLoading &&
            isTruncated == other.isTruncated &&
            encoding == other.encoding &&
            textContent == other.textContent &&
            errorMessage == other.errorMessage &&
            bytesEqual
    }

    override fun hashCode(): Int {
        var result = entryId?.hashCode() ?: 0
        result = 31 * result + fileName.hashCode()
        result = 31 * result + path.hashCode()
        result = 31 * result + origin.hashCode()
        result = 31 * result + kind.hashCode()
        result = 31 * result + mimeType.hashCode()
        result = 31 * result + sizeBytes.hashCode()
        result = 31 * result + isLoading.hashCode()
        result = 31 * result + isTruncated.hashCode()
        result = 31 * result + (encoding?.hashCode() ?: 0)
        result = 31 * result + (textContent?.hashCode() ?: 0)
        result = 31 * result + (binaryBytes?.contentHashCode() ?: 0)
        result = 31 * result + (errorMessage?.hashCode() ?: 0)
        return result
    }
}

/**
 * Loads, classifies via [MediaPathRules], and size-caps file preview content off the main thread
 * (`<= 512 KB` UTF-8 text previews, bounded raw bytes for image/pdf/share) across Cloud Space,
 * Environments, and chat attachments without referencing sibling stores or UI frameworks.
 */
class FilePreviewStore(
    private val cloudSpaceBytesLoader: suspend (entryId: String) -> ByteArray?,
    private val environmentBytesLoader: suspend (envId: String, path: String) -> ByteArray?,
    private val mediaBytesLoader: suspend (pathOrUrl: String) -> ByteArray?,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val maxTextBytes: Int = MediaPathRules.MAX_TEXT_PREVIEW_BYTES,
    private val maxBinaryBytes: Int = DEFAULT_MAX_BINARY_PREVIEW_BYTES,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val requestGeneration = AtomicLong(0L)
    private val activeJob = AtomicReference<Job?>(null)
    private val viewportStates = ConcurrentHashMap<String, FilePreviewViewportState>()

    private val _state = MutableStateFlow(FilePreviewUiState())
    val state: StateFlow<FilePreviewUiState> = _state.asStateFlow()

    fun viewportStateFor(entryId: String): FilePreviewViewportState =
        viewportStates[entryId] ?: FilePreviewViewportState()

    fun updateViewportState(
        entryId: String,
        scrollOffsetPx: Int? = null,
        showRawSource: Boolean? = null,
        imageScale: Float? = null,
        imageOffsetXPx: Float? = null,
        imageOffsetYPx: Float? = null,
        pdfPageIndex: Int? = null,
        pdfScale: Float? = null,
        pdfOffsetXPx: Float? = null,
        pdfOffsetYPx: Float? = null,
        viewportWidthPx: Float? = null,
        viewportHeightPx: Float? = null,
    ) {
        if (entryId.isBlank()) return
        viewportStates.compute(entryId) { _, existing ->
            val base = existing ?: FilePreviewViewportState()
            base.copy(
                scrollOffsetPx = (scrollOffsetPx ?: base.scrollOffsetPx).coerceAtLeast(0),
                showRawSource = showRawSource ?: base.showRawSource,
                imageScale = (imageScale ?: base.imageScale).coerceIn(1f, 5f),
                imageOffsetXPx = imageOffsetXPx?.takeIf { it.isFinite() } ?: base.imageOffsetXPx,
                imageOffsetYPx = imageOffsetYPx?.takeIf { it.isFinite() } ?: base.imageOffsetYPx,
                pdfPageIndex = (pdfPageIndex ?: base.pdfPageIndex).coerceAtLeast(0),
                pdfScale = (pdfScale ?: base.pdfScale).coerceIn(1f, 4f),
                pdfOffsetXPx = pdfOffsetXPx?.takeIf { it.isFinite() } ?: base.pdfOffsetXPx,
                pdfOffsetYPx = pdfOffsetYPx?.takeIf { it.isFinite() } ?: base.pdfOffsetYPx,
                viewportWidthPx = viewportWidthPx?.takeIf { it.isFinite() && it >= 0f } ?: base.viewportWidthPx,
                viewportHeightPx = viewportHeightPx?.takeIf { it.isFinite() && it >= 0f } ?: base.viewportHeightPx,
            )
        }
    }

    fun clearViewportState(entryId: String) {
        if (entryId.isNotBlank()) viewportStates.remove(entryId)
    }

    fun clearViewportStates(entryIds: Collection<String>) {
        if (entryIds.isEmpty()) return
        val activeEntryId = _state.value.entryId
        var clearedActive = false
        for (id in entryIds) {
            if (id.isNotBlank()) {
                viewportStates.remove(id)
                if (id == activeEntryId) clearedActive = true
            }
        }
        if (clearedActive) clear()
    }

    fun load(request: FilePreviewRequest): Job {
        val reqGen = requestGeneration.incrementAndGet()
        activeJob.getAndSet(null)?.cancel()
        val kind = MediaPathRules.classifyPreviewKind(request.fileName, request.mimeType)
        _state.value = FilePreviewUiState(
            entryId = request.entryId,
            fileName = request.fileName,
            path = request.path,
            origin = request.origin,
            kind = kind,
            mimeType = request.mimeType,
            sizeBytes = request.sizeBytes,
            isLoading = true,
        )
        val job = scopeOwner.launchGuarded { isCurrent ->
            try {
                val bytes = fetchBytes(request)
                if (!isCurrent() || requestGeneration.get() != reqGen) return@launchGuarded
                if (bytes == null) {
                    _state.value = FilePreviewUiState(
                        entryId = request.entryId,
                        fileName = request.fileName,
                        path = request.path,
                        origin = request.origin,
                        kind = kind,
                        mimeType = request.mimeType,
                        sizeBytes = request.sizeBytes,
                        isLoading = false,
                        errorMessage = LOAD_FAILED_MESSAGE,
                    )
                    return@launchGuarded
                }
                val resolved = withContext(dispatcher) {
                    buildPreviewState(request, kind, bytes)
                }
                if (!isCurrent() || requestGeneration.get() != reqGen) return@launchGuarded
                _state.value = resolved
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!isCurrent() || requestGeneration.get() != reqGen) return@launchGuarded
                _state.value = FilePreviewUiState(
                    entryId = request.entryId,
                    fileName = request.fileName,
                    path = request.path,
                    origin = request.origin,
                    kind = kind,
                    mimeType = request.mimeType,
                    sizeBytes = request.sizeBytes,
                    isLoading = false,
                    errorMessage = e.message ?: LOAD_FAILED_MESSAGE,
                )
            }
        }
        activeJob.set(job)
        return job
    }

    fun clear() {
        requestGeneration.incrementAndGet()
        activeJob.getAndSet(null)?.cancel()
        _state.value = FilePreviewUiState()
    }

    fun resetForScope(scope: ServerIdentityScope?) {
        requestGeneration.incrementAndGet()
        activeJob.getAndSet(null)?.cancel()
        viewportStates.clear()
        scopeOwner.reset()
        _state.value = FilePreviewUiState()
    }

    fun close() {
        requestGeneration.incrementAndGet()
        activeJob.getAndSet(null)?.cancel()
        viewportStates.clear()
        scopeOwner.close()
    }

    private suspend fun fetchBytes(request: FilePreviewRequest): ByteArray? = when (request.origin) {
        FilePreviewOrigin.CLOUD_SPACE -> {
            val targetId = request.cloudEntryId?.takeIf { it.isNotBlank() } ?: request.path
            cloudSpaceBytesLoader(targetId)
        }
        FilePreviewOrigin.ENVIRONMENT -> {
            val envId = request.environmentId?.takeIf { it.isNotBlank() }
            if (envId != null) environmentBytesLoader(envId, request.path) else mediaBytesLoader(request.path)
        }
        FilePreviewOrigin.ATTACHMENT -> mediaBytesLoader(request.path)
    }

    private fun buildPreviewState(
        request: FilePreviewRequest,
        kind: FilePreviewKind,
        bytes: ByteArray,
    ): FilePreviewUiState {
        val totalSize = if (request.sizeBytes > 0L) request.sizeBytes else bytes.size.toLong()
        if (MediaPathRules.isBinaryPreviewKind(kind)) {
            val withinCap = bytes.size <= maxBinaryBytes
            return FilePreviewUiState(
                entryId = request.entryId,
                fileName = request.fileName,
                path = request.path,
                origin = request.origin,
                kind = kind,
                mimeType = request.mimeType,
                sizeBytes = totalSize,
                isLoading = false,
                isTruncated = !withinCap,
                binaryBytes = if (withinCap) bytes else null,
                errorMessage = if (withinCap) null else BINARY_TOO_LARGE_MESSAGE,
            )
        }
        val truncated = bytes.size > maxTextBytes
        val sliceLength = if (truncated) maxTextBytes else bytes.size
        val decodedText = String(bytes, 0, sliceLength, StandardCharsets.UTF_8)
        return FilePreviewUiState(
            entryId = request.entryId,
            fileName = request.fileName,
            path = request.path,
            origin = request.origin,
            kind = kind,
            mimeType = request.mimeType,
            sizeBytes = totalSize,
            isLoading = false,
            isTruncated = truncated,
            encoding = "UTF-8",
            textContent = decodedText,
            binaryBytes = if (truncated) null else bytes,
        )
    }

    companion object {
        const val DEFAULT_MAX_BINARY_PREVIEW_BYTES: Int = 16 * 1024 * 1024
        const val LOAD_FAILED_MESSAGE: String = "无法加载文件内容，请稍后重试"
        const val BINARY_TOO_LARGE_MESSAGE: String = "文件过大，暂不支持预览"
    }
}
