package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.MochyThinkingBulbIcon
import com.mochy.android.designsystem.symbols.ThinkingBulbMode
import com.mochy.android.designsystem.symbols.ThinkingSparks
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.markdown.MochyMarkdownText
import kotlin.math.roundToLong
import kotlinx.coroutines.delay

private const val REASONING_AUTO_FOLD_BEAT_MS: Long = 300L

/**
 * Frameless left-vertical-rule reasoning block with collapsible header (`reasoningShowHeader`),
 * [ThinkingSparks] shimmer while live, `metaMono` elapsed seconds, `300ms` auto-fold after
 * reasoning settles, and [MochyMarkdownText] body.
 */
@Composable
fun ThinkingBlock(
    thinking: MessagePart.Thinking,
    modifier: Modifier = Modifier,
    stableKey: String? = null,
    reasoningShowHeader: Boolean = false,
    autoCollapse: Boolean = true,
    onLinkClick: (String) -> Unit = {},
    onCopyCode: ((String) -> Unit)? = null,
) {
    if (thinking.text.isBlank() && !thinking.isLive) return

    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val stateKey = remember(stableKey, thinking.id) {
        when {
            !stableKey.isNullOrBlank() -> stableKey
            thinking.id.isNotBlank() -> thinking.id
            else -> "thinking"
        }
    }
    var userToggled by rememberSaveable(stateKey) { mutableStateOf(false) }
    var expanded by rememberSaveable(stateKey) {
        mutableStateOf(thinking.isLive || !autoCollapse)
    }
    var wasLive by remember(stateKey) { mutableStateOf(thinking.isLive) }
    var liveElapsedMs by remember(stateKey) { mutableLongStateOf(thinking.durationMs ?: 0L) }

    LaunchedEffect(thinking.isLive) {
        if (thinking.isLive) {
            wasLive = true
            if (!userToggled) expanded = true
            val startedAt = System.currentTimeMillis() - liveElapsedMs
            while (true) {
                liveElapsedMs = (System.currentTimeMillis() - startedAt).coerceAtLeast(0L)
                delay(1000L)
            }
        } else if (wasLive) {
            if (!userToggled && autoCollapse) {
                delay(REASONING_AUTO_FOLD_BEAT_MS)
                if (!userToggled) expanded = false
            }
            wasLive = false
        }
    }

    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 90f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "thinking_chevron",
    )

    val bulbPulseAlpha = if (thinking.isLive && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "thinking_bulb_pulse")
        val alpha by infinite.animateFloat(
            initialValue = 0.45f,
            targetValue = 1.0f,
            animationSpec = infiniteRepeatable(
                animation = tween(durationMillis = 900, easing = FastOutSlowInEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "thinking_bulb_alpha",
        )
        alpha
    } else {
        1f
    }

    val showHeader = reasoningShowHeader || !expanded
    val resolvedDurationMs = thinking.durationMs ?: liveElapsedMs.takeIf { it > 0L }
    val headerLabel = formatThinkingHeaderLabel(
        isLive = thinking.isLive,
        durationMs = resolvedDurationMs,
    )

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(start = 4.dp, bottom = 4.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (showHeader) {
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(MochyRadius.Md))
                    .mochyClickable(
                        feedback = MochyPressFeedback.NeutralFill,
                        shape = RoundedCornerShape(MochyRadius.Md),
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            userToggled = true
                            expanded = !expanded
                        },
                    ),
            ) {
                if (thinking.isLive && !reducedMotion) {
                    ThinkingSparks(
                        active = true,
                        at = 0.72f,
                        tint = tokens.semantic.thinkingInk.copy(alpha = 0.55f),
                        reducedMotion = false,
                        modifier = Modifier
                            .matchParentSize()
                            .clip(RoundedCornerShape(MochyRadius.Md)),
                    )
                }

                Row(
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 3.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyThinkingBulbIcon(
                        tint = if (thinking.isLive) tokens.semantic.thinkingInk else tokens.ink3,
                        mode = ThinkingBulbMode.NORMAL,
                        size = 15.dp,
                        modifier = Modifier.graphicsLayer { alpha = bulbPulseAlpha },
                    )
                    MochyText(
                        text = headerLabel,
                        style = typography.caption,
                        color = tokens.ink3,
                        maxLines = 1,
                    )
                    if (!thinking.isLive && resolvedDurationMs != null && resolvedDurationMs > 0L) {
                        val sec = ((resolvedDurationMs / 1000.0).roundToLong()).coerceAtLeast(1L)
                        MochyText(
                            text = "${sec}s",
                            style = typography.metaMono,
                            color = tokens.ink3,
                            tabularNums = true,
                        )
                    }
                    MochyHugeicon(
                        name = MochyIconName.ChevronRight,
                        tint = tokens.ink3,
                        size = 12.dp,
                        modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
                    )
                }
            }
        }

        AnimatedVisibility(
            visible = expanded && thinking.text.isNotBlank(),
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(modifier = Modifier.fillMaxWidth()) {
                val barColor = tokens.lineStrong.copy(alpha = 0.60f)
                MochyMarkdownText(
                    markdown = thinking.text,
                    textColor = tokens.ink3,
                    showCodeLineNumbers = false,
                    onLinkClick = onLinkClick,
                    onCopyCode = onCopyCode,
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(start = 2.dp)
                        .drawBehind {
                            drawRoundRect(
                                color = barColor,
                                topLeft = Offset.Zero,
                                size = Size(2.dp.toPx(), size.height),
                                cornerRadius = CornerRadius(1.dp.toPx(), 1.dp.toPx()),
                            )
                        }
                        .padding(start = 14.dp, top = 2.dp, bottom = 2.dp),
                )

                if (!reasoningShowHeader && !thinking.isLive) {
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomEnd)
                            .defaultMinSize(minWidth = 36.dp, minHeight = 36.dp)
                            .mochyClickable(
                                feedback = MochyPressFeedback.NeutralFill,
                                shape = RoundedCornerShape(MochyRadius.Md),
                                onClick = {
                                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                    userToggled = true
                                    expanded = false
                                },
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        MochyHugeicon(
                            name = MochyIconName.ChevronUp,
                            tint = tokens.ink3,
                            size = 14.dp,
                            contentDescription = "收起思考过程",
                        )
                    }
                }
            }
        }
    }
}

private fun formatThinkingHeaderLabel(
    isLive: Boolean,
    durationMs: Long?,
): String {
    if (isLive) return "思考中"
    if (durationMs == null || durationMs <= 0L) return "思考过程"
    val totalSeconds = ((durationMs / 1000.0).roundToLong()).coerceAtLeast(1L)
    return if (totalSeconds < 60L) {
        "思考 $totalSeconds 秒"
    } else {
        "思考 ${totalSeconds / 60L} 分 ${totalSeconds % 60L} 秒"
    }
}
