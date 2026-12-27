package com.mochy.android.shared.pairing

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.MachinePairingPreview
import com.mochy.android.domain.workspace.PairingCodeFormatter
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.navigation.MochyPageHeader

/**
 * Three-step computer pairing wizard stages (`ENV-02`).
 */
enum class PairingStep {
    ENTER_CODE,
    CONFIRM_HOST,
    POLLING_ONLINE,
}

enum class PairingInstallPlatform(val label: String) {
    UNIX("macOS / Linux"),
    WINDOWS("Windows"),
}

@Immutable
data class PairingSheetState(
    val step: PairingStep = PairingStep.ENTER_CODE,
    val rawCode: String = "",
    val installCommandUnix: String = "",
    val installCommandWindows: String = "",
    val hostPreview: MachinePairingPreview? = null,
    val deviceNameInput: String = "",
    val isDeepLinkFlow: Boolean = false,
    val isSubmitting: Boolean = false,
    val isPolling: Boolean = false,
    val remainingSeconds: Int? = null,
    val statusMessage: String? = null,
    val errorMessage: String? = null,
    val isCompleted: Boolean = false,
)

/**
 * Layer-3 `MochySheetScaffold` 3-step machine pairing wizard displaying formatted `ABCD-EFGH`
 * code via [PairingCodeFormatter], copyable install/pair command, host fingerprint verification,
 * and live polling/countdown status (`ENV-02`).
 */
@Composable
fun PairingSheet(
    visible: Boolean,
    state: PairingSheetState,
    onCodeChange: (String) -> Unit,
    onVerifyCode: (formattedCode: String) -> Unit,
    onDeviceNameChange: (String) -> Unit,
    onConfirmPair: () -> Unit,
    onBackStep: () -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    onCopyCommand: ((String) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val context = LocalContext.current
    val formattedCode = remember(state.rawCode) {
        PairingCodeFormatter.normalizeAndFormat(state.rawCode)
    }

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "添加设备",
        escapePriority = EscapePriority.FULL_SCREEN_OVERLAY,
    ) {
        MochyPageHeader(
            title = "添加设备",
            subtitle = stepSubtitle(state.step),
            applyStatusBarPadding = false,
            actions = {
                MochyButton(
                    text = if (state.isCompleted) "完成" else "取消",
                    onClick = onDismiss,
                    variant = MochyButtonVariant.Ghost,
                    size = MochyButtonSize.Sm,
                )
            },
        )

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 16.dp, end = 16.dp, bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            if (!state.errorMessage.isNullOrBlank()) {
                val errShape = RoundedCornerShape(MochyRadius.Md)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(errShape)
                        .background(tokens.dangerSoft, errShape)
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyHugeicon(name = MochyIconName.AlertCircle, tint = tokens.dangerInk, size = 15.dp)
                    MochyText(
                        text = state.errorMessage,
                        style = MochyTheme.typography.caption,
                        color = tokens.dangerInk,
                    )
                }
            }

            when (state.step) {
                PairingStep.ENTER_CODE -> EnterCodeStepBody(
                    state = state,
                    formattedCode = formattedCode,
                    onCodeChange = { input ->
                        onCodeChange(PairingCodeFormatter.normalizeAndFormat(input))
                    },
                    onVerifyCode = { onVerifyCode(formattedCode) },
                    onCopy = { cmd ->
                        if (onCopyCommand != null) {
                            onCopyCommand(cmd)
                        } else {
                            MediaShareSaver.copyTextToClipboard(context, "Mochy Pair Command", cmd)
                        }
                    },
                )

                PairingStep.CONFIRM_HOST -> ConfirmHostStepBody(
                    state = state,
                    formattedCode = formattedCode,
                    onDeviceNameChange = onDeviceNameChange,
                    onBackStep = onBackStep,
                    onConfirmPair = onConfirmPair,
                )

                PairingStep.POLLING_ONLINE -> PollingOnlineStepBody(
                    state = state,
                    formattedCode = formattedCode,
                    onDismiss = onDismiss,
                )
            }
        }
    }
}

private fun stepSubtitle(step: PairingStep): String = when (step) {
    PairingStep.ENTER_CODE -> "步骤 1 / 3 · 输入配对码"
    PairingStep.CONFIRM_HOST -> "步骤 2 / 3 · 核对主机指纹"
    PairingStep.POLLING_ONLINE -> "步骤 3 / 3 · 等待终端上线"
}
