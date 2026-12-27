package com.mochy.android.features.sidebar

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.CustomAccessibilityAction
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.customActions
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.AvatarSize
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyCombinedClickable
import com.mochy.android.designsystem.icons.MochyPinIcon
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationLabelRules
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Shared interaction callbacks passed down from `SidebarScreen` to pinned and bucketed rows.
 */
@Immutable
data class ConversationRowActions(
    val onSelect: (branchId: String) -> Unit,
    val onToggleBranches: (lineKey: String) -> Unit,
    val onSwipeOpenChange: (branchId: String?) -> Unit,
    val onRequestContextMenu: (BranchSummary) -> Unit,
    val onTogglePin: (BranchSummary) -> Unit,
    val onToggleRead: (BranchSummary) -> Unit,
    val onRequestDelete: (BranchSummary) -> Unit,
)

/**
 * Web-parity conversation item supporting default (`56.dp`), compact (`44.dp`), and nested child
 * branch (`32.dp`) densities, running halo vs fallback spinner driven by
 * `DisplayPreferences.conversationRunningHalo`, text-gated draft preview, `"N枝"` expandable
 * branch toggle chip, `99ms` velocity-projected swipe actions, and `400ms` `4%` long-press sink.
 */
@Composable
fun ConversationRow(
    branch: BranchSummary,
    isActive: Boolean,
    isCompact: Boolean,
    isNested: Boolean,
    underPin: Boolean,
    showRunningHalo: Boolean,
    isRunning: Boolean,
    nowEpochMs: Long,
    actions: ConversationRowActions,
    modifier: Modifier = Modifier,
    lineKey: String? = null,
    draftPreview: String? = null,
    matchedPreviousTitle: String? = null,
    branchCountBadge: String? = null,
    isBranchLineExpanded: Boolean = false,
    isSwipeOpen: Boolean = false,
    isContextSunk: Boolean = false,
) {
    val tactile = LocalTactileEngine.current
    val rowHeight = when {
        isNested -> NestedRowHeight
        isCompact -> CompactRowHeight
        else -> StandardRowHeight
    }

    val swipeRow: @Composable () -> Unit = {
        SwipeConversationRow(
            isPinned = branch.pinned,
            hasUnread = branch.hasUnread,
            rowHeight = rowHeight,
            compactActions = isCompact || isNested,
            swipeEnabled = true,
            isOpen = isSwipeOpen,
            onOpenChange = { open -> actions.onSwipeOpenChange(if (open) branch.id else null) },
            onTogglePin = { actions.onTogglePin(branch) },
            onToggleRead = { actions.onToggleRead(branch) },
            onDelete = { actions.onRequestDelete(branch) },
            modifier = modifier,
        ) {
            ConversationRowCard(
                branch = branch,
                isActive = isActive,
                isCompact = isCompact,
                isNested = isNested,
                underPin = underPin,
                showRunningHalo = showRunningHalo,
                isRunning = isRunning,
                nowEpochMs = nowEpochMs,
                draftPreview = draftPreview,
                matchedPreviousTitle = matchedPreviousTitle,
                branchCountBadge = branchCountBadge,
                isBranchLineExpanded = isBranchLineExpanded,
                isContextSunk = isContextSunk,
                onClick = {
                    if (isSwipeOpen) actions.onSwipeOpenChange(null) else actions.onSelect(branch.id)
                },
                onLongPress = {
                    tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                    actions.onRequestContextMenu(branch)
                },
                onToggleBranches = if (branchCountBadge != null && lineKey != null) {
                    { actions.onToggleBranches(lineKey) }
                } else {
                    null
                },
                onTogglePin = { actions.onTogglePin(branch) },
                onToggleRead = { actions.onToggleRead(branch) },
                onDelete = { actions.onRequestDelete(branch) },
            )
        }
    }

    if (isActive && !underPin) {
        ProvidePromotedQuietInk { swipeRow() }
    } else {
        swipeRow()
    }
}

@Composable
private fun ConversationRowCard(
    branch: BranchSummary,
    isActive: Boolean,
    isCompact: Boolean,
    isNested: Boolean,
    underPin: Boolean,
    showRunningHalo: Boolean,
    isRunning: Boolean,
    nowEpochMs: Long,
    draftPreview: String?,
    matchedPreviousTitle: String?,
    branchCountBadge: String?,
    isBranchLineExpanded: Boolean,
    isContextSunk: Boolean,
    onClick: () -> Unit,
    onLongPress: () -> Unit,
    onToggleBranches: (() -> Unit)?,
    onTogglePin: () -> Unit,
    onToggleRead: () -> Unit,
    onDelete: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val rowShape = RoundedCornerShape(MochyRadius.Md)

    val titleText = branch.title.ifBlank { "新对话" }
    val trimmedDraft = draftPreview?.trim()?.takeIf { it.isNotEmpty() }
    val formattedTime = remember(branch.updatedAtMs, nowEpochMs) {
        if (branch.updatedAtMs > 0L) ConversationLabelRules.formatSidebarTimestamp(branch.updatedAtMs, nowEpochMs) else ""
    }
    val avatarEntries = remember(branch.responders) { resolveAvatarEntries(branch.responders) }
    val agentState = remember(isRunning, isActive, branch.hasUnread, branch.latestRun) {
        resolveAgentSymbolState(branch, isRunning, isActive)
    }
    val isWaitingQuestion = isRunning && branch.activeRun?.phase == RunPhase.WAITING_QUESTION
    val showFallbackSpinner = isRunning && !showRunningHalo

    val a11yLabel = remember(branch.isSubagent, branch.origin, titleText) {
        if (branch.isSubagent) {
            val starter = branch.origin?.parentTitle?.takeIf { it.isNotBlank() }
                ?: branch.origin?.spawnedByAgentName?.takeIf { it.isNotBlank() }
                ?: "父会话"
            "子任务（来自 $starter）：$titleText"
        } else {
            titleText
        }
    }

    val pressFeedback = when {
        isContextSunk -> MochyPressFeedback.LongPressSink
        underPin -> MochyPressFeedback.RaisedNeutralFill
        else -> MochyPressFeedback.NeutralFill
    }

    val rowModifier = Modifier
        .fillMaxWidth()
        .fillMaxHeight()
        .let { mod -> if (isActive) mod.mochyElevation(MochyElevation.Elev0, rowShape) else mod }
        .clip(rowShape)
        .background(if (isActive) tokens.selectedSurface else Color.Transparent, rowShape)
        .semantics {
            contentDescription = a11yLabel
            customActions = listOf(
                CustomAccessibilityAction(if (branch.pinned) "取消置顶" else "置顶") { onTogglePin(); true },
                CustomAccessibilityAction(if (branch.hasUnread) "标为已读" else "标为未读") { onToggleRead(); true },
                CustomAccessibilityAction("删除") { onDelete(); true },
            )
        }
        .mochyCombinedClickable(
            role = Role.Button,
            feedback = pressFeedback,
            shape = rowShape,
            isSunk = isContextSunk,
            onClick = onClick,
            onLongClick = onLongPress,
        )

    if (isNested) {
        NestedBranchRowBody(
            branch = branch,
            avatarEntries = avatarEntries,
            agentState = agentState,
            showRunningHalo = isRunning && showRunningHalo,
            showFallbackSpinner = showFallbackSpinner,
            isWaitingQuestion = isWaitingQuestion,
            formattedTime = formattedTime,
            trimmedDraft = trimmedDraft,
            modifier = rowModifier,
        )
        return
    }

    Row(
        modifier = rowModifier.padding(horizontal = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(if (isCompact) 10.dp else 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ModelAvatar(
            entries = avatarEntries,
            isDark = tokens.isDark,
            avatarSize = if (isCompact) AvatarSize.Compact else AvatarSize.List,
            agentState = agentState,
            showRunningHalo = isRunning && showRunningHalo,
            reducedMotion = reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            fill1Color = tokens.fill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )

        if (isCompact) {
            Row(modifier = Modifier.weight(1f), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                if (branch.isSubagent) SubagentTag()
                MochyText(titleText, style = typography.body, color = tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                if (!matchedPreviousTitle.isNullOrBlank()) {
                    MochyText("曾用名：$matchedPreviousTitle", style = typography.caption, color = tokens.ink3, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusSlotIndicator(showFallbackSpinner, isWaitingQuestion, branch.hasUnread && !isRunning)
                if (branch.pinned) MochyPinIcon(tint = tokens.accent, size = 12.dp, reducedMotion = reducedMotion)
                if (formattedTime.isNotEmpty()) MochyText(formattedTime, style = typography.meta, color = tokens.ink3, tabularNums = true, maxLines = 1)
                if (branchCountBadge != null && onToggleBranches != null) {
                    LineToggleChip(branchCountBadge, isBranchLineExpanded, onToggleBranches)
                }
            }
        } else {
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (branch.isSubagent) SubagentTag()
                    MochyText(titleText, style = typography.bodyMedium, color = tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                when {
                    !matchedPreviousTitle.isNullOrBlank() -> MochyText("曾用名：$matchedPreviousTitle", style = typography.caption, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    trimmedDraft != null -> Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                        MochyText("[草稿]", style = typography.captionMedium, color = tokens.accentInk, maxLines = 1)
                        MochyText(trimmedDraft, style = typography.caption, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    else -> MochyText(branch.lastMessage.ifBlank { "还没有消息" }, style = typography.caption, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
            Column(horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (branch.pinned) MochyPinIcon(tint = tokens.accent, size = 12.dp, reducedMotion = reducedMotion)
                    if (formattedTime.isNotEmpty()) MochyText(formattedTime, style = typography.meta, color = tokens.ink3, tabularNums = true, maxLines = 1)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                    StatusSlotIndicator(showFallbackSpinner, isWaitingQuestion, branch.hasUnread && !isRunning)
                    if (branchCountBadge != null && onToggleBranches != null) {
                        LineToggleChip(branchCountBadge, isBranchLineExpanded, onToggleBranches)
                    }
                }
            }
        }
    }
}
