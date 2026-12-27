package com.mochy.android.features.cloudspace

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.stores.state.CloudSpaceUploadDraftItem

@Composable
internal fun QueuedUploadFileRow(
    attachment: CloudSpaceUploadDraftItem,
    enabled: Boolean,
    onRemove: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)
    val isImage = attachment.mimeType.startsWith("image/", ignoreCase = true)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(start = 10.dp, end = 4.dp, top = 6.dp, bottom = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = if (isImage) MochyIconName.Image else MochyIconName.FileText,
            tint = if (isImage) tokens.okInk else tokens.ink2,
            size = 16.dp,
        )
        Column(modifier = Modifier.weight(1f)) {
            MochyText(
                text = attachment.displayName,
                style = typography.captionMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            MochyText(
                text = formatCloudSpaceBytes(attachment.sizeBytes),
                style = typography.meta,
                color = tokens.ink3,
                tabularNums = true,
            )
        }
        MochyIconButton(
            onClick = onRemove,
            contentDescription = "移除 ${attachment.displayName}",
            enabled = enabled,
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.X, tint = tokens.ink3, size = 14.dp)
        }
    }
}

@Composable
internal fun UploadProgressCard(
    isReadingLocalBytes: Boolean,
    uploadProgressText: String?,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val fraction = remember(isReadingLocalBytes, uploadProgressText) {
        parseProgressFraction(isReadingLocalBytes = isReadingLocalBytes, progressText = uploadProgressText)
    }
    val animatedFraction by animateFloatAsState(
        targetValue = fraction,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "upload_progress_fraction",
    )
    val pct = (animatedFraction * 100f).toInt().coerceIn(0, 100)
    val label = if (isReadingLocalBytes) {
        "正在读取本地文件…"
    } else {
        "正在上传 ${uploadProgressText.orEmpty()}".trim()
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(MochyRadius.Md))
            .background(tokens.fill1, RoundedCornerShape(MochyRadius.Md))
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyRunningSpinnerArc(
                    isDark = tokens.isDark,
                    size = 14.dp,
                    reducedMotion = reducedMotion,
                    arcColor = tokens.accentInk,
                    trackColor = tokens.fill2,
                )
                MochyText(text = label, style = typography.captionMedium, color = tokens.ink)
            }
            MochyText(
                text = "$pct%",
                style = typography.metaMono,
                color = tokens.ink2,
                tabularNums = true,
            )
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(4.dp)
                .clip(CircleShape)
                .background(tokens.fill2, CircleShape),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxWidth(animatedFraction.coerceIn(0.08f, 1f))
                    .fillMaxHeight()
                    .clip(CircleShape)
                    .background(tokens.accent, CircleShape),
            )
        }
    }
}

private fun parseProgressFraction(
    isReadingLocalBytes: Boolean,
    progressText: String?,
): Float {
    if (isReadingLocalBytes) return 0.15f
    val raw = progressText?.trim().orEmpty()
    val parts = raw.split('/')
    if (parts.size == 2) {
        val done = parts[0].trim().toFloatOrNull()
        val total = parts[1].trim().toFloatOrNull()
        if (done != null && total != null && total > 0f) {
            return (done / total).coerceIn(0.18f, 1f)
        }
    }
    return 0.45f
}
