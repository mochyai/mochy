package com.mochy.android.features.chat.composer

import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.symbols.MochyThinkingBulbIcon
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ThinkingLadderRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private val DEFAULT_THINKING_LADDER = listOf("off", "low", "medium", "high", "max")

/**
 * Layer-3 `MochySheetScaffold` thinking effort ladder selector (`off` / `low` / `medium` / `high` /
 * `max` / `auto` derived from [ThinkingLadderRules]) firing `TactileBoundary.THINKING_DETENT` on
 * every step change.
 */
@Composable
fun ThinkingControlPopup(
    visible: Boolean,
    selectedTier: String,
    thinkingLadder: List<String>,
    modelName: String,
    onSelectTier: (String) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val ladder = remember(thinkingLadder) {
        if (ThinkingLadderRules.isValidLadder(thinkingLadder) || thinkingLadder.size >= ThinkingLadderRules.MIN_RUNGS) {
            thinkingLadder
        } else {
            DEFAULT_THINKING_LADDER
        }
    }
    val resolvedTier = remember(selectedTier, ladder) {
        ThinkingLadderRules.snapTierToLadder(selectedTier, ladder)
    }
    val isAuto = resolvedTier == "auto"
    val isOff = resolvedTier == "off"
    var lastManualTier by remember(ladder) {
        mutableStateOf(
            if (isAuto) ThinkingLadderRules.snapTierToLadder("high", ladder) else resolvedTier,
        )
    }
    if (!isAuto && resolvedTier != lastManualTier) {
        lastManualTier = resolvedTier
    }

    val displayRung = if (isAuto) lastManualTier else resolvedTier
    val activeIndex = ladder.indexOf(displayRung).coerceIn(0, ladder.lastIndex)
    val isMaxTier = !isAuto && !isOff && activeIndex == ladder.lastIndex && ladder.size > 2
    val normalizedPos = ThinkingLadderRules.normalizedPosition(displayRung, ladder)
    val animatedPos by animateFloatAsState(
        targetValue = normalizedPos,
        animationSpec = MochyMotion.popSpec(reducedMotion),
        label = "thinking_rung_pos",
    )

    val selectWithDetent: (String) -> Unit = { nextTier ->
        if (nextTier != resolvedTier) {
            tactile?.trigger(TactileBoundary.THINKING_DETENT)
            onSelectTier(nextTier)
        }
    }
    val currentSelect by rememberUpdatedState(selectWithDetent)
    val currentLadder by rememberUpdatedState(ladder)

    val accentTint by animateColorAsState(
        targetValue = when {
            isOff -> tokens.ink3
            isMaxTier -> tokens.semantic.thinkingUltraInk
            else -> tokens.semantic.thinkingInk
        },
        animationSpec = MochyMotion.fadeSpec(reducedMotion),
        label = "thinking_accent_tint",
    )

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "思考深度",
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AutoThinkingPill(
                    isAuto = isAuto,
                    onClick = { selectWithDetent(if (isAuto) lastManualTier else "auto") },
                )

                Column(horizontalAlignment = Alignment.CenterHorizontally) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochyThinkingBulbIcon(
                            tint = accentTint,
                            mode = thinkingBulbModeFor(resolvedTier),
                            size = 16.dp,
                        )
                        MochyText(
                            text = thinkingTierDisplayLabel(resolvedTier),
                            style = MochyTheme.typography.bodyMedium,
                            color = accentTint,
                        )
                    }
                    val helperText = when {
                        isAuto -> "由 ${modelName.ifBlank { "模型" }} 自动决定"
                        isMaxTier -> "最高档位 · 额度消耗更快"
                        isOff -> "直接回复，不启用深度推理"
                        else -> "档位：$resolvedTier"
                    }
                    MochyText(text = helperText, style = MochyTheme.typography.meta, color = tokens.ink3)
                }

                MochyButton(
                    text = "默认",
                    onClick = { selectWithDetent(ThinkingLadderRules.snapTierToLadder("high", ladder)) },
                    variant = MochyButtonVariant.Ghost,
                    size = MochyButtonSize.Sm,
                )
            }

            ThinkingLadderTrack(
                ladder = ladder,
                animatedPos = animatedPos,
                isAuto = isAuto,
                isOff = isOff,
                isMaxTier = isMaxTier,
                onSelectIndex = { idx ->
                    currentSelect(currentLadder[idx.coerceIn(0, currentLadder.lastIndex)])
                },
            )

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                ladder.forEach { rung ->
                    val isSelected = !isAuto && rung == resolvedTier
                    val shape = RoundedCornerShape(MochyRadius.Md)
                    val bg = if (isSelected) tokens.selectedSurface else tokens.fill1
                    val fg = when {
                        isSelected && rung == ladder.last() && ladder.size > 2 -> tokens.semantic.thinkingUltraInk
                        isSelected && rung != "off" -> tokens.semantic.thinkingInk
                        isSelected -> tokens.ink
                        else -> tokens.ink2
                    }

                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .defaultMinSize(minHeight = 34.dp)
                            .clip(shape)
                            .background(bg, shape)
                            .mochyClickable(
                                role = Role.RadioButton,
                                feedback = MochyPressFeedback.RaisedNeutralFill,
                                shape = shape,
                                onClick = { selectWithDetent(rung) },
                            ),
                        contentAlignment = Alignment.Center,
                    ) {
                        MochyText(
                            text = thinkingTierShortLabel(rung),
                            style = MochyTheme.typography.metaMedium,
                            color = fg,
                            maxLines = 1,
                        )
                    }
                }
            }
        }
    }
}
