package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyAnimatedCheckIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.islandGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Priority-ordered indicator states for [BackToBottomButton] (`ANDROID-NATIVE-R1-03`):
 * `Waiting > Completed > Count > Idle`.
 */
sealed interface BackToBottomState {
    data object Waiting : BackToBottomState
    data object Completed : BackToBottomState
    data class Count(val unreadCount: Int) : BackToBottomState
    data object Idle : BackToBottomState
}

/**
 * Resolves the highest-priority [BackToBottomState] strictly honoring `Waiting > Completed > Count > Idle`.
 */
fun resolveBackToBottomState(
    hasWaitingPrompt: Boolean,
    completedWhileDetached: Boolean,
    unreadCount: Int,
): BackToBottomState = when {
    hasWaitingPrompt -> BackToBottomState.Waiting
    completedWhileDetached -> BackToBottomState.Completed
    unreadCount > 0 -> BackToBottomState.Count(unreadCount)
    else -> BackToBottomState.Idle
}

/**
 * `34×34.dp` (`44×48.dp` accessible touch box) `45°`-rotated `islandGlass` droplet button with
 * a `4.dp` bottom-right pin corner and `7.dp` spring lift (`ANDROID-NATIVE-R1-03`).
 */
@Composable
fun BackToBottomButton(
    visible: Boolean,
    state: BackToBottomState,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val isPin = state !is BackToBottomState.Idle
    val bottomRightRadius by animateDpAsState(
        targetValue = if (isPin) 4.dp else 17.dp,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "back_to_bottom_pin_corner",
    )
    val liftOffset by animateDpAsState(
        targetValue = if (isPin) (-7).dp else 0.dp,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "back_to_bottom_lift",
    )

    val dropletShape = RoundedCornerShape(
        topStart = 17.dp,
        topEnd = 17.dp,
        bottomEnd = bottomRightRadius,
        bottomStart = 17.dp,
    )
    val tintOverlay = when (state) {
        BackToBottomState.Waiting -> tokens.accentFill1
        BackToBottomState.Completed -> tokens.okSoft
        is BackToBottomState.Count -> tokens.runSoft
        BackToBottomState.Idle -> Color.Transparent
    }
    val accessibilityLabel = when (state) {
        BackToBottomState.Waiting -> "等待你回应，回到底部"
        BackToBottomState.Completed -> "已完成，回到底部"
        is BackToBottomState.Count -> "${state.unreadCount} 个新气泡，回到底部"
        BackToBottomState.Idle -> "回到底部"
    }

    AnimatedVisibility(
        visible = visible,
        modifier = modifier,
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
            slideInVertically(MochyMotion.fadeSpec(reducedMotion)) { it / 3 },
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
            slideOutVertically(MochyMotion.fadeSpec(reducedMotion)) { it / 3 },
    ) {
        Box(
            modifier = Modifier
                .size(width = 44.dp, height = 48.dp)
                .semantics { contentDescription = accessibilityLabel }
                .mochyClickable(
                    role = Role.Button,
                    feedback = MochyPressFeedback.SpringScale,
                    shape = RoundedCornerShape(22.dp),
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onClick()
                    },
                ),
            contentAlignment = Alignment.Center,
        ) {
            Box(
                modifier = Modifier
                    .offset(y = liftOffset)
                    .size(34.dp)
                    .graphicsLayer { rotationZ = 45f }
                    .islandGlass(
                        shape = dropletShape,
                        active = state is BackToBottomState.Waiting,
                        elevation = MochyElevation.Elev1,
                    )
                    .background(tintOverlay, dropletShape)
                    .border(width = 0.5.dp, color = tokens.edge, shape = dropletShape),
                contentAlignment = Alignment.Center,
            ) {
                Box(
                    modifier = Modifier.graphicsLayer { rotationZ = -45f },
                    contentAlignment = Alignment.Center,
                ) {
                    when (state) {
                        BackToBottomState.Waiting -> MochyHugeicon(
                            name = MochyIconName.MessageQuestion,
                            tint = tokens.accent,
                            size = 16.dp,
                        )
                        BackToBottomState.Completed -> MochyAnimatedCheckIcon(
                            tint = tokens.okInk,
                            size = 16.dp,
                            strokeWidth = 2.5.dp,
                            animate = true,
                            reducedMotion = reducedMotion,
                        )
                        is BackToBottomState.Count -> {
                            val label = if (state.unreadCount > 99) "99+" else state.unreadCount.toString()
                            MochyText(
                                text = label,
                                style = typography.metaMono,
                                color = tokens.runInk,
                                tabularNums = true,
                                maxLines = 1,
                            )
                        }
                        BackToBottomState.Idle -> MochyHugeicon(
                            name = MochyIconName.ChevronDown,
                            tint = tokens.ink2,
                            size = 16.dp,
                        )
                    }
                }
            }
        }
    }
}
