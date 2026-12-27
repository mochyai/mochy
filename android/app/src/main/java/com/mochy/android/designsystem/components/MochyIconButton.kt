package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Icon button visual & accessible hit-target dimensions (`32.dp` / `36.dp` / `44.dp`, `>= 48.dp` touch target).
 */
enum class MochyIconButtonSize(
    val visualSize: Dp,
    val hitTargetSize: Dp,
) {
    Sm(visualSize = 32.dp, hitTargetSize = 48.dp),
    Md(visualSize = 36.dp, hitTargetSize = 48.dp),
    Lg(visualSize = 44.dp, hitTargetSize = 48.dp),
}

/**
 * Ripple-free icon button with accessible hit target (`32.dp`/`36.dp`/`44.dp`).
 * When `isIsland == true` (`.header-island-btn`), renders as a `CircleShape` floating glass island
 * where disabled state dims ONLY the inner icon (`0.45f`) so the glass backdrop never bleeds sharp text.
 */
@Composable
fun MochyIconButton(
    onClick: () -> Unit,
    contentDescription: String?,
    modifier: Modifier = Modifier,
    size: MochyIconButtonSize = MochyIconButtonSize.Md,
    variant: MochyButtonVariant = MochyButtonVariant.Ghost,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    isIsland: Boolean = false,
    active: Boolean = false,
    enabled: Boolean = true,
    icon: @Composable () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val isHovered by interactionSource.collectIsHoveredAsState()
    val isFocused by interactionSource.collectIsFocusedAsState()

    val effectiveShape = if (isIsland) CircleShape else shape

    Box(
        modifier = modifier
            .defaultMinSize(minWidth = size.hitTargetSize, minHeight = size.hitTargetSize)
            .let { mod ->
                if (contentDescription != null) {
                    mod.semantics { this.contentDescription = contentDescription }
                } else {
                    mod
                }
            }
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (isIsland) {
            val islandFg = when {
                active -> tokens.accentInk
                (isPressed || isHovered) && enabled -> tokens.ink
                else -> tokens.ink2
            }
            Box(
                modifier = Modifier
                    .size(size.visualSize)
                    .let { mod ->
                        if (isFocused && enabled) {
                            mod.mochyOuterFocusHalo(shape = effectiveShape, haloColor = tokens.mark, haloWidth = 2.dp)
                        } else {
                            mod
                        }
                    }
                    .islandGlass(
                        shape = effectiveShape,
                        active = active,
                        hovered = enabled && (isPressed || isHovered),
                    ),
                contentAlignment = Alignment.Center,
            ) {
                Box(modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.45f }) {
                    CompositionLocalProvider(LocalMochyContentColor provides islandFg) {
                        icon()
                    }
                }
            }
        } else {
            val resolvedVariant = if (active && variant == MochyButtonVariant.Ghost) {
                MochyButtonVariant.Secondary
            } else {
                variant
            }
            val colors = resolveButtonColors(tokens, resolvedVariant, enabled, isPressed || isHovered)
            val bg by animateColorAsState(colors.background, MochyMotion.fadeSpec(reducedMotion), label = "icon_btn_bg")
            val fg = if (active) tokens.accentInk else colors.foreground

            Box(
                modifier = Modifier
                    .size(size.visualSize)
                    .let { mod ->
                        if (isFocused && enabled) {
                            mod.mochyOuterFocusHalo(shape = effectiveShape, haloColor = tokens.mark, haloWidth = 2.dp)
                        } else {
                            mod
                        }
                    }
                    .graphicsLayer { alpha = colors.alpha }
                    .clip(effectiveShape)
                    .background(bg, effectiveShape),
                contentAlignment = Alignment.Center,
            ) {
                CompositionLocalProvider(LocalMochyContentColor provides fg) {
                    icon()
                }
            }
        }
    }
}

/**
 * Web `.ms-link`: `12.sp` `captionMedium` text link in `tokens.accentInk` (`>= 4.65:1` contrast)
 * with an expanded `48.dp` accessible touch target.
 */
@Composable
fun MochyTextLink(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    Box(
        modifier = modifier
            .defaultMinSize(minWidth = 48.dp, minHeight = 48.dp)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = RoundedCornerShape(MochyRadius.Sm),
                onClick = onClick,
            )
            .padding(horizontal = 4.dp),
        contentAlignment = Alignment.Center,
    ) {
        MochyText(
            text = text,
            style = MochyTheme.typography.captionMedium,
            color = tokens.accentInk,
            modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.45f },
        )
    }
}
