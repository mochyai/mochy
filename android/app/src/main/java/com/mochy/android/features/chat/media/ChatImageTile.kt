package com.mochy.android.features.chat.media

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.MessagePart

@Composable
internal fun BoundImageTile(
    image: MessagePart.ImageAttachment,
    width: Dp,
    height: Dp,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    indexBadge: Int? = null,
    overflowCountBadge: Int? = null,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)? = null,
) {
    var reloadToken by remember(image.id) { mutableIntStateOf(0) }
    val loadState = rememberChatImageLoadState(image, loadImageBytes, reloadToken)
    ChatImageTile(
        image = image,
        loadState = loadState,
        indexBadge = indexBadge,
        overflowCountBadge = overflowCountBadge,
        onClick = onClick,
        onRetry = {
            reloadToken++
            onRetryLoad?.invoke(image)
        },
        modifier = modifier.size(width = width, height = height),
    )
}

@Composable
internal fun ChatImageTile(
    image: MessagePart.ImageAttachment,
    loadState: ChatImageLoadState,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    cropKind: ImageCropKind = ImageCropKind.NORMAL,
    indexBadge: Int? = null,
    overflowCountBadge: Int? = null,
    onRetry: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val tileShape = RoundedCornerShape(MochyRadius.Lg)

    if (image.deleted) {
        Row(
            modifier = modifier
                .heightIn(min = 48.dp)
                .clip(tileShape)
                .background(tokens.fill1, tileShape)
                .border(width = 1.dp, color = tokens.edge, shape = tileShape)
                .padding(horizontal = 12.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = MochyIconName.FileQuestion, tint = tokens.ink3, size = 16.dp)
            MochyText(
                text = "附件已删除",
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
                maxLines = 1,
            )
        }
        return
    }

    val badgeScrim = Color.Black.copy(alpha = 0.62f)
    val badgeFg = Color.White

    Box(
        modifier = modifier
            .clip(tileShape)
            .background(tokens.fill1, tileShape)
            .border(width = 1.dp, color = tokens.edge, shape = tileShape)
            .mochyClickable(
                role = Role.Image,
                feedback = MochyPressFeedback.SpringScale,
                shape = tileShape,
                onClickLabel = "查看图片",
                onClick = {
                    if (loadState is ChatImageLoadState.Failed && onRetry != null) {
                        onRetry()
                    } else {
                        onClick()
                    }
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        when (loadState) {
            is ChatImageLoadState.Ready -> {
                val alignment = if (cropKind == ImageCropKind.TALL) Alignment.TopCenter else Alignment.Center
                Image(
                    bitmap = loadState.decoded.bitmap,
                    contentDescription = "聊天图片",
                    contentScale = ContentScale.Crop,
                    alignment = alignment,
                    modifier = Modifier.fillMaxSize(),
                )
            }

            ChatImageLoadState.Loading -> MochyRunningSpinnerArc(
                isDark = tokens.isDark,
                size = 20.dp,
                reducedMotion = MochyTheme.reducedMotion,
                arcColor = tokens.ink2,
                trackColor = tokens.fill2,
            )

            ChatImageLoadState.Failed -> Row(
                modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = if (onRetry != null) MochyIconName.RefreshCw else MochyIconName.Image,
                    tint = tokens.ink3,
                    size = 16.dp,
                )
                MochyText(
                    text = if (onRetry != null) "重试加载" else "图片预览",
                    style = MochyTheme.typography.caption,
                    color = tokens.ink3,
                    maxLines = 1,
                )
            }

            ChatImageLoadState.Idle -> MochyHugeicon(
                name = MochyIconName.Image,
                tint = tokens.ink3,
                size = 22.dp,
            )
        }

        if (indexBadge != null) {
            OverlayScrimPill(
                text = indexBadge.toString(),
                background = badgeScrim,
                foreground = badgeFg,
                tabularNums = true,
                modifier = Modifier.align(Alignment.TopStart).padding(8.dp),
            )
        }

        val bottomEndLabel = when {
            overflowCountBadge != null && overflowCountBadge > 0 -> "+$overflowCountBadge"
            cropKind == ImageCropKind.PANORAMA -> "全景"
            cropKind == ImageCropKind.TALL -> "长图"
            else -> null
        }
        if (bottomEndLabel != null) {
            OverlayScrimPill(
                text = bottomEndLabel,
                background = badgeScrim,
                foreground = badgeFg,
                tabularNums = overflowCountBadge != null,
                modifier = Modifier.align(Alignment.BottomEnd).padding(8.dp),
            )
        }
    }
}

@Composable
private fun OverlayScrimPill(
    text: String,
    background: Color,
    foreground: Color,
    modifier: Modifier = Modifier,
    tabularNums: Boolean = false,
) {
    val pillShape = RoundedCornerShape(MochyRadius.Sm)
    Box(
        modifier = modifier
            .clip(pillShape)
            .background(background, pillShape)
            .padding(horizontal = 6.dp, vertical = 2.dp),
        contentAlignment = Alignment.Center,
    ) {
        MochyText(
            text = text,
            style = MochyTheme.typography.metaMedium,
            color = foreground,
            tabularNums = tabularNums,
            maxLines = 1,
        )
    }
}
