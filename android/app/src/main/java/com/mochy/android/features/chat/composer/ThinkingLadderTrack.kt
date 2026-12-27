package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.glassTrack
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.symbols.MochyThinkingBulbIcon
import com.mochy.android.designsystem.symbols.ThinkingBulbMode
import com.mochy.android.designsystem.symbols.ThinkingSparks
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.roundToInt

@Composable
internal fun ThinkingLadderTrack(
    ladder: List<String>,
    animatedPos: Float,
    isAuto: Boolean,
    isOff: Boolean,
    isMaxTier: Boolean,
    onSelectIndex: (Int) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val density = LocalDensity.current
    var trackWidthPx by remember { mutableFloatStateOf(1f) }
    val thumbSizePx = with(density) { 24.dp.toPx() }
    val trackPadPx = with(density) { 2.dp.toPx() }
    val maxTravelPx = (trackWidthPx - thumbSizePx - trackPadPx * 2f).coerceAtLeast(1f)

    fun indexFromX(xPx: Float): Int {
        val ratio = ((xPx - trackPadPx - thumbSizePx * 0.5f) / maxTravelPx).coerceIn(0f, 1f)
        return (ratio * (ladder.size - 1)).roundToInt().coerceIn(0, ladder.lastIndex)
    }

    val fillBrush = if (isMaxTier) {
        Brush.horizontalGradient(
            listOf(
                tokens.semantic.thinkingUltraFrom,
                tokens.semantic.thinkingUltraMid,
                tokens.semantic.thinkingUltraTo,
            ),
        )
    } else {
        Brush.horizontalGradient(listOf(tokens.semantic.thinking, tokens.semantic.thinking))
    }

    Box(
        modifier = Modifier
            .fillMaxWidth()
            .height(28.dp)
            .onSizeChanged { sz -> if (sz.width > 0) trackWidthPx = sz.width.toFloat() }
            .glassTrack(shape = CircleShape)
            .pointerInput(ladder) {
                detectTapGestures { offset -> onSelectIndex(indexFromX(offset.x)) }
            }
            .pointerInput(ladder) {
                var dragX = 0f
                detectHorizontalDragGestures(
                    onDragStart = { start ->
                        dragX = start.x
                        onSelectIndex(indexFromX(dragX))
                    },
                    onHorizontalDrag = { change, dragAmount ->
                        change.consume()
                        dragX += dragAmount
                        onSelectIndex(indexFromX(dragX))
                    },
                )
            }
            .padding(2.dp),
        contentAlignment = Alignment.CenterStart,
    ) {
        if (!isOff) {
            val fillFraction = ((thumbSizePx + animatedPos * maxTravelPx) / trackWidthPx)
                .coerceIn(0.12f, 1f)
            Box(
                modifier = Modifier
                    .fillMaxWidth(fillFraction)
                    .fillMaxHeight()
                    .graphicsLayer { alpha = if (isAuto) 0.18f else 1f }
                    .clip(CircleShape)
                    .background(fillBrush, CircleShape),
            ) {
                ThinkingSparks(
                    active = !isAuto && !isOff,
                    at = animatedPos,
                    tint = Color.White,
                    reducedMotion = reducedMotion,
                    modifier = Modifier.fillMaxSize(),
                )
            }
        }

        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 10.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ladder.indices.forEach { idx ->
                val activeDot = !isOff && !isAuto && idx <= (animatedPos * (ladder.size - 1)).roundToInt()
                Box(
                    modifier = Modifier
                        .size(4.dp)
                        .clip(CircleShape)
                        .background(
                            color = if (activeDot) Color.White.copy(alpha = 0.72f) else tokens.lineStrong,
                            shape = CircleShape,
                        ),
                )
            }
        }

        Box(
            modifier = Modifier
                .offset { IntOffset(x = (animatedPos * maxTravelPx).roundToInt(), y = 0) }
                .size(24.dp)
                .mochyElevation(MochyElevation.Contact, CircleShape)
                .clip(CircleShape)
                .background(tokens.switchThumbOff, CircleShape),
        )
    }
}

@Composable
internal fun AutoThinkingPill(
    isAuto: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val bg = if (isAuto) tokens.semantic.thinking.copy(alpha = 0.16f) else tokens.fill1
    val fg = if (isAuto) tokens.semantic.thinkingInk else tokens.ink2

    Row(
        modifier = Modifier
            .defaultMinSize(minHeight = 32.dp)
            .clip(CircleShape)
            .background(bg, CircleShape)
            .mochyClickable(
                role = Role.Switch,
                feedback = MochyPressFeedback.RaisedNeutralFill,
                shape = CircleShape,
                onClickLabel = "自动思考模式",
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyThinkingBulbIcon(tint = fg, mode = ThinkingBulbMode.AUTO, size = 14.dp)
        MochyText(text = "自动", style = MochyTheme.typography.captionMedium, color = fg)
    }
}

internal fun thinkingBulbModeFor(tier: String?): ThinkingBulbMode = when (tier?.trim()?.lowercase()) {
    "off" -> ThinkingBulbMode.OFF
    "auto", null, "" -> ThinkingBulbMode.AUTO
    else -> ThinkingBulbMode.NORMAL
}

internal fun thinkingTierDisplayLabel(tier: String): String = when (tier.trim().lowercase()) {
    "off" -> "关闭思考"
    "auto" -> "自动思考"
    "low" -> "低强度思考"
    "medium" -> "中等思考"
    "high" -> "深度思考"
    "max", "xhigh" -> "极深思考"
    else -> "思考 · $tier"
}

internal fun thinkingTierShortLabel(tier: String): String = when (tier.trim().lowercase()) {
    "off" -> "关闭"
    "low" -> "低"
    "medium" -> "中"
    "high" -> "高"
    "max", "xhigh" -> "极高"
    else -> tier
}
