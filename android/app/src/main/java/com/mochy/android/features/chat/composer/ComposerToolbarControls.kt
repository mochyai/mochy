package com.mochy.android.features.chat.composer

import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.mochyInteractionVisuals
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.icons.MochySendIcon
import com.mochy.android.designsystem.symbols.MochyThinkingBulbIcon
import com.mochy.android.designsystem.symbols.ThinkingBulbMode
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.shared.media.PickedLocalAttachment
import com.mochy.android.shared.navigation.keepFocusOnPress
import java.util.UUID

/**
 * Frameless quiet `28.dp` (`RoundedCornerShape(8.dp)`) toolbar icon button inside a transparent
 * `40.dp` touch target: zero fill at rest, `tokens.fill1` on hover and `tokens.fill2` on press.
 */
@Composable
internal fun ComposerToolbarIconButton(
    icon: MochyIconName,
    contentDescription: String,
    onClick: () -> Unit,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val interactionSource = remember { MutableInteractionSource() }

    Box(
        modifier = Modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = if (compact) 34.dp else 40.dp, minHeight = 40.dp)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClickLabel = contentDescription,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(28.dp)
                .mochyInteractionVisuals(
                    interactionSource = interactionSource,
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = shape,
                ),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(name = icon, tint = tokens.ink2, size = 16.dp)
        }
    }
}

/**
 * Circular `28.dp` thinking-level trigger (`CircleShape`) inside a transparent `40.dp` touch box.
 */
@Composable
internal fun ThinkingTriggerPill(
    tier: String,
    isMaxTier: Boolean,
    onClick: () -> Unit,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val mode = thinkingBulbModeFor(tier)
    val interactionSource = remember { MutableInteractionSource() }
    val isPressed by interactionSource.collectIsPressedAsState()
    val isHovered by interactionSource.collectIsHoveredAsState()

    val baseBg = when {
        mode == ThinkingBulbMode.OFF -> if (isPressed || isHovered) tokens.fill2 else tokens.fill1
        isMaxTier -> tokens.semantic.thinkingUltraMid.copy(alpha = if (isPressed || isHovered) 0.20f else 0.14f)
        else -> tokens.semantic.thinking.copy(alpha = if (isPressed || isHovered) 0.18f else 0.12f)
    }
    val tint = when {
        mode == ThinkingBulbMode.OFF -> tokens.ink3
        isMaxTier -> tokens.semantic.thinkingUltraInk
        else -> tokens.semantic.thinkingInk
    }
    val animatedBg by animateColorAsState(
        targetValue = baseBg,
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "thinking_pill_bg",
    )

    Box(
        modifier = Modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = if (compact) 34.dp else 40.dp, minHeight = 40.dp)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClickLabel = thinkingTierDisplayLabel(tier),
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(28.dp)
                .mochyInteractionVisuals(
                    interactionSource = interactionSource,
                    feedback = MochyPressFeedback.SpringScale,
                    shape = CircleShape,
                )
                .background(animatedBg, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            MochyThinkingBulbIcon(tint = tint, mode = mode, size = 16.dp)
        }
    }
}

@Composable
internal fun StopRunCircleButton(
    onClick: () -> Unit,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val interactionSource = remember { MutableInteractionSource() }

    Box(
        modifier = Modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = if (compact) 36.dp else 40.dp, minHeight = 40.dp)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClickLabel = "停止生成",
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(32.dp)
                .mochyInteractionVisuals(
                    interactionSource = interactionSource,
                    feedback = MochyPressFeedback.SpringScale,
                    shape = CircleShape,
                )
                .background(tokens.dangerSoft, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(name = MochyIconName.Square, tint = tokens.dangerInk, size = 12.dp)
        }
    }
}

@Composable
internal fun SendActionCircleButton(
    enabled: Boolean,
    isEnqueue: Boolean,
    onClick: () -> Unit,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val bg = if (enabled) tokens.btnPrimaryBg else tokens.fill2
    val fg = if (enabled) tokens.btnPrimaryFg else tokens.ink3
    val interactionSource = remember { MutableInteractionSource() }

    // Focus retention: keepFocusOnPress keeps IME open across rapid sends.
    Box(
        modifier = Modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = if (compact) 36.dp else 40.dp, minHeight = 40.dp)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                enabled = enabled,
                role = Role.Button,
                onClickLabel = if (isEnqueue) "排队发送" else "发送消息",
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            modifier = Modifier
                .size(32.dp)
                .mochyInteractionVisuals(
                    interactionSource = interactionSource,
                    enabled = enabled,
                    feedback = MochyPressFeedback.SpringScale,
                    shape = CircleShape,
                )
                .let { mod -> if (enabled) mod else mod.graphicsLayer { alpha = 0.72f } }
                .background(bg, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (isEnqueue) {
                MochyHugeicon(name = MochyIconName.ArrowUp, tint = fg, size = 16.dp)
            } else {
                MochySendIcon(tint = fg, size = 16.dp)
            }
        }
    }
}

internal fun PickedLocalAttachment.toDraftAttachment(): DraftAttachment = DraftAttachment(
    id = "local-${UUID.randomUUID()}",
    name = displayName,
    mimeType = mimeType,
    sizeBytes = sizeBytes,
    localUri = uriString,
)
