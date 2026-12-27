package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.DeviceOsTag
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxRuntimeState

@Composable
internal fun EnvSectionHeader(title: String) {
    MochyText(
        text = title,
        style = MochyTheme.typography.metaMedium,
        color = MochyTheme.tokens.ink3,
        modifier = Modifier.padding(start = 8.dp, top = 8.dp, bottom = 4.dp),
    )
}

@Composable
internal fun EnvironmentOptionRow(
    title: String,
    subtitle: String,
    icon: MochyIconName,
    lampState: StatusLampState?,
    selected: Boolean,
    onClick: () -> Unit,
    trailingBadge: String? = null,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (selected) tokens.selectedSurface else tokens.surfaceTool

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 48.dp)
            .clip(shape)
            .background(bg, shape)
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = icon, tint = if (selected) tokens.accentInk else tokens.ink2, size = 18.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (lampState != null) StatusLamp(state = lampState)
                MochyText(
                    text = title,
                    style = MochyTheme.typography.bodyMedium,
                    color = if (selected) tokens.accentInk else tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            MochyText(
                text = subtitle,
                style = MochyTheme.typography.caption,
                color = tokens.ink3,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (!trailingBadge.isNullOrBlank()) {
            MochyBadge(text = trailingBadge, variant = MochyBadgeVariant.Run)
        }
        if (selected) {
            MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 15.dp)
        }
    }
}

@Composable
internal fun PairedMachineOptionRow(
    machine: PairedMachine,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val shape = RoundedCornerShape(MochyRadius.Md)
    val bg = if (selected) tokens.selectedSurface else tokens.surfaceTool

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .clip(shape)
            .background(bg, shape)
            .mochyClickable(
                role = Role.RadioButton,
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(horizontal = 10.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = MochyIconName.Laptop,
            tint = if (selected) tokens.accentInk else tokens.ink2,
            size = 18.dp,
        )
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                StatusLamp(state = if (machine.online) StatusLampState.Ok else StatusLampState.Offline)
                MochyText(
                    text = machine.effectiveDisplayName,
                    style = MochyTheme.typography.bodyMedium,
                    color = if (selected) tokens.accentInk else tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
            }
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                DeviceOsTag(
                    os = machine.os,
                    arch = machine.arch,
                    contentColor = tokens.ink2,
                    backgroundColor = tokens.fill1,
                )
                MochyText(
                    text = machine.hardwareSummary ?: if (machine.online) "在线" else "离线",
                    style = MochyTheme.typography.meta,
                    color = tokens.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (selected) {
            MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 15.dp)
        }
    }
}

internal fun sandboxLampState(state: SandboxRuntimeState): StatusLampState = when (state) {
    SandboxRuntimeState.RUNNING -> StatusLampState.Ok
    SandboxRuntimeState.STARTING -> StatusLampState.Run
    SandboxRuntimeState.SLEEPING,
    SandboxRuntimeState.STOPPING,
    SandboxRuntimeState.DESTROYED,
    -> StatusLampState.Offline
}

internal fun sandboxStateLabel(state: SandboxRuntimeState): String = when (state) {
    SandboxRuntimeState.RUNNING -> "运行中"
    SandboxRuntimeState.STARTING -> "启动中"
    SandboxRuntimeState.SLEEPING -> "休眠中"
    SandboxRuntimeState.STOPPING -> "停止中"
    SandboxRuntimeState.DESTROYED -> "已释放"
}
