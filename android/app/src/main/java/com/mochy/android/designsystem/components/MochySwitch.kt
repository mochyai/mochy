package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Custom toggle switch dimensions matching `.ui-switch` and `.ui-switch--sm` in
 * `web/src/assets/styles/utilities/switch.css` (zero Material 3 Switch!).
 */
enum class MochySwitchSize(
    val trackWidth: Dp,
    val trackHeight: Dp,
    val thumbSize: Dp,
    val thumbTravel: Dp,
    val expandTouchTarget: Boolean,
) {
    /** Standalone `36x20.dp` switch (`16.dp` knob) with an expanded `44x44.dp` coarse-pointer hit box. */
    Regular(
        trackWidth = 36.dp,
        trackHeight = 20.dp,
        thumbSize = 16.dp,
        thumbTravel = 16.dp,
        expandTouchTarget = true,
    ),

    /** Inline `28x16.dp` state mark (`12.dp` knob) inside a full-row `Role.Switch` container. */
    Small(
        trackWidth = 28.dp,
        trackHeight = 16.dp,
        thumbSize = 12.dp,
        thumbTravel = 12.dp,
        expandTouchTarget = false,
    ),
}

/**
 * Damped-spring pill toggle switch (`tokens.accent` active track, `tokens.fill2` inactive track,
 * crisp `switchThumbOn` pure-white light knob / `onAccent` dark knob).
 *
 * Pass `onCheckedChange = null` for `Small` inline indicators whose parent row owns `Role.Switch`.
 */
@Composable
fun MochySwitch(
    checked: Boolean,
    onCheckedChange: ((Boolean) -> Unit)?,
    modifier: Modifier = Modifier,
    size: MochySwitchSize = MochySwitchSize.Regular,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val interactionSource = remember { MutableInteractionSource() }
    val isFocused by interactionSource.collectIsFocusedAsState()

    val trackColor by animateColorAsState(
        targetValue = if (checked) tokens.accent else tokens.fill2,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_switch_track",
    )
    val thumbColor by animateColorAsState(
        targetValue = if (checked) tokens.switchThumbOn else tokens.switchThumbOff,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_switch_thumb_color",
    )
    val thumbOffset by animateDpAsState(
        targetValue = if (checked) size.thumbTravel else 0.dp,
        animationSpec = MochyMotion.popSpec(reducedMotion),
        label = "mochy_switch_thumb_offset",
    )

    val interactiveModifier = if (onCheckedChange != null) {
        Modifier
            .let { mod ->
                if (size.expandTouchTarget) {
                    mod.defaultMinSize(minWidth = 44.dp, minHeight = 44.dp)
                } else {
                    mod
                }
            }
            .toggleable(
                value = checked,
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Switch,
                onValueChange = onCheckedChange,
            )
    } else {
        Modifier
    }

    Box(
        modifier = modifier.then(interactiveModifier),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(width = size.trackWidth, height = size.trackHeight)
                .let { mod ->
                    if (isFocused && enabled && onCheckedChange != null) {
                        mod.mochyOuterFocusHalo(shape = CircleShape, haloColor = tokens.mark, haloWidth = 2.dp)
                    } else {
                        mod
                    }
                }
                .graphicsLayer { alpha = if (enabled) 1f else 0.45f }
                .clip(CircleShape)
                .background(trackColor, CircleShape)
                .padding(2.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            Box(
                modifier = Modifier
                    .offset(x = thumbOffset)
                    .size(size.thumbSize)
                    .mochyElevation(MochyElevation.Contact, CircleShape)
                    .clip(CircleShape)
                    .background(thumbColor, CircleShape),
            )
        }
    }
}
