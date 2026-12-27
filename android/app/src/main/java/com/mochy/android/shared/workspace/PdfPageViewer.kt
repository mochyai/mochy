package com.mochy.android.shared.workspace

import android.util.Log
import androidx.compose.foundation.Image
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import java.io.File
import kotlin.math.roundToInt
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext

private const val TAG = "PdfPageViewer"
private const val MIN_PDF_ZOOM = 1f
private const val MAX_PDF_ZOOM = 4f

/**
 * Zero-dependency native Android `PdfRenderer` page viewer with crisp DPI rendering, pinch-zoom,
 * prev/next controls, and strict `DisposableEffect` + `finally` handle and temp-file cleanup
 * (`ANDROID-NATIVE-R2-05`, `CS-06`).
 */
@Composable
fun PdfPageViewer(
    pdfBytes: ByteArray? = null,
    pdfFile: File? = null,
    modifier: Modifier = Modifier,
    initialPageIndex: Int = 0,
    onPageChanged: ((currentPage: Int, pageCount: Int) -> Unit)? = null,
    initialZoom: Float = MIN_PDF_ZOOM,
    initialOffsetXPx: Float = 0f,
    initialOffsetYPx: Float = 0f,
    initialViewportWidthPx: Float = 0f,
    initialViewportHeightPx: Float = 0f,
    onTransformChanged: ((zoom: Float, offsetXPx: Float, offsetYPx: Float, viewportWidthPx: Float, viewportHeightPx: Float) -> Unit)? = null,
    documentKey: String? = null,
) {
    val context = LocalContext.current
    val tokens = MochyTheme.tokens
    val latestBytes by rememberUpdatedState(pdfBytes)
    val latestFile by rememberUpdatedState(pdfFile)
    val currentOnPageChanged by rememberUpdatedState(onPageChanged)
    val currentOnTransformChanged by rememberUpdatedState(onTransformChanged)
    val hasSource = pdfFile != null || pdfBytes != null
    val effectiveKey = if (!hasSource) "empty" else pdfSourceKey(documentKey, pdfFile, pdfBytes)

    var handle by remember(effectiveKey) { mutableStateOf<PdfDocumentHandle?>(null) }
    var openError by remember(effectiveKey) { mutableStateOf<String?>(null) }
    var currentPage by remember(effectiveKey) { mutableIntStateOf(initialPageIndex.coerceAtLeast(0)) }
    var lastRenderedPage by remember(effectiveKey) { mutableStateOf<Int?>(null) }
    var pageBitmap by remember(effectiveKey) { mutableStateOf<ImageBitmap?>(null) }
    var isRendering by remember(effectiveKey) { mutableStateOf(true) }
    var zoom by remember(effectiveKey) { mutableFloatStateOf(initialZoom.coerceIn(MIN_PDF_ZOOM, MAX_PDF_ZOOM)) }
    var panOffset by remember(effectiveKey) {
        mutableStateOf(
            if (initialZoom > MIN_PDF_ZOOM + 0.01f && initialOffsetXPx.isFinite() && initialOffsetYPx.isFinite()) {
                Offset(initialOffsetXPx, initialOffsetYPx)
            } else {
                Offset.Zero
            },
        )
    }
    var viewportSize by remember { mutableStateOf(IntSize.Zero) }
    var lastMeasuredViewportSize by remember(effectiveKey) {
        mutableStateOf(
            if (initialViewportWidthPx.isFinite() &&
                initialViewportWidthPx > 0f &&
                initialViewportHeightPx.isFinite() &&
                initialViewportHeightPx > 0f
            ) {
                IntSize(initialViewportWidthPx.roundToInt(), initialViewportHeightPx.roundToInt())
            } else {
                IntSize.Zero
            },
        )
    }

    LaunchedEffect(effectiveKey) {
        if (effectiveKey == "empty") {
            isRendering = false
            return@LaunchedEffect
        }
        val sourceBytes = latestBytes
        val sourceFile = latestFile
        isRendering = true
        openError = null
        val opened = withContext(Dispatchers.IO + NonCancellable) {
            openPdfHandle(context, sourceBytes, sourceFile)
        }
        if (!isActive) {
            opened.onSuccess { doc -> doc.closeQuietly() }
            return@LaunchedEffect
        }
        opened
            .onSuccess { doc ->
                handle = doc
                if (doc.pageCount <= 0) {
                    openError = "PDF 文档不含可渲染页面"
                    isRendering = false
                } else if (currentPage >= doc.pageCount) {
                    currentPage = (doc.pageCount - 1).coerceAtLeast(0)
                }
            }
            .onFailure {
                openError = "无法解析该 PDF 文档"
                isRendering = false
            }
    }

    DisposableEffect(handle) {
        val activeHandle = handle
        onDispose {
            activeHandle?.closeQuietly()
        }
    }

    LaunchedEffect(handle, currentPage, viewportSize.width) {
        val activeHandle = handle ?: return@LaunchedEffect
        if (activeHandle.pageCount <= 0) return@LaunchedEffect
        val safePage = currentPage.coerceIn(0, activeHandle.pageCount - 1)
        if (safePage != currentPage) {
            currentPage = safePage
            return@LaunchedEffect
        }
        currentOnPageChanged?.invoke(safePage, activeHandle.pageCount)
        if (lastRenderedPage != null && lastRenderedPage != safePage) {
            zoom = MIN_PDF_ZOOM
            panOffset = Offset.Zero
            currentOnTransformChanged?.invoke(
                MIN_PDF_ZOOM,
                0f,
                0f,
                viewportSize.width.toFloat(),
                viewportSize.height.toFloat(),
            )
        }
        lastRenderedPage = safePage
        isRendering = true
        val targetWidth = (viewportSize.width * 2).coerceAtLeast(MIN_PDF_RENDER_WIDTH_PX)
        val rendered = try {
            withContext(Dispatchers.IO) {
                activeHandle.renderPage(currentPage, targetWidth)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed rendering PDF page $currentPage", e)
            openError = "PDF 第 ${currentPage + 1} 页渲染失败"
            null
        }
        pageBitmap = rendered
        isRendering = false
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .onSizeChanged { nextSize ->
                val prevSize = if (viewportSize.width > 0 && viewportSize.height > 0) viewportSize else lastMeasuredViewportSize
                viewportSize = nextSize
                if (nextSize.width > 0 && nextSize.height > 0) {
                    val nextOffset = clampPdfPanOffsetOnResize(
                        currentOffset = panOffset,
                        zoom = zoom,
                        previousSize = prevSize,
                        newSize = nextSize,
                    )
                    val sizeChanged = prevSize != nextSize
                    lastMeasuredViewportSize = nextSize
                    val offsetChanged = nextOffset != panOffset
                    panOffset = nextOffset
                    if (offsetChanged || sizeChanged) {
                        currentOnTransformChanged?.invoke(
                            zoom,
                            nextOffset.x,
                            nextOffset.y,
                            nextSize.width.toFloat(),
                            nextSize.height.toFloat(),
                        )
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        val activeHandle = handle
        val rendered = pageBitmap
        when {
            openError != null -> MochyText(
                text = openError.orEmpty(),
                style = MochyTheme.typography.body,
                color = tokens.dangerInk,
            )
            rendered != null -> {
                val pageShape = RoundedCornerShape(MochyRadius.Md)
                Image(
                    bitmap = rendered,
                    contentDescription = "PDF 第 ${currentPage + 1} 页",
                    contentScale = ContentScale.Fit,
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(horizontal = 12.dp, vertical = 16.dp)
                        .pointerInput(currentPage) {
                            detectTransformGestures { _, pan, gestureZoom, _ ->
                                val nextZoom = (zoom * gestureZoom).coerceIn(MIN_PDF_ZOOM, MAX_PDF_ZOOM)
                                zoom = nextZoom
                                val nextOffset = if (nextZoom <= MIN_PDF_ZOOM + 0.01f) {
                                    Offset.Zero
                                } else {
                                    val maxX = viewportSize.width * (nextZoom - 1f) * 0.5f
                                    val maxY = viewportSize.height * (nextZoom - 1f) * 0.5f
                                    Offset(
                                        x = (panOffset.x + pan.x).coerceIn(-maxX, maxX),
                                        y = (panOffset.y + pan.y).coerceIn(-maxY, maxY),
                                    )
                                }
                                panOffset = nextOffset
                                currentOnTransformChanged?.invoke(
                                    nextZoom,
                                    nextOffset.x,
                                    nextOffset.y,
                                    viewportSize.width.toFloat(),
                                    viewportSize.height.toFloat(),
                                )
                            }
                        }
                        .graphicsLayer {
                            scaleX = zoom
                            scaleY = zoom
                            translationX = panOffset.x
                            translationY = panOffset.y
                        }
                        .mochyElevation(MochyElevation.Card, pageShape)
                        .clip(pageShape),
                )
            }
            isRendering -> MochyRunningSpinnerArc(isDark = tokens.isDark, size = 24.dp, reducedMotion = MochyTheme.reducedMotion, arcColor = tokens.accentInk, trackColor = tokens.fill2)
        }

        if (activeHandle != null && activeHandle.pageCount > 0) {
            Row(
                modifier = Modifier.align(Alignment.BottomCenter).padding(bottom = 16.dp)
                    .popoverGlass(shape = CircleShape, elevation = MochyElevation.Elev2)
                    .padding(horizontal = 6.dp, vertical = 2.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyIconButton(
                    onClick = { if (currentPage > 0) currentPage -= 1 }, contentDescription = "上一页",
                    enabled = currentPage > 0, size = MochyIconButtonSize.Sm,
                ) { MochyHugeicon(MochyIconName.ChevronLeft, tokens.ink, size = 16.dp) }
                MochyText(
                    text = "${currentPage + 1} / ${activeHandle.pageCount}", style = MochyTheme.typography.metaMono,
                    color = tokens.ink, tabularNums = true, modifier = Modifier.padding(horizontal = 6.dp),
                )
                MochyIconButton(
                    onClick = { if (currentPage < activeHandle.pageCount - 1) currentPage += 1 }, contentDescription = "下一页",
                    enabled = currentPage < activeHandle.pageCount - 1, size = MochyIconButtonSize.Sm,
                ) { MochyHugeicon(MochyIconName.ChevronRight, tokens.ink, size = 16.dp) }
            }
        }
    }
}

private fun pdfSourceKey(
    documentKey: String?,
    pdfFile: File?,
    pdfBytes: ByteArray?,
): String = when {
    !documentKey.isNullOrBlank() -> "doc:$documentKey"
    pdfFile != null -> "file:${pdfFile.absolutePath}:${pdfFile.length()}:${pdfFile.lastModified()}"
    pdfBytes != null -> {
        val n = pdfBytes.size
        val stride = (n / 32).coerceAtLeast(1)
        var h = n
        var i = 0
        while (i < n) {
            h = 31 * h + pdfBytes[i].toInt()
            i += stride
        }
        "bytes:$n:$h"
    }
    else -> "empty"
}

/**
 * Proportionally scales and clamps the active PDF pan offset whenever the viewer's viewport
 * resizes (e.g. docked <-> full-screen transition or foldable posture change) so zoomed pages
 * stay anchored to the same relative region and never drift past pan bounds.
 */
internal fun clampPdfPanOffsetOnResize(
    currentOffset: Offset,
    zoom: Float,
    previousSize: IntSize,
    newSize: IntSize,
): Offset {
    if (zoom <= MIN_PDF_ZOOM + 0.01f || newSize.width <= 0 || newSize.height <= 0) return Offset.Zero
    val scaledX = if (previousSize.width > 0) currentOffset.x * (newSize.width.toFloat() / previousSize.width.toFloat()) else currentOffset.x
    val scaledY = if (previousSize.height > 0) currentOffset.y * (newSize.height.toFloat() / previousSize.height.toFloat()) else currentOffset.y
    val maxX = newSize.width * (zoom - 1f) * 0.5f
    val maxY = newSize.height * (zoom - 1f) * 0.5f
    return Offset(
        x = if (scaledX.isFinite()) scaledX.coerceIn(-maxX, maxX) else 0f,
        y = if (scaledY.isFinite()) scaledY.coerceIn(-maxY, maxY) else 0f,
    )
}
