package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySlider
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.MochyThinkingBulbIcon
import com.mochy.android.designsystem.symbols.ThinkingBulbMode
import com.mochy.android.designsystem.symbols.ThinkingSparks
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ThinkingLadderRules
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlin.math.roundToInt

private val DEFAULT_THINKING_LADDER: List<String> = listOf("off", "low", "medium", "high")

/**
 * Reusable thinking effort selector and ladder rung editor (`2..10` rungs, `"off"` locked at
 * index 0, reserved keyword `"auto"` blocked as a rung name, validated by [ThinkingLadderRules]).
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
fun ThinkingLadderField(
    rungs: List<String>,
    selectedTier: String,
    onSelectTier: (String) -> Unit,
    modifier: Modifier = Modifier,
    editable: Boolean = false,
    allowAuto: Boolean = false,
    onRungsChange: ((List<String>) -> Unit)? = null,
    showResetToDefault: Boolean? = null,
    onResetToDefault: (() -> Unit)? = null,
    enabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val effectiveRungs = remember(rungs) {
        if (rungs.isEmpty()) listOf("off") else rungs
    }
    var newRungInput by remember { mutableStateOf("") }
    var rungError by remember { mutableStateOf<String?>(null) }

    val sliderValue = remember(selectedTier, effectiveRungs) {
        if (selectedTier == "auto") {
            ThinkingLadderRules.normalizedPosition(
                ThinkingLadderRules.snapTierToLadder("high", effectiveRungs),
                effectiveRungs,
            )
        } else {
            ThinkingLadderRules.normalizedPosition(selectedTier, effectiveRungs)
        }
    }
    val bulbMode = when (selectedTier) {
        "auto" -> ThinkingBulbMode.AUTO
        "off" -> ThinkingBulbMode.OFF
        else -> ThinkingBulbMode.NORMAL
    }

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyThinkingBulbIcon(
                    tint = if (selectedTier == "off") tokens.ink3 else tokens.accentInk,
                    mode = bulbMode,
                    size = 16.dp,
                )
                MochyText(text = "思考档位", style = typography.bodyMedium, color = tokens.ink)
                MochyBadge(
                    text = formatTierLabel(selectedTier),
                    variant = if (selectedTier == "off") MochyBadgeVariant.Neutral else MochyBadgeVariant.Brand,
                )
            }

            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (allowAuto) {
                    MochyTextLink(
                        text = if (selectedTier == "auto") "已自动" else "自动",
                        onClick = {
                            tactile?.trigger(TactileBoundary.THINKING_DETENT)
                            onSelectTier("auto")
                        },
                        enabled = enabled,
                    )
                }
                val canResetToDefault = showResetToDefault ?: (effectiveRungs != DEFAULT_THINKING_LADDER)
                if (editable && onRungsChange != null && canResetToDefault) {
                    MochyTextLink(
                        text = "恢复默认",
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            rungError = null
                            if (onResetToDefault != null) {
                                onResetToDefault()
                            } else {
                                onRungsChange(DEFAULT_THINKING_LADDER)
                                onSelectTier(ThinkingLadderRules.snapTierToLadder(selectedTier, DEFAULT_THINKING_LADDER))
                            }
                        },
                        enabled = enabled,
                    )
                }
            }
        }

        if (effectiveRungs.size > 1) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(28.dp),
                contentAlignment = Alignment.Center,
            ) {
                if (selectedTier != "off" && enabled) {
                    ThinkingSparks(
                        active = true,
                        at = sliderValue,
                        tint = tokens.accentInk,
                        reducedMotion = MochyTheme.reducedMotion,
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(28.dp)
                            .clip(CircleShape),
                    )
                }
                MochySlider(
                    value = sliderValue,
                    onValueChange = { fraction ->
                        val maxIdx = (effectiveRungs.size - 1).coerceAtLeast(1)
                        val idx = (fraction * maxIdx).roundToInt().coerceIn(0, maxIdx)
                        onSelectTier(effectiveRungs[idx])
                    },
                    enabled = enabled,
                    valueRange = 0f..1f,
                    steps = (effectiveRungs.size - 2).coerceAtLeast(0),
                    fillColor = tokens.accentFill2,
                    onDetentSnapped = { tactile?.trigger(TactileBoundary.THINKING_DETENT) },
                )
            }
        } else {
            MochyText(
                text = "该模型无可选思考档位。",
                style = typography.caption,
                color = tokens.ink3,
            )
        }

        FlowRow(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            effectiveRungs.forEachIndexed { index, rung ->
                val isSelected = selectedTier == rung
                val chipShape = RoundedCornerShape(MochyRadius.Md)
                Row(
                    modifier = Modifier
                        .clip(chipShape)
                        .background(
                            if (isSelected) tokens.accentFill1 else tokens.fill1,
                            chipShape,
                        )
                        .mochyClickable(
                            enabled = enabled,
                            feedback = MochyPressFeedback.NeutralFill,
                            shape = chipShape,
                            onClick = {
                                tactile?.trigger(TactileBoundary.THINKING_DETENT)
                                onSelectTier(rung)
                            },
                        )
                        .padding(start = 10.dp, end = if (editable && index > 0) 4.dp else 10.dp, top = 4.dp, bottom = 4.dp),
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = rung,
                        style = typography.metaMono,
                        color = if (isSelected) tokens.accentInk else tokens.ink2,
                    )
                    if (editable && onRungsChange != null && index > 0 && effectiveRungs.size > ThinkingLadderRules.MIN_RUNGS) {
                        MochyIconButton(
                            onClick = {
                                val next = effectiveRungs.filterIndexed { i, _ -> i != index }
                                if (ThinkingLadderRules.isValidLadder(next)) {
                                    rungError = null
                                    onRungsChange(next)
                                    onSelectTier(ThinkingLadderRules.snapTierToLadder(selectedTier, next))
                                }
                            },
                            contentDescription = "删除档位 $rung",
                            size = MochyIconButtonSize.Sm,
                        ) {
                            MochyHugeicon(name = MochyIconName.X, tint = tokens.ink3, size = 12.dp)
                        }
                    }
                }
            }
        }

        if (editable && onRungsChange != null && effectiveRungs.size < ThinkingLadderRules.MAX_RUNGS) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochySurfaceInput(
                    value = newRungInput,
                    onValueChange = {
                        newRungInput = it.lowercase()
                        rungError = null
                    },
                    placeholder = "新增档位（如 xhigh）",
                    isError = rungError != null,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "添加",
                    onClick = {
                        val candidate = newRungInput.trim().lowercase()
                        val next = effectiveRungs + candidate
                        when {
                            candidate.isEmpty() -> rungError = "请输入档位标识"
                            candidate == "auto" || candidate == "off" -> rungError = "不能使用保留名 auto 或 off"
                            candidate in effectiveRungs -> rungError = "档位 $candidate 已存在"
                            !ThinkingLadderRules.isValidLadder(next) ->
                                rungError = "仅支持小写字母、数字、- 和 _（最多 24 字符）"
                            else -> {
                                rungError = null
                                newRungInput = ""
                                onRungsChange(next)
                                tactile?.trigger(TactileBoundary.THINKING_DETENT)
                            }
                        }
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    enabled = enabled && newRungInput.isNotBlank(),
                )
            }
            if (!rungError.isNullOrBlank()) {
                MochyText(text = rungError.orEmpty(), style = typography.caption, color = tokens.dangerInk)
            }
        }
    }
}

private fun formatTierLabel(tier: String): String = when (tier) {
    "auto" -> "自动"
    "off" -> "关闭"
    else -> tier
}
