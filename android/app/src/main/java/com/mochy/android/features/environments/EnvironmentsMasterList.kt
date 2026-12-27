package com.mochy.android.features.environments

import androidx.compose.foundation.background
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsHoveredAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyCombinedClickable
import com.mochy.android.designsystem.components.mochySecondaryClick
import com.mochy.android.designsystem.icons.DeviceOsTag
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

private val MasterDockClearance = 88.dp
private val RegularMasterBottomClearance = 16.dp

/**
 * Three-section master list (`在线配对电脑`, `云端沙箱`, `离线设备`) displaying `StatusLamp`,
 * `DeviceOsTag`, CPU/RAM badges, and bottom dock clearance (`navigationBars + 88.dp`).
 */
@Composable
internal fun EnvironmentsMasterList(
    pairedMachines: List<PairedMachine>,
    sandboxes: List<SandboxEnvironment>,
    selectedEnvironmentId: String?,
    highlightSelectedRow: Boolean,
    isLoading: Boolean,
    canPairMachine: Boolean,
    onSelectEnvironment: (String) -> Unit,
    onOpenPairingSheet: () -> Unit,
    modifier: Modifier = Modifier,
    isRegularShell: Boolean = false,
    onOpenEnvironmentActions: ((SelectedEnvironmentTarget) -> Unit)? = null,
) {
    val onlineMachines = remember(pairedMachines) {
        pairedMachines.filter { it.online }.sortedByDescending { it.isLocalHost }
    }
    val offlineMachines = remember(pairedMachines) {
        pairedMachines.filterNot { it.online }.sortedByDescending { it.isLocalHost }
    }
    val orderedSandboxes = remember(sandboxes) {
        sandboxes.sortedWith(
            compareBy<SandboxEnvironment> { it.isEphemeral }
                .thenByDescending { it.isDefault }
                .thenBy { it.effectiveDisplayName },
        )
    }

    val navBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()
    val bottomClearance = navBottom + if (isRegularShell) RegularMasterBottomClearance else MasterDockClearance
    val hasAnyItem = onlineMachines.isNotEmpty() || orderedSandboxes.isNotEmpty() || offlineMachines.isNotEmpty()

    if (!hasAnyItem) {
        EnvironmentCenteredStateCard(
            icon = MochyIconName.Server,
            title = if (isLoading) "正在加载环境列表…" else "暂无可用环境",
            body = if (isLoading) "" else "配对你的个人电脑或等待云端沙箱就绪后，即可在这里直接操作终端、文件与端口预览。",
            actionLabel = if (!isLoading && canPairMachine) "+ 配对电脑" else null,
            onAction = onOpenPairingSheet,
            modifier = modifier.padding(bottom = bottomClearance),
        )
        return
    }

    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(
            start = 12.dp,
            end = 12.dp,
            top = 6.dp,
            bottom = bottomClearance,
        ),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (onlineMachines.isNotEmpty()) {
            item(key = "section_online_machines") {
                SectionHeader(title = "在线配对电脑", count = onlineMachines.size, topSpacing = false)
            }
            items(onlineMachines, key = { "machine_${it.id}" }) { machine ->
                PairedMachineRow(
                    machine = machine,
                    selected = highlightSelectedRow && machine.id == selectedEnvironmentId,
                    onClick = { onSelectEnvironment(machine.id) },
                    onOpenActions = onOpenEnvironmentActions?.let { cb ->
                        { cb(SelectedEnvironmentTarget.Machine(machine)) }
                    },
                )
            }
        }

        if (orderedSandboxes.isNotEmpty()) {
            item(key = "section_sandboxes") {
                SectionHeader(
                    title = "云端沙箱",
                    count = orderedSandboxes.size,
                    topSpacing = onlineMachines.isNotEmpty(),
                )
            }
            items(orderedSandboxes, key = { "sandbox_${it.id}" }) { sandbox ->
                SandboxEnvironmentRow(
                    sandbox = sandbox,
                    selected = highlightSelectedRow && sandbox.id == selectedEnvironmentId,
                    onClick = { onSelectEnvironment(sandbox.id) },
                    onOpenActions = onOpenEnvironmentActions?.let { cb ->
                        { cb(SelectedEnvironmentTarget.Sandbox(sandbox)) }
                    },
                )
            }
        }

        if (offlineMachines.isNotEmpty()) {
            item(key = "section_offline_machines") {
                SectionHeader(
                    title = "离线设备",
                    count = offlineMachines.size,
                    topSpacing = onlineMachines.isNotEmpty() || orderedSandboxes.isNotEmpty(),
                )
            }
            items(offlineMachines, key = { "offline_${it.id}" }) { machine ->
                PairedMachineRow(
                    machine = machine,
                    selected = highlightSelectedRow && machine.id == selectedEnvironmentId,
                    onClick = { onSelectEnvironment(machine.id) },
                    onOpenActions = onOpenEnvironmentActions?.let { cb ->
                        { cb(SelectedEnvironmentTarget.Machine(machine)) }
                    },
                )
            }
        }
    }
}

@Composable
private fun SectionHeader(title: String, count: Int, topSpacing: Boolean) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 8.dp, end = 8.dp, top = if (topSpacing) 20.dp else 4.dp, bottom = 4.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyText(text = title, style = typography.caption, color = tokens.ink3)
        MochyText(text = count.toString(), style = typography.metaMono, color = tokens.ink3, tabularNums = true)
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun PairedMachineRow(
    machine: PairedMachine,
    selected: Boolean,
    onClick: () -> Unit,
    onOpenActions: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    EnvironmentMasterRowFrame(
        rowKey = "machine:${machine.id}",
        icon = MochyIconName.Laptop,
        title = machine.effectiveDisplayName,
        titleMuted = !machine.online,
        selected = selected,
        onClick = onClick,
        onOpenActions = onOpenActions,
        titleBadges = {
            if (machine.isLocalHost) MochyBadge(text = "本机", variant = MochyBadgeVariant.Neutral)
            if (machine.isDefault) MochyBadge(text = "默认", variant = MochyBadgeVariant.Brand)
        },
        metaChips = {
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusLamp(state = if (machine.online) StatusLampState.Ok else StatusLampState.Offline)
                MochyText(
                    text = if (machine.online) "在线" else "离线",
                    style = typography.meta,
                    color = if (machine.online) tokens.okInk else tokens.ink3,
                )
            }
            DeviceOsTag(
                os = machine.os.ifBlank { "linux" },
                arch = machine.arch,
                contentColor = tokens.ink2,
                backgroundColor = tokens.fill1,
            )
            machine.hardwareSummary?.let { MochyBadge(text = it, variant = MochyBadgeVariant.Neutral) }
        },
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SandboxEnvironmentRow(
    sandbox: SandboxEnvironment,
    selected: Boolean,
    onClick: () -> Unit,
    onOpenActions: (() -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    EnvironmentMasterRowFrame(
        rowKey = "sandbox:${sandbox.id}",
        icon = MochyIconName.Server,
        title = sandbox.effectiveDisplayName,
        titleMuted = false,
        selected = selected,
        onClick = onClick,
        onOpenActions = onOpenActions,
        titleBadges = {
            if (sandbox.isDefault) MochyBadge(text = "默认", variant = MochyBadgeVariant.Brand)
            if (sandbox.isEphemeral) MochyBadge(text = "临时", variant = MochyBadgeVariant.Neutral)
        },
        metaChips = {
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusLamp(state = sandboxLampState(sandbox))
                MochyText(text = sandboxStatusLabel(sandbox), style = typography.meta, color = tokens.ink2)
            }
            DeviceOsTag(
                os = "docker",
                arch = sandbox.profile,
                contentColor = tokens.ink2,
                backgroundColor = tokens.fill1,
            )
            sandbox.quotaSummary?.let { MochyBadge(text = it, variant = MochyBadgeVariant.Neutral) }
        },
    )
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun EnvironmentMasterRowFrame(
    rowKey: String,
    icon: MochyIconName,
    title: String,
    titleMuted: Boolean,
    selected: Boolean,
    onClick: () -> Unit,
    onOpenActions: (() -> Unit)?,
    titleBadges: @Composable () -> Unit,
    metaChips: @Composable () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val hoverInteraction = remember(rowKey) { MutableInteractionSource() }
    val isHovered by hoverInteraction.collectIsHoveredAsState()

    val rowBody: @Composable () -> Unit = {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .let { mod ->
                    when {
                        selected -> mod.mochyElevation(MochyElevation.Elev0, rowShape)
                            .clip(rowShape)
                            .background(tokens.selectedSurface, rowShape)
                        isHovered -> mod.clip(rowShape).background(tokens.fill1, rowShape)
                        else -> mod.clip(rowShape).background(Color.Transparent, rowShape)
                    }
                }
                .mochySecondaryClick(
                    enabled = onOpenActions != null,
                    interactionSource = hoverInteraction,
                ) {
                    tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                    onOpenActions?.invoke()
                }
                .mochyCombinedClickable(
                    role = Role.Button,
                    feedback = if (selected) MochyPressFeedback.None else MochyPressFeedback.NeutralFill,
                    shape = rowShape,
                    onLongClickLabel = if (onOpenActions != null) "更多操作" else null,
                    onLongClick = onOpenActions?.let { action ->
                        {
                            tactile?.trigger(TactileBoundary.CONTEXT_MENU_LIFT)
                            action()
                        }
                    },
                    onClick = onClick,
                )
                .padding(horizontal = 10.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = icon, tint = if (selected) tokens.accentInk else tokens.ink3, size = 18.dp)
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    MochyText(
                        text = title,
                        style = typography.bodyMedium,
                        color = if (titleMuted) tokens.ink2 else tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    titleBadges()
                }
                FlowRow(
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    metaChips()
                }
            }
            MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 15.dp)
        }
    }

    if (selected) ProvidePromotedQuietInk(content = rowBody) else rowBody()
}
