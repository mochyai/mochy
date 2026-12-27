package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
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
import com.mochy.android.designsystem.brands.BrandMark
import com.mochy.android.designsystem.brands.ChannelIconResolver
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.stores.SettingsStore

/**
 * Section 5 — Provider channels list with `BrandMark` vendor icons, channel presets, live probe
 * action & status badge, CRUD sheet (`ChannelEditorSheet`), and atomic `BindingSheet`.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ChannelsBindingsPage(
    settingsStore: SettingsStore,
    onOpenEditor: (SettingsEditorRoute) -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by settingsStore.state.collectAsStateWithLifecycle()
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    var pendingDelete by remember { mutableStateOf<ChannelConfig?>(null) }

    val enabledChannels = remember(state.channels) { state.channels.filter { it.enabled }.sortedBy { it.priority } }
    val disabledChannels = remember(state.channels) { state.channels.filter { !it.enabled }.sortedBy { it.priority } }

    fun triggerProbe(channel: ChannelConfig) {
        settingsStore.probeChannel(
            request = ChannelProbeRequest(channel = channel.id, baseUrl = null, formats = emptyList()),
            targetKey = channel.id,
        )
    }

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            val statusMsg = state.errorMessage ?: state.statusMessage
            if (!statusMsg.isNullOrBlank()) {
                item(key = "banner") {
                    SettingsStatusBanner(
                        message = statusMsg,
                        isError = !state.errorMessage.isNullOrBlank(),
                        onDismiss = settingsStore::clearMessages,
                    )
                }
            }

            item(key = "actions_bar") {
                Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    MochyButton(
                        text = "添加渠道",
                        onClick = { onOpenEditor(SettingsEditorRoute.ChannelEditor(initialChannel = null, preset = null)) },
                        variant = MochyButtonVariant.Primary,
                        size = MochyButtonSize.Md,
                        leadingIcon = { MochyHugeicon(MochyIconName.Plus, tokens.btnPrimaryFg, size = 15.dp) },
                    )
                    if (state.models.isNotEmpty()) {
                        MochyButton(
                            text = "模型绑定优先级",
                            onClick = { onOpenEditor(SettingsEditorRoute.BindingEditor(state.models.first())) },
                            variant = MochyButtonVariant.Quiet,
                            size = MochyButtonSize.Md,
                            leadingIcon = { MochyHugeicon(MochyIconName.Link, tokens.ink, size = 15.dp) },
                        )
                    }
                }
            }

            if (state.channelPresets.isNotEmpty()) {
                item(key = "presets") {
                    MochySettingsGroup(title = "快速添加预设服务商") {
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            state.channelPresets.forEach { preset ->
                                ChannelPresetPill(
                                    preset = preset,
                                    onClick = {
                                        onOpenEditor(SettingsEditorRoute.ChannelEditor(initialChannel = null, preset = preset))
                                    },
                                )
                            }
                        }
                    }
                }
            }

            item(key = "enabled_header") {
                MochyText(
                    text = "已启用 · 按顺序尝试 (${enabledChannels.size})",
                    style = typography.caption,
                    color = tokens.ink3,
                    modifier = Modifier.padding(horizontal = 4.dp),
                )
            }

            if (enabledChannels.isEmpty()) {
                item(key = "no_enabled") {
                    MochyText(
                        text = if (state.isLoading) "正在加载渠道列表…" else "暂无已启用的渠道。",
                        style = typography.caption,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
            } else {
                items(enabledChannels, key = { it.id }) { channel ->
                    ChannelListRow(
                        channel = channel,
                        probeResult = state.probes[channel.id]?.result,
                        onEdit = { onOpenEditor(SettingsEditorRoute.ChannelEditor(initialChannel = channel, preset = null)) },
                        onProbe = { triggerProbe(channel) },
                        onRequestDelete = { pendingDelete = channel },
                    )
                }
            }

            if (disabledChannels.isNotEmpty()) {
                item(key = "disabled_header") {
                    MochyText(
                        text = "未启用 (${disabledChannels.size})",
                        style = typography.caption,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
                items(disabledChannels, key = { "disabled_${it.id}" }) { channel ->
                    ChannelListRow(
                        channel = channel,
                        probeResult = state.probes[channel.id]?.result,
                        onEdit = { onOpenEditor(SettingsEditorRoute.ChannelEditor(initialChannel = channel, preset = null)) },
                        onProbe = { triggerProbe(channel) },
                        onRequestDelete = { pendingDelete = channel },
                    )
                }
            }
        }

        val delChannel = pendingDelete
        MochyConfirmDialog(
            visible = delChannel != null,
            title = "删除渠道「${delChannel?.name.orEmpty()}」？",
            body = "删除后使用此渠道的模型将自动切换至其他可用渠道。",
            confirmLabel = "删除渠道",
            isDanger = true,
            onConfirm = {
                val target = pendingDelete
                pendingDelete = null
                if (target != null) settingsStore.deleteChannel(target.id, target.version)
            },
            onDismissRequest = { pendingDelete = null },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ChannelListRow(
    channel: ChannelConfig,
    probeResult: ChannelProbeResult?,
    onEdit: () -> Unit,
    onProbe: () -> Unit,
    onRequestDelete: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val vendor = remember(channel) {
        ChannelIconResolver.resolve(channel.name, channel.baseUrl, channel.presetId, channel.isOfficialEndpoint)
    }
    val host = remember(channel.baseUrl) { ServerUrlNormalizer.displayHost(channel.baseUrl) }
    val lampState = when {
        channel.machineOffline -> StatusLampState.Warn
        !channel.enabled -> StatusLampState.Offline
        probeResult != null && (!probeResult.reachable || !probeResult.isAuthValid) -> StatusLampState.Danger
        else -> StatusLampState.Ok
    }

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .mochyClickable(feedback = MochyPressFeedback.RaisedNeutralFill, shape = shape, onClick = onEdit)
            .padding(start = 12.dp, end = 6.dp, top = 10.dp, bottom = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (vendor != null) {
            BrandMark(vendor = vendor, isDark = tokens.isDark, size = 32.dp, isTile = true, tileLineColor = tokens.line)
        } else {
            Box(
                modifier = Modifier
                    .size(32.dp)
                    .clip(RoundedCornerShape(MochyRadius.Md))
                    .background(tokens.fill2, RoundedCornerShape(MochyRadius.Md)),
                contentAlignment = Alignment.Center,
            ) {
                MochyHugeicon(name = MochyIconName.Server, tint = tokens.ink2, size = 16.dp)
            }
        }

        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                MochyText(
                    text = channel.name,
                    style = typography.bodyMedium,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (channel.isOfficialEndpoint) MochyBadge(text = "官方", variant = MochyBadgeVariant.Brand)
                if (channel.serverManaged) MochyBadge(text = "服务端配置", variant = MochyBadgeVariant.Neutral)
            }

            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                StatusLamp(state = lampState)
                MochyText(
                    text = "$host · ${channel.linkedModelCount} 个模型",
                    style = typography.caption,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }

            FlowRow(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (channel.unlinkedCount > 0) {
                    MochyBadge(text = "${channel.unlinkedCount} 个未关联", variant = MochyBadgeVariant.Warn)
                }
                val balance = channel.balance
                if (balance != null) {
                    val balText = if (balance.exhausted) "余额不足" else balance.displayText
                    if (balText.isNotBlank()) {
                        MochyBadge(
                            text = balText,
                            variant = if (balance.exhausted) MochyBadgeVariant.Danger else MochyBadgeVariant.Neutral,
                        )
                    }
                }
                if (probeResult != null) ChannelProbeBadge(probeResult)
            }
        }

        MochyIconButton(onClick = onProbe, contentDescription = "探测渠道连通性", size = MochyIconButtonSize.Sm) {
            MochyHugeicon(name = MochyIconName.Activity, tint = tokens.accentInk, size = 16.dp)
        }
        if (!channel.serverManaged) {
            MochyIconButton(
                onClick = onRequestDelete,
                contentDescription = "删除渠道 ${channel.name}",
                size = MochyIconButtonSize.Sm,
            ) {
                MochyHugeicon(name = MochyIconName.Trash2, tint = tokens.ink3, size = 16.dp)
            }
        }
    }
}
