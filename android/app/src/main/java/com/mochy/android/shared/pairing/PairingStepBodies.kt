package com.mochy.android.shared.pairing

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.PairingCodeFormatter
import com.mochy.android.shared.markdown.MochyCodeBlockWell

@Composable
internal fun EnterCodeStepBody(
    state: PairingSheetState,
    formattedCode: String,
    onCodeChange: (String) -> Unit,
    onVerifyCode: () -> Unit,
    onCopy: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    var platform by remember { mutableStateOf(PairingInstallPlatform.UNIX) }
    val activeCommand = when (platform) {
        PairingInstallPlatform.UNIX -> state.installCommandUnix
        PairingInstallPlatform.WINDOWS -> state.installCommandWindows
    }
    val codeReady = PairingCodeFormatter.isCompleteCode(formattedCode) && !state.isSubmitting

    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(
                text = "1. 在电脑终端运行安装与配对命令",
                style = typography.captionMedium,
                color = tokens.inkSoft,
            )
            MochyPillToggle(
                options = listOf(
                    MochyPillOption(PairingInstallPlatform.UNIX, PairingInstallPlatform.UNIX.label),
                    MochyPillOption(PairingInstallPlatform.WINDOWS, PairingInstallPlatform.WINDOWS.label),
                ),
                selectedValue = platform,
                onSelect = { platform = it },
                style = MochyPillToggleStyle.Standard,
            )
        }
        if (activeCommand.isNotBlank()) {
            MochyCodeBlockWell(
                code = activeCommand,
                language = if (platform == PairingInstallPlatform.UNIX) "sh" else "powershell",
                showHeader = true,
                onCopy = onCopy,
            )
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        MochyText(
            text = "2. 输入终端显示的 8 位配对码",
            style = typography.captionMedium,
            color = tokens.inkSoft,
        )
        MochySurfaceInput(
            value = formattedCode,
            onValueChange = onCodeChange,
            placeholder = "ABCD-EFGH",
            textStyle = typography.code,
            keyboardOptions = KeyboardOptions(
                capitalization = KeyboardCapitalization.Characters,
                autoCorrectEnabled = false,
                imeAction = ImeAction.Done,
            ),
            keyboardActions = KeyboardActions(
                onDone = { if (codeReady) onVerifyCode() },
            ),
        )
    }

    MochyButton(
        text = if (state.isSubmitting) "正在校验配对码…" else "下一步",
        onClick = onVerifyCode,
        variant = MochyButtonVariant.Primary,
        size = MochyButtonSize.Large,
        enabled = codeReady,
        fullWidth = true,
    )
}

@Composable
internal fun ConfirmHostStepBody(
    state: PairingSheetState,
    formattedCode: String,
    onDeviceNameChange: (String) -> Unit,
    onBackStep: () -> Unit,
    onConfirmPair: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Md)
    val host = state.hostPreview

    if (state.isDeepLinkFlow) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(cardShape)
                .background(tokens.warnSoft, cardShape)
                .padding(12.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.Top,
        ) {
            MochyHugeicon(name = MochyIconName.ShieldQuestion, tint = tokens.warnInk, size = 16.dp)
            MochyText(
                text = "仅在你刚刚于该电脑运行了 mochy 时确认。确认后，挂载该设备的会话可在此电脑执行命令。",
                style = typography.caption,
                color = tokens.warnInk,
            )
        }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.fill1, cardShape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        if (formattedCode.isNotBlank()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(text = "配对码", style = typography.caption, color = tokens.ink3)
                MochyBadge(text = formattedCode, variant = MochyBadgeVariant.Brand)
            }
        }
        if (host != null) {
            HostMetaRow(label = "主机名", value = host.hostname)
            HostMetaRow(
                label = "系统架构",
                value = listOf(host.os, host.arch).filter { it.isNotBlank() }.joinToString(" · "),
            )
            Column(verticalArrangement = Arrangement.spacedBy(2.dp)) {
                MochyText(text = "设备指纹", style = typography.caption, color = tokens.ink3)
                MochyText(
                    text = host.fingerprint.ifBlank { "-" },
                    style = typography.codeSmall,
                    color = tokens.ink2,
                )
            }
        }
    }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        MochyText(
            text = "设备名称（可选）",
            style = typography.captionMedium,
            color = tokens.inkSoft,
        )
        MochySurfaceInput(
            value = state.deviceNameInput,
            onValueChange = { next -> onDeviceNameChange(next.take(64)) },
            placeholder = host?.hostname.orEmpty().ifBlank { "我的电脑" },
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(
                onDone = { if (!state.isSubmitting) onConfirmPair() },
            ),
        )
    }

    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        MochyButton(
            text = "上一步",
            onClick = onBackStep,
            variant = MochyButtonVariant.Quiet,
            size = MochyButtonSize.Large,
            enabled = !state.isSubmitting,
            modifier = Modifier.weight(1f),
        )
        MochyButton(
            text = if (state.isSubmitting) "正在确认…" else "确认添加",
            onClick = onConfirmPair,
            variant = MochyButtonVariant.Primary,
            size = MochyButtonSize.Large,
            enabled = !state.isSubmitting,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
internal fun PollingOnlineStepBody(
    state: PairingSheetState,
    formattedCode: String,
    onDismiss: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Lg)

    val lampState = when {
        state.isCompleted -> StatusLampState.Ok
        state.isPolling -> StatusLampState.Run
        else -> StatusLampState.Warn
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.fill1, cardShape)
            .padding(16.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusLamp(state = lampState, size = StatusLampSize.Large)
            MochyText(
                text = when {
                    state.isCompleted -> "配对完成，设备已上线"
                    state.isPolling -> "等待设备上线"
                    else -> "配对状态待确认"
                },
                style = typography.bodyMedium,
                color = tokens.ink,
            )
        }

        if (formattedCode.isNotBlank()) {
            MochyBadge(text = formattedCode, variant = MochyBadgeVariant.Brand)
        }

        MochyText(
            text = state.statusMessage?.takeIf { it.isNotBlank() }
                ?: if (state.isDeepLinkFlow) "正在建立连接…" else "请在电脑终端输入 y 确认配对",
            style = typography.caption,
            color = tokens.ink2,
        )

        val seconds = state.remainingSeconds
        if (!state.isCompleted && seconds != null && seconds >= 0) {
            MochyText(
                text = "剩余 ${seconds}s",
                style = typography.metaMono,
                color = tokens.ink3,
                tabularNums = true,
            )
        }
    }

    MochyButton(
        text = if (state.isCompleted) "完成" else "取消",
        onClick = onDismiss,
        variant = if (state.isCompleted) MochyButtonVariant.Primary else MochyButtonVariant.Quiet,
        size = MochyButtonSize.Large,
        fullWidth = true,
    )
}

@Composable
private fun HostMetaRow(
    label: String,
    value: String,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyText(text = label, style = typography.caption, color = tokens.ink3)
        MochyText(text = value.ifBlank { "-" }, style = typography.captionMedium, color = tokens.ink)
    }
}
