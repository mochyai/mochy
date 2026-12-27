package com.mochy.android.features.sidebar

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.chat.FoldedConversationLine
import com.mochy.android.domain.session.DisplayPreferences

private val PinnedPlateCornerRadius = 10.dp

/**
 * Elevated `10.dp`-radius backing plate (`tokens.tray`) grouping pinned conversations and their
 * visible nested child branches above day buckets, promoting quiet `ink3` metadata text to `ink2`
 * via [ProvidePromotedQuietInk] for `>= 5.5:1` contrast.
 *
 * Inner `2.dp` padding aligns concentrically with each child row's `8.dp` corner radius (`10 - 2`).
 */
@Composable
fun PinnedConversationsPlate(
    pinnedItems: List<FoldedConversationLine>,
    activeBranchId: String?,
    displayPreferences: DisplayPreferences,
    expandedTreeIds: Set<String>,
    openSwipeRowId: String?,
    sunkRowId: String?,
    nowEpochMs: Long,
    draftPreviewsByBranchId: Map<String, String>,
    actions: ConversationRowActions,
    modifier: Modifier = Modifier,
) {
    if (pinnedItems.isEmpty()) return

    val tokens = MochyTheme.tokens
    val plateShape = RoundedCornerShape(PinnedPlateCornerRadius)

    ProvidePromotedQuietInk {
        Column(
            modifier = modifier
                .fillMaxWidth()
                .padding(bottom = 4.dp)
                .clip(plateShape)
                .background(tokens.tray, plateShape)
                .padding(2.dp)
                .testTag("sidebar.pinnedPlate"),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            pinnedItems.forEach { line ->
                val head = line.head
                val isExpanded = line.key in expandedTreeIds || line.treeId in expandedTreeIds

                SidebarRowPointerWrapper(
                    branch = head,
                    onSecondaryClick = { actions.onRequestContextMenu(head) },
                ) { rowModifier ->
                    ConversationRow(
                        branch = head,
                        isActive = head.id == activeBranchId,
                        isCompact = displayPreferences.conversationListCompact,
                        isNested = false,
                        underPin = true,
                        showRunningHalo = displayPreferences.conversationRunningHalo,
                        isRunning = head.isActivelyRunning() && line.hasActiveRun,
                        nowEpochMs = nowEpochMs,
                        actions = actions,
                        lineKey = line.key,
                        draftPreview = draftPreviewsByBranchId[head.id],
                        branchCountBadge = line.branchCountBadge,
                        isBranchLineExpanded = isExpanded,
                        isSwipeOpen = openSwipeRowId == head.id,
                        isContextSunk = sunkRowId == head.id,
                        modifier = rowModifier,
                    )
                }

                line.visibleNestedBranches.forEach { nested ->
                    SidebarRowPointerWrapper(
                        branch = nested,
                        onSecondaryClick = { actions.onRequestContextMenu(nested) },
                    ) { rowModifier ->
                        ConversationRow(
                            branch = nested,
                            isActive = nested.id == activeBranchId,
                            isCompact = displayPreferences.conversationListCompact,
                            isNested = true,
                            underPin = true,
                            showRunningHalo = displayPreferences.conversationRunningHalo,
                            isRunning = nested.isActivelyRunning() && line.hasActiveRun,
                            nowEpochMs = nowEpochMs,
                            actions = actions,
                            draftPreview = draftPreviewsByBranchId[nested.id],
                            isSwipeOpen = openSwipeRowId == nested.id,
                            isContextSunk = sunkRowId == nested.id,
                            modifier = rowModifier,
                        )
                    }
                }
            }
        }
    }
}
