package com.mochy.android.shared.serverconnect

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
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
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerUrlNormalizer

@Composable
internal fun LocalDesktopBlockCard() {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.warnSoft, shape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = MochyIconName.Monitor, tint = tokens.warnInk, size = 15.dp)
            MochyText(
                text = "当前服务为桌面本机模式，未开启远程登录",
                style = typography.bodyMedium,
                color = tokens.warnInk,
            )
        }
        MochyText(
            text = "桌面版仅监听本机回环地址，未启用远程鉴权。请在单机或云端服务器启用内置密码或 OIDC 登录后再连接。",
            style = typography.caption,
            color = tokens.ink2,
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ProbedCapabilitiesCard(
    origin: String,
    capabilities: DeploymentCapabilities,
    isSigningIn: Boolean,
    onStartSignIn: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val hostLabel = remember(origin) { ServerUrlNormalizer.displayHost(origin) }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            StatusLamp(state = StatusLampState.Ok, size = StatusLampSize.Large)
            MochyText(
                text = hostLabel,
                style = typography.bodyMedium,
                color = tokens.ink,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            MochyBadge(
                text = capabilities.formDisplayLabel,
                variant = MochyBadgeVariant.Brand,
            )
        }

        MochyText(
            text = "鉴权方式：${capabilities.identityDisplayLabel}",
            style = typography.caption,
            color = tokens.ink2,
        )

        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (capabilities.showCloudSpaceTab) MochyChip(text = "文件空间")
            if (capabilities.showEnvironmentsTab) MochyChip(text = "运行环境")
            if (capabilities.push) MochyBadge(text = "推送", variant = MochyBadgeVariant.Ok)
            if (capabilities.webSearch) MochyChip(text = "联网搜索")
            if (capabilities.memory) MochyChip(text = "记忆")
        }

        MochyButton(
            text = if (isSigningIn) "正在跳转登录…" else "前往登录",
            onClick = onStartSignIn,
            variant = MochyButtonVariant.Primary,
            size = MochyButtonSize.Large,
            enabled = !isSigningIn,
            fullWidth = true,
            leadingIcon = {
                MochyHugeicon(
                    name = MochyIconName.Lock,
                    tint = tokens.btnPrimaryFg,
                    size = 16.dp,
                )
            },
        )
    }
}
