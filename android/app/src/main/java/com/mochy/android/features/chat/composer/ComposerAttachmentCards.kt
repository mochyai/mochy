package com.mochy.android.features.chat.composer

import android.content.Context
import android.graphics.BitmapFactory
import android.util.Log
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.shared.media.readAttachmentBytes
import java.util.Locale
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

private const val TAG = "ComposerAttachCards"
private const val THUMB_MAX_DECODE_PX = 256

@Composable
internal fun DraftImageThumbnailCard(
    attachment: DraftAttachment,
    orderNumber: Int?,
    onRemove: () -> Unit,
    onRetry: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val context = LocalContext.current
    val shape = RoundedCornerShape(MochyRadius.Lg)
    var bitmap by remember(attachment.id, attachment.localUri) { mutableStateOf<ImageBitmap?>(null) }

    LaunchedEffect(attachment.id, attachment.localUri) {
        val uri = attachment.localUri ?: return@LaunchedEffect
        bitmap = withContext(Dispatchers.IO) { decodeLocalThumbnail(context, uri) }
    }

    val isReference = !attachment.sourceRef.isNullOrBlank()
    val borderColor = if (isReference) tokens.accent else tokens.lineStrong

    Box(
        modifier = Modifier
            .size(64.dp)
            .mochyElevation(MochyElevation.Thumb, shape)
            .clip(shape)
            .background(if (isReference) tokens.accentFill1 else tokens.fill1, shape)
            .border(width = 1.dp, color = borderColor, shape = shape),
        contentAlignment = Alignment.Center,
    ) {
        val previewBmp = bitmap
        if (previewBmp != null) {
            Image(
                bitmap = previewBmp,
                contentDescription = attachment.name,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize(),
            )
        } else {
            MochyHugeicon(name = MochyIconName.Image, tint = tokens.ink3, size = 20.dp)
        }

        if (attachment.isUploading) {
            val progress = (attachment.uploadProgress ?: 0f).coerceIn(0f, 1f)
            Box(
                modifier = Modifier.fillMaxSize().background(Color.Black.copy(alpha = 0.52f)),
                contentAlignment = Alignment.Center,
            ) {
                Canvas(modifier = Modifier.size(24.dp)) {
                    drawCircle(color = Color.White.copy(alpha = 0.25f))
                    drawArc(color = Color.White, startAngle = -90f, sweepAngle = 360f * progress, useCenter = true)
                }
            }
        } else if (!attachment.uploadError.isNullOrBlank()) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(Color.Black.copy(alpha = 0.62f))
                    .mochyClickable(
                        enabled = onRetry != null,
                        feedback = MochyPressFeedback.None,
                        shape = shape,
                        onClickLabel = "重试上传",
                        onClick = { onRetry?.invoke() },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = MochyIconName.RefreshCw, tint = Color.White, size = 16.dp)
            }
        }

        if (orderNumber != null) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopStart)
                    .padding(4.dp)
                    .clip(RoundedCornerShape(MochyRadius.Sm))
                    .background(Color.Black.copy(alpha = 0.62f))
                    .padding(horizontal = 4.dp, vertical = 1.dp),
            ) {
                MochyText(text = orderNumber.toString(), style = MochyTheme.typography.labelSm, color = Color.White, tabularNums = true)
            }
        }

        if (isReference) {
            Box(
                modifier = Modifier
                    .align(Alignment.BottomStart)
                    .padding(4.dp)
                    .clip(CircleShape)
                    .background(Color.Black.copy(alpha = 0.62f))
                    .padding(3.dp),
            ) {
                MochyHugeicon(name = MochyIconName.Quote, tint = Color.White, size = 10.dp)
            }
        }

        Box(
            modifier = Modifier
                .align(Alignment.TopEnd)
                .padding(3.dp)
                .size(20.dp)
                .clip(CircleShape)
                .background(Color.Black.copy(alpha = 0.62f), CircleShape)
                .mochyClickable(
                    role = Role.Button,
                    feedback = MochyPressFeedback.None,
                    shape = CircleShape,
                    onClickLabel = "移除附件",
                    onClick = onRemove,
                ),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(name = MochyIconName.X, tint = Color.White, size = 11.dp)
        }
    }
}

@Composable
internal fun DraftFileAttachmentCard(
    attachment: DraftAttachment,
    onRemove: () -> Unit,
    onRetry: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val bg = if (attachment.isCloudSpaceReference) tokens.accentFill1 else tokens.fill1
    val iconTint = if (attachment.isCloudSpaceReference) tokens.accentInk else tokens.ink2

    Row(
        modifier = Modifier
            .widthIn(min = 144.dp, max = 220.dp)
            .height(64.dp)
            .clip(shape)
            .background(bg, shape)
            .padding(start = 10.dp, end = 6.dp, top = 8.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = if (attachment.isCloudSpaceReference) MochyIconName.Cloud else MochyIconName.FileText,
            tint = iconTint,
            size = 18.dp,
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(
                text = attachment.name,
                style = MochyTheme.typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val subtitle = when {
                !attachment.uploadError.isNullOrBlank() -> "上传失败"
                attachment.isUploading -> "上传中 ${((attachment.uploadProgress ?: 0f) * 100f).toInt()}%"
                attachment.isCloudSpaceReference -> attachment.cloudSpacePath.orEmpty()
                else -> formatCompactBytes(attachment.sizeBytes)
            }
            MochyText(
                text = subtitle,
                style = MochyTheme.typography.meta,
                color = if (!attachment.uploadError.isNullOrBlank()) tokens.dangerInk else tokens.ink3,
                tabularNums = true,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }

        if (!attachment.uploadError.isNullOrBlank() && onRetry != null) {
            Box(
                modifier = Modifier
                    .size(24.dp)
                    .clip(CircleShape)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = CircleShape,
                        onClickLabel = "重试上传",
                        onClick = onRetry,
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.dangerInk, size = 13.dp)
            }
        }
        CompactDismissButton(contentDescription = "移除文件", onClick = onRemove)
    }
}

@Composable
internal fun CompactDismissButton(
    contentDescription: String,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    Box(
        modifier = Modifier
            .size(22.dp)
            .clip(CircleShape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = CircleShape,
                onClickLabel = contentDescription,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        MochyHugeicon(name = MochyIconName.X, tint = tokens.ink3, size = 12.dp)
    }
}

private fun decodeLocalThumbnail(context: Context, uriString: String): ImageBitmap? {
    val bytes = readAttachmentBytes(context, uriString)
        .onFailure { err -> Log.w(TAG, "Failed reading draft thumbnail bytes", err) }
        .getOrNull() ?: return null
    return try {
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
        var sample = 1
        while (bounds.outWidth / sample > THUMB_MAX_DECODE_PX || bounds.outHeight / sample > THUMB_MAX_DECODE_PX) {
            sample *= 2
        }
        val opts = BitmapFactory.Options().apply { inSampleSize = sample }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, opts)?.asImageBitmap()
    } catch (e: CancellationException) {
        throw e
    } catch (e: RuntimeException) {
        Log.w(TAG, "Failed decoding draft thumbnail bitmap", e)
        null
    }
}

private fun formatCompactBytes(sizeBytes: Long): String = when {
    sizeBytes <= 0L -> "文件"
    sizeBytes < 1024L -> "$sizeBytes B"
    sizeBytes < 1024L * 1024L -> "${sizeBytes / 1024L} KB"
    else -> String.format(Locale.ROOT, "%.1f MB", sizeBytes / (1024.0 * 1024.0))
}
