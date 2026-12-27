package com.mochy.android.shared.serverconnect

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Saved multi-server profile list displaying the active server checkmark on neutral
 * `tokens.selectedSurface` (`fill2`), quick switching, and confirmed removal (`NAV-04`).
 */
@Composable
fun SavedServersSection(
    servers: List<ServerProfile>,
    activeServerId: String?,
    onSelectServer: (ServerProfile) -> Unit,
    onRemoveServer: (ServerProfile) -> Unit,
    modifier: Modifier = Modifier,
    title: String = "已保存的服务器",
) {
    if (servers.isEmpty()) return
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    var pendingRemoval by remember { mutableStateOf<ServerProfile?>(null) }

    Column(
        modifier = modifier.fillMaxWidth(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        MochyText(
            text = title,
            style = typography.caption,
            color = tokens.ink3,
            modifier = Modifier.padding(horizontal = 4.dp),
        )

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            servers.forEach { profile ->
                val isActive = profile.id == activeServerId
                SavedServerRow(
                    profile = profile,
                    isActive = isActive,
                    onClick = {
                        if (!isActive) {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        }
                        onSelectServer(profile)
                    },
                    onRequestRemove = { pendingRemoval = profile },
                )
            }
        }
    }

    val target = pendingRemoval
    MochyConfirmDialog(
        visible = target != null,
        title = "移除服务器？",
        body = target?.let { "将从本机移除「${it.effectiveLabel}」的连接档案及已保存凭据。" },
        confirmLabel = "移除",
        isDanger = true,
        onConfirm = {
            val confirmed = pendingRemoval
            pendingRemoval = null
            if (confirmed != null) {
                onRemoveServer(confirmed)
            }
        },
        onDismissRequest = { pendingRemoval = null },
    )
}

@Composable
private fun SavedServerRow(
    profile: ServerProfile,
    isActive: Boolean,
    onClick: () -> Unit,
    onRequestRemove: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val hostText = remember(profile.baseUrl) { ServerUrlNormalizer.displayHost(profile.baseUrl) }
    val subtitle = remember(hostText, profile.lastUserLabel) {
        listOfNotNull(
            hostText.takeIf { it.isNotBlank() && it != profile.effectiveLabel },
            profile.lastUserLabel?.takeIf { it.isNotBlank() },
        ).joinToString(" · ").ifBlank { hostText }
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 52.dp)
            .clip(shape)
            .background(if (isActive) tokens.selectedSurface else tokens.fill1, shape)
            .mochyClickable(
                feedback = MochyPressFeedback.NeutralFill,
                shape = shape,
                onClick = onClick,
            )
            .padding(start = 14.dp, end = 6.dp, top = 8.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(2.dp),
        ) {
            MochyText(
                text = profile.effectiveLabel,
                style = typography.bodyMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (subtitle.isNotBlank()) {
                MochyText(
                    text = subtitle,
                    style = typography.caption,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        if (isActive) {
            MochyHugeicon(
                name = MochyIconName.Check,
                tint = tokens.accentInk,
                size = 16.dp,
                contentDescription = "当前已连接",
            )
        }

        MochyIconButton(
            onClick = onRequestRemove,
            contentDescription = "移除服务器 ${profile.effectiveLabel}",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(
                name = MochyIconName.Trash2,
                tint = tokens.ink3,
                size = 16.dp,
            )
        }
    }
}
