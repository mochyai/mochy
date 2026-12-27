package com.mochy.android.features.environments

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.DeviceOsTag
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.SandboxRuntimeState
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.TerminalLineSelectionSnapshot
import com.mochy.android.stores.TerminalScrollState
import com.mochy.android.stores.TerminalSessionUiState

/**
 * Header and status metadata strip for [EnvironmentDetailPane] displaying `StatusLamp`,
 * `DeviceOsTag`, hardware/quota badges, and wake/sleep/rename/reset/unpair controls.
 */
@Composable
internal fun EnvironmentDetailHeader(
    target: SelectedEnvironmentTarget,
    showBackNavigation: Boolean,
    onBack: () -> Unit,
    onWake: (String) -> Unit,
    onSleep: (String) -> Unit,
    onRequestRename: (EnvironmentModalRequest.Rename) -> Unit,
    onRequestUnpair: (EnvironmentModalRequest.UnpairMachine) -> Unit,
    onRequestResetOrDelete: (EnvironmentModalRequest.ResetOrDelete) -> Unit,
    onNavigateToBranch: ((String) -> Unit)?,
    showMasterToggle: Boolean = false,
    isMasterVisible: Boolean = true,
    onToggleMaster: (() -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell

    MochyPageHeader(
        title = target.displayName,
        subtitle = when (target) {
            is SelectedEnvironmentTarget.Machine -> target.machine.hostname.takeIf { it != target.displayName }
            is SelectedEnvironmentTarget.Sandbox -> target.sandbox.quotaSummary
        },
        onBack = if (showBackNavigation) onBack else null,
        applyStatusBarPadding = !isRegularShell,
        leadingContent = if (!showBackNavigation && showMasterToggle) {
            {
                RegularCollapsedGlassNavCapsule()
            }
        } else {
            null
        },
        actions = {
            when (target) {
                is SelectedEnvironmentTarget.Sandbox -> {
                    val sb = target.sandbox
                    if (sb.state == SandboxRuntimeState.SLEEPING) {
                        MochyButton(
                            text = "唤醒",
                            onClick = { onWake(sb.id) },
                            variant = MochyButtonVariant.Primary,
                            size = MochyButtonSize.Sm,
                            leadingIcon = {
                                MochyHugeicon(name = MochyIconName.Play, tint = tokens.btnPrimaryFg, size = 14.dp)
                            },
                        )
                    } else if (sb.state == SandboxRuntimeState.RUNNING) {
                        MochyButton(
                            text = "休眠",
                            onClick = { onSleep(sb.id) },
                            variant = MochyButtonVariant.Quiet,
                            size = MochyButtonSize.Sm,
                            leadingIcon = {
                                MochyHugeicon(name = MochyIconName.Moon, tint = tokens.ink, size = 14.dp)
                            },
                        )
                    }
                    if (!sb.isEphemeral) {
                        MochyIconButton(
                            onClick = {
                                onRequestRename(
                                    EnvironmentModalRequest.Rename(sb.id, sb.effectiveDisplayName, isMachine = false),
                                )
                            },
                            contentDescription = "重命名环境",
                            size = MochyIconButtonSize.Sm,
                        ) {
                            MochyHugeicon(name = MochyIconName.Pencil, tint = tokens.ink2, size = 16.dp)
                        }
                    } else if (!sb.sourceBranchId.isNullOrBlank() && onNavigateToBranch != null) {
                        MochyIconButton(
                            onClick = { onNavigateToBranch(sb.sourceBranchId) },
                            contentDescription = "打开所属对话",
                            size = MochyIconButtonSize.Sm,
                        ) {
                            MochyHugeicon(name = MochyIconName.ArrowUpRight, tint = tokens.ink2, size = 16.dp)
                        }
                    }
                    MochyIconButton(
                        onClick = {
                            onRequestResetOrDelete(
                                EnvironmentModalRequest.ResetOrDelete(sb.id, sb.effectiveDisplayName, sb.isEphemeral),
                            )
                        },
                        contentDescription = "销毁环境",
                        size = MochyIconButtonSize.Sm,
                        variant = MochyButtonVariant.GhostDanger,
                    ) {
                        MochyHugeicon(name = MochyIconName.Trash2, tint = tokens.dangerInk, size = 16.dp)
                    }
                }
                is SelectedEnvironmentTarget.Machine -> {
                    val m = target.machine
                    if (!m.isLocalHost) {
                        MochyIconButton(
                            onClick = {
                                onRequestRename(
                                    EnvironmentModalRequest.Rename(m.id, m.effectiveDisplayName, isMachine = true),
                                )
                            },
                            contentDescription = "重命名设备",
                            size = MochyIconButtonSize.Sm,
                        ) {
                            MochyHugeicon(name = MochyIconName.Pencil, tint = tokens.ink2, size = 16.dp)
                        }
                        MochyIconButton(
                            onClick = {
                                onRequestUnpair(EnvironmentModalRequest.UnpairMachine(m.id, m.effectiveDisplayName))
                            },
                            contentDescription = "解绑设备",
                            size = MochyIconButtonSize.Sm,
                            variant = MochyButtonVariant.GhostDanger,
                        ) {
                            MochyHugeicon(name = MochyIconName.Unlink, tint = tokens.dangerInk, size = 16.dp)
                        }
                    }
                }
            }
        },
    )

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .padding(horizontal = 16.dp, vertical = 2.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        when (target) {
            is SelectedEnvironmentTarget.Machine -> {
                val m = target.machine
                StatusLamp(state = if (m.online) StatusLampState.Ok else StatusLampState.Offline)
                MochyText(
                    text = if (m.online) "在线" else "离线",
                    style = typography.caption,
                    color = if (m.online) tokens.okInk else tokens.ink3,
                )
                DeviceOsTag(
                    os = m.os.ifBlank { "linux" },
                    arch = m.arch,
                    contentColor = tokens.ink2,
                    backgroundColor = tokens.fill1,
                )
                if (m.isLocalHost) MochyBadge(text = "本机", variant = MochyBadgeVariant.Neutral)
                if (m.isDefault) MochyBadge(text = "默认", variant = MochyBadgeVariant.Brand)
                m.hardwareSummary?.let { MochyBadge(text = it, variant = MochyBadgeVariant.Neutral) }
            }
            is SelectedEnvironmentTarget.Sandbox -> {
                val sb = target.sandbox
                StatusLamp(state = sandboxLampState(sb))
                MochyText(text = sandboxStatusLabel(sb), style = typography.caption, color = tokens.ink2)
                DeviceOsTag(
                    os = "docker",
                    arch = sb.profile,
                    contentColor = tokens.ink2,
                    backgroundColor = tokens.fill1,
                )
                if (sb.isDefault) MochyBadge(text = "默认", variant = MochyBadgeVariant.Brand)
                if (sb.isEphemeral) MochyBadge(text = "临时", variant = MochyBadgeVariant.Neutral)
            }
        }
    }
}

/**
 * Terminal tab body composing the connection status bar, [AnsiTerminalCanvas],
 * and IME-docked [TerminalAccessoryBar].
 */
@Composable
internal fun EnvironmentTerminalTabBody(
    envId: String,
    terminalState: TerminalSessionUiState,
    isSleeping: Boolean,
    isOffline: Boolean,
    onWake: (() -> Unit)?,
    onReconnect: () -> Unit,
    onSendText: (String) -> Boolean,
    onSendRawBytes: (ByteArray) -> Boolean,
    onResize: (cols: Int, rows: Int) -> Unit,
    onToggleCtrl: () -> Unit,
    onToggleAlt: () -> Unit,
    initialScrollState: TerminalScrollState = TerminalScrollState(),
    onScrollStateChange: (scrollbackOffsetLines: Float, isPinnedToBottom: Boolean) -> Unit = { _, _ -> },
    onLineSelectionChange: ((TerminalLineSelectionSnapshot?) -> Unit)? = null,
    onClearError: () -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    val focusRequester = remember(envId) { FocusRequester() }
    val canSendInput = terminalState.isConnected && terminalState.environmentId == envId

    if (isSleeping || isOffline) {
        EnvironmentCenteredStateCard(
            icon = if (isSleeping) MochyIconName.Moon else MochyIconName.WifiOff,
            title = if (isSleeping) "环境已休眠" else "电脑已离线",
            body = if (isSleeping) "唤醒环境后即可连接交互式终端。" else "重新连接该电脑后即可使用终端。",
            actionLabel = if (isSleeping && onWake != null) "唤醒环境" else null,
            onAction = onWake,
        )
        return
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .let { mod -> if (isRegularShell) mod else mod.windowInsetsPadding(WindowInsets.navigationBars) }
            .imePadding()
            .padding(start = 12.dp, end = 12.dp, top = 4.dp, bottom = 8.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            val lamp = when {
                terminalState.errorMessage != null -> StatusLampState.Danger
                canSendInput -> StatusLampState.Ok
                terminalState.exitCode != null -> StatusLampState.Offline
                else -> StatusLampState.Warn
            }
            StatusLamp(state = lamp)
            MochyText(
                text = when {
                    terminalState.errorMessage != null -> "连接错误 · 输入已禁用"
                    canSendInput -> "terminal.v1 · 已连接"
                    terminalState.exitCode != null -> "已退出 (${terminalState.exitCode})"
                    else -> "正在连接终端…"
                },
                style = typography.caption,
                color = if (terminalState.errorMessage != null) tokens.dangerInk else tokens.ink2,
                modifier = Modifier.weight(1f),
            )
            MochyText(
                text = "${terminalState.cols}×${terminalState.rows}",
                style = typography.metaMono,
                color = tokens.ink3,
                tabularNums = true,
            )
            if (!canSendInput && (terminalState.errorMessage != null || terminalState.exitCode != null)) {
                MochyButton(
                    text = "重连",
                    onClick = onReconnect,
                    variant = MochyButtonVariant.Quiet,
                    size = MochyButtonSize.Sm,
                )
            } else {
                MochyIconButton(
                    onClick = onReconnect,
                    contentDescription = "重新连接终端",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 15.dp)
                }
            }
        }

        EnvironmentErrorBanner(message = terminalState.errorMessage, onDismiss = onClearError)

        AnsiTerminalCanvas(
            state = terminalState,
            onSendText = onSendText,
            onSendRawBytes = onSendRawBytes,
            onResize = onResize,
            initialScrollState = initialScrollState,
            onScrollStateChange = onScrollStateChange,
            onLineSelectionChange = onLineSelectionChange,
            enabled = canSendInput,
            focusRequester = focusRequester,
            modifier = Modifier.fillMaxWidth().weight(1f),
        )

        TerminalAccessoryBar(
            ctrlLatched = terminalState.ctrlLatched,
            altLatched = terminalState.altLatched,
            applicationCursorKeys = terminalState.applicationCursorKeys,
            bracketedPasteMode = terminalState.bracketedPasteMode,
            enabled = canSendInput,
            onToggleCtrl = onToggleCtrl,
            onToggleAlt = onToggleAlt,
            onSendText = onSendText,
            onSendRawBytes = onSendRawBytes,
        )
    }
}
