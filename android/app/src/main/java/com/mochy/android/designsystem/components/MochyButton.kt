package com.mochy.android.designsystem.components

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.RowScope
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens

/**
 * Button color roles ported 1:1 from `web/src/assets/styles/utilities/button.css` (`.ms-btn-*`).
 * `Primary` uses foreground ink slab (`btnPrimaryBg`/`btnPrimaryFg`), NEVER brand accent fill!
 */
enum class MochyButtonVariant {
    /** Commit action: `btnPrimaryBg` / `btnPrimaryFg`, hover `btnPrimaryHover`; disabled -> `fill2` / `ink3`. */
    Primary,

    /** Neutral secondary action (`.ms-btn-quiet`): `btnQuietBg` (`fill1`) / `ink`, hover `fill2`. */
    Secondary,

    /** Direct Web `.ms-btn-quiet` alias matching [Secondary]. */
    Quiet,

    /** Frameless action beside others (`.ms-btn-ghost`): transparent / `ink2`, hover `fill1` / `ink`. */
    Ghost,

    /** Quiet translucent action: transparent / `inkSoft`, hover `fill1` / `ink`. */
    Subtle,

    /** Destructive ghost action (`.ms-btn-ghost-danger`): transparent / `dangerInk`, hover `fill1`. */
    GhostDanger,

    /** Soft destructive entry (`.ms-btn-danger`): `dangerSoft` / `dangerInk`, hover `18% danger`. */
    Danger,

    /** Final irreversible confirmation (`.ms-btn-danger-solid`): solid `danger` / `onDanger`. */
    DangerSolid,
}

/**
 * Touch-calibrated button height scale matching coarse-pointer rules in `button.css`.
 */
enum class MochyButtonSize(
    val visualHeight: Dp,
    val minTouchHeight: Dp,
    val horizontalPadding: Dp,
) {
    Sm(visualHeight = 32.dp, minTouchHeight = 48.dp, horizontalPadding = 12.dp),
    Md(visualHeight = 40.dp, minTouchHeight = 48.dp, horizontalPadding = 12.dp),
    Lg(visualHeight = 44.dp, minTouchHeight = 48.dp, horizontalPadding = 16.dp),
    ;

    companion object {
        val Small: MochyButtonSize = Sm
        val Medium: MochyButtonSize = Md
        val Large: MochyButtonSize = Lg
    }
}

@Composable
fun MochyButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    variant: MochyButtonVariant = MochyButtonVariant.Primary,
    size: MochyButtonSize = MochyButtonSize.Md,
    enabled: Boolean = true,
    fullWidth: Boolean = false,
    leadingIcon: (@Composable () -> Unit)? = null,
    trailingIcon: (@Composable () -> Unit)? = null,
) {
    MochyButton(
        onClick = onClick,
        modifier = modifier,
        variant = variant,
        size = size,
        enabled = enabled,
        fullWidth = fullWidth,
    ) {
        if (leadingIcon != null) leadingIcon()
        MochyText(
            text = text,
            style = MochyTheme.typography.bodyMedium,
            color = LocalMochyContentColor.current,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (trailingIcon != null) trailingIcon()
    }
}

@Composable
fun MochyButton(
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    variant: MochyButtonVariant = MochyButtonVariant.Primary,
    size: MochyButtonSize = MochyButtonSize.Md,
    enabled: Boolean = true,
    fullWidth: Boolean = false,
    shape: Shape = RoundedCornerShape(MochyRadius.Md),
    content: @Composable RowScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val isHovered by interactionSource.collectIsHoveredAsState()
    val isFocused by interactionSource.collectIsFocusedAsState()

    val colors = resolveButtonColors(
        tokens = tokens,
        variant = variant,
        enabled = enabled,
        active = isPressed || isHovered,
    )
    val bg by animateColorAsState(
        targetValue = colors.background,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_btn_bg",
    )
    val fg by animateColorAsState(
        targetValue = colors.foreground,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "mochy_btn_fg",
    )

    Box(
        modifier = modifier
            .let { if (fullWidth) it.fillMaxWidth() else it }
            .defaultMinSize(minHeight = size.minTouchHeight)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Button,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .let { if (fullWidth) it.fillMaxWidth() else it }
                .heightIn(min = size.visualHeight)
                .let { mod ->
                    if (isFocused && enabled) {
                        mod.mochyOuterFocusHalo(shape = shape, haloColor = tokens.mark, haloWidth = 2.dp)
                    } else {
                        mod
                    }
                }
                .graphicsLayer { alpha = colors.alpha }
                .clip(shape)
                .background(bg, shape)
                .padding(horizontal = size.horizontalPadding),
            horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            CompositionLocalProvider(LocalMochyContentColor provides fg) {
                content()
            }
        }
    }
}

internal data class ButtonPaint(
    val background: Color,
    val foreground: Color,
    val alpha: Float,
)

internal fun resolveButtonColors(
    tokens: MochyTokens,
    variant: MochyButtonVariant,
    enabled: Boolean,
    active: Boolean,
): ButtonPaint {
    if (!enabled && variant == MochyButtonVariant.Primary) {
        return ButtonPaint(background = tokens.fill2, foreground = tokens.ink3, alpha = 1f)
    }
    val disabledAlpha = if (enabled) 1f else 0.40f
    return when (variant) {
        MochyButtonVariant.Primary -> ButtonPaint(
            background = if (active && enabled) tokens.btnPrimaryHover else tokens.btnPrimaryBg,
            foreground = tokens.btnPrimaryFg,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.Secondary,
        MochyButtonVariant.Quiet,
        -> ButtonPaint(
            background = if (active && enabled) tokens.btnQuietHover else tokens.btnQuietBg,
            foreground = tokens.ink,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.Ghost -> ButtonPaint(
            background = if (active && enabled) tokens.fill1 else Color.Transparent,
            foreground = if (active && enabled) tokens.ink else tokens.ink2,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.Subtle -> ButtonPaint(
            background = if (active && enabled) tokens.fill1 else Color.Transparent,
            foreground = if (active && enabled) tokens.ink else tokens.inkSoft,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.GhostDanger -> ButtonPaint(
            background = if (active && enabled) tokens.fill1 else Color.Transparent,
            foreground = tokens.dangerInk,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.Danger -> ButtonPaint(
            background = if (active && enabled) tokens.danger.copy(alpha = 0.18f) else tokens.dangerSoft,
            foreground = tokens.dangerInk,
            alpha = disabledAlpha,
        )
        MochyButtonVariant.DangerSolid -> ButtonPaint(
            background = if (active && enabled) tokens.dangerHover else tokens.danger,
            foreground = tokens.onDanger,
            alpha = disabledAlpha,
        )
    }
}
