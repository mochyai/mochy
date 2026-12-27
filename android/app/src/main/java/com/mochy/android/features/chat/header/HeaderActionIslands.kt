package com.mochy.android.features.chat.header

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

@Composable
internal fun MapTriggerIsland(
    isMapOpen: Boolean,
    isLoading: Boolean,
    expanded: Boolean,
    onClick: () -> Unit,
    compactWidth: Dp = 44.dp,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val shape = if (expanded || compactWidth < 44.dp) RoundedCornerShape(percent = 50) else CircleShape

    val spinAngle = if (isLoading && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "map_loader_spin")
        val angle by infinite.animateFloat(
            initialValue = 0f,
            targetValue = 360f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900, easing = LinearEasing),
                repeatMode = RepeatMode.Restart,
            ),
            label = "map_loader_deg",
        )
        angle
    } else {
        0f
    }

    val fg = if (isMapOpen) tokens.accentInk else tokens.ink2
    val desc = if (isMapOpen) "返回对话" else "打开会话地图"

    Box(
        modifier = Modifier
            .height(44.dp)
            .let { mod ->
                if (!expanded) mod.width(compactWidth) else mod.defaultMinSize(minWidth = compactWidth)
            }
            .semantics { contentDescription = desc }
            .islandGlass(
                shape = shape,
                active = isMapOpen,
                hovered = !isLoading && isPressed,
            )
            .mochyClickable(
                enabled = !isLoading,
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = shape,
                interactionSource = interactionSource,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onClick()
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        val innerAlpha = if (isLoading) 0.45f else 1f
        Row(
            modifier = Modifier
                .graphicsLayer { alpha = innerAlpha }
                .padding(horizontal = if (expanded) 14.dp else 0.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = if (isLoading) MochyIconName.Loader2 else MochyIconName.MapPinned,
                tint = fg,
                size = 16.dp,
                modifier = if (isLoading) Modifier.graphicsLayer { rotationZ = spinAngle } else Modifier,
            )
            if (expanded) {
                MochyText(
                    text = "返回对话",
                    style = typography.captionMedium,
                    color = fg,
                    maxLines = 1,
                )
            }
        }
    }
}

@Composable
internal fun HeaderCircularActionIsland(
    icon: MochyIconName,
    iconSize: Dp,
    contentDescription: String,
    active: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    compactWidth: Dp = 44.dp,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val tint = if (active) tokens.accentInk else tokens.ink2
    val shape = if (compactWidth < 44.dp) RoundedCornerShape(percent = 50) else CircleShape

    Box(
        modifier = modifier
            .width(compactWidth)
            .height(44.dp)
            .semantics { this.contentDescription = contentDescription }
            .islandGlass(
                shape = shape,
                active = active,
                hovered = enabled && isPressed,
            )
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = shape,
                interactionSource = interactionSource,
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onClick()
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        MochyHugeicon(
            name = icon,
            tint = tint,
            size = iconSize,
            modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.45f },
        )
    }
}
