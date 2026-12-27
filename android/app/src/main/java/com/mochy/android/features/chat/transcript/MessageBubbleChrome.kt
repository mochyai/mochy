package com.mochy.android.features.chat.transcript

import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.isSecondaryPressed
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.platform.LocalViewConfiguration
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import java.util.Locale
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Assistant sender attribution header pairing [ModelAvatar] (`20.dp`), agent or model display name,
 * optional model subtitle, and compact `metaMono` usage/TTFT metadata.
 */
@Composable
fun MessageSenderHeader(
    message: ChatMessage,
    isAgentMode: Boolean,
    modifier: Modifier = Modifier,
    showRunningHalo: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val primaryLabel = if (isAgentMode) {
        message.agentName?.takeIf { it.isNotBlank() } ?: "Agent"
    } else {
        message.modelName?.takeIf { it.isNotBlank() }
            ?: message.modelId?.takeIf { it.isNotBlank() }
            ?: "助手"
    }
    val modelSubtitle = if (isAgentMode) {
        message.modelName?.takeIf { it.isNotBlank() } ?: message.modelId?.takeIf { it.isNotBlank() }
    } else {
        null
    }
    val usageMeta = remember(message.usage, message.createdAtMs, message.contentStartAtMs) {
        formatSenderUsageMetadata(message)
    }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = 4.dp, bottom = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ModelAvatar(
            modelId = message.modelId,
            isDark = tokens.isDark,
            displayName = primaryLabel,
            size = 20.dp,
            isAgent = isAgentMode,
            showRunningHalo = showRunningHalo,
            reducedMotion = MochyTheme.reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )
        MochyText(
            text = primaryLabel,
            style = typography.bodyMedium,
            color = tokens.inkSoft,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        if (!modelSubtitle.isNullOrBlank()) {
            MochyText(
                text = modelSubtitle,
                style = typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
            )
        }
        if (usageMeta.isNotEmpty()) {
            MochyText(
                text = usageMeta,
                style = typography.metaMono,
                color = tokens.ink3,
                tabularNums = true,
                maxLines = 1,
            )
        }
    }
}

/**
 * Frameless `< k/n >` sibling branch switcher with [TactileBoundary.BRANCH_SWITCH_TICK] feedback.
 */
@Composable
fun BranchSwitcherRow(
    siblingIndex: SiblingForkIndex,
    isUser: Boolean,
    enabled: Boolean,
    onSelectBranch: (String) -> Unit,
    modifier: Modifier = Modifier,
) {
    if (siblingIndex.totalSiblings <= 1) return
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current

    val prevTarget = siblingIndex.prevSiblingId
    val nextTarget = siblingIndex.nextSiblingId
    val feedback = if (isUser) MochyPressFeedback.AccentFill else MochyPressFeedback.NeutralFill

    Row(
        modifier = modifier.padding(top = 4.dp),
        horizontalArrangement = Arrangement.spacedBy(0.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        BranchPagerArrow(
            icon = MochyIconName.ChevronLeft,
            contentDescription = "上一分支",
            enabled = enabled && prevTarget != null,
            feedback = feedback,
            onClick = {
                if (prevTarget != null) {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onSelectBranch(prevTarget)
                }
            },
        )
        MochyText(
            text = siblingIndex.label,
            style = typography.caption,
            color = tokens.ink2,
            tabularNums = true,
            maxLines = 1,
        )
        BranchPagerArrow(
            icon = MochyIconName.ChevronRight,
            contentDescription = "下一分支",
            enabled = enabled && nextTarget != null,
            feedback = feedback,
            onClick = {
                if (nextTarget != null) {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onSelectBranch(nextTarget)
                }
            },
        )
    }
}

@Composable
private fun BranchPagerArrow(
    icon: MochyIconName,
    contentDescription: String,
    enabled: Boolean,
    feedback: MochyPressFeedback,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    Box(
        modifier = Modifier
            .defaultMinSize(minWidth = 48.dp, minHeight = 48.dp)
            .mochyClickable(
                enabled = enabled,
                role = Role.Button,
                feedback = feedback,
                shape = CircleShape,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        MochyHugeicon(
            name = icon,
            tint = tokens.ink2,
            size = 12.dp,
            contentDescription = contentDescription,
            modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.35f },
        )
    }
}

@Composable
internal fun Modifier.messageLongPressSinkDetector(
    key: Any,
    enabled: Boolean,
    slopPx: Float = LocalViewConfiguration.current.touchSlop,
    coordsProvider: () -> LayoutCoordinates?,
    onSinkChanged: (sunk: Boolean, origin: TransformOrigin) -> Unit,
    onLongPressTriggered: (anchorInRoot: Offset) -> Unit,
    onLongPressAnchored: ((anchorInRoot: Offset, localDownPos: Offset) -> Unit)? = null,
): Modifier {
    val currentCoordsProvider by rememberUpdatedState(coordsProvider)
    val currentOnSinkChanged by rememberUpdatedState(onSinkChanged)
    val currentOnLongPressTriggered by rememberUpdatedState(onLongPressTriggered)
    val currentOnLongPressAnchored by rememberUpdatedState(onLongPressAnchored)
    if (!enabled) return this
    return this.pointerInput(key, slopPx) {
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            if (down.isConsumed) return@awaitEachGesture
            val downPos = down.position
            if (currentEvent.buttons.isSecondaryPressed) {
                down.consume()
                val anchorInRoot = currentCoordsProvider()?.localToRoot(downPos) ?: downPos
                val anchoredCallback = currentOnLongPressAnchored
                if (anchoredCallback != null) {
                    anchoredCallback(anchorInRoot, downPos)
                } else {
                    currentOnLongPressTriggered(anchorInRoot)
                }
                while (true) {
                    val event = awaitPointerEvent(PointerEventPass.Initial)
                    val change = event.changes.firstOrNull { it.id == down.id } ?: break
                    change.consume()
                    if (!change.pressed) break
                }
                return@awaitEachGesture
            }
            val w = size.width.coerceAtLeast(1).toFloat()
            val h = size.height.coerceAtLeast(1).toFloat()
            var moved = false
            var aborted = false

            val endedEarly = withTimeoutOrNull(MochyMotion.SINK_LONG_PRESS_MS) {
                while (true) {
                    val event = awaitPointerEvent(PointerEventPass.Main)
                    val change = event.changes.firstOrNull { it.id == down.id }
                    if (change == null || !change.pressed || change.isConsumed) {
                        aborted = true
                        break
                    }
                    if ((change.position - downPos).getDistance() > slopPx) {
                        moved = true
                        break
                    }
                }
                true
            }

            if (endedEarly == null && !moved && !aborted) {
                val origin = TransformOrigin(
                    pivotFractionX = (downPos.x / w).coerceIn(0.1f, 0.9f),
                    pivotFractionY = (downPos.y / h).coerceIn(0.1f, 0.9f),
                )
                try {
                    currentOnSinkChanged(true, origin)
                    val anchorInRoot = currentCoordsProvider()?.localToRoot(downPos) ?: downPos
                    val anchoredCallback = currentOnLongPressAnchored
                    if (anchoredCallback != null) {
                        anchoredCallback(anchorInRoot, downPos)
                    } else {
                        currentOnLongPressTriggered(anchorInRoot)
                    }

                    // Consume parent-first on Initial pass so underlying Markdown links never fire on lift.
                    while (true) {
                        val event = awaitPointerEvent(PointerEventPass.Initial)
                        val change = event.changes.firstOrNull { it.id == down.id } ?: break
                        change.consume()
                        if (!change.pressed) break
                    }
                } finally {
                    currentOnSinkChanged(false, origin)
                }
            }
        }
    }
}

private fun formatSenderUsageMetadata(message: ChatMessage): String {
    val parts = ArrayList<String>(2)
    val start = message.contentStartAtMs
    if (start != null && message.createdAtMs > 0L && start >= message.createdAtMs) {
        val ttftMs = start - message.createdAtMs
        if (ttftMs > 0L) {
            parts.add(
                if (ttftMs < 1000L) "TTFT ${ttftMs}ms"
                else String.format(Locale.ROOT, "TTFT %.1fs", ttftMs / 1000.0),
            )
        }
    }
    val usage = message.usage
    if (usage != null && usage.contextUsedTokens > 0L) {
        val tok = usage.contextUsedTokens
        parts.add(if (tok >= 1000L) String.format(Locale.ROOT, "%.1fk tok", tok / 1000.0) else "$tok tok")
    }
    return parts.joinToString(" · ")
}
