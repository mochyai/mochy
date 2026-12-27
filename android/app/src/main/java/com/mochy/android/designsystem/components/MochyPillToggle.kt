package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.IntrinsicSize
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateMapOf
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInParent
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.glassThumb
import com.mochy.android.designsystem.materials.glassTrack
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.roundToInt

/**
 * Single option item in [MochyPillToggle].
 */
data class MochyPillOption<T>(
    val value: T,
    val label: String,
    val enabled: Boolean = true,
    val leadingIcon: (@Composable () -> Unit)? = null,
    val trailingCount: String? = null,
)

/**
 * Visual track/thumb material modes for [MochyPillToggle]:
 * - [RecessedGlass]: sunken `glassTrack` groove + frosted `glassThumb` with 135° chamfer (`ComposerResponderMenu.vue`).
 * - [Standard]: `fill1` `8.dp` track + `raisedSolid` `6.dp` (`= 8 - 2` concentric) thumb + `Elev0` (`PillToggle.vue`).
 */
enum class MochyPillToggleStyle {
    RecessedGlass,
    Standard,
}

private data class MeasuredSegment(
    val leftPx: Float,
    val widthPx: Float,
)

/**
 * Segmented radio pill control with a velocity-continuous `MochyMotion.layout` sliding thumb.
 */
@Composable
fun <T> MochyPillToggle(
    options: List<MochyPillOption<T>>,
    selectedValue: T,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
    style: MochyPillToggleStyle = MochyPillToggleStyle.RecessedGlass,
    equalWeight: Boolean = false,
    enabled: Boolean = true,
) {
    if (options.isEmpty()) return
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val density = LocalDensity.current
    val measuredSegments = remember { mutableStateMapOf<Int, MeasuredSegment>() }

    val selectedIndex = options.indexOfFirst { it.value == selectedValue }.coerceAtLeast(0)
    val selectedSegment = measuredSegments[selectedIndex]

    val animatedLeftPx by animateFloatAsState(
        targetValue = selectedSegment?.leftPx ?: 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "pill_thumb_left",
    )
    val animatedWidthPx by animateFloatAsState(
        targetValue = selectedSegment?.widthPx ?: 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "pill_thumb_width",
    )

    val isGlass = style == MochyPillToggleStyle.RecessedGlass
    val trackShape = if (isGlass) CircleShape else RoundedCornerShape(MochyRadius.Md)
    val thumbShape = if (isGlass) CircleShape else RoundedCornerShape(6.dp)

    val trackModifier = if (isGlass) {
        Modifier.glassTrack(shape = trackShape)
    } else {
        Modifier
            .clip(trackShape)
            .background(tokens.fill1, trackShape)
    }

    Box(
        modifier = modifier
            .selectableGroup()
            .graphicsLayer { alpha = if (enabled) 1f else 0.50f }
            .then(trackModifier)
            .padding(2.dp)
            .height(IntrinsicSize.Min),
    ) {
        if (selectedSegment != null && animatedWidthPx > 0.5f) {
            val thumbWidthDp = with(density) { animatedWidthPx.toDp() }
            val thumbBaseModifier = Modifier
                .offset { IntOffset(x = animatedLeftPx.roundToInt(), y = 0) }
                .width(thumbWidthDp)
                .fillMaxHeight()

            if (isGlass) {
                Box(modifier = thumbBaseModifier.glassThumb(shape = thumbShape))
            } else {
                Box(
                    modifier = thumbBaseModifier
                        .mochyElevation(MochyElevation.Elev0, thumbShape)
                        .clip(thumbShape)
                        .background(tokens.raisedSolid, thumbShape),
                )
            }
        }

        Row(
            verticalAlignment = Alignment.CenterVertically,
        ) {
            options.forEachIndexed { index, option ->
                val isSelected = option.value == selectedValue
                val itemEnabled = enabled && option.enabled
                val interactionSource = remember(index) { MutableInteractionSource() }
                val isHovered by interactionSource.collectIsHoveredAsState()
                val isFocused by interactionSource.collectIsFocusedAsState()

                val targetFg = when {
                    isSelected -> tokens.ink
                    isHovered && itemEnabled -> if (isGlass) tokens.ink2 else tokens.ink
                    else -> if (isGlass) tokens.ink3 else tokens.ink2
                }
                val fg by animateColorAsState(
                    targetValue = targetFg,
                    animationSpec = MochyMotion.fadeSpec(reducedMotion),
                    label = "pill_item_fg",
                )

                Row(
                    modifier = Modifier
                        .let { if (equalWeight) it.weight(1f) else it }
                        .onGloballyPositioned { coords ->
                            measuredSegments[index] = MeasuredSegment(
                                leftPx = coords.positionInParent().x,
                                widthPx = coords.size.width.toFloat(),
                            )
                        }
                        .let { mod ->
                            if (isFocused && itemEnabled) {
                                mod.mochyOuterFocusHalo(shape = thumbShape, haloColor = tokens.mark, haloWidth = 2.dp)
                            } else {
                                mod
                            }
                        }
                        .graphicsLayer { alpha = if (!enabled || option.enabled) 1f else 0.50f }
                        .clip(thumbShape)
                        .selectable(
                            selected = isSelected,
                            interactionSource = interactionSource,
                            indication = null,
                            enabled = itemEnabled,
                            role = Role.RadioButton,
                            onClick = { if (!isSelected) onSelect(option.value) },
                        )
                        .padding(horizontal = 10.dp, vertical = 5.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp, Alignment.CenterHorizontally),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    CompositionLocalProvider(LocalMochyContentColor provides fg) {
                        if (option.leadingIcon != null) {
                            option.leadingIcon.invoke()
                        }
                        MochyText(
                            text = option.label,
                            style = MochyTheme.typography.captionMedium,
                            color = fg,
                            maxLines = 1,
                        )
                        if (option.trailingCount != null) {
                            MochyText(
                                text = option.trailingCount,
                                style = MochyTheme.typography.labelSm,
                                color = if (isSelected) tokens.ink2 else tokens.ink3,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
        }
    }
}
