package com.mochy.android.features.settings

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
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
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.DeviceOsTag
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.PushRegistrationStore
import com.mochy.android.stores.PushRegistrationUiState
import com.mochy.android.stores.SettingsStore

/**
 * Section 8 — Paired user machines (`DeviceOsTag`, `StatusLamp`, inline revoke confirmation bar)
 * and Android mobile push registration status card (`PushRegistrationUiState`).
 */
@Composable
internal fun DevicesSettingsPage(
    settingsStore: SettingsStore,
    pushRegistrationStore: PushRegistrationStore,
    onReregisterPush: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val settingsState by settingsStore.state.collectAsStateWithLifecycle()
    val pushState by pushRegistrationStore.state.collectAsStateWithLifecycle()
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    var confirmingRevokeId by remember { mutableStateOf<String?>(null) }

    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(20.dp),
    ) {
        val statusMsg = settingsState.errorMessage ?: settingsState.statusMessage
        if (!statusMsg.isNullOrBlank()) {
            item(key = "banner") {
                SettingsStatusBanner(
                    message = statusMsg,
                    isError = !settingsState.errorMessage.isNullOrBlank(),
                    onDismiss = settingsStore::clearMessages,
                )
            }
        }

        item(key = "machines_header") {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = "已配对电脑 (${settingsState.pairedDevices.size})",
                    style = typography.caption,
                    color = tokens.ink3,
                    modifier = Modifier.padding(horizontal = 4.dp),
                )
                MochyIconButton(
                    onClick = { settingsStore.loadDevices() },
                    contentDescription = "刷新设备列表",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(name = MochyIconName.RefreshCw, tint = tokens.ink2, size = 15.dp)
                }
            }
        }

        if (settingsState.pairedDevices.isEmpty()) {
            item(key = "machines_empty") {
                MochyText(
                    text = if (settingsState.isLoading) "正在加载已配对电脑…" else "尚未配对任何电脑，可在「环境」页通过配对码添加。",
                    style = typography.caption,
                    color = tokens.ink3,
                    modifier = Modifier.padding(horizontal = 4.dp),
                )
            }
        } else {
            items(settingsState.pairedDevices, key = { it.id }) { machine ->
                PairedMachineCard(
                    machine = machine,
                    isConfirmingRevoke = confirmingRevokeId == machine.id,
                    isBusy = settingsState.isSaving,
                    onToggleConfirm = {
                        confirmingRevokeId = if (confirmingRevokeId == machine.id) null else machine.id
                    },
                    onConfirmRevoke = {
                        confirmingRevokeId = null
                        settingsStore.revokeDevice(machine.id)
                    },
                )
            }
        }

        item(key = "push_card") {
            MochySettingsGroup(title = "本台移动设备推送登记") {
                PushRegistrationStatusCard(
                    pushState = pushState,
                    onReregister = onReregisterPush,
                    onUnregister = { pushRegistrationStore.unregister() },
                )
            }
        }
    }
}

@Composable
private fun PairedMachineCard(
    machine: PairedMachine,
    isConfirmingRevoke: Boolean,
    isBusy: Boolean,
    onToggleConfirm: () -> Unit,
    onConfirmRevoke: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val cardShape = RoundedCornerShape(MochyRadius.Lg)
    val confirmShape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.fill1, cardShape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusLamp(
                state = if (machine.online) StatusLampState.Ok else StatusLampState.Offline,
                size = StatusLampSize.Large,
            )

            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    MochyText(
                        text = machine.effectiveDisplayName,
                        style = typography.bodyMedium,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (machine.isLocalHost) MochyBadge(text = "本机", variant = MochyBadgeVariant.Neutral)
                    if (machine.isDefault) MochyBadge(text = "默认", variant = MochyBadgeVariant.Brand)
                }

                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    if (machine.os.isNotBlank()) {
                        DeviceOsTag(
                            os = machine.os,
                            arch = machine.arch,
                            contentColor = tokens.ink2,
                            backgroundColor = tokens.fill2,
                        )
                    }
                    MochyText(
                        text = listOfNotNull(
                            machine.hostname.takeIf { it.isNotBlank() },
                            if (machine.online) "当前在线" else "离线",
                            machine.hardwareSummary,
                        ).joinToString(" · "),
                        style = typography.caption,
                        color = tokens.ink3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }

            if (!machine.isLocalHost) {
                MochyIconButton(
                    onClick = {
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        onToggleConfirm()
                    },
                    contentDescription = "撤销设备 ${machine.effectiveDisplayName}",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(
                        name = MochyIconName.Trash2,
                        tint = if (isConfirmingRevoke) tokens.dangerInk else tokens.ink3,
                        size = 16.dp,
                    )
                }
            }
        }

        AnimatedVisibility(visible = isConfirmingRevoke) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(confirmShape)
                    .background(tokens.dangerSoft, confirmShape)
                    .padding(10.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                MochyText(
                    text = "撤销后该设备会立即断开，需重新配对才能使用。",
                    style = typography.caption,
                    color = tokens.dangerInk,
                )
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp, Alignment.End),
                ) {
                    MochyButton(text = "取消", onClick = onToggleConfirm, variant = MochyButtonVariant.Ghost, size = MochyButtonSize.Sm)
                    MochyButton(
                        text = "确认撤销",
                        onClick = onConfirmRevoke,
                        variant = MochyButtonVariant.DangerSolid,
                        size = MochyButtonSize.Sm,
                        enabled = !isBusy,
                    )
                }
            }
        }
    }
}

@Composable
private fun PushRegistrationStatusCard(
    pushState: PushRegistrationUiState,
    onReregister: () -> Unit,
    onUnregister: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val shortDeviceId = pushState.deviceId.take(12).ifBlank { "未分配" }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusLamp(
                    state = if (pushState.isRegistered) StatusLampState.Ok else StatusLampState.Offline,
                    size = StatusLampSize.Large,
                )
                MochyText(text = "Android 推送通道", style = typography.bodyMedium, color = tokens.ink)
            }
            MochyBadge(
                text = if (pushState.isRegistered) "已注册" else "未注册",
                variant = if (pushState.isRegistered) MochyBadgeVariant.Ok else MochyBadgeVariant.Neutral,
            )
        }

        MochyText(text = "设备标识：$shortDeviceId", style = typography.metaMono, color = tokens.ink2)

        if (!pushState.lastError.isNullOrBlank()) {
            MochyText(text = pushState.lastError, style = typography.caption, color = tokens.dangerInk)
        }

        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            MochyButton(
                text = "重新同步推送令牌",
                onClick = onReregister,
                variant = MochyButtonVariant.Quiet,
                size = MochyButtonSize.Sm,
                leadingIcon = { MochyHugeicon(MochyIconName.RefreshCw, tokens.ink, size = 14.dp) },
            )
            if (pushState.isRegistered || pushState.deviceId.isNotBlank()) {
                MochyButton(
                    text = "注销推送",
                    onClick = onUnregister,
                    variant = MochyButtonVariant.Danger,
                    size = MochyButtonSize.Sm,
                )
            }
        }
    }
}
