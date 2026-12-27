package com.mochy.android.features.sidebar

import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.icons.MochyPinIcon
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlin.math.roundToInt
import kotlinx.coroutines.launch

private val SwipeActionGap = 4.dp
private val StandardActionWidth = 56.dp
private val CompactActionWidth = 50.dp

/**
 * Horizontal swipe action wrapper using `99ms` velocity projection (`MochyMotion.SWIPE_PROJECTION_MS`)
 * to settle on `MochyMotion.layoutSpec` and emit [TactileBoundary.SWIPE_THRESHOLD_SNAP] on threshold
 * crossing.
 */
@Composable
fun SwipeConversationRow(
    isPinned: Boolean,
    hasUnread: Boolean,
    rowHeight: Dp,
    compactActions: Boolean,
    swipeEnabled: Boolean,
    isOpen: Boolean,
    onOpenChange: (Boolean) -> Unit,
    onTogglePin: () -> Unit,
    onToggleRead: () -> Unit,
    onDelete: () -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()

    val actionWidth = if (compactActions) CompactActionWidth else StandardActionWidth
    val revealWidthDp = actionWidth * 3 + SwipeActionGap * 2 + 6.dp
    val revealWidthPx = with(density) { revealWidthDp.toPx() }
    val snapThresholdPx = revealWidthPx / 3f

    val offsetPx = remember { Animatable(0f) }
    val currentOnOpenChange by rememberUpdatedState(onOpenChange)

    LaunchedEffect(isOpen, revealWidthPx, swipeEnabled) {
        val target = if (swipeEnabled && isOpen) -revealWidthPx else 0f
        if (offsetPx.value != target) {
            offsetPx.animateTo(targetValue = target, animationSpec = MochyMotion.layoutSpec(reducedMotion))
        }
    }

    Box(modifier = modifier.fillMaxWidth().height(rowHeight)) {
        if (swipeEnabled && (isOpen || offsetPx.value < -1f)) {
            Row(
                modifier = Modifier
                    .align(Alignment.CenterEnd)
                    .fillMaxHeight()
                    .padding(start = 6.dp),
                horizontalArrangement = Arrangement.spacedBy(SwipeActionGap),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                SwipeActionPill(
                    label = if (isPinned) "取消" else "置顶",
                    background = tokens.accent,
                    foreground = tokens.onAccent,
                    width = actionWidth,
                    compact = compactActions,
                    onClick = {
                        currentOnOpenChange(false)
                        onTogglePin()
                    },
                ) {
                    if (isPinned) {
                        MochyHugeicon(MochyIconName.PinOff, tint = tokens.onAccent, size = 15.dp)
                    } else {
                        MochyPinIcon(tint = tokens.onAccent, size = 14.dp, reducedMotion = reducedMotion)
                    }
                }
                SwipeActionPill(
                    label = if (hasUnread) "已读" else "未读",
                    background = tokens.warn,
                    foreground = tokens.onWarn,
                    width = actionWidth,
                    compact = compactActions,
                    onClick = {
                        currentOnOpenChange(false)
                        onToggleRead()
                    },
                ) {
                    MochyHugeicon(
                        name = if (hasUnread) MochyIconName.Check else MochyIconName.SquareUnread,
                        tint = tokens.onWarn,
                        size = 15.dp,
                    )
                }
                SwipeActionPill(
                    label = "删除",
                    background = tokens.danger,
                    foreground = tokens.onDanger,
                    width = actionWidth,
                    compact = compactActions,
                    onClick = {
                        currentOnOpenChange(false)
                        onDelete()
                    },
                ) {
                    MochyHugeicon(MochyIconName.Trash2, tint = tokens.onDanger, size = 15.dp)
                }
            }
        }

        Box(
            modifier = Modifier
                .fillMaxSize()
                .offset { IntOffset(x = offsetPx.value.roundToInt(), y = 0) }
                .let { mod ->
                    if (!swipeEnabled) {
                        mod
                    } else {
                        mod.pointerInput(revealWidthPx, reducedMotion) {
                            val tracker = VelocityTracker()
                            var wasPastThreshold = false
                            detectHorizontalDragGestures(
                                onDragStart = {
                                    tracker.resetTracking()
                                    wasPastThreshold = offsetPx.value <= -snapThresholdPx
                                },
                                onHorizontalDrag = { change, dragAmount ->
                                    val next = (offsetPx.value + dragAmount).coerceIn(-revealWidthPx, 0f)
                                    if (next != offsetPx.value) {
                                        change.consume()
                                        tracker.addPosition(change.uptimeMillis, change.position)
                                        val isPast = next <= -snapThresholdPx
                                        if (isPast != wasPastThreshold) {
                                            wasPastThreshold = isPast
                                            tactile?.trigger(TactileBoundary.SWIPE_THRESHOLD_SNAP)
                                        }
                                        scope.launch { offsetPx.snapTo(next) }
                                    }
                                },
                                onDragCancel = {
                                    scope.launch {
                                        offsetPx.animateTo(
                                            targetValue = if (isOpen) -revealWidthPx else 0f,
                                            animationSpec = MochyMotion.layoutSpec(reducedMotion),
                                        )
                                    }
                                },
                                onDragEnd = {
                                    val velocityPxPerSec = tracker.calculateVelocity().x
                                    val velocityPxPerMs = velocityPxPerSec / 1000f
                                    val projected = offsetPx.value + velocityPxPerMs * MochyMotion.SWIPE_PROJECTION_MS
                                    val shouldOpen = projected <= -snapThresholdPx
                                    currentOnOpenChange(shouldOpen)
                                    scope.launch {
                                        offsetPx.animateTo(
                                            targetValue = if (shouldOpen) -revealWidthPx else 0f,
                                            animationSpec = MochyMotion.layoutSpec(reducedMotion),
                                            initialVelocity = velocityPxPerSec,
                                        )
                                    }
                                },
                            )
                        }
                    }
                },
        ) {
            content()
        }
    }
}

@Composable
private fun SwipeActionPill(
    label: String,
    background: Color,
    foreground: Color,
    width: Dp,
    compact: Boolean,
    onClick: () -> Unit,
    icon: @Composable () -> Unit,
) {
    val shape = RoundedCornerShape(MochyRadius.Md)
    Box(
        modifier = Modifier
            .width(width)
            .fillMaxHeight()
            .clip(shape)
            .background(background, shape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.SpringScale,
                shape = shape,
                onClickLabel = label,
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        if (compact) {
            icon()
        } else {
            Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(2.dp)) {
                icon()
                MochyText(text = label, style = MochyTheme.typography.labelSm, color = foreground, maxLines = 1)
            }
        }
    }
}
