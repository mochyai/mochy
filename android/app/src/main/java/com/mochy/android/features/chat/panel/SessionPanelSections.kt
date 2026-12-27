package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary

@Composable
internal fun SessionBranchesSection(
    branches: List<BranchSummary>,
    activeBranchId: String?,
    onSwitchBranch: (String) -> Unit,
    onForkBranch: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    if (branches.isEmpty()) {
        EmptySectionPlaceholder("当前对话树暂无其他分支。")
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        branches.forEach { branch ->
            val isCurrent = branch.id == activeBranchId
            val isRunning = branch.isActivelyRunning()
            val rowShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .clip(rowShape)
                    .background(if (isCurrent) tokens.accentFill1 else tokens.fill1, rowShape)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = if (isCurrent) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                        shape = rowShape,
                        onClick = { onSwitchBranch(branch.id) },
                    )
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = MochyIconName.GitBranch,
                    tint = if (isCurrent) tokens.accentInk else tokens.ink2,
                    size = 16.dp,
                )
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochyText(
                            text = branch.title.ifBlank { "未命名分支" },
                            style = typography.captionMedium,
                            color = if (isCurrent) tokens.accentInk else tokens.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                        if (isRunning) StatusLamp(state = StatusLampState.Run)
                        if (branch.isPrimary) {
                            MochyBadge(text = "主枝", variant = MochyBadgeVariant.Neutral)
                        }
                    }
                    if (branch.lastMessage.isNotBlank()) {
                        MochyText(
                            text = branch.lastMessage,
                            style = typography.meta,
                            color = tokens.ink2,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (isCurrent) {
                    MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 14.dp)
                }
                MochyButton(
                    text = "分叉",
                    onClick = { onForkBranch(branch.id) },
                    variant = MochyButtonVariant.Ghost,
                    size = MochyButtonSize.Sm,
                )
            }
        }
    }
}

@Composable
internal fun SessionSubagentsSection(
    subagents: List<BranchSummary>,
    onOpenSubagent: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    if (subagents.isEmpty()) {
        EmptySectionPlaceholder("本会话还没有子 Agent 任务。")
        return
    }
    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        subagents.forEach { agent ->
            val running = agent.isActivelyRunning()
            val rowShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .clip(rowShape)
                    .background(tokens.fill1, rowShape)
                    .mochyClickable(
                        role = Role.Button,
                        feedback = MochyPressFeedback.RaisedNeutralFill,
                        shape = rowShape,
                        onClick = { onOpenSubagent(agent.id) },
                    )
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Box(
                    modifier = Modifier
                        .size(28.dp)
                        .clip(RoundedCornerShape(MochyRadius.Md))
                        .background(if (running) tokens.runSoft else tokens.fill2),
                    contentAlignment = Alignment.Center,
                ) {
                    AgentSymbol(
                        tint = if (running) tokens.runInk else tokens.ink2,
                        size = 16.dp,
                        state = if (running) AgentSymbolState.WORKING else AgentSymbolState.DONE,
                        dangerColor = tokens.dangerInk,
                        reducedMotion = reducedMotion,
                    )
                }
                Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    MochyText(
                        text = agent.title.ifBlank { agent.origin?.spawnedByAgentName ?: "子 Agent" },
                        style = typography.captionMedium,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    MochyText(
                        text = if (running) "运行中 · 点击查看对话" else "已结束 · 点击查看对话",
                        style = typography.meta,
                        color = if (running) tokens.runInk else tokens.ink3,
                        maxLines = 1,
                    )
                }
                MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 14.dp)
            }
        }
    }
}

@Composable
internal fun CollapsibleFinishedHeader(
    count: Int,
    expanded: Boolean,
    onToggle: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = RoundedCornerShape(MochyRadius.Md),
                onClick = onToggle,
            )
            .padding(horizontal = 8.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = if (expanded) MochyIconName.ChevronDown else MochyIconName.ChevronRight,
            tint = tokens.ink3,
            size = 14.dp,
        )
        MochyText(
            text = "已结束 $count",
            style = typography.metaMedium,
            color = tokens.ink3,
            tabularNums = true,
        )
    }
}

@Composable
internal fun EmptySectionPlaceholder(text: String) {
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(vertical = 20.dp),
        contentAlignment = Alignment.Center,
    ) {
        MochyText(
            text = text,
            style = MochyTheme.typography.caption,
            color = MochyTheme.tokens.ink3,
        )
    }
}
