package com.mochy.android.features.chat.media

import android.graphics.BitmapFactory
import android.util.Log
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.decodeInlineImageDataUriBytes
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val TAG = "ChatImageGeometry"
private const val EXTREME_ASPECT_RATIO = 2.5f
private const val MIN_TAP_SIZE_DP = 48f
private const val MAX_DECODE_DIMENSION_PX = 1440

internal enum class ImageCropKind {
    NORMAL,
    PANORAMA,
    TALL,
}

internal data class ResolvedImageTileMetrics(
    val width: Dp,
    val height: Dp,
    val cropKind: ImageCropKind,
)

internal data class DecodedChatImage(
    val bitmap: ImageBitmap,
    val width: Int,
    val height: Int,
)

internal sealed interface ChatImageLoadState {
    data object Idle : ChatImageLoadState
    data object Loading : ChatImageLoadState
    data class Ready(val decoded: DecodedChatImage) : ChatImageLoadState
    data object Failed : ChatImageLoadState
}

internal fun resolveSingleImageMetrics(
    naturalWidth: Int?,
    naturalHeight: Int?,
    boxSize: Dp,
): ResolvedImageTileMetrics {
    val boxVal = boxSize.value.coerceAtLeast(MIN_TAP_SIZE_DP)
    if (naturalWidth == null || naturalHeight == null || naturalWidth <= 0 || naturalHeight <= 0) {
        return ResolvedImageTileMetrics(
            width = boxSize,
            height = (boxVal * 0.75f).coerceAtLeast(MIN_TAP_SIZE_DP).dp,
            cropKind = ImageCropKind.NORMAL,
        )
    }

    val aspect = naturalWidth.toFloat() / naturalHeight.toFloat()
    return when {
        aspect > EXTREME_ASPECT_RATIO -> ResolvedImageTileMetrics(
            width = boxVal.dp,
            height = (boxVal / EXTREME_ASPECT_RATIO).coerceAtLeast(MIN_TAP_SIZE_DP).dp,
            cropKind = ImageCropKind.PANORAMA,
        )

        (1f / aspect) > EXTREME_ASPECT_RATIO -> ResolvedImageTileMetrics(
            width = (boxVal / EXTREME_ASPECT_RATIO).coerceAtLeast(MIN_TAP_SIZE_DP).dp,
            height = boxVal.dp,
            cropKind = ImageCropKind.TALL,
        )

        aspect >= 1f -> ResolvedImageTileMetrics(
            width = boxVal.dp,
            height = (boxVal / aspect).coerceAtLeast(MIN_TAP_SIZE_DP).dp,
            cropKind = ImageCropKind.NORMAL,
        )

        else -> ResolvedImageTileMetrics(
            width = (boxVal * aspect).coerceAtLeast(MIN_TAP_SIZE_DP).dp,
            height = boxVal.dp,
            cropKind = ImageCropKind.NORMAL,
        )
    }
}

@Composable
internal fun rememberChatImageLoadState(
    image: MessagePart.ImageAttachment,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    reloadToken: Int = 0,
): ChatImageLoadState {
    val lookupKey = image.url?.takeIf { it.isNotBlank() }
        ?: image.storageKey?.takeIf { it.isNotBlank() }
        ?: image.inlineDataUri?.takeIf { it.isNotBlank() }
        ?: image.ref
    val hasInlineData = image.inlineDataUri?.isNotBlank() == true || lookupKey.startsWith("data:", ignoreCase = true)
    var loadState by remember(image.id, lookupKey, reloadToken) {
        mutableStateOf<ChatImageLoadState>(
            if ((loadImageBytes == null && !hasInlineData) || lookupKey.isBlank()) {
                ChatImageLoadState.Idle
            } else {
                ChatImageLoadState.Loading
            },
        )
    }

    LaunchedEffect(image.id, lookupKey, loadImageBytes, reloadToken) {
        if (image.deleted || lookupKey.isBlank() || (loadImageBytes == null && !hasInlineData)) {
            loadState = ChatImageLoadState.Idle
            return@LaunchedEffect
        }
        loadState = ChatImageLoadState.Loading
        val loadedBytes = decodeInlineImageDataUriBytes(lookupKey) ?: try {
            loadImageBytes?.invoke(lookupKey)
        } catch (e: CancellationException) {
            throw e
        } catch (e: RuntimeException) {
            Log.w(TAG, "Image byte loader failed for ${image.id}", e)
            null
        }
        if (loadedBytes == null || loadedBytes.isEmpty()) {
            loadState = ChatImageLoadState.Failed
            return@LaunchedEffect
        }
        val decoded = withContext(Dispatchers.Default) {
            decodeChatBitmap(loadedBytes)
        }
        loadState = if (decoded != null) {
            ChatImageLoadState.Ready(decoded)
        } else {
            ChatImageLoadState.Failed
        }
    }
    return loadState
}

private fun decodeChatBitmap(bytes: ByteArray): DecodedChatImage? {
    return try {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        var sampleSize = 1
        while (
            bounds.outWidth / sampleSize > MAX_DECODE_DIMENSION_PX ||
            bounds.outHeight / sampleSize > MAX_DECODE_DIMENSION_PX
        ) {
            sampleSize *= 2
        }
        val opts = BitmapFactory.Options().apply { inSampleSize = sampleSize }
        val bitmap = BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts) ?: return null
        DecodedChatImage(
            bitmap = bitmap.asImageBitmap(),
            width = bounds.outWidth,
            height = bounds.outHeight,
        )
    } catch (e: RuntimeException) {
        Log.w(TAG, "Failed decoding chat image bitmap", e)
        null
    }
}
