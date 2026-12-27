package com.mochy.android.designsystem.symbols

import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.icons.MochyConversationIcon

/**
 * Decorative `-12°` rotated mode watermark rendered behind the empty-chat composer
 * (`web/src/components/chat/emptyScreen/EmptyWatermark.vue`).
 *
 * Scales stroke weight (`0.65f` default viewBox hairline) so the enlarged `230..340.dp` artwork
 * stays a delicate line drawing while filled elements stay solid, and hides completely when
 * [highContrastEnabled] is active.
 */
@Composable
fun MochyEmptyWatermark(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 260.dp,
    rotationDegrees: Float = -12f,
    strokeScale: Float = 0.65f,
    isAgentMode: Boolean = true,
    highContrastEnabled: Boolean = false,
) {
    if (highContrastEnabled) return
    val explicitViewBoxStroke = if (strokeScale == 0.65f) 0.65f else null
    val conversationScale = if (strokeScale == 0.65f) 0.65f / 1.5f else strokeScale

    Box(
        modifier = modifier
            .size(size)
            .graphicsLayer {
                rotationZ = rotationDegrees
            }
            .clearAndSetSemantics {},
        contentAlignment = Alignment.Center,
    ) {
        if (isAgentMode) {
            AgentSymbol(
                tint = tint,
                size = size,
                state = AgentSymbolState.REST,
                strokeScale = strokeScale,
                absoluteStrokeWidth = explicitViewBoxStroke,
                reducedMotion = true,
            )
        } else {
            MochyConversationIcon(
                tint = tint,
                size = size,
                filled = false,
                strokeScale = conversationScale,
            )
        }
    }
}
