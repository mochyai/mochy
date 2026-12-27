package com.mochy.android.features.sidebar

import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.AvatarEntry
import com.mochy.android.designsystem.brands.AvatarSize
import com.mochy.android.designsystem.brands.MochyRunningSpinnerArc
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.EphemeralDraftCandidate
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

internal val StandardRowHeight = 56.dp
internal val CompactRowHeight = 44.dp
internal val NestedRowHeight = 32.dp

/**
 * Independent clickable `"N枝"` branch folding capsule with `180°` rotating chevron.
 */
@Composable
fun LineToggleChip(
    badge: String,
    expanded: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val chevronRotation by animateFloatAsState(
        targetValue = if (expanded) 180f else 0f,
        animationSpec = MochyMotion.layoutSpec(reducedMotion),
        label = "line_toggle_chevron",
    )

    Box(
        modifier = modifier
            .defaultMinSize(minWidth = 32.dp, minHeight = 24.dp)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.None,
                shape = CircleShape,
                onClickLabel = if (expanded) "收起分支" else "展开 $badge",
                onClick = {
                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                    onToggle()
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .height(16.dp)
                .clip(CircleShape)
                .background(if (expanded) tokens.fill1 else Color.Transparent, CircleShape)
                .border(width = 1.dp, color = tokens.line, shape = CircleShape)
                .padding(start = 6.dp, end = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(2.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = badge, style = typography.labelSm, color = tokens.ink2, tabularNums = true, maxLines = 1)
            MochyHugeicon(
                name = MochyIconName.ChevronDown,
                tint = tokens.ink3,
                size = 10.dp,
                modifier = Modifier.graphicsLayer { rotationZ = chevronRotation },
            )
        }
    }
}

/**
 * Ephemeral text-gated draft row rendered when the new-conversation composer contains non-blank
 * text (`ConversationLabelRules.shouldListDraftInSidebar`). Swipe and context menu are disabled.
 */
@Composable
fun EphemeralDraftRow(
    draft: EphemeralDraftCandidate,
    isActive: Boolean,
    isCompact: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val preview = remember(draft) { ConversationLabelRules.draftPreviewText(draft) }

    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(if (isCompact) CompactRowHeight else StandardRowHeight)
            .clip(rowShape)
            .background(if (isActive) tokens.selectedSurface else Color.Transparent, rowShape)
            .mochyClickable(
                role = Role.Button,
                feedback = MochyPressFeedback.NeutralFill,
                shape = rowShape,
                onClick = onClick,
            )
            .padding(horizontal = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(if (isCompact) 10.dp else 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ModelAvatar(
            entries = emptyList(),
            isDark = tokens.isDark,
            avatarSize = if (isCompact) AvatarSize.Compact else AvatarSize.List,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            fill1Color = tokens.fill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            MochyText(
                text = "新对话",
                style = if (isCompact) typography.body else typography.bodyMedium,
                color = tokens.ink,
                maxLines = 1,
            )
            if (!isCompact) {
                MochyText(
                    text = preview,
                    style = typography.caption,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        MochyText(text = "草稿", style = typography.meta, color = tokens.accentInk, maxLines = 1)
    }
}

@Composable
internal fun NestedBranchRowBody(
    branch: BranchSummary,
    avatarEntries: List<AvatarEntry>,
    agentState: AgentSymbolState,
    showRunningHalo: Boolean,
    showFallbackSpinner: Boolean,
    isWaitingQuestion: Boolean,
    formattedTime: String,
    trimmedDraft: String?,
    modifier: Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val summaryText = trimmedDraft ?: branch.lastMessage.ifBlank { branch.title.ifBlank { "分支" } }

    Row(
        modifier = modifier.padding(start = 24.dp, end = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(modifier = Modifier.width(1.dp).height(16.dp).background(tokens.line))
        Box(modifier = Modifier.width(7.dp))
        ModelAvatar(
            entries = avatarEntries,
            isDark = tokens.isDark,
            avatarSize = AvatarSize.Message,
            agentState = agentState,
            showRunningHalo = showRunningHalo,
            reducedMotion = MochyTheme.reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            fill1Color = tokens.fill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )
        MochyText(
            text = summaryText,
            style = typography.caption,
            color = tokens.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f),
        )
        StatusSlotIndicator(
            showSpinner = showFallbackSpinner,
            isWaitingQuestion = isWaitingQuestion,
            hasUnread = branch.hasUnread && !showRunningHalo && !showFallbackSpinner,
        )
        if (formattedTime.isNotEmpty()) {
            MochyText(formattedTime, style = typography.meta, color = tokens.ink3, tabularNums = true, maxLines = 1)
        }
    }
}

@Composable
internal fun SubagentTag() {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Sm)
    MochyText(
        text = "子任务",
        style = MochyTheme.typography.meta,
        color = tokens.ink2,
        maxLines = 1,
        modifier = Modifier
            .clip(shape)
            .background(tokens.fill2, shape)
            .padding(horizontal = 4.dp, vertical = 1.dp),
    )
}

@Composable
internal fun StatusSlotIndicator(
    showSpinner: Boolean,
    isWaitingQuestion: Boolean,
    hasUnread: Boolean,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    when {
        isWaitingQuestion -> StatusLamp(state = StatusLampState.Waiting, size = StatusLampSize.Regular)
        showSpinner -> MochyRunningSpinnerArc(
            isDark = tokens.isDark,
            size = 12.dp,
            strokeWidth = 1.6.dp,
            reducedMotion = reducedMotion,
            arcColor = if (tokens.isDark) tokens.lampRun else tokens.runInk,
            trackColor = tokens.fill2,
        )
        hasUnread -> Box(modifier = Modifier.size(6.dp).clip(CircleShape).background(tokens.mark, CircleShape))
    }
}

internal fun resolveAvatarEntries(responders: List<String>): List<AvatarEntry> =
    responders.mapNotNull { raw ->
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) {
            null
        } else if (trimmed.startsWith("agent:", ignoreCase = true)) {
            val name = trimmed.substringAfter(':').trim()
            AvatarEntry(kind = AvatarEntry.Kind.AGENT, displayName = name.ifEmpty { null })
        } else {
            AvatarEntry(kind = AvatarEntry.Kind.MODEL, modelId = trimmed, displayName = trimmed)
        }
    }

internal fun resolveAgentSymbolState(
    branch: BranchSummary,
    isRunning: Boolean,
    isActive: Boolean,
): AgentSymbolState {
    if (isRunning) {
        return if (branch.activeRun?.phase == RunPhase.WAITING_QUESTION) AgentSymbolState.WAITING else AgentSymbolState.WORKING
    }
    if (isActive || !branch.hasUnread) return AgentSymbolState.REST
    return when (branch.latestRun?.phase) {
        RunPhase.SUCCEEDED -> AgentSymbolState.DONE
        RunPhase.FAILED -> AgentSymbolState.FAILED
        RunPhase.WAITING_QUESTION -> AgentSymbolState.WAITING
        RunPhase.CANCELLED -> AgentSymbolState.CANCELLED
        else -> AgentSymbolState.REST
    }
}
