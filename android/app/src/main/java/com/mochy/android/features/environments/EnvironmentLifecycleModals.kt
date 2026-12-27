package com.mochy.android.features.environments

import androidx.activity.compose.BackHandler
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.systemBars
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.paneTitle
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyInputDialog
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.popoverGlass
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.LocalMochyEscapeRegistrar
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.WorldBusyConflict
import com.mochy.android.domain.workspace.WorldBusyHoldInfo

private const val MAX_ENV_NAME_LENGTH: Int = 64

/**
 * Active lifecycle modal request for paired machines and cloud sandboxes.
 */
sealed interface EnvironmentModalRequest {
    data class Rename(val id: String, val currentName: String, val isMachine: Boolean) : EnvironmentModalRequest
    data class UnpairMachine(val id: String, val displayName: String) : EnvironmentModalRequest
    data class ResetOrDelete(val id: String, val displayName: String, val isEphemeral: Boolean) : EnvironmentModalRequest
}

/**
 * Hosts rename, unpair, reset/destroy confirmation, and HTTP 409 `world_busy` conflict modals.
 */
@Composable
fun EnvironmentLifecycleModals(
    activeModal: EnvironmentModalRequest?,
    worldBusyConflict: WorldBusyConflict?,
    onConfirmRename: (id: String, isMachine: Boolean, newName: String) -> Unit,
    onConfirmUnpair: (machineId: String) -> Unit,
    onConfirmResetOrDelete: (envId: String) -> Unit,
    onDismissModal: () -> Unit,
    onDismissWorldBusy: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val renameRequest = activeModal as? EnvironmentModalRequest.Rename
    var renameInput by remember(renameRequest?.id, renameRequest?.currentName) {
        mutableStateOf(renameRequest?.currentName.orEmpty())
    }
    val unpairRequest = activeModal as? EnvironmentModalRequest.UnpairMachine
    val destroyRequest = activeModal as? EnvironmentModalRequest.ResetOrDelete

    Box(modifier = modifier.fillMaxSize()) {
        MochyInputDialog(
            visible = renameRequest != null,
            title = if (renameRequest?.isMachine == true) "重命名设备" else "重命名环境",
            value = renameInput,
            onValueChange = { renameInput = it.take(MAX_ENV_NAME_LENGTH) },
            confirmLabel = "保存",
            placeholder = if (renameRequest?.isMachine == true) "输入设备名称" else "输入工作区名称",
            confirmEnabled = renameInput.trim().isNotEmpty(),
            onConfirm = {
                val req = renameRequest ?: return@MochyInputDialog
                val trimmed = renameInput.trim()
                if (trimmed.isNotEmpty()) onConfirmRename(req.id, req.isMachine, trimmed)
            },
            onDismissRequest = onDismissModal,
        )

        MochyConfirmDialog(
            visible = unpairRequest != null,
            title = "解绑「${unpairRequest?.displayName.orEmpty()}」？",
            body = "解绑后该设备会立即断开连接，需重新配对才能继续使用。",
            confirmLabel = "确认解绑",
            isDanger = true,
            onConfirm = { unpairRequest?.let { onConfirmUnpair(it.id) } },
            onDismissRequest = onDismissModal,
        )

        MochyConfirmDialog(
            visible = destroyRequest != null && destroyRequest.isEphemeral,
            title = "销毁「${destroyRequest?.displayName.orEmpty()}」？",
            body = "将立刻清理此临时沙箱及其临时工作目录，无法恢复。",
            confirmLabel = "立刻销毁",
            isDanger = true,
            onConfirm = { destroyRequest?.let { onConfirmResetOrDelete(it.id) } },
            onDismissRequest = onDismissModal,
        )

        PersistentWorkspaceDestroyDialog(
            request = destroyRequest?.takeUnless { it.isEphemeral },
            onConfirm = onConfirmResetOrDelete,
            onDismiss = onDismissModal,
        )

        WorldBusyConflictDialog(
            conflict = worldBusyConflict,
            onDismiss = onDismissWorldBusy,
        )
    }
}

@Composable
private fun PersistentWorkspaceDestroyDialog(
    request: EnvironmentModalRequest.ResetOrDelete?,
    onConfirm: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    var acknowledged by remember(request?.id) { mutableStateOf(false) }

    CenteredLifecycleModalHost(visible = request != null, title = "销毁工作区", onDismissRequest = onDismiss) {
        MochyText(text = "销毁「${request?.displayName.orEmpty()}」？", style = typography.heading, color = tokens.ink)
        MochyText(
            text = "永久删除此工作区及其磁盘数据，此操作无法恢复。",
            style = typography.body,
            color = tokens.ink2,
            modifier = Modifier.padding(top = 8.dp),
        )

        val checkBoxShape = RoundedCornerShape(MochyRadius.Sm)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 14.dp)
                .mochyClickable(
                    role = Role.Checkbox,
                    feedback = MochyPressFeedback.NeutralFill,
                    shape = RoundedCornerShape(MochyRadius.Md),
                    onClick = { acknowledged = !acknowledged },
                )
                .padding(horizontal = 8.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .size(18.dp)
                    .clip(checkBoxShape)
                    .background(if (acknowledged) tokens.danger else tokens.field, checkBoxShape)
                    .border(1.dp, if (acknowledged) tokens.danger else tokens.lineStrong, checkBoxShape),
                contentAlignment = Alignment.Center,
            ) {
                if (acknowledged) {
                    MochyHugeicon(name = MochyIconName.Check, tint = tokens.onDanger, size = 12.dp)
                }
            }
            MochyText(text = "确认永久销毁此工作区", style = typography.body, color = tokens.ink)
        }

        Column(modifier = Modifier.fillMaxWidth().padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            MochyButton(
                text = "确认销毁",
                onClick = { request?.let { onConfirm(it.id) } },
                variant = MochyButtonVariant.DangerSolid,
                enabled = acknowledged,
                fullWidth = true,
            )
            MochyButton(text = "取消", onClick = onDismiss, variant = MochyButtonVariant.Quiet, fullWidth = true)
        }
    }
}

@Composable
private fun WorldBusyConflictDialog(
    conflict: WorldBusyConflict?,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val summary = conflict?.chineseSummary?.takeIf { it.isNotBlank() } ?: "当前仍有活跃任务占用"

    CenteredLifecycleModalHost(visible = conflict != null, title = "环境正在占用中", onDismissRequest = onDismiss) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.warnInk, size = 20.dp)
            MochyText(text = "环境正在占用中", style = typography.heading, color = tokens.ink)
        }

        val bannerShape = RoundedCornerShape(MochyRadius.Md)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 12.dp)
                .clip(bannerShape)
                .background(tokens.warnSoft, bannerShape)
                .padding(horizontal = 12.dp, vertical = 10.dp),
        ) {
            MochyText(text = "暂无法休眠或重置：$summary", style = typography.body, color = tokens.warnInk)
        }

        val holds = conflict?.activeHolds.orEmpty()
        if (holds.isNotEmpty()) {
            Column(
                modifier = Modifier.fillMaxWidth().padding(top = 12.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                MochyText(text = "活跃占用项 (${holds.size})", style = typography.captionMedium, color = tokens.ink3)
                val rowShape = RoundedCornerShape(MochyRadius.Md)
                holds.forEach { rawHold ->
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(rowShape)
                            .background(tokens.fill1, rowShape)
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        StatusLamp(state = StatusLampState.Run)
                        MochyText(
                            text = WorldBusyHoldInfo.mapHoldKindToChinese(rawHold),
                            style = typography.body,
                            color = tokens.ink,
                            modifier = Modifier.weight(1f),
                        )
                        MochyBadge(text = rawHold, variant = MochyBadgeVariant.Neutral)
                    }
                }
            }
        }

        MochyButton(
            text = "知道了",
            onClick = onDismiss,
            variant = MochyButtonVariant.Primary,
            fullWidth = true,
            modifier = Modifier.padding(top = 18.dp),
        )
    }
}

@Composable
private fun CenteredLifecycleModalHost(
    visible: Boolean,
    title: String,
    onDismissRequest: () -> Unit,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val escapeRegistrar = LocalMochyEscapeRegistrar.current
    val currentOnDismiss by rememberUpdatedState(onDismissRequest)
    val modalShape = RoundedCornerShape(MochyRadius.Xl)

    BackHandler(enabled = visible, onBack = onDismissRequest)
    DisposableEffect(visible, escapeRegistrar) {
        if (!visible || escapeRegistrar == null) {
            onDispose {}
        } else {
            val unregister = escapeRegistrar.register(EscapePriority.MODAL_DIALOG) {
                currentOnDismiss()
                true
            }
            onDispose { unregister() }
        }
    }

    Box(modifier = Modifier.fillMaxSize()) {
        AnimatedVisibility(
            visible = visible,
            enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
            exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)),
        ) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(tokens.dialogBackdrop)
                    .clickable(
                        interactionSource = remember { MutableInteractionSource() },
                        indication = null,
                        onClick = onDismissRequest,
                    ),
            )
        }

        AnimatedVisibility(
            visible = visible,
            modifier = Modifier.align(Alignment.Center),
            enter = fadeIn(animationSpec = MochyMotion.fadeSpec(reducedMotion)) +
                scaleIn(animationSpec = MochyMotion.popSpec(reducedMotion), initialScale = if (reducedMotion) 1f else 0.96f),
            exit = fadeOut(animationSpec = MochyMotion.fadeSpec(reducedMotion)) +
                scaleOut(animationSpec = MochyMotion.fadeSpec(reducedMotion), targetScale = if (reducedMotion) 1f else 0.98f),
        ) {
            Column(
                modifier = Modifier
                    .windowInsetsPadding(WindowInsets.systemBars.union(WindowInsets.ime))
                    .padding(16.dp)
                    .widthIn(max = 384.dp)
                    .fillMaxWidth()
                    .semantics { paneTitle = title }
                    .popoverGlass(shape = modalShape, highOcclusionModal = true, elevation = MochyElevation.Elev2)
                    .clickable(interactionSource = remember { MutableInteractionSource() }, indication = null, onClick = {})
                    .padding(horizontal = 20.dp, vertical = 18.dp),
                content = content,
            )
        }
    }
}
