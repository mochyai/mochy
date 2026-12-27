package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Ripple-free press & hover feedback strategies matching `web/docs/design-system.md` §1 & `motion.md` §4.
 * Material circular ink ripples (`ripple()` / `rememberRipple()`) are never used anywhere in Mochy.
 */
enum class MochyPressFeedback {
    /** Pure interaction without surface tint or scale deformation. */
    None,

    /** Transparent at rest -> `fill1` hovered -> `fill2` pressed. */
    NeutralFill,

    /** `fill1` at rest -> `fill2` hovered or pressed. */
    RaisedNeutralFill,

    /** `accentFill1` at rest -> `accentFill2` hovered or pressed. */
    AccentFill,

    /** Crisp `0.97f` damped-spring press response (`stream` down, `layout` release). */
    SpringScale,

    /** Holds `1.0f` on tap/scroll start; sinks to `0.96f` only when `isSunk` (long-press recognized). */
    LongPressSink,
}

/**
 * Ripple-free `clickable` modifier (`indication = null`) driving Mochy surface ladder fills,
 * damped spring scale, and `2.dp tokens.mark` keyboard focus ring.
 */
@Composable
fun Modifier.mochyClickable(
    enabled: Boolean = true,
    role: Role? = Role.Button,
    feedback: MochyPressFeedback = MochyPressFeedback.NeutralFill,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    isSunk: Boolean = false,
    onClickLabel: String? = null,
    interactionSource: MutableInteractionSource? = null,
    onClick: () -> Unit,
): Modifier {
    val source = interactionSource ?: remember { MutableInteractionSource() }
    return this
        .mochyInteractionVisuals(
            interactionSource = source,
            enabled = enabled,
            feedback = feedback,
            shape = shape,
            isSunk = isSunk,
        )
        .clickable(
            interactionSource = source,
            indication = null,
            enabled = enabled,
            onClickLabel = onClickLabel,
            role = role,
            onClick = onClick,
        )
}

/**
 * Ripple-free `combinedClickable` modifier (`indication = null`) supporting click + long-press
 * without Material ink ripples.
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun Modifier.mochyCombinedClickable(
    enabled: Boolean = true,
    role: Role? = Role.Button,
    feedback: MochyPressFeedback = MochyPressFeedback.NeutralFill,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    isSunk: Boolean = false,
    onClickLabel: String? = null,
    onLongClickLabel: String? = null,
    interactionSource: MutableInteractionSource? = null,
    onLongClick: (() -> Unit)? = null,
    onClick: () -> Unit,
): Modifier {
    val source = interactionSource ?: remember { MutableInteractionSource() }
    return this
        .mochyInteractionVisuals(
            interactionSource = source,
            enabled = enabled,
            feedback = feedback,
            shape = shape,
            isSunk = isSunk,
        )
        .combinedClickable(
            interactionSource = source,
            indication = null,
            enabled = enabled,
            onClickLabel = onClickLabel,
            role = role,
            onLongClickLabel = onLongClickLabel,
            onLongClick = onLongClick,
            onClick = onClick,
        )
}

/**
 * Applies Mochy's ripple-free hover/press surface fill, damped spring scale, focus ring halo,
 * and shape clip driven by [interactionSource], allowing outer transparent touch boxes to host
 * `.clickable(interactionSource, indication = null)` while painting single-layer visuals on the
 * inner compact visual shape.
 */
@Composable
fun Modifier.mochyInteractionVisuals(
    interactionSource: MutableInteractionSource,
    enabled: Boolean = true,
    feedback: MochyPressFeedback = MochyPressFeedback.NeutralFill,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    isSunk: Boolean = false,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val isPressed by interactionSource.collectIsPressedAsState()
    val isHovered by interactionSource.collectIsHoveredAsState()
    val isFocused by interactionSource.collectIsFocusedAsState()

    val targetFill = if (!enabled) {
        when (feedback) {
            MochyPressFeedback.RaisedNeutralFill -> tokens.fill1
            MochyPressFeedback.AccentFill -> tokens.accentFill1
            else -> Color.Transparent
        }
    } else {
        when (feedback) {
            MochyPressFeedback.NeutralFill -> when {
                isPressed -> tokens.fill2
                isHovered -> tokens.fill1
                else -> Color.Transparent
            }
            MochyPressFeedback.RaisedNeutralFill ->
                if (isPressed || isHovered) tokens.fill2 else tokens.fill1
            MochyPressFeedback.AccentFill ->
                if (isPressed || isHovered) tokens.accentFill2 else tokens.accentFill1
            MochyPressFeedback.None,
            MochyPressFeedback.SpringScale,
            MochyPressFeedback.LongPressSink,
            -> Color.Transparent
        }
    }

    val animatedFill by animateColorAsState(
        targetValue = targetFill,
        animationSpec = MochyMotion.fadeSpec(reducedMotion = reducedMotion),
        label = "mochy_click_fill",
    )

    val targetScale = when {
        !enabled || reducedMotion -> 1f
        feedback == MochyPressFeedback.SpringScale && isPressed -> 0.97f
        feedback == MochyPressFeedback.LongPressSink && isSunk -> MochyMotion.SINK_SCALE_MIN
        else -> 1f
    }
    val scaleSpec = if (targetScale < 1f) {
        MochyMotion.streamSpec<Float>(reducedMotion = reducedMotion)
    } else {
        MochyMotion.layoutSpec<Float>(reducedMotion = reducedMotion)
    }
    val animatedScale by animateFloatAsState(
        targetValue = targetScale,
        animationSpec = scaleSpec,
        label = "mochy_click_scale",
    )

    return this
        .let { mod ->
            if (isFocused && enabled) {
                mod.mochyOuterFocusHalo(shape = shape, haloColor = tokens.mark, haloWidth = 2.dp)
            } else {
                mod
            }
        }
        .let { mod ->
            if (animatedScale != 1f) {
                mod.graphicsLayer {
                    scaleX = animatedScale
                    scaleY = animatedScale
                }
            } else {
                mod
            }
        }
        .clip(shape)
        .let { mod ->
            if (animatedFill != Color.Transparent) mod.background(animatedFill, shape) else mod
        }
}
