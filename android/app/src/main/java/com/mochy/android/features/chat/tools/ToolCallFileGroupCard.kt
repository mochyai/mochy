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
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.ToolStatusTick
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.FileToolKind
import com.mochy.android.domain.chat.FileToolMemberSummary
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.chat.ToolFileGroupCoalescer
import com.mochy.android.domain.chat.TranscriptToolSlot
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.markdown.MochyCodeBlockWell
import com.mochy.android.shared.markdown.UnifiedDiffView

/**
 * Coalesces consecutive same-kind file tools via [ToolFileGroupCoalescer.coalesceToolParts] and
 * renders either [ToolCallFileGroupCard] or [FriendlyToolCard] for each slot.
 */
@Composable
fun TranscriptToolSlotsColumn(
    toolUses: List<MessagePart.ToolUse>,
    modifier: Modifier = Modifier,
    outputsByCallId: Map<String, MessagePart.ToolOutput> = emptyMap(),
    toolCallCompact: Boolean = true,
    autoExpandStreamingTools: Boolean = true,
    mergeConsecutiveFileTools: Boolean = true,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit = {},
    onOpenFilePreview: (String) -> Unit = {},
    onStopBackgroundTask: ((String) -> Unit)? = null,
    onCopyCode: ((String) -> Unit)? = null,
) {
    val toolById = remember(toolUses) { toolUses.associateBy { it.toolCallId } }
    val slots = remember(toolUses, mergeConsecutiveFileTools) {
        if (mergeConsecutiveFileTools) {
            ToolFileGroupCoalescer.coalesceToolParts(toolUses)
        } else {
            toolUses.map { tool ->
                TranscriptToolSlot.SingleTool(
                    toolUse = tool,
                    descriptor = MochyToolNameCatalog.describe(tool.toolName, tool.argumentsJson),
                )
            }
        }
    }

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        slots.forEach { slot ->
            when (slot) {
                is TranscriptToolSlot.SingleTool -> FriendlyToolCard(
                    part = slot.toolUse,
                    output = outputsByCallId[slot.toolUse.toolCallId],
                    toolCallCompact = toolCallCompact,
                    autoExpandStreamingTools = autoExpandStreamingTools,
                    onOpenToolSource = onOpenToolSource,
                    onOpenFilePreview = onOpenFilePreview,
                    onStopBackgroundTask = onStopBackgroundTask,
                    onCopyCode = onCopyCode,
                )
                is TranscriptToolSlot.CoalescedFileGroup -> ToolCallFileGroupCard(
                    group = slot,
                    toolUsesById = toolById,
                    outputsByCallId = outputsByCallId,
                    toolCallCompact = toolCallCompact,
                    autoExpandStreamingTools = autoExpandStreamingTools,
                    onOpenToolSource = onOpenToolSource,
                    onOpenFilePreview = onOpenFilePreview,
                    onCopyCode = onCopyCode,
                )
            }
        }
    }
}

/**
 * Coalesced consecutive file-tool card consuming [TranscriptToolSlot.CoalescedFileGroup]:
 * displays grouped files with `300ms` [ToolCallFlipCount] `±N` metrics, expandable
 * [UnifiedDiffView] for edits, and bottom-pinned collapsible [MochyCodeBlockWell] for writes.
 */
@Composable
fun ToolCallFileGroupCard(
    group: TranscriptToolSlot.CoalescedFileGroup,
    modifier: Modifier = Modifier,
    toolUsesById: Map<String, MessagePart.ToolUse> = emptyMap(),
    outputsByCallId: Map<String, MessagePart.ToolOutput> = emptyMap(),
    toolCallCompact: Boolean = true,
    autoExpandStreamingTools: Boolean = true,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit = {},
    onOpenFilePreview: (String) -> Unit = {},
    onCopyCode: ((String) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val groupKey = remember(group.members) { group.members.joinToString("|") { it.toolCallId } }
    val initialExpanded = !toolCallCompact ||
        (group.groupStatus == ToolCallStatus.RUNNING && autoExpandStreamingTools)
    var groupExpanded by rememberSaveable(groupKey) { mutableStateOf(initialExpanded) }
    val chevronRotation by animateFloatAsState(
        targetValue = if (groupExpanded) 90f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "file_group_chevron",
    )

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
                        groupExpanded = !groupExpanded
                    },
                )
                .padding(horizontal = 4.dp, vertical = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ToolStatusTick(state = toToolTickState(group.groupStatus))
            ToolCategoryIcon(
                iconKey = group.iconKey,
                tint = tokens.accent,
                size = 12.dp,
                isRunning = group.groupStatus == ToolCallStatus.RUNNING,
            )
            MochyText(text = group.groupTitle, style = typography.captionMedium, color = tokens.ink, maxLines = 1)
            MochyChip(text = "${group.members.size} 个文件")
            Box(modifier = Modifier.weight(1f))
            if (group.totalAddedLines > 0) {
                ToolCallFlipCount(count = group.totalAddedLines, prefix = "+", color = tokens.okInk)
            }
            if (group.totalRemovedLines > 0) {
                ToolCallFlipCount(count = group.totalRemovedLines, prefix = "−", color = tokens.dangerInk)
            }
            MochyHugeicon(
                name = MochyIconName.ChevronRight,
                tint = tokens.ink3,
                size = 12.dp,
                modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
            )
        }

        AnimatedVisibility(
            visible = groupExpanded,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 4.dp, bottom = 4.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                group.members.forEach { member ->
                    FileGroupMemberRow(
                        member = member,
                        toolUse = toolUsesById[member.toolCallId],
                        output = outputsByCallId[member.toolCallId],
                        onOpenToolSource = onOpenToolSource,
                        onOpenFilePreview = onOpenFilePreview,
                        onCopyCode = onCopyCode,
                    )
                }
            }
        }
    }
}

@Composable
private fun FileGroupMemberRow(
    member: FileToolMemberSummary,
    toolUse: MessagePart.ToolUse?,
    output: MessagePart.ToolOutput?,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit,
    onOpenFilePreview: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    var memberExpanded by rememberSaveable(member.toolCallId) { mutableStateOf(false) }

    val errorText = remember(toolUse?.errorMessage, output?.content, output?.isError) {
        extractToolOutputError(toolUse?.errorMessage, output?.content, output?.isError == true)
    }

    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 24.dp)
                .mochyClickable(
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Md),
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        memberExpanded = !memberExpanded
                    },
                )
                .padding(horizontal = 6.dp, vertical = 2.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = MochyIconName.FileText, tint = tokens.ink3, size = 12.dp)
            MochyText(
                text = member.displayPath.ifBlank { member.filePath },
                style = typography.codeSmall,
                color = tokens.inkSoft,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            when (member.kind) {
                FileToolKind.READ -> {
                    member.readOffset?.let { MochyChip(text = "offset:$it") }
                    member.readLimit?.let { MochyChip(text = "limit:$it") }
                }
                FileToolKind.WRITE -> {
                    if (member.addedLines > 0) ToolCallFlipCount(member.addedLines, "+", tokens.okInk)
                }
                FileToolKind.EDIT -> {
                    if (member.addedLines > 0) ToolCallFlipCount(member.addedLines, "+", tokens.okInk)
                    if (member.removedLines > 0) ToolCallFlipCount(member.removedLines, "−", tokens.dangerInk)
                }
            }
        }

        if (errorText != null) {
            ToolCallFailureBar(errorMessage = errorText, expanded = memberExpanded)
        }

        AnimatedVisibility(
            visible = memberExpanded,
            enter = expandVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = shrinkVertically(MochyMotion.layoutSpec(reducedMotion)) + fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 4.dp, bottom = 4.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                when (member.kind) {
                    FileToolKind.EDIT -> {
                        val diffText = remember(member.hunks, toolUse?.argumentsJson) {
                            val rawPatch = toolUse?.argumentsJson?.let { extractToolArg(it, "diff", "patch") }.orEmpty()
                            rawPatch.ifBlank { buildUnifiedDiffFromHunks(member.displayPath, member.hunks) }
                        }
                        if (diffText.isNotBlank()) UnifiedDiffView(diffText = diffText)
                    }
                    FileToolKind.WRITE -> {
                        val content = remember(toolUse?.argumentsJson) {
                            toolUse?.argumentsJson?.let { extractToolArg(it, "content", "Content") }.orEmpty()
                        }
                        if (content.isNotBlank()) {
                            WriteBottomPinnedCodeWell(content, inferCodeLanguageFromPath(member.filePath), onCopyCode)
                        }
                    }
                    FileToolKind.READ -> {
                        val content = output?.content?.trim().orEmpty()
                        if (content.isNotBlank()) {
                            MochyCodeBlockWell(
                                code = content,
                                language = inferCodeLanguageFromPath(member.filePath),
                                showLineNumbers = true,
                                onCopy = onCopyCode,
                            )
                        }
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(12.dp, Alignment.End),
                ) {
                    if (member.filePath.isNotBlank()) {
                        MochyTextLink(text = "在预览中打开", onClick = { onOpenFilePreview(member.filePath) })
                    }
                    if (toolUse != null) {
                        MochyTextLink(text = "工具原文", onClick = { onOpenToolSource(toolUse) })
                    }
                }
            }
        }
    }
}
