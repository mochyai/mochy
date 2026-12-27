package com.mochy.android.features.chat.share

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyCheckSquareIcon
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
 * Layer-2 floating bottom control bar replacing the composer during multi-select share mode
 * (`SHR-01`, `SHR-02`).
 *
 * Displays selected count (`已选择 N / M 条`), `"全选"` / `"取消全选"` toggle, `"取消"`, and
 * `"生成分享图"` primary button (disabled when `selectedCount == 0`).
 */
@Composable
fun ChatShareSelectionBar(
    visible: Boolean,
    selectedCount: Int,
    totalCount: Int,
    onSelectAll: (Boolean) -> Unit,
    onCancel: () -> Unit,
    onGenerateShareImage: () -> Unit,
    modifier: Modifier = Modifier,
    isStreaming: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    val allSelected = totalCount > 0 && selectedCount >= totalCount
    val canGenerate = selectedCount > 0

    AnimatedVisibility(
        visible = visible,
        modifier = modifier.fillMaxWidth(),
        enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)) +
            slideInVertically(MochyMotion.layoutSpec(reducedMotion)) { it / 3 },
        exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)) +
            slideOutVertically(MochyMotion.layoutSpec(reducedMotion)) { it / 3 },
    ) {
        val barShape = RoundedCornerShape(MochyRadius.Xl)
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .windowInsetsPadding(WindowInsets.navigationBars)
                .padding(horizontal = 12.dp, vertical = 8.dp)
                .popoverGlass(shape = barShape, elevation = MochyElevation.Elev2)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                val statusText = when {
                    selectedCount == 0 -> "请至少选择一条消息"
                    isStreaming -> "已选择 $selectedCount / $totalCount 条 · 将使用当前已显示内容"
                    else -> "已选择 $selectedCount / $totalCount 条"
                }
                MochyText(
                    text = statusText,
                    style = typography.caption,
                    color = if (selectedCount == 0) tokens.ink3 else tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    tabularNums = true,
                    modifier = Modifier.weight(1f),
                )

                MochyTextLink(
                    text = if (allSelected) "取消全选" else "全选",
                    enabled = totalCount > 0,
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onSelectAll(!allSelected)
                    },
                )
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyButton(
                    text = "取消",
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onCancel()
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Md,
                    modifier = Modifier.weight(1f),
                )
                MochyButton(
                    text = "生成分享图",
                    onClick = {
                        tactile?.trigger(TactileBoundary.SEND_LANDING)
                        onGenerateShareImage()
                    },
                    variant = MochyButtonVariant.Primary,
                    size = MochyButtonSize.Md,
                    enabled = canGenerate,
                    leadingIcon = {
                        MochyHugeicon(
                            name = MochyIconName.Share2,
                            tint = if (canGenerate) tokens.btnPrimaryFg else tokens.ink3,
                            size = 15.dp,
                        )
                    },
                    modifier = Modifier.weight(1.4f),
                )
            }
        }
    }
}

/**
 * `32x32.dp` multi-select checkbox target rendered beside transcript rows in share mode (`SHR-01`).
 */
@Composable
fun ChatShareSelectionCheckbox(
    checked: Boolean,
    onToggle: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val tactile = LocalTactileEngine.current

    Box(
        modifier = modifier
            .size(32.dp)
            .semantics { contentDescription = if (checked) "取消选中消息" else "选中消息" }
            .mochyClickable(
                role = Role.Checkbox,
                feedback = MochyPressFeedback.NeutralFill,
                shape = RoundedCornerShape(MochyRadius.Md),
                onClick = {
                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                    onToggle()
                },
            ),
        contentAlignment = Alignment.Center,
    ) {
        MochyCheckSquareIcon(
            tint = if (checked) tokens.accent else tokens.ink3,
            checked = checked,
            size = 18.dp,
            reducedMotion = reducedMotion,
        )
    }
}
