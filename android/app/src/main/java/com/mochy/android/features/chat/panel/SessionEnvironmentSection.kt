package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySwitch
import com.mochy.android.designsystem.components.MochySwitchSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.DeviceOsTag
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.BranchEnvironmentState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment

/**
 * Multi-mount, single-focus execution environment section (`PNL-03`, `PNL-04`).
 */
@Composable
internal fun SessionEnvironmentSection(
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    branchEnv: BranchEnvironmentState,
    hasSandbox: Boolean,
    isEnvironmentLocked: Boolean,
    workMode: WorkMode,
    pairingEnabled: Boolean,
    isMutating: Boolean,
    errorMessage: String?,
    envCallbacks: SessionEnvironmentCallbacks,
    onOpenPairing: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isInteractive = workMode == WorkMode.AGENT && !isMutating
    val mountedRows = buildMountedEnvRows(sandboxes, pairedMachines, branchEnv, hasSandbox, isEnvironmentLocked)
    val availableRows = buildAvailableEnvRows(sandboxes, pairedMachines, branchEnv)

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (workMode == WorkMode.CHAT) {
            MochyText(text = "Chat 模式只对话，环境挂载与锁定设置不生效。", style = typography.meta, color = tokens.ink3)
        }
        EnvironmentLockTileRow(
            locked = isEnvironmentLocked,
            enabled = isInteractive,
            onToggle = { envCallbacks.onToggleEnvironmentLock(!isEnvironmentLocked) },
        )
        if (isEnvironmentLocked) {
            EnvironmentInfoBanner(
                icon = MochyIconName.Lock,
                text = "已锁定环境：Agent 仅可在已挂载环境间切换或新建临时沙箱，不可申请外部环境，文件空间只读；你仍可在此手动挂载或移除。",
                isWarn = false,
            )
            if (!hasSandbox) {
                EnvironmentInfoBanner(icon = MochyIconName.AlertCircle, text = "默认锁定环境需要沙箱部署", isWarn = true)
            }
        }
        if (!hasSandbox && pairedMachines.isEmpty()) {
            NoSandboxEmptyCard(pairingEnabled = pairingEnabled, onOpenPairing = onOpenPairing)
        } else {
            MochyText(text = "本会话已挂载 (${mountedRows.size})", style = typography.metaMedium, color = tokens.ink2)
            if (mountedRows.isEmpty()) {
                MochyText(
                    text = "暂未挂载环境，可从下方添加。",
                    style = typography.meta,
                    color = tokens.ink3,
                    modifier = Modifier.padding(horizontal = 4.dp, vertical = 2.dp),
                )
            } else {
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    mountedRows.forEach { row ->
                        val canFocus = isInteractive && !row.focused && (row.kind != EnvRowKind.MACHINE || row.online)
                        MountedEnvironmentRow(
                            row = row,
                            canFocus = canFocus,
                            canRemove = isInteractive && row.removable,
                            onFocus = {
                                val target = when (row.kind) {
                                    EnvRowKind.MACHINE -> BranchFocusTarget.Machine(row.id)
                                    EnvRowKind.WORLD -> BranchFocusTarget.Sandbox(row.id, row.title)
                                    EnvRowKind.BASE_SANDBOX -> BranchFocusTarget.None
                                }
                                envCallbacks.onFocusTarget(target)
                            },
                            onUnmount = {
                                when (row.kind) {
                                    EnvRowKind.MACHINE -> envCallbacks.onUnmountMachine(row.id)
                                    EnvRowKind.WORLD -> envCallbacks.onUnmountWorld(row.id)
                                    EnvRowKind.BASE_SANDBOX -> Unit
                                }
                            },
                        )
                    }
                }
            }
            if (availableRows.isNotEmpty()) {
                MochyText(text = "可添加到本会话", style = typography.metaMedium, color = tokens.ink2)
                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    availableRows.forEach { row ->
                        AvailableEnvironmentRow(
                            row = row,
                            enabled = isInteractive,
                            onMount = {
                                when (row.kind) {
                                    EnvRowKind.MACHINE -> envCallbacks.onMountMachine(row.id, row.online)
                                    EnvRowKind.WORLD -> envCallbacks.onMountWorld(
                                        BranchWorldMount(worldId = row.id, name = row.title, lifecycle = "persistent_workspace"),
                                    )
                                    EnvRowKind.BASE_SANDBOX -> Unit
                                }
                            },
                        )
                    }
                }
            }
            if (pairingEnabled) {
                MochyButton(
                    text = "配对新电脑",
                    onClick = onOpenPairing,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                    fullWidth = true,
                    leadingIcon = { MochyHugeicon(name = MochyIconName.Plus, tint = tokens.ink2, size = 14.dp) },
                )
            }
            MochyText(
                text = "可同时挂载多台电脑与虚拟环境，点击切换当前焦点；移出后 Agent 立即失去访问权，不会改动全局默认电脑。",
                style = typography.meta,
                color = tokens.ink3,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
        if (!errorMessage.isNullOrBlank()) {
            MochyText(text = errorMessage, style = typography.caption, color = tokens.dangerInk)
        }
    }
}

@Composable
private fun EnvironmentLockTileRow(locked: Boolean, enabled: Boolean, onToggle: () -> Unit) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val alpha = if (enabled) 1f else 0.45f
    Row(
        modifier = Modifier
            .fillMaxWidth().defaultMinSize(minHeight = 44.dp).clip(rowShape)
            .background(if (locked) tokens.accentFill1 else tokens.fill1, rowShape)
            .mochyClickable(enabled = enabled, role = Role.Switch, feedback = if (locked) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill, shape = rowShape, onClick = onToggle)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.Lock, tint = if (locked) tokens.accentInk else tokens.ink2, size = 16.dp, modifier = Modifier.graphicsLayer { this.alpha = alpha })
        Column(modifier = Modifier.weight(1f).graphicsLayer { this.alpha = alpha }, verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(text = "锁定环境", style = typography.captionMedium, color = if (locked) tokens.accentInk else tokens.ink, maxLines = 1)
            MochyText(text = if (locked) "已锁定 · 文件空间只读" else "未锁定 · 可按需切换环境", style = typography.meta, color = if (locked) tokens.accentInk else tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        MochySwitch(checked = locked, onCheckedChange = null, size = MochySwitchSize.Small, enabled = enabled)
    }
}

@Composable
private fun EnvironmentInfoBanner(icon: MochyIconName, text: String, isWarn: Boolean) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier.fillMaxWidth().clip(shape).background(if (isWarn) tokens.warnSoft else tokens.fill1, shape).padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.Top,
    ) {
        MochyHugeicon(name = icon, tint = if (isWarn) tokens.warnInk else tokens.accentInk, size = 14.dp, modifier = Modifier.padding(top = 1.dp))
        MochyText(text = text, style = MochyTheme.typography.meta, color = if (isWarn) tokens.warnInk else tokens.ink2)
    }
}

@Composable
private fun NoSandboxEmptyCard(pairingEnabled: Boolean, onOpenPairing: () -> Unit) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    Column(modifier = Modifier.fillMaxWidth().clip(shape).background(tokens.fill1, shape).padding(12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
            MochyHugeicon(name = MochyIconName.Cloud, tint = tokens.ink3, size = 16.dp)
            MochyText(text = "暂无可用执行环境", style = MochyTheme.typography.captionMedium, color = tokens.ink)
        }
        MochyText(text = "当前服务器未配置云端沙箱，也没有已配对的电脑；你可以配对本地电脑以执行文件与命令工具。", style = MochyTheme.typography.meta, color = tokens.ink2)
        if (pairingEnabled) {
            MochyButton(text = "配对我的电脑", onClick = onOpenPairing, variant = MochyButtonVariant.Quiet, size = MochyButtonSize.Sm, fullWidth = true)
        }
    }
}

@Composable
private fun MountedEnvironmentRow(
    row: EnvRowModel,
    canFocus: Boolean,
    canRemove: Boolean,
    onFocus: () -> Unit,
    onUnmount: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val offlineMachine = row.kind == EnvRowKind.MACHINE && !row.online
    val contentAlpha = if (offlineMachine) 0.55f else 1f
    Row(
        modifier = Modifier
            .fillMaxWidth().defaultMinSize(minHeight = 44.dp).clip(shape)
            .background(if (row.focused) tokens.accentFill1 else tokens.fill1, shape)
            .mochyClickable(enabled = canFocus, role = Role.Button, feedback = if (row.focused) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill, shape = shape, onClick = onFocus)
            .padding(start = 12.dp, end = if (row.removable) 6.dp else 12.dp, top = 8.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = row.icon, tint = if (row.focused) tokens.accentInk else tokens.ink2, size = 16.dp, modifier = Modifier.graphicsLayer { alpha = contentAlpha })
        Column(modifier = Modifier.weight(1f).graphicsLayer { alpha = contentAlpha }, verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                row.lampState?.let { StatusLamp(state = it) }
                MochyText(text = row.title, style = MochyTheme.typography.captionMedium, color = if (row.focused) tokens.accentInk else tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                if (row.os.isNotBlank()) {
                    DeviceOsTag(os = row.os, arch = row.arch, contentColor = tokens.ink2, backgroundColor = if (row.focused) tokens.fill1 else tokens.fill2)
                }
                val sub = if (row.focused) "当前焦点 · ${row.subtitle}" else row.subtitle
                MochyText(text = sub, style = MochyTheme.typography.meta, color = if (row.focused) tokens.ink2 else tokens.ink3, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (row.focused) MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 14.dp)
        if (row.removable) {
            MochyIconButton(onClick = onUnmount, contentDescription = "移除挂载", size = MochyIconButtonSize.Sm, enabled = canRemove) {
                MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 14.dp)
            }
        }
    }
}

@Composable
private fun AvailableEnvironmentRow(row: EnvRowModel, enabled: Boolean, onMount: () -> Unit) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val pillShape = RoundedCornerShape(percent = 50)
    Row(
        modifier = Modifier
            .fillMaxWidth().defaultMinSize(minHeight = 44.dp).clip(shape)
            .background(tokens.fill1, shape)
            .padding(start = 12.dp, end = 10.dp, top = 8.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = row.icon, tint = tokens.ink2, size = 16.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                row.lampState?.let { StatusLamp(state = it) }
                MochyText(text = row.title, style = MochyTheme.typography.captionMedium, color = tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
            }
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                if (row.os.isNotBlank()) DeviceOsTag(os = row.os, arch = row.arch, contentColor = tokens.ink2, backgroundColor = tokens.fill2)
                MochyText(text = row.subtitle, style = MochyTheme.typography.meta, color = tokens.ink3, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Box(
            modifier = Modifier
                .height(28.dp).clip(pillShape).background(tokens.accentFill1, pillShape)
                .mochyClickable(enabled = enabled, role = Role.Button, feedback = MochyPressFeedback.AccentFill, shape = pillShape, onClick = onMount)
                .padding(horizontal = 10.dp),
            contentAlignment = Alignment.Center,
        ) {
            MochyText(text = "+ 挂载", style = MochyTheme.typography.metaMedium, color = tokens.accentInk, modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.45f })
        }
    }
}
