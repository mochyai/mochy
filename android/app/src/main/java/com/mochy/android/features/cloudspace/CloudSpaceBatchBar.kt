package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Floating multi-select action bar (`popoverGlass`) for batch `@space` quote into Chat,
 * batch Move (opening the destination picker dialog), and batch Delete.
 */
@Composable
fun CloudSpaceBatchBar(
    visible: Boolean,
    selectedCount: Int,
    allVisibleSelected: Boolean,
    selectedPaths: List<String>,
    enabled: Boolean,
    onToggleSelectAll: () -> Unit,
    onQuotePathsToChat: (List<String>) -> Unit,
    onRequestBatchMove: () -> Unit,
    onRequestBatchDelete: () -> Unit,
    onClearSelection: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current
    val shape = RoundedCornerShape(MochyRadius.Xl)

    AnimatedVisibility(
        visible = visible,
        modifier = modifier,
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
            slideInVertically(
                animationSpec = MochyMotion.popSpec(reducedMotion),
                initialOffsetY = { fullHeight -> fullHeight / 2 },
            ),
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
            slideOutVertically(
                animationSpec = MochyMotion.fadeSpec(reducedMotion),
                targetOffsetY = { fullHeight -> fullHeight / 2 },
            ),
    ) {
        Column(
            modifier = Modifier
                .widthIn(max = 520.dp)
                .fillMaxWidth()
                .popoverGlass(
                    shape = shape,
                    highOcclusionModal = false,
                    elevation = MochyElevation.Elev2,
                )
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Row(
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = "已选 $selectedCount 项",
                        style = typography.captionMedium,
                        color = tokens.ink,
                        tabularNums = true,
                    )
                    MochyTextLink(
                        text = if (allVisibleSelected) "取消全选" else "全选",
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onToggleSelectAll()
                        },
                        enabled = enabled,
                    )
                }

                MochyIconButton(
                    onClick = onClearSelection,
                    contentDescription = "退出多选",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(
                        name = MochyIconName.X,
                        tint = tokens.ink2,
                        size = 16.dp,
                    )
                }
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyButton(
                    text = "引用",
                    onClick = {
                        if (selectedPaths.isNotEmpty()) {
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onQuotePathsToChat(selectedPaths)
                        }
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                    enabled = enabled && selectedPaths.isNotEmpty(),
                    leadingIcon = {
                        MochyHugeicon(
                            name = MochyIconName.Quote,
                            tint = tokens.accentInk,
                            size = 15.dp,
                        )
                    },
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "移动",
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onRequestBatchMove()
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                    enabled = enabled && selectedCount > 0,
                    leadingIcon = {
                        MochyHugeicon(
                            name = MochyIconName.FolderUp,
                            tint = tokens.ink,
                            size = 15.dp,
                        )
                    },
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "删除",
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onRequestBatchDelete()
                    },
                    variant = MochyButtonVariant.Danger,
                    size = MochyButtonSize.Sm,
                    enabled = enabled && selectedCount > 0,
                    leadingIcon = {
                        MochyHugeicon(
                            name = MochyIconName.Trash2,
                            tint = tokens.dangerInk,
                            size = 15.dp,
                        )
                    },
                    modifier = Modifier.weight(1f),
                )
            }
        }
    }
}
