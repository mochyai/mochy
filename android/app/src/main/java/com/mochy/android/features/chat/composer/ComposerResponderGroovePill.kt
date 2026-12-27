package com.mochy.android.features.chat.composer

import androidx.compose.animation.core.animateDpAsState
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsFocusedAsState
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.glassThumb
import com.mochy.android.designsystem.materials.glassTrack
import com.mochy.android.designsystem.materials.mochyOuterFocusHalo
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.keepFocusOnPress
import kotlin.math.abs
import kotlin.math.roundToInt

private val GROOVE_PADDING_DP = 2.dp
private val GROOVE_SLOT_WIDTH_DP = 22.dp
private val GROOVE_THUMB_HEIGHT_DP = 28.dp
private val GROOVE_DRAG_THRESHOLD_DP = 12.dp

/**
 * Applies a physical horizontal drag delta to the logical groove thumb offset, inverting sign
 * in RTL so dragging visually toward the exposed slot works identically in LTR and RTL.
 */
internal fun applyGrooveDragDelta(
    currentMode: WorkMode,
    currentOffsetPx: Float,
    physicalDragAmountPx: Float,
    slideDistancePx: Float,
    isRtl: Boolean = false,
): Float {
    val logicalDelta = if (isRtl) -physicalDragAmountPx else physicalDragAmountPx
    val next = currentOffsetPx + logicalDelta
    return if (currentMode == WorkMode.AGENT) {
        next.coerceIn(0f, slideDistancePx)
    } else {
        next.coerceIn(-slideDistancePx, 0f)
    }
}

/**
 * Resolves the target [WorkMode] when the responder groove thumb is dragged past [thresholdPx],
 * or `null` when the horizontal gesture did not cross the switch threshold.
 */
internal fun resolveGrooveDragTargetMode(
    currentMode: WorkMode,
    dragOffsetPx: Float,
    thresholdPx: Float,
): WorkMode? {
    if (abs(dragOffsetPx) <= thresholdPx) return null
    return when {
        currentMode == WorkMode.AGENT && dragOffsetPx > 0f -> WorkMode.CHAT
        currentMode == WorkMode.CHAT && dragOffsetPx < 0f -> WorkMode.AGENT
        else -> null
    }
}

/**
 * Recessed `.glassTrack` + frosted `.glassThumb` responder & work-mode pill matching
 * `ComposerResponder.vue`:
 * - `WorkMode.AGENT`: thumb rests on the left, exposing a `22.dp` right slot with `MessageSquare`.
 * - `WorkMode.CHAT`: thumb rests on the right, exposing a `22.dp` left slot with `AgentSymbol`.
 * - Tapping the exposed slot or sliding the thumb switches mode when [onToggleWorkMode] is
 *   supplied, falling back to [onOpenResponderSheet] otherwise; tapping the thumb always opens
 *   the responder selector sheet.
 */
@Composable
internal fun ComposerResponderGroovePill(
    responderName: String,
    modelId: String?,
    workMode: WorkMode,
    isAgent: Boolean,
    onOpenResponderSheet: () -> Unit,
    modifier: Modifier = Modifier,
    onToggleWorkMode: ((WorkMode) -> Unit)? = null,
    compact: Boolean = false,
    showChevron: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val density = LocalDensity.current
    val isRtl = LocalLayoutDirection.current == LayoutDirection.Rtl

    val slideDistancePx = with(density) { GROOVE_SLOT_WIDTH_DP.toPx() }
    val dragThresholdPx = with(density) { GROOVE_DRAG_THRESHOLD_DP.toPx() }
    var dragOffsetPx by remember(workMode) { mutableFloatStateOf(0f) }

    val targetOffsetDp = if (workMode == WorkMode.CHAT) GROOVE_SLOT_WIDTH_DP else 0.dp
    val animatedOffsetDp by animateDpAsState(
        targetValue = targetOffsetDp,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "responder_groove_offset",
    )

    val currentWorkMode by rememberUpdatedState(workMode)
    val currentOnToggleMode by rememberUpdatedState(onToggleWorkMode)
    val currentOnOpenSheet by rememberUpdatedState(onOpenResponderSheet)

    val triggerModeAction: (WorkMode) -> Unit = { target ->
        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
        val toggler = currentOnToggleMode
        if (toggler != null) {
            if (target != currentWorkMode) toggler(target)
        } else {
            currentOnOpenSheet()
        }
    }

    val thumbInteraction = remember { MutableInteractionSource() }
    val isThumbHovered by thumbInteraction.collectIsHoveredAsState()
    val isThumbFocused by thumbInteraction.collectIsFocusedAsState()
    val agentSlotInteraction = remember { MutableInteractionSource() }
    val chatSlotInteraction = remember { MutableInteractionSource() }

    Box(
        modifier = modifier
            .keepFocusOnPress()
            .defaultMinSize(minHeight = 40.dp),
        contentAlignment = Alignment.CenterStart,
    ) {
        Box(
            modifier = Modifier
                .height(GROOVE_THUMB_HEIGHT_DP + GROOVE_PADDING_DP * 2)
                .glassTrack(CircleShape)
                .padding(GROOVE_PADDING_DP),
            contentAlignment = Alignment.CenterStart,
        ) {
            // Left exposed slot (active in Chat mode -> switch to Agent).
            Box(
                modifier = Modifier
                    .align(Alignment.CenterStart)
                    .size(width = GROOVE_SLOT_WIDTH_DP, height = GROOVE_THUMB_HEIGHT_DP)
                    .alpha(if (workMode == WorkMode.CHAT) 1f else 0f)
                    .clickable(
                        interactionSource = agentSlotInteraction,
                        indication = null,
                        enabled = workMode == WorkMode.CHAT,
                        role = Role.Button,
                        onClickLabel = "切换为 Agent",
                        onClick = { triggerModeAction(WorkMode.AGENT) },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                AgentSymbol(
                    tint = tokens.ink3,
                    size = 14.dp,
                    state = AgentSymbolState.REST,
                    reducedMotion = reducedMotion,
                )
            }

            // Right exposed slot (active in Agent mode -> switch to Chat).
            Box(
                modifier = Modifier
                    .align(Alignment.CenterEnd)
                    .size(width = GROOVE_SLOT_WIDTH_DP, height = GROOVE_THUMB_HEIGHT_DP)
                    .alpha(if (workMode == WorkMode.AGENT) 1f else 0f)
                    .clickable(
                        interactionSource = chatSlotInteraction,
                        indication = null,
                        enabled = workMode == WorkMode.AGENT,
                        role = Role.Button,
                        onClickLabel = "切换为 Chat",
                        onClick = { triggerModeAction(WorkMode.CHAT) },
                    ),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = MochyIconName.MessageSquare, tint = tokens.ink3, size = 13.dp)
            }

            // Reserve 22.dp horizontal travel inside the groove so the sliding thumb never clips.
            Box(modifier = Modifier.padding(end = GROOVE_SLOT_WIDTH_DP)) {
                Row(
                    modifier = Modifier
                        .offset {
                            val basePx = animatedOffsetDp.toPx()
                            IntOffset((basePx + dragOffsetPx).roundToInt(), 0)
                        }
                        .height(GROOVE_THUMB_HEIGHT_DP)
                        .let { mod ->
                            if (isThumbFocused) mod.mochyOuterFocusHalo(CircleShape, tokens.mark, 2.dp) else mod
                        }
                        .glassThumb(shape = CircleShape, hovered = isThumbHovered)
                        .pointerInput(workMode, slideDistancePx, dragThresholdPx, isRtl) {
                            detectHorizontalDragGestures(
                                onDragEnd = {
                                    val target = resolveGrooveDragTargetMode(
                                        currentMode = currentWorkMode,
                                        dragOffsetPx = dragOffsetPx,
                                        thresholdPx = dragThresholdPx,
                                    )
                                    dragOffsetPx = 0f
                                    if (target != null) triggerModeAction(target)
                                },
                                onDragCancel = { dragOffsetPx = 0f },
                                onHorizontalDrag = { change, dragAmount ->
                                    change.consume()
                                    dragOffsetPx = applyGrooveDragDelta(
                                        currentMode = currentWorkMode,
                                        currentOffsetPx = dragOffsetPx,
                                        physicalDragAmountPx = dragAmount,
                                        slideDistancePx = slideDistancePx,
                                        isRtl = isRtl,
                                    )
                                },
                            )
                        }
                        .clickable(
                            interactionSource = thumbInteraction,
                            indication = null,
                            role = Role.Button,
                            onClickLabel = "切换回答者：$responderName",
                            onClick = onOpenResponderSheet,
                        )
                        .padding(
                            start = if (compact) 3.dp else 4.dp,
                            end = if (compact) 5.dp else 6.dp,
                        ),
                    horizontalArrangement = Arrangement.spacedBy(if (compact) 4.dp else 6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    ModelAvatar(
                        modelId = modelId,
                        displayName = responderName,
                        isDark = tokens.isDark,
                        size = 20.dp,
                        isAgent = isAgent,
                        reducedMotion = reducedMotion,
                        accentColor = tokens.accent,
                        accentFillColor = tokens.accentFill1,
                        plateColor = tokens.plateSolid,
                        lampRunColor = tokens.lampRun,
                    )
                    MochyText(
                        text = responderName,
                        style = MochyTheme.typography.captionMedium,
                        color = tokens.inkSoft,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (showChevron) {
                        MochyHugeicon(name = MochyIconName.ChevronUp, tint = tokens.ink3, size = 12.dp)
                    }
                }
            }
        }
    }
}
