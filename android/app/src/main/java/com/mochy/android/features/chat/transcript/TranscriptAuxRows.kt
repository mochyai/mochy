package com.mochy.android.features.chat.transcript

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.expandVertically
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.shrinkVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.CompactSymbol
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Centered timestamp separator shown across calendar-day changes or gaps strictly `> 300s`,
 * hidden globally when `DisplayPreferences.hideTimestamp` is enabled.
 */
@Composable
fun MessageTimeSeparator(
    timestampMs: Long,
    nowMs: Long,
    hideTimestamp: Boolean,
    modifier: Modifier = Modifier,
) {
    if (hideTimestamp || timestampMs <= 0L) return
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val formatted = ConversationLabelRules.formatMessageSeparatorTimestamp(
        itemEpochMs = timestampMs,
        nowEpochMs = nowMs,
    )
    Box(
        modifier = modifier
            .fillMaxWidth()
            .padding(vertical = 8.dp),
        contentAlignment = Alignment.Center,
    ) {
        MochyText(
            text = formatted,
            style = typography.metaMono,
            color = tokens.ink3,
            tabularNums = true,
            maxLines = 1,
        )
    }
}

/**
 * Context-compaction divider row featuring gradient hairlines, `2600ms` [CompactSymbol],
 * and a collapsible summary well.
 */
@Composable
fun CompactionDividerRow(
    compaction: MessagePart.CompactionSummary,
    modifier: Modifier = Modifier,
    stableKey: String? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val hasSummary = !compaction.isWorking && compaction.summary.isNotBlank()
    val stateKey = stableKey?.takeIf { it.isNotBlank() } ?: "compaction"
    var expanded by rememberSaveable(stateKey) { mutableStateOf(false) }
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 90f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "compaction_chevron",
    )

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(vertical = 8.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(1.dp)
                    .background(Brush.horizontalGradient(listOf(tokens.line.copy(alpha = 0f), tokens.line))),
            )

            Row(
                modifier = Modifier
                    .clip(CircleShape)
                    .let { mod ->
                        if (hasSummary) {
                            mod
                                .background(if (expanded) tokens.fill2 else tokens.fill1, CircleShape)
                                .mochyClickable(
                                    feedback = MochyPressFeedback.NeutralFill,
                                    shape = CircleShape,
                                    onClick = {
                                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                        expanded = !expanded
                                    },
                                )
                                .padding(start = 10.dp, end = 8.dp, top = 3.dp, bottom = 3.dp)
                        } else {
                            mod.padding(horizontal = 4.dp, vertical = 2.dp)
                        }
                    },
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                CompactSymbol(
                    tint = if (expanded) tokens.ink2 else tokens.ink3,
                    size = 13.dp,
                    working = compaction.isWorking,
                    reducedMotion = reducedMotion,
                )
                MochyText(
                    text = if (compaction.isWorking) "正在压缩中" else "上下文已压缩",
                    style = typography.caption,
                    color = if (expanded) tokens.ink2 else tokens.ink3,
                    maxLines = 1,
                )
                if (hasSummary) {
                    MochyHugeicon(
                        name = MochyIconName.ChevronRight,
                        tint = if (expanded) tokens.ink2 else tokens.ink3,
                        size = 12.dp,
                        modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
                    )
                }
            }

            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(1.dp)
                    .background(Brush.horizontalGradient(listOf(tokens.line, tokens.line.copy(alpha = 0f)))),
            )
        }

        AnimatedVisibility(
            visible = hasSummary && expanded,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            SelectionContainer(
                modifier = Modifier
                    .padding(top = 8.dp)
                    .widthIn(max = 672.dp)
                    .fillMaxWidth()
                    .heightIn(max = 320.dp)
                    .clip(RoundedCornerShape(MochyRadius.Lg))
                    .background(tokens.fill1)
                    .verticalScroll(rememberScrollState())
                    .padding(12.dp),
            ) {
                MochyText(
                    text = compaction.summary,
                    style = typography.codeSmall,
                    color = tokens.ink2,
                )
            }
        }
    }
}

/**
 * Default-collapsed fold wrapper for superseded (`round_discard`) partial outputs preserved
 * across retries.
 */
@Composable
fun RoundDiscardFoldRow(
    supersededMessages: List<ChatMessage>,
    modifier: Modifier = Modifier,
    content: @Composable (ChatMessage) -> Unit,
) {
    if (supersededMessages.isEmpty()) return
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val key = supersededMessages.first().id
    var expanded by rememberSaveable(key) { mutableStateOf(false) }

    Column(modifier = modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Sm),
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        expanded = !expanded
                    },
                )
                .padding(horizontal = 4.dp, vertical = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(
                name = if (expanded) MochyIconName.ChevronUp else MochyIconName.ChevronDown,
                tint = tokens.ink3,
                size = 12.dp,
            )
            MochyText(
                text = if (expanded) "收起" else "已中断的输出",
                style = typography.caption,
                color = tokens.ink3,
            )
        }

        AnimatedVisibility(
            visible = expanded,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Column(
                modifier = Modifier.fillMaxWidth(),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                supersededMessages.forEach { msg -> content(msg) }
            }
        }
    }
}

/**
 * Centered pill for hidden injected system notices (`background_task`, monitor triggers, reminders)
 * with a collapsible raw-content inspection well.
 */
@Composable
fun SystemNoticePill(
    notice: MessagePart.SystemNotice,
    modifier: Modifier = Modifier,
    stableKey: String? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val stateKey = stableKey?.takeIf { it.isNotBlank() } ?: "notice"
    var expanded by rememberSaveable(stateKey) { mutableStateOf(false) }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(vertical = 4.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Row(
            modifier = Modifier
                .clip(CircleShape)
                .background(if (expanded) tokens.fill2 else tokens.fill1, CircleShape)
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = CircleShape,
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        expanded = !expanded
                    },
                )
                .padding(start = 10.dp, end = 8.dp, top = 3.dp, bottom = 3.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(
                text = notice.label.ifBlank { "系统提示" },
                style = typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            MochyHugeicon(
                name = MochyIconName.Code2,
                tint = if (expanded) tokens.ink2 else tokens.ink3,
                size = 11.dp,
            )
        }

        AnimatedVisibility(
            visible = expanded && notice.rawContent.isNotBlank(),
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            SelectionContainer(
                modifier = Modifier
                    .padding(top = 8.dp)
                    .widthIn(max = 640.dp)
                    .fillMaxWidth()
                    .heightIn(max = 320.dp)
                    .clip(RoundedCornerShape(MochyRadius.Lg))
                    .background(tokens.fill1)
                    .verticalScroll(rememberScrollState())
                    .padding(12.dp),
            ) {
                MochyText(
                    text = notice.rawContent,
                    style = typography.codeSmall,
                    color = tokens.ink2,
                )
            }
        }
    }
}
