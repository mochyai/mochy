package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochySwitch
import com.mochy.android.designsystem.components.MochySwitchSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.components.mochyInteractionVisuals
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.keepFocusOnPress

private val WIDE_CHIP_THRESHOLD = 608.dp
private val COMPACT_CHIP_THRESHOLD = 360.dp

/**
 * Narrow-screen 3-tier execution environment trigger chip for the composer toolbar:
 * - `>= 608.dp`: icon + [StatusLamp] + environment label + chevron.
 * - `360..607.dp`: icon + [StatusLamp] + chevron.
 * - `< 360.dp`: icon + [StatusLamp] only.
 */
@Composable
fun ComposerEnvironmentChip(
    selectedEnvironmentId: String?,
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    availableWidthDp: Dp,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    environmentLocked: Boolean = false,
    active: Boolean = false,
    compact: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val selectedMachine = pairedMachines.firstOrNull { it.id == selectedEnvironmentId }
    val selectedSandbox = sandboxes.firstOrNull { it.id == selectedEnvironmentId }

    val icon = when {
        selectedMachine != null -> MochyIconName.Laptop
        selectedSandbox != null -> MochyIconName.Server
        else -> MochyIconName.Cloud
    }
    val lampState = when {
        selectedMachine != null -> if (selectedMachine.online) StatusLampState.Ok else StatusLampState.Offline
        selectedSandbox != null -> sandboxLampState(selectedSandbox.state)
        else -> null
    }
    val label = when {
        selectedMachine != null -> selectedMachine.effectiveDisplayName
        selectedSandbox != null -> selectedSandbox.effectiveDisplayName
        else -> "无环境"
    }

    val highlighted = active || environmentLocked
    val interactionSource = remember { MutableInteractionSource() }
    val fg = if (highlighted) tokens.accentInk else tokens.ink2

    Box(
        modifier = modifier
            .keepFocusOnPress()
            .defaultMinSize(minWidth = if (compact) 32.dp else 36.dp, minHeight = 40.dp)
            .clickable(
                interactionSource = interactionSource,
                indication = null,
                role = Role.Button,
                onClickLabel = "选择执行环境：$label",
                onClick = onClick,
            ),
        contentAlignment = Alignment.Center,
    ) {
        Row(
            modifier = Modifier
                .height(28.dp)
                .mochyInteractionVisuals(
                    interactionSource = interactionSource,
                    feedback = if (highlighted) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill,
                    shape = shape,
                )
                .padding(horizontal = if (compact) 6.dp else 8.dp),
            horizontalArrangement = Arrangement.spacedBy(if (compact) 3.dp else 5.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = icon, tint = fg, size = 14.dp)
            if (environmentLocked) {
                MochyHugeicon(name = MochyIconName.Lock, tint = tokens.accentInk, size = 11.dp)
            }
            if (lampState != null) StatusLamp(state = lampState)
            if (availableWidthDp >= WIDE_CHIP_THRESHOLD) {
                MochyText(
                    text = label,
                    style = MochyTheme.typography.captionMedium,
                    color = fg,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.widthIn(max = 128.dp),
                )
            }
            if (availableWidthDp >= COMPACT_CHIP_THRESHOLD) {
                MochyHugeicon(name = MochyIconName.ChevronUp, tint = fg, size = 12.dp)
            }
        }
    }
}

/**
 * Layer-3 `MochySheetScaffold` 3-tier execution environment selector (none / cloud sandbox /
 * paired user machine with [StatusLamp] & OS tag) plus a "配对新电脑" trigger.
 */
@Composable
fun ComposerEnvironmentControl(
    visible: Boolean,
    selectedEnvironmentId: String?,
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    onSelectEnvironment: (String?) -> Unit,
    onRequestPairing: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    environmentLocked: Boolean = false,
    onToggleEnvironmentLock: ((Boolean) -> Unit)? = null,
    pairingEnabled: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "执行环境",
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = "执行环境", style = MochyTheme.typography.heading, color = tokens.ink)
            if (pairingEnabled) {
                MochyButton(
                    text = "配对新电脑",
                    onClick = {
                        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                        onDismiss()
                        onRequestPairing()
                    },
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                    leadingIcon = {
                        MochyHugeicon(name = MochyIconName.Plus, tint = tokens.ink, size = 14.dp)
                    },
                )
            }
        }

        LazyColumn(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 400.dp)
                .padding(start = 12.dp, end = 12.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            item(key = "env_tier_none") {
                EnvironmentOptionRow(
                    title = "不使用执行环境",
                    subtitle = "清除当前焦点；若无沙箱且仍挂载电脑，执行时会回退到已挂载设备",
                    icon = MochyIconName.Cloud,
                    lampState = null,
                    selected = selectedEnvironmentId == null,
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onSelectEnvironment(null)
                        onDismiss()
                    },
                )
            }

            if (sandboxes.isNotEmpty()) {
                item(key = "header_sandboxes") { EnvSectionHeader("云端沙箱 (${sandboxes.size})") }
                items(items = sandboxes, key = { "sandbox_${it.id}" }) { sandbox ->
                    EnvironmentOptionRow(
                        title = sandbox.effectiveDisplayName,
                        subtitle = sandbox.quotaSummary ?: sandboxStateLabel(sandbox.state),
                        icon = MochyIconName.Server,
                        lampState = sandboxLampState(sandbox.state),
                        selected = sandbox.id == selectedEnvironmentId,
                        trailingBadge = sandbox.takeIf { it.hasActiveHolds }?.activeHoldsChineseSummary,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onSelectEnvironment(sandbox.id)
                            onDismiss()
                        },
                    )
                }
            }

            if (pairedMachines.isNotEmpty()) {
                item(key = "header_machines") { EnvSectionHeader("已配对电脑 (${pairedMachines.size})") }
                items(items = pairedMachines, key = { "machine_${it.id}" }) { machine ->
                    PairedMachineOptionRow(
                        machine = machine,
                        selected = machine.id == selectedEnvironmentId,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onSelectEnvironment(machine.id)
                            onDismiss()
                        },
                    )
                }
            }

            if (onToggleEnvironmentLock != null) {
                item(key = "env_lock_row") {
                    val lockShape = RoundedCornerShape(MochyRadius.Md)
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(top = 8.dp)
                            .clip(lockShape)
                            .background(tokens.fill1, lockShape)
                            .mochyClickable(
                                role = Role.Switch,
                                feedback = MochyPressFeedback.RaisedNeutralFill,
                                shape = lockShape,
                                onClick = {
                                    tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                                    onToggleEnvironmentLock(!environmentLocked)
                                },
                            )
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochyHugeicon(name = MochyIconName.Lock, tint = tokens.ink2, size = 15.dp)
                        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                            MochyText(text = "锁定环境", style = MochyTheme.typography.bodyMedium, color = tokens.ink)
                            MochyText(
                                text = if (environmentLocked) {
                                    "已锁定 · 禁止自动切换到未挂载环境"
                                } else {
                                    "防止任务期间自动切换至其他电脑或沙箱"
                                },
                                style = MochyTheme.typography.meta,
                                color = tokens.ink3,
                            )
                        }
                        MochySwitch(checked = environmentLocked, onCheckedChange = null, size = MochySwitchSize.Small)
                    }
                }
            }
        }
    }
}
