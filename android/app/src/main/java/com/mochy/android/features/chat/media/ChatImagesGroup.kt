package com.mochy.android.features.chat.media

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.zIndex
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private val DEFAULT_BASE_BOX_SIZE = 240.dp
private val TILE_GAP = 6.dp
private val TOGGLE_RESERVE_WIDTH = 68.dp
private const val FAN_FOLD_THRESHOLD = 3

/**
 * Pixel-parity Web chat image gallery (`240.dp` base box):
 * - 1 image: aspect-clamped (`2.5:1` panorama/tall crop) rounded card.
 * - 2-3 images: compact horizontal/grid layout.
 * - >3 images: tilted 3-card fan pile stack (`-6°`, `0°`, `+5°` rotation offsets) with `+N` badge
 *   and fast expand/fold toggle beside the first picture.
 */
@Composable
fun ChatImagesGroup(
    images: List<MessagePart.ImageAttachment>,
    onOpenLightbox: (List<MessagePart.ImageAttachment>, Int) -> Unit,
    modifier: Modifier = Modifier,
    alignEnd: Boolean = false,
    numbered: Boolean = false,
    defaultFolded: Boolean = true,
    baseBoxSize: Dp = DEFAULT_BASE_BOX_SIZE,
    loadImageBytes: (suspend (String) -> ByteArray?)? = null,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)? = null,
) {
    if (images.isEmpty()) return

    val tactile = LocalTactileEngine.current
    val groupKey = remember(images) { images.joinToString("|") { it.id } }
    var isFolded by rememberSaveable(groupKey) {
        mutableStateOf(images.size > FAN_FOLD_THRESHOLD && defaultFolded)
    }

    val openAt: (Int) -> Unit = { index ->
        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
        onOpenLightbox(images, index.coerceIn(0, images.lastIndex))
    }

    BoxWithConstraints(modifier = modifier) {
        val maxColumnWidth = maxWidth
        when {
            images.size == 1 -> SingleImageLayout(
                image = images[0],
                boxSize = minOf(baseBoxSize, maxColumnWidth * 0.88f),
                loadImageBytes = loadImageBytes,
                onClick = { openAt(0) },
                onRetryLoad = onRetryLoad,
            )

            images.size <= FAN_FOLD_THRESHOLD -> CompactMultiImageLayout(
                images = images,
                containerWidth = minOf(baseBoxSize, maxColumnWidth * 0.92f),
                numbered = numbered,
                loadImageBytes = loadImageBytes,
                onOpenAt = openAt,
                onRetryLoad = onRetryLoad,
            )

            else -> FanPileExpandableLayout(
                images = images,
                boxSize = minOf(baseBoxSize, (maxColumnWidth - TOGGLE_RESERVE_WIDTH).coerceAtLeast(156.dp)),
                alignEnd = alignEnd,
                numbered = numbered,
                isFolded = isFolded,
                loadImageBytes = loadImageBytes,
                onToggleFold = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    isFolded = !isFolded
                },
                onOpenAt = openAt,
                onRetryLoad = onRetryLoad,
            )
        }
    }
}

@Composable
private fun SingleImageLayout(
    image: MessagePart.ImageAttachment,
    boxSize: Dp,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    onClick: () -> Unit,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)?,
) {
    var reloadToken by remember(image.id) { mutableIntStateOf(0) }
    val loadState = rememberChatImageLoadState(image, loadImageBytes, reloadToken)
    val decoded = (loadState as? ChatImageLoadState.Ready)?.decoded
    val metrics = resolveSingleImageMetrics(
        naturalWidth = decoded?.width ?: image.width,
        naturalHeight = decoded?.height ?: image.height,
        boxSize = boxSize,
    )
    ChatImageTile(
        image = image,
        loadState = loadState,
        cropKind = metrics.cropKind,
        onClick = onClick,
        onRetry = {
            reloadToken++
            onRetryLoad?.invoke(image)
        },
        modifier = Modifier.size(width = metrics.width, height = metrics.height),
    )
}

@Composable
private fun CompactMultiImageLayout(
    images: List<MessagePart.ImageAttachment>,
    containerWidth: Dp,
    numbered: Boolean,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    onOpenAt: (Int) -> Unit,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)?,
) {
    val tileSide = ((containerWidth - TILE_GAP) / 2f).coerceAtLeast(88.dp)
    if (images.size == 2) {
        Row(horizontalArrangement = Arrangement.spacedBy(TILE_GAP)) {
            images.forEachIndexed { idx, img ->
                BoundImageTile(
                    image = img,
                    width = tileSide,
                    height = tileSide,
                    indexBadge = if (numbered) idx + 1 else null,
                    loadImageBytes = loadImageBytes,
                    onClick = { onOpenAt(idx) },
                    onRetryLoad = onRetryLoad,
                )
            }
        }
    } else {
        Column(verticalArrangement = Arrangement.spacedBy(TILE_GAP)) {
            BoundImageTile(
                image = images[0],
                width = containerWidth,
                height = (containerWidth * 0.56f).coerceAtLeast(112.dp),
                indexBadge = if (numbered) 1 else null,
                loadImageBytes = loadImageBytes,
                onClick = { onOpenAt(0) },
                onRetryLoad = onRetryLoad,
            )
            Row(horizontalArrangement = Arrangement.spacedBy(TILE_GAP)) {
                BoundImageTile(images[1], tileSide, tileSide, loadImageBytes, { onOpenAt(1) }, indexBadge = if (numbered) 2 else null, onRetryLoad = onRetryLoad)
                BoundImageTile(images[2], tileSide, tileSide, loadImageBytes, { onOpenAt(2) }, indexBadge = if (numbered) 3 else null, onRetryLoad = onRetryLoad)
            }
        }
    }
}

@Composable
private fun FanPileExpandableLayout(
    images: List<MessagePart.ImageAttachment>,
    boxSize: Dp,
    alignEnd: Boolean,
    numbered: Boolean,
    isFolded: Boolean,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    onToggleFold: () -> Unit,
    onOpenAt: (Int) -> Unit,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)?,
) {
    val reducedMotion = MochyTheme.reducedMotion
    val fanProgress by animateFloatAsState(
        targetValue = if (isFolded) 1f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "chat_images_fan_progress",
    )

    AnimatedContent(
        targetState = isFolded,
        transitionSpec = {
            fadeIn(MochyMotion.fadeSpec(reducedMotion)) togetherWith
                fadeOut(MochyMotion.fadeSpec(reducedMotion))
        },
        label = "chat_images_fold_mode",
    ) { folded ->
        if (folded) {
            val cardWidth = (boxSize * 0.80f).coerceAtLeast(136.dp)
            val cardHeight = (boxSize * 0.72f).coerceAtLeast(124.dp)
            Row(
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.Bottom,
            ) {
                if (alignEnd) FanFoldToggleChip(true, images.size, onToggleFold)
                FanPileStack(images, cardWidth, cardHeight, fanProgress, loadImageBytes, { onOpenAt(0) }, onRetryLoad)
                if (!alignEnd) FanFoldToggleChip(true, images.size, onToggleFold)
            }
        } else {
            val gridTile = ((boxSize - TILE_GAP) / 2f).coerceAtLeast(88.dp)
            val rows = remember(images) { images.chunked(2) }
            Column(
                horizontalAlignment = if (alignEnd) Alignment.End else Alignment.Start,
                verticalArrangement = Arrangement.spacedBy(TILE_GAP),
            ) {
                rows.forEachIndexed { rowIndex, rowItems ->
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(TILE_GAP),
                        verticalAlignment = Alignment.Bottom,
                    ) {
                        if (rowIndex == 0 && alignEnd) FanFoldToggleChip(false, images.size, onToggleFold)
                        rowItems.forEachIndexed { colIndex, item ->
                            val absoluteIndex = rowIndex * 2 + colIndex
                            BoundImageTile(
                                image = item,
                                width = gridTile,
                                height = gridTile,
                                indexBadge = if (numbered) absoluteIndex + 1 else null,
                                loadImageBytes = loadImageBytes,
                                onClick = { onOpenAt(absoluteIndex) },
                                onRetryLoad = onRetryLoad,
                            )
                        }
                        if (rowIndex == 0 && !alignEnd) FanFoldToggleChip(false, images.size, onToggleFold)
                    }
                }
            }
        }
    }
}

@Composable
private fun FanPileStack(
    images: List<MessagePart.ImageAttachment>,
    cardWidth: Dp,
    cardHeight: Dp,
    fanProgress: Float,
    loadImageBytes: (suspend (String) -> ByteArray?)?,
    onTapTop: () -> Unit,
    onRetryLoad: ((MessagePart.ImageAttachment) -> Unit)?,
) {
    val overflowCount = (images.size - FAN_FOLD_THRESHOLD).coerceAtLeast(0)
    val cardShape = RoundedCornerShape(MochyRadius.Lg)
    val layers = listOf(
        Triple(2, 5f, Pair(9f, 4f)),
        Triple(1, -6f, Pair(-7f, 6f)),
        Triple(0, 0f, Pair(0f, 0f)),
    )

    Box(
        modifier = Modifier.width(cardWidth + 24.dp).height(cardHeight + 18.dp),
        contentAlignment = Alignment.Center,
    ) {
        layers.forEachIndexed { zIdx, (imgIndex, deg, xy) ->
            val isTop = imgIndex == 0
            BoundImageTile(
                image = images[imgIndex],
                width = cardWidth,
                height = cardHeight,
                loadImageBytes = loadImageBytes,
                overflowCountBadge = if (isTop) overflowCount else null,
                onClick = onTapTop,
                onRetryLoad = onRetryLoad,
                modifier = Modifier
                    .zIndex((zIdx + 1).toFloat())
                    .offset(x = (xy.first * fanProgress).dp, y = (xy.second * fanProgress).dp)
                    .graphicsLayer { rotationZ = deg * fanProgress }
                    .mochyElevation(if (isTop) MochyElevation.Elev0 else MochyElevation.Bubble, cardShape),
            )
        }
    }
}

@Composable
private fun FanFoldToggleChip(
    isFolded: Boolean,
    count: Int,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val label = if (isFolded) "展开" else "叠起"

    Box(
        modifier = Modifier
            .defaultMinSize(minHeight = 40.dp)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = shape,
                onClickLabel = "$label $count 张图片",
                onClick = onClick,
            ),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Row(
            modifier = Modifier
                .clip(shape)
                .background(tokens.fill1, shape)
                .padding(horizontal = 8.dp, vertical = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(3.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = if (isFolded) MochyIconName.Layers else MochyIconName.ChevronUp,
                tint = tokens.ink2,
                size = 12.dp,
            )
            MochyText(text = label, style = MochyTheme.typography.caption, color = tokens.ink2, maxLines = 1)
        }
    }
}
