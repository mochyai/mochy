package com.mochy.android.features.cloudspace

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.CloudSpaceDeleteImpact
import com.mochy.android.domain.workspace.CloudSpaceEntry

/**
 * Impact-checked deletion modal built on [MochyConfirmDialog].
 *
 * Displays affected files/directories and referencing sessions from [CloudSpaceDeleteImpact],
 * disables confirmation while impact is loading, and prominently surfaces the HTTP 409
 * `delete_impact_changed` drift state (`deleteImpactRefreshed == true`) requiring explicit
 * user re-confirmation before issuing a forced delete.
 */
@Composable
fun CloudSpaceDeleteConfirmDialog(
    target: CloudSpaceEntry?,
    impact: CloudSpaceDeleteImpact?,
    deleteImpactRefreshed: Boolean,
    isLoading: Boolean,
    onConfirmDelete: (force: Boolean) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val visible = target != null
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion

    val title = remember(target, deleteImpactRefreshed) {
        if (target == null) {
            ""
        } else {
            val kindLabel = if (target.isDir) "文件夹" else "文件"
            if (deleteImpactRefreshed) {
                "引用状态已更新：删除$kindLabel「${target.name}」？"
            } else {
                "删除$kindLabel「${target.name}」？"
            }
        }
    }

    val bodyText = remember(target, impact, deleteImpactRefreshed) {
        if (target == null) {
            null
        } else {
            buildDeleteImpactBody(
                target = target,
                impact = impact,
                deleteImpactRefreshed = deleteImpactRefreshed,
            )
        }
    }

    val confirmLabel = remember(impact, deleteImpactRefreshed) {
        when {
            deleteImpactRefreshed -> "重新确认删除"
            impact?.requiresForceConfirmation == true -> "仍要删除"
            else -> "删除"
        }
    }

    val confirmEnabled = target != null && impact != null && !isLoading

    Box(modifier = modifier.fillMaxSize()) {
        MochyConfirmDialog(
            visible = visible,
            title = title,
            body = bodyText,
            confirmLabel = confirmLabel,
            cancelLabel = "取消",
            isDanger = true,
            confirmEnabled = confirmEnabled,
            onConfirm = {
                val force = impact?.requiresForceConfirmation == true || deleteImpactRefreshed
                onConfirmDelete(force)
            },
            onDismissRequest = onDismiss,
        )

        AnimatedVisibility(
            visible = visible && deleteImpactRefreshed,
            modifier = Modifier
                .align(Alignment.TopCenter)
                .windowInsetsPadding(WindowInsets.statusBars)
                .padding(horizontal = 16.dp, vertical = 12.dp),
            enter = fadeIn(MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(MochyMotion.fadeSpec(reducedMotion)),
        ) {
            val pillShape = RoundedCornerShape(MochyRadius.Lg)
            Row(
                modifier = Modifier
                    .mochyElevation(MochyElevation.Notice, pillShape)
                    .clip(pillShape)
                    .background(tokens.raisedSolid, pillShape)
                    .background(tokens.warnSoft, pillShape)
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = MochyIconName.AlertCircle,
                    tint = tokens.warnInk,
                    size = 16.dp,
                )
                MochyText(
                    text = "引用状态已更新，请核对最新影响后重新确认删除",
                    style = typography.captionMedium,
                    color = tokens.warnInk,
                )
            }
        }
    }
}

private fun buildDeleteImpactBody(
    target: CloudSpaceEntry,
    impact: CloudSpaceDeleteImpact?,
    deleteImpactRefreshed: Boolean,
): String {
    if (impact == null) {
        return "正在检查历史会话引用与影响范围…"
    }

    val lines = ArrayList<String>(4)
    if (deleteImpactRefreshed) {
        lines.add("提示：服务端检测到会话引用已发生变化（409 冲突保护），以下为最新统计，请再次确认。")
    }

    if (impact.requiresForceConfirmation) {
        if (target.isDir) {
            lines.add(
                "该文件夹包含 ${impact.affectedFiles} 个受影响文件，被 ${impact.sessionCount} 个会话引用" +
                    "（共 ${impact.totalRefs} 处引用）。删除后，这些历史对话将无法再查看相关文件。",
            )
        } else {
            lines.add(
                "有 ${impact.sessionCount} 个会话引用了此文件（共 ${impact.totalRefs} 处引用）。" +
                    "删除后，相关历史对话将无法再查看此文件。",
            )
        }
    } else if (target.isDir && impact.affectedFiles > 0) {
        lines.add("该文件夹包含 ${impact.affectedFiles} 个文件，未检测到历史会话引用，删除后无法恢复。")
    } else {
        lines.add("未检测到历史会话引用，删除后无法恢复。")
    }

    if (impact.siblingCopies > 0) {
        lines.add("另有 ${impact.siblingCopies} 份副本使用相同内容，删除此项不会影响其他副本。")
    }

    return lines.joinToString("\n\n")
}
