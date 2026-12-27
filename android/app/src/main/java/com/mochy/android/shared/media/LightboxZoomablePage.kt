package com.mochy.android.shared.media

import androidx.compose.foundation.Image
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectTransformGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.abs
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

internal const val LIGHTBOX_MIN_ZOOM = 1f
private const val LIGHTBOX_MAX_ZOOM = 5f
private const val LIGHTBOX_DOUBLE_TAP_ZOOM = 2.5f

@Composable
internal fun LightboxZoomablePage(
    item: LightboxImageItem,
    isMultiPage: Boolean,
    onZoomChanged: (Float) -> Unit,
    onVerticalDismissDrag: (Float) -> Unit,
    onVerticalDismissEnd: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    var decodedBitmap by remember(item.id, item.bitmap, item.rawBytes) {
        mutableStateOf(item.bitmap)
    }
    var decodeError by remember(item.id, item.rawBytes) { mutableStateOf<String?>(null) }
    var scale by remember(item.id) { mutableFloatStateOf(LIGHTBOX_MIN_ZOOM) }
    var offset by remember(item.id) { mutableStateOf(Offset.Zero) }
    var containerSize by remember { mutableStateOf(IntSize.Zero) }

    LaunchedEffect(item.id, item.bitmap, item.rawBytes) {
        if (item.bitmap != null) {
            decodedBitmap = item.bitmap
            decodeError = null
            return@LaunchedEffect
        }
        val bytes = item.rawBytes ?: return@LaunchedEffect
        val decoded = withContext(Dispatchers.Default) {
            ImageBitmapDecoder.decodeBytes(bytes)
        }
        if (decoded != null) {
            decodedBitmap = decoded
            decodeError = null
        } else {
            decodeError = "无法解码图片内容"
        }
    }

    val isZoomed = scale > 1.02f

    Box(
        modifier = Modifier
            .fillMaxSize()
            .onSizeChanged { containerSize = it }
            .pointerInput(item.id) {
                detectTapGestures(
                    onDoubleTap = {
                        if (scale > LIGHTBOX_MIN_ZOOM + 0.05f) {
                            scale = LIGHTBOX_MIN_ZOOM
                            offset = Offset.Zero
                        } else {
                            scale = LIGHTBOX_DOUBLE_TAP_ZOOM
                        }
                        onZoomChanged(scale)
                    },
                )
            }
            .pointerInput(item.id, isZoomed) {
                if (isZoomed) {
                    detectTransformGestures { _, pan, zoom, _ ->
                        val nextScale = (scale * zoom).coerceIn(LIGHTBOX_MIN_ZOOM, LIGHTBOX_MAX_ZOOM)
                        scale = nextScale
                        offset = if (nextScale <= LIGHTBOX_MIN_ZOOM + 0.01f) {
                            Offset.Zero
                        } else {
                            clampPanOffset(offset + pan, containerSize, nextScale)
                        }
                        onZoomChanged(nextScale)
                    }
                } else {
                    awaitEachGesture {
                        awaitFirstDown(requireUnconsumed = false)
                        var draggingVertically = false
                        var accumX = 0f
                        var accumY = 0f
                        val touchSlop = viewConfiguration.touchSlop
                        while (true) {
                            val event = awaitPointerEvent()
                            val active = event.changes.filter { it.pressed }
                            if (active.isEmpty()) break
                            if (active.size >= 2) {
                                val zoomChange = event.calculateZoom()
                                if (zoomChange != 1f) {
                                    val next = (scale * zoomChange).coerceIn(LIGHTBOX_MIN_ZOOM, LIGHTBOX_MAX_ZOOM)
                                    scale = next
                                    onZoomChanged(next)
                                    active.forEach { it.consume() }
                                }
                            } else {
                                val change = active.first()
                                val delta = change.positionChange()
                                accumX += delta.x
                                accumY += delta.y
                                if (!draggingVertically && (abs(accumY) > touchSlop || abs(accumX) > touchSlop)) {
                                    val verticalIntent = abs(accumY) > abs(accumX) * 1.25f
                                    if (verticalIntent || !isMultiPage) {
                                        draggingVertically = verticalIntent
                                    } else {
                                        break
                                    }
                                }
                                if (draggingVertically) {
                                    change.consume()
                                    onVerticalDismissDrag(delta.y)
                                }
                            }
                        }
                        if (draggingVertically) {
                            onVerticalDismissEnd()
                        }
                    }
                }
            },
        contentAlignment = Alignment.Center,
    ) {
        val image = decodedBitmap
        when {
            image != null -> Image(
                bitmap = image,
                contentDescription = item.title.ifBlank { "图片预览" },
                contentScale = ContentScale.Fit,
                modifier = Modifier
                    .fillMaxSize()
                    .graphicsLayer {
                        scaleX = scale
                        scaleY = scale
                        translationX = offset.x
                        translationY = offset.y
                    },
            )
            item.isLoading -> MochyRunningSpinnerArc(
                isDark = true,
                size = 24.dp,
                reducedMotion = MochyTheme.reducedMotion,
                arcColor = tokens.ink,
                trackColor = tokens.fill2,
            )
            else -> MochyText(
                text = item.errorMessage ?: decodeError ?: "图片暂不可用",
                style = MochyTheme.typography.body,
                color = tokens.ink2,
            )
        }
    }
}

private fun clampPanOffset(
    candidate: Offset,
    containerSize: IntSize,
    scale: Float,
): Offset {
    val maxX = (containerSize.width * (scale - 1f)) * 0.5f
    val maxY = (containerSize.height * (scale - 1f)) * 0.5f
    return Offset(
        x = candidate.x.coerceIn(-maxX, maxX),
        y = candidate.y.coerceIn(-maxY, maxY),
    )
}
