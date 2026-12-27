package com.mochy.android.features.chat.tools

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
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.ToolStatusTick
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.BackgroundLayersIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.chat.ToolCategory
import com.mochy.android.domain.chat.ToolDescriptor
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlinx.coroutines.delay

private const val AUTO_COLLAPSE_SETTLE_MS: Long = 260L

/**
 * Renders any [MessagePart.ToolUse] across all 28 canonical tool categories and 38+ aliases using
 * [MochyToolNameCatalog.describe], pairing a transparent header row, [ToolStatusTick] /
 * [BackgroundLayersIcon], elapsed `metaMono` timing, and compact-vs-expanded detail views.
 */
@Composable
fun FriendlyToolCard(
    part: MessagePart.ToolUse,
    modifier: Modifier = Modifier,
    output: MessagePart.ToolOutput? = null,
    elapsedMs: Long? = null,
    toolCallCompact: Boolean = true,
    autoExpandStreamingTools: Boolean = true,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit = {},
    onOpenFilePreview: (String) -> Unit = {},
    onStopBackgroundTask: ((String) -> Unit)? = null,
    onCopyCode: ((String) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val descriptor = remember(part.toolName, part.argumentsJson) {
        MochyToolNameCatalog.describe(part.toolName, part.argumentsJson)
    }
    val resolvedError = remember(part.errorMessage, output?.content, output?.isError) {
        extractToolOutputError(part.errorMessage, output?.content, output?.isError == true)
    }
    val hasDetails = remember(descriptor, part.argumentsJson, output) {
        !descriptor.isSingleLineHeaderOnly && (
            part.argumentsJson.isNotBlank() ||
                !output?.content.isNullOrBlank() ||
                !output?.offloadedPath.isNullOrBlank()
            )
    }
    val isLiveStreaming = part.status == ToolCallStatus.RUNNING || part.status == ToolCallStatus.WAITING_APPROVAL
    val initialExpanded = (!toolCallCompact && hasDetails) ||
        (isLiveStreaming && autoExpandStreamingTools && hasDetails) ||
        descriptor.category == ToolCategory.ASK_USER

    var userToggled by rememberSaveable(part.toolCallId) { mutableStateOf(false) }
    var expanded by rememberSaveable(part.toolCallId) { mutableStateOf(initialExpanded) }
    var wasLive by remember(part.toolCallId) { mutableStateOf(isLiveStreaming) }

    LaunchedEffect(isLiveStreaming, autoExpandStreamingTools, toolCallCompact, hasDetails) {
        if (userToggled) return@LaunchedEffect
        if (isLiveStreaming && autoExpandStreamingTools && hasDetails) {
            wasLive = true
            expanded = true
        } else if (wasLive && !isLiveStreaming && toolCallCompact && descriptor.category != ToolCategory.ASK_USER) {
            delay(AUTO_COLLAPSE_SETTLE_MS)
            if (!userToggled) expanded = false
            wasLive = false
        }
    }

    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 90f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "friendly_tool_chevron",
    )
    val canExpand = hasDetails || resolvedError != null

    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(tokens.surfaceTool),
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 24.dp)
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Md),
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        if (canExpand) {
                            userToggled = true
                            expanded = !expanded
                        } else {
                            onOpenToolSource(part)
                        }
                    },
                )
                .padding(horizontal = 4.dp, vertical = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ToolHeaderLeading(part = part, descriptor = descriptor, modifier = Modifier.weight(1f))
            ToolHeaderTrailing(
                part = part,
                output = output,
                elapsedMs = elapsedMs,
                expanded = expanded,
                canExpand = canExpand,
                chevronRotation = chevronRotation,
                onOpenToolSource = { onOpenToolSource(part) },
                onStopBackgroundTask = onStopBackgroundTask,
            )
        }

        if (resolvedError != null) {
            ToolCallFailureBar(errorMessage = resolvedError, expanded = expanded)
        }

        AnimatedVisibility(
            visible = expanded && hasDetails,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            FriendlyToolDetailsBody(
                part = part,
                descriptor = descriptor,
                output = output,
                onOpenFilePreview = onOpenFilePreview,
                onOpenToolSource = onOpenToolSource,
                onCopyCode = onCopyCode,
            )
        }
    }
}

@Composable
private fun ToolHeaderLeading(
    part: MessagePart.ToolUse,
    descriptor: ToolDescriptor,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isRunning = part.status == ToolCallStatus.RUNNING

    Row(
        modifier = modifier,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (part.backgroundTaskId != null) {
            val bgTint = when (part.status) {
                ToolCallStatus.RUNNING -> tokens.lampRun
                ToolCallStatus.FAILED -> tokens.lampErr
                ToolCallStatus.SUCCEEDED -> tokens.ok
                ToolCallStatus.WAITING_APPROVAL -> tokens.accent
                ToolCallStatus.INTERRUPTED -> tokens.ink3.copy(alpha = 0.60f)
            }
            BackgroundLayersIcon(
                tint = bgTint,
                size = 13.dp,
                animated = isRunning,
                reducedMotion = MochyTheme.reducedMotion,
            )
        } else {
            ToolStatusTick(state = toToolTickState(part.status))
        }

        ToolCategoryIcon(
            iconKey = descriptor.iconKey,
            tint = tokens.accent,
            size = 12.dp,
            isRunning = isRunning,
        )

        MochyText(
            text = descriptor.verbLabel,
            style = typography.captionMedium,
            color = tokens.ink,
            maxLines = 1,
        )

        if (descriptor.targetLabel.isNotBlank()) {
            MochyText(
                text = descriptor.targetLabel,
                style = typography.caption,
                color = tokens.inkSoft,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f, fill = false),
            )
        }

        val scopeBadge = descriptor.scopeBadge
        if (!scopeBadge.isNullOrBlank()) {
            MochyChip(text = scopeBadge)
        }
    }
}

@Composable
private fun ToolHeaderTrailing(
    part: MessagePart.ToolUse,
    output: MessagePart.ToolOutput?,
    elapsedMs: Long?,
    expanded: Boolean,
    canExpand: Boolean,
    chevronRotation: Float,
    onOpenToolSource: () -> Unit,
    onStopBackgroundTask: ((String) -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Row(
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when {
            part.progressPercent != null && part.status == ToolCallStatus.RUNNING -> {
                MochyText("${part.progressPercent}%", style = typography.metaMono, color = tokens.ink3, tabularNums = true)
            }
            part.progressRound != null && part.status == ToolCallStatus.RUNNING -> {
                MochyText("第 ${part.progressRound + 1} 步", style = typography.metaMono, color = tokens.ink3, tabularNums = true)
            }
            part.status == ToolCallStatus.INTERRUPTED -> {
                MochyText(
                    text = if (part.argsComplete) "已中止" else "未执行 · 参数未完成",
                    style = typography.metaMono,
                    color = tokens.ink3,
                )
            }
        }

        if (!expanded && output?.offloadedPath != null) {
            MochyBadge(
                text = if (output.offloadFailed) "转存失败" else "已转存",
                variant = if (output.offloadFailed) MochyBadgeVariant.Warn else MochyBadgeVariant.Neutral,
            )
        }

        if (elapsedMs != null && elapsedMs >= 0L) {
            MochyText(formatToolElapsedMs(elapsedMs), style = typography.metaMono, color = tokens.ink3, tabularNums = true)
        }

        val bgId = part.backgroundTaskId
        if (bgId != null && part.status == ToolCallStatus.RUNNING && onStopBackgroundTask != null) {
            MochyTextLink(text = "停止", onClick = { onStopBackgroundTask(bgId) })
        }

        Box(
            modifier = Modifier
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Sm),
                    onClick = onOpenToolSource,
                )
                .padding(4.dp),
            contentAlignment = Alignment.Center,
        ) {
            MochyHugeicon(
                name = MochyIconName.Code2,
                tint = tokens.ink3,
                size = 12.dp,
                contentDescription = "查看工具源码",
            )
        }

        if (canExpand) {
            MochyHugeicon(
                name = MochyIconName.ChevronRight,
                tint = tokens.ink3,
                size = 12.dp,
                modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
            )
        }
    }
}
