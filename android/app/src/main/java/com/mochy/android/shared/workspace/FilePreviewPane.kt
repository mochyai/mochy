package com.mochy.android.shared.workspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpacePathRules
import com.mochy.android.domain.workspace.FilePreviewKind
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.PredictiveBackVisualState
import com.mochy.android.shared.navigation.mochyPredictiveBackTransform
import java.io.File
import kotlinx.coroutines.delay

private const val COPY_FEEDBACK_MS = 1500L

/**
 * Pure UI payload rendered by [FilePreviewPane].
 */
@Immutable
data class FilePreviewContent(
    val fileName: String,
    val path: String,
    val source: FilePreviewSource = FilePreviewSource.CLOUD_SPACE,
    val mimeType: String = "",
    val sizeBytes: Long = 0L,
    val encoding: String? = null,
    val textContent: String? = null,
    val binaryBytes: ByteArray? = null,
    val localFile: File? = null,
    val isLoading: Boolean = false,
    val errorMessage: String? = null,
    val loadedBytes: Long = 0L,
    val hasMoreChunks: Boolean = false,
) {
    override fun equals(other: Any?): Boolean {
        if (this === other) return true
        if (other !is FilePreviewContent) return false
        return fileName == other.fileName &&
            path == other.path &&
            source == other.source &&
            mimeType == other.mimeType &&
            sizeBytes == other.sizeBytes &&
            encoding == other.encoding &&
            textContent == other.textContent &&
            binaryBytes.contentEquals(other.binaryBytes) &&
            localFile == other.localFile &&
            isLoading == other.isLoading &&
            errorMessage == other.errorMessage &&
            loadedBytes == other.loadedBytes &&
            hasMoreChunks == other.hasMoreChunks
    }

    override fun hashCode(): Int {
        var result = fileName.hashCode()
        result = 31 * result + path.hashCode()
        result = 31 * result + source.hashCode()
        result = 31 * result + mimeType.hashCode()
        result = 31 * result + sizeBytes.hashCode()
        result = 31 * result + (encoding?.hashCode() ?: 0)
        result = 31 * result + (textContent?.hashCode() ?: 0)
        result = 31 * result + (binaryBytes?.contentHashCode() ?: 0)
        result = 31 * result + (localFile?.hashCode() ?: 0)
        result = 31 * result + isLoading.hashCode()
        result = 31 * result + (errorMessage?.hashCode() ?: 0)
        result = 31 * result + loadedBytes.hashCode()
        result = 31 * result + hasMoreChunks.hashCode()
        return result
    }
}

/**
 * Layer-3 full-screen opaque file preview pane classifying content via
 * [CloudSpacePathRules.classifyPreviewKind] (`MARKDOWN`, `CODE`, `JSON`, `CSV`, `IMAGE`,
 * `PDF`, `TEXT`, `BINARY`) (`CS-06`).
 */
@Composable
fun FilePreviewPane(
    content: FilePreviewContent,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
    initialScrollOffsetPx: Int = 0,
    initialShowRawSource: Boolean = false,
    onScrollOffsetChange: ((Int) -> Unit)? = null,
    onShowRawSourceChange: ((Boolean) -> Unit)? = null,
    initialImageScale: Float = 1f,
    initialImageOffsetXPx: Float = 0f,
    initialImageOffsetYPx: Float = 0f,
    onImageTransformChange: ((scale: Float, offsetXPx: Float, offsetYPx: Float) -> Unit)? = null,
    initialPdfPageIndex: Int = 0,
    onPdfPageChange: ((Int) -> Unit)? = null,
    initialPdfScale: Float = 1f,
    initialPdfOffsetXPx: Float = 0f,
    initialPdfOffsetYPx: Float = 0f,
    initialPdfViewportWidthPx: Float = 0f,
    initialPdfViewportHeightPx: Float = 0f,
    onPdfTransformChange: ((scale: Float, offsetXPx: Float, offsetYPx: Float, viewportWidthPx: Float, viewportHeightPx: Float) -> Unit)? = null,
    onQuoteToChat: ((spaceReference: String) -> Unit)? = null,
    onDownload: (() -> Unit)? = null,
    onShare: (() -> Unit)? = null,
    onLoadMore: (() -> Unit)? = null,
    onLinkClick: (String) -> Unit = {},
    isDocked: Boolean = false,
    footerContent: (@Composable () -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current

    val previewKind = remember(content.fileName, content.mimeType) {
        CloudSpacePathRules.classifyPreviewKind(content.fileName, content.mimeType)
    }
    val supportsFormattedToggle = previewKind == FilePreviewKind.MARKDOWN ||
        previewKind == FilePreviewKind.CSV ||
        previewKind == FilePreviewKind.JSON

    var showRawSource by remember(content.path) { mutableStateOf(initialShowRawSource) }
    var copiedNotice by remember(content.path) { mutableStateOf(false) }
    var backVisual by remember { mutableStateOf(PredictiveBackVisualState()) }

    LaunchedEffect(copiedNotice) {
        if (copiedNotice) {
            delay(COPY_FEEDBACK_MS)
            copiedNotice = false
        }
    }

    MochyPredictiveBackHandler(
        enabled = !isDocked,
        onBackCompleted = onClose,
        onProgressChanged = { backVisual = it },
    )

    val subtitleText = remember(content.source, content.sizeBytes, content.encoding) {
        buildList {
            add(content.source.labelZh)
            if (content.sizeBytes > 0L) add(formatByteSize(content.sizeBytes))
            content.encoding?.takeIf { it.isNotBlank() }?.let { add(it) }
        }.joinToString(" · ")
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .let { mod -> if (isDocked) mod else mod.mochyPredictiveBackTransform(backVisual, MochyTheme.reducedMotion) }
            .background(if (isDocked) Color.Transparent else tokens.plateSolid),
    ) {
        MochyPageHeader(
            title = content.fileName,
            subtitle = subtitleText,
            onBack = if (isDocked) null else onClose,
            backContentDescription = "关闭预览",
            applyStatusBarPadding = !isDocked,
            actions = {
                if (onQuoteToChat != null && content.source == FilePreviewSource.CLOUD_SPACE) {
                    val spaceRef = CloudSpacePathRules.toSpaceColonReference(content.path) ?: content.path
                    MochyIconButton(
                        onClick = {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onQuoteToChat(spaceRef)
                        },
                        contentDescription = "引用到对话",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.Quote, tint = tokens.accentInk, size = 17.dp)
                    }
                }
                if (supportsFormattedToggle) {
                    MochyIconButton(
                        onClick = {
                            val next = !showRawSource
                            showRawSource = next
                            onShowRawSourceChange?.invoke(next)
                        },
                        contentDescription = if (showRawSource) "查看渲染视图" else "查看源码",
                        active = showRawSource,
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.Code2, tint = tokens.ink2, size = 17.dp)
                    }
                }
                if (!content.textContent.isNullOrEmpty()) {
                    MochyIconButton(
                        onClick = {
                            MediaShareSaver.copyTextToClipboard(
                                context = context,
                                label = content.fileName,
                                text = content.textContent,
                            ).onSuccess {
                                copiedNotice = true
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            }
                        },
                        contentDescription = "复制内容",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(
                            name = if (copiedNotice) MochyIconName.Check else MochyIconName.Copy,
                            tint = if (copiedNotice) tokens.okInk else tokens.ink2,
                            size = 17.dp,
                        )
                    }
                }
                if (onDownload != null) {
                    MochyIconButton(
                        onClick = onDownload,
                        contentDescription = "下载文件",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.Download, tint = tokens.ink2, size = 17.dp)
                    }
                }
                if (onShare != null) {
                    MochyIconButton(
                        onClick = onShare,
                        contentDescription = "分享文件",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.Share2, tint = tokens.ink2, size = 17.dp)
                    }
                }
                if (isDocked) {
                    MochyIconButton(
                        onClick = onClose,
                        contentDescription = "关闭预览",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 17.dp)
                    }
                }
            },
        )

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(0.5.dp)
                .background(tokens.line),
        )

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth(),
        ) {
            when {
                content.isLoading -> Box(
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
                !content.errorMessage.isNullOrBlank() -> Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(24.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    MochyText(
                        text = content.errorMessage,
                        style = MochyTheme.typography.body,
                        color = tokens.dangerInk,
                    )
                }
                previewKind == FilePreviewKind.PDF -> PdfPageViewer(
                    pdfBytes = content.binaryBytes,
                    pdfFile = content.localFile,
                    modifier = Modifier.fillMaxSize(),
                    initialPageIndex = initialPdfPageIndex,
                    onPageChanged = onPdfPageChange?.let { cb -> { page, _ -> cb(page) } },
                    initialZoom = initialPdfScale,
                    initialOffsetXPx = initialPdfOffsetXPx,
                    initialOffsetYPx = initialPdfOffsetYPx,
                    initialViewportWidthPx = initialPdfViewportWidthPx,
                    initialViewportHeightPx = initialPdfViewportHeightPx,
                    onTransformChanged = onPdfTransformChange,
                    documentKey = content.path.ifBlank { content.fileName },
                )
                previewKind == FilePreviewKind.IMAGE -> ZoomableImagePreviewBody(
                    bytes = content.binaryBytes,
                    localFile = content.localFile,
                    fileName = content.fileName,
                    initialScale = initialImageScale,
                    initialOffsetXPx = initialImageOffsetXPx,
                    initialOffsetYPx = initialImageOffsetYPx,
                    onTransformChange = onImageTransformChange,
                )
                previewKind == FilePreviewKind.BINARY -> BinaryFileMetadataBody(
                    content = content,
                    onDownload = onDownload,
                    onShare = onShare,
                )
                else -> ScrollableTextPreviewBody(
                    content = content,
                    previewKind = previewKind,
                    showRawSource = showRawSource,
                    initialScrollOffsetPx = initialScrollOffsetPx,
                    onScrollOffsetChange = onScrollOffsetChange,
                    onLinkClick = onLinkClick,
                    onCopyCode = { snippet ->
                        MediaShareSaver.copyTextToClipboard(context, content.fileName, snippet)
                    },
                    onLoadMore = onLoadMore,
                )
            }
        }

        if (footerContent != null) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .let { mod -> if (isDocked) mod else mod.windowInsetsPadding(WindowInsets.navigationBars) },
            ) {
                footerContent()
            }
        } else if (!isDocked) {
            Box(modifier = Modifier.windowInsetsPadding(WindowInsets.navigationBars))
        }
    }
}
