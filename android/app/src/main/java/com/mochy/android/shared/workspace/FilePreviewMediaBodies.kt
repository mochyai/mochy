package com.mochy.android.shared.workspace

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.FilePreviewKind
import com.mochy.android.shared.markdown.MochyCodeBlockWell
import com.mochy.android.shared.markdown.MochyMarkdownText
import com.mochy.android.shared.media.ImageBitmapDecoder
import java.io.File
import java.util.Locale
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.withContext

@Composable
internal fun ScrollableTextPreviewBody(
    content: FilePreviewContent,
    previewKind: FilePreviewKind,
    showRawSource: Boolean,
    initialScrollOffsetPx: Int = 0,
    onScrollOffsetChange: ((Int) -> Unit)? = null,
    onLinkClick: (String) -> Unit,
    onCopyCode: (String) -> Unit,
    onLoadMore: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val text = content.textContent.orEmpty()
    val ext = content.fileName.substringAfterLast('.', missingDelimiterValue = "").lowercase(Locale.ROOT)
    val scrollState = rememberScrollState(initial = initialScrollOffsetPx.coerceAtLeast(0))
    val currentOnScrollChange by rememberUpdatedState(onScrollOffsetChange)

    LaunchedEffect(scrollState) {
        snapshotFlow { scrollState.value }
            .distinctUntilChanged()
            .collect { offsetPx -> currentOnScrollChange?.invoke(offsetPx) }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(scrollState)
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        when {
            previewKind == FilePreviewKind.MARKDOWN && !showRawSource -> MochyMarkdownText(
                markdown = text,
                showCodeLineNumbers = false,
                compactDocumentStyle = true,
                onLinkClick = onLinkClick,
                onCopyCode = onCopyCode,
            )
            previewKind == FilePreviewKind.CSV && !showRawSource -> FilePreviewCsvTable(
                rawText = text,
                isTsv = ext == "tsv" || content.mimeType.equals("text/tab-separated-values", ignoreCase = true),
            )
            previewKind == FilePreviewKind.JSON && !showRawSource -> {
                val formatted = remember(text) { formatPrettyJson(text) }
                MochyCodeBlockWell(
                    code = formatted,
                    language = "json",
                    showLineNumbers = true,
                    onCopy = onCopyCode,
                )
            }
            else -> MochyCodeBlockWell(
                code = text,
                language = ext.ifBlank { "text" },
                showLineNumbers = true,
                onCopy = onCopyCode,
            )
        }

        if (content.hasMoreChunks && onLoadMore != null) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = "已加载 ${formatByteSize(content.loadedBytes)} / ${formatByteSize(content.sizeBytes)}",
                    style = MochyTheme.typography.caption,
                    color = tokens.ink3,
                    tabularNums = true,
                )
                MochyButton(
                    text = "加载更多",
                    onClick = onLoadMore,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                )
            }
        }
    }
}

@Composable
internal fun ZoomableImagePreviewBody(
    bytes: ByteArray?,
    localFile: File?,
    fileName: String,
    initialScale: Float = 1f,
    initialOffsetXPx: Float = 0f,
    initialOffsetYPx: Float = 0f,
    onTransformChange: ((scale: Float, offsetXPx: Float, offsetYPx: Float) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val currentOnTransformChange by rememberUpdatedState(onTransformChange)
    var imageBitmap by remember(bytes, localFile) { mutableStateOf<ImageBitmap?>(null) }
    var decodeFailed by remember(bytes, localFile) { mutableStateOf(false) }
    var scale by remember(bytes, localFile) { mutableFloatStateOf(initialScale.coerceIn(1f, 5f)) }
    var offset by remember(bytes, localFile) {
        val safeScale = initialScale.coerceIn(1f, 5f)
        mutableStateOf(if (safeScale <= 1.01f) Offset.Zero else Offset(initialOffsetXPx, initialOffsetYPx))
    }

    LaunchedEffect(bytes, localFile) {
        decodeFailed = false
        val decoded = withContext(Dispatchers.Default) {
            ImageBitmapDecoder.decode(bytes = bytes, localFile = localFile)
        }
        imageBitmap = decoded
        decodeFailed = decoded == null
    }

    Box(
        modifier = Modifier
            .fillMaxSize()
            .pointerInput(bytes, localFile) {
                detectTransformGestures { _, pan, zoom, _ ->
                    val next = (scale * zoom).coerceIn(1f, 5f)
                    val nextOffset = if (next <= 1.01f) Offset.Zero else offset + pan
                    scale = next
                    offset = nextOffset
                    currentOnTransformChange?.invoke(next, nextOffset.x, nextOffset.y)
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        val bmp = imageBitmap
        when {
            bmp != null -> Image(
                bitmap = bmp,
                contentDescription = fileName,
                contentScale = ContentScale.Fit,
                modifier = Modifier
                    .fillMaxSize()
                    .padding(16.dp)
                    .graphicsLayer {
                        scaleX = scale
                        scaleY = scale
                        translationX = offset.x
                        translationY = offset.y
                    },
            )
            decodeFailed -> MochyText(
                text = "无法解码图片文件",
                style = MochyTheme.typography.body,
                color = tokens.ink2,
            )
            else -> MochyRunningSpinnerArc(
                isDark = tokens.isDark,
                size = 24.dp,
                reducedMotion = MochyTheme.reducedMotion,
                arcColor = tokens.accentInk,
                trackColor = tokens.fill2,
            )
        }
    }
}

@Composable
internal fun BinaryFileMetadataBody(
    content: FilePreviewContent,
    onDownload: (() -> Unit)?,
    onShare: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Box(
        modifier = Modifier
            .fillMaxSize()
            .padding(24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .widthIn(max = 360.dp)
                .fillMaxWidth()
                .clip(shape)
                .background(tokens.fill1, shape)
                .padding(20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            MochyHugeicon(name = MochyIconName.File, tint = tokens.ink2, size = 32.dp)
            MochyText(
                text = content.fileName,
                style = MochyTheme.typography.bodyMedium,
                color = tokens.ink,
            )
            val meta = listOfNotNull(
                content.mimeType.takeIf { it.isNotBlank() },
                content.sizeBytes.takeIf { it > 0L }?.let { formatByteSize(it) },
            ).joinToString(" · ").ifBlank { "二进制文件" }
            MochyText(
                text = meta,
                style = MochyTheme.typography.caption,
                color = tokens.ink2,
            )
            MochyText(
                text = "该文件格式暂不支持内联预览，可下载或分享到其他应用查看。",
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
            )
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier.padding(top = 6.dp),
            ) {
                if (onDownload != null) {
                    MochyButton(
                        text = "保存文件",
                        onClick = onDownload,
                        variant = MochyButtonVariant.Primary,
                        size = MochyButtonSize.Sm,
                    )
                }
                if (onShare != null) {
                    MochyButton(
                        text = "分享",
                        onClick = onShare,
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Sm,
                    )
                }
            }
        }
    }
}
