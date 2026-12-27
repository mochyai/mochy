package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ExternalLinkOpenMode
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.shared.feedback.LocalAmbientSoundEngine
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.GeneralSettingsDraft
import com.mochy.android.stores.state.SettingsDraftSlots
import java.time.ZoneId
import kotlinx.coroutines.launch

/**
 * Section 3 — Live-wired reading & tool call toggles, Android native haptics/ambient-sound/push
 * toggles, routing policy draft fields, experience recording consent, and IANA timezone sync.
 */
@Composable
internal fun GeneralFeaturesPage(
    preferencesStore: PreferencesStore,
    settingsStore: SettingsStore,
    saveController: SettingsSaveController,
    discardSignal: Int,
    modifier: Modifier = Modifier,
) {
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()
    val settingsState by settingsStore.state.collectAsStateWithLifecycle()
    val display = prefsState.display
    val serverPrefs = prefsState.serverSynced
    val tactile = LocalTactileEngine.current
    val ambientSound = LocalAmbientSoundEngine.current
    val scope = rememberCoroutineScope()

    val deviceZoneId = remember { ZoneId.systemDefault().id }
    val syncedZoneId = prefsState.timeZone
    val policyLoaded = settingsState.hasLoadedAccountPolicy
    val basePolicy = settingsState.routingPolicy ?: RoutingPolicy(manualChannelSwitch = serverPrefs.manualChannelSwitch)

    val activeDraft = settingsState.generalDraft
    val stickyTtlText = activeDraft?.stickyTtlText ?: basePolicy.stickyTtlSec.toString()
    val slowTtftText = activeDraft?.slowTtftText ?: basePolicy.slowTtftSec.toString()
    val firstFrameText = activeDraft?.firstFrameText ?: basePolicy.firstFrameTimeoutSec.toString()
    val slowAction = activeDraft?.slowAction ?: basePolicy.slowTtftAction

    fun updateDraft(
        sticky: String = stickyTtlText,
        slow: String = slowTtftText,
        firstFrame: String = firstFrameText,
        action: String = slowAction,
    ) {
        if (!policyLoaded) return
        saveController.markEdited()
        val nextDraft = GeneralSettingsDraft(
            stickyTtlText = sticky,
            slowTtftText = slow,
            firstFrameText = firstFrame,
            slowAction = action,
        )
        val matchesBase = !nextDraft.isDirtyAgainst(basePolicy)
        // Retain explicit user edits while a save is in flight so mid-save reverts are not dropped.
        settingsStore.updateGeneralDraft(if (matchesBase && !settingsState.isSaving) null else nextDraft)
    }

    val stickySec = stickyTtlText.toIntOrNull()
    val slowSec = slowTtftText.toIntOrNull()
    val firstFrameSec = firstFrameText.toIntOrNull()
    val draftPolicy = if (stickySec != null && slowSec != null && firstFrameSec != null) {
        RoutingPolicy(
            manualChannelSwitch = serverPrefs.manualChannelSwitch,
            stickyTtlSec = stickySec.coerceAtLeast(0),
            slowTtftSec = slowSec.coerceAtLeast(0),
            slowTtftAction = slowAction,
            firstFrameTimeoutSec = firstFrameSec.coerceAtLeast(0),
        )
    } else {
        null
    }

    val policyError = when {
        stickySec == null || slowSec == null || firstFrameSec == null -> "路由时长必须为非负整数秒"
        draftPolicy != null && !draftPolicy.isValidTimeoutOrdering -> "首字超时红线必须大于慢首字响应阈值"
        else -> null
    }
    val policyDirty = policyLoaded && (
        stickyTtlText != basePolicy.stickyTtlSec.toString() ||
            slowTtftText != basePolicy.slowTtftSec.toString() ||
            firstFrameText != basePolicy.firstFrameTimeoutSec.toString() ||
            slowAction != basePolicy.slowTtftAction
        )

    LaunchedEffect(policyLoaded, policyDirty, policyError, draftPolicy, discardSignal) {
        saveController.isDirty = policyDirty
        if (!saveController.isServerError || policyError != null || !policyDirty) {
            saveController.validationError = if (policyDirty) policyError else null
        }
        settingsStore.markDirty(policyDirty)
        val boundInstance = saveController.activeInstanceId
        saveController.onSaveAction = {
            if (policyLoaded && draftPolicy != null && policyError == null) {
                val submittedRev = settingsStore.state.value.draftRevisionFor(SettingsDraftSlots.GENERAL)
                val boundSubmit = saveController.beginSubmit(boundInstance)
                settingsStore.updateRoutingPolicy(
                    policy = draftPolicy,
                    submittedDraftRevision = submittedRev,
                    onComplete = { ok, err ->
                        if (saveController.isCurrentSubmission(boundInstance, boundSubmit) && !ok) {
                            saveController.showSaveError(err)
                        }
                    },
                )
            }
        }
        saveController.onDiscardAction = {
            settingsStore.updateGeneralDraft(null)
        }
    }

    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(24.dp),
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

        item(key = "reading_group") {
            MochySettingsGroup(title = "消息阅读") {
                MochySettingsPillRow(
                    title = "次要长内容",
                    subtitle = "控制思考过程等辅助内容的展开方式",
                    options = listOf(MochyPillOption(false, "始终展开"), MochyPillOption(true, "自动折叠")),
                    selectedValue = display.secondaryLongContentAutoCollapse,
                    onSelect = { v -> preferencesStore.updateDisplay { it.copy(secondaryLongContentAutoCollapse = v) } },
                )
                MochySettingsPillRow(
                    title = "思考标题",
                    options = listOf(MochyPillOption(false, "简洁"), MochyPillOption(true, "带标题")),
                    selectedValue = display.reasoningShowHeader,
                    onSelect = { v -> preferencesStore.updateDisplay { it.copy(reasoningShowHeader = v) } },
                )
                MochySettingsSwitchRow(
                    title = "消息时间",
                    subtitle = "在气泡旁展示消息发送时间戳",
                    checked = !display.hideTimestamp,
                    onCheckedChange = { show -> preferencesStore.updateDisplay { it.copy(hideTimestamp = !show) } },
                )
            }
        }

        item(key = "tools_group") {
            MochySettingsGroup(title = "工具调用") {
                MochySettingsPillRow(
                    title = "工具调用样式",
                    options = listOf(MochyPillOption(true, "简洁"), MochyPillOption(false, "经典")),
                    selectedValue = display.toolCallCompact,
                    onSelect = { v -> preferencesStore.updateDisplay { it.copy(toolCallCompact = v) } },
                )
                MochySettingsSwitchRow(
                    title = "合并工具调用",
                    subtitle = "连续调用以一组摘要展示",
                    checked = display.mergeToolCalls,
                    onCheckedChange = { v -> preferencesStore.updateDisplay { it.copy(mergeToolCalls = v) } },
                )
                MochySettingsSwitchRow(
                    title = "流式工具自动展开",
                    subtitle = "展开末尾连续运行中的工具，完成后自动收起",
                    checked = display.autoExpandStreamingTools,
                    onCheckedChange = { v -> preferencesStore.updateDisplay { it.copy(autoExpandStreamingTools = v) } },
                )
            }
        }

        item(key = "native_device_group") {
            MochySettingsGroup(title = "本设备") {
                MochySettingsSwitchRow(
                    title = "触感反馈",
                    subtitle = "仅在发送、换档、吸附与状态边界触发轻震动",
                    checked = display.hapticsEnabled,
                    onCheckedChange = { enabled ->
                        tactile?.setEnabled(enabled)
                        preferencesStore.updateDisplay { it.copy(hapticsEnabled = enabled) }
                    },
                )
                MochySettingsSwitchRow(
                    title = "环境微音效",
                    subtitle = "自动遵循静音模式，不打断音乐或播客",
                    checked = display.ambientSoundEnabled,
                    onCheckedChange = { enabled ->
                        ambientSound?.setEnabled(enabled)
                        preferencesStore.updateDisplay { it.copy(ambientSoundEnabled = enabled) }
                    },
                )
                MochySettingsSwitchRow(
                    title = "推送与实时进度通知",
                    subtitle = "接收运行完成提醒与 Android 实时进度通知",
                    checked = display.pushNotificationsEnabled,
                    onCheckedChange = { v -> preferencesStore.updateDisplay { it.copy(pushNotificationsEnabled = v) } },
                )
                MochySettingsPillRow(
                    title = "外部链接",
                    options = listOf(
                        MochyPillOption(ExternalLinkOpenMode.IN_APP_CUSTOM_TAB, "应用内打开"),
                        MochyPillOption(ExternalLinkOpenMode.SYSTEM_BROWSER, "系统浏览器"),
                    ),
                    selectedValue = display.externalLinkOpenMode,
                    onSelect = { v -> preferencesStore.updateDisplay { it.copy(externalLinkOpenMode = v) } },
                )
                TimeZoneSyncRow(
                    deviceZoneId = deviceZoneId,
                    syncedZoneId = syncedZoneId,
                    isSaving = prefsState.isSaving,
                    onSyncNow = { scope.launch { preferencesStore.syncTimeZone(deviceZoneId) } },
                )
            }
        }

        item(key = "routing_group") {
            MochySettingsGroup(title = "渠道切换与路由策略") {
                MochySettingsPillRow(
                    title = "渠道切换",
                    options = listOf(MochyPillOption(false, "自动"), MochyPillOption(true, "手动")),
                    selectedValue = serverPrefs.manualChannelSwitch,
                    onSelect = { manual -> preferencesStore.updateServerPreferencesAsync(manualChannelSwitch = manual) },
                )
                MochySettingsSwitchRow(
                    title = "会话标题总结",
                    subtitle = "首轮对话后自动总结简短会话标题",
                    checked = serverPrefs.titleSummaryEnabled,
                    onCheckedChange = { v -> preferencesStore.updateServerPreferencesAsync(titleSummaryEnabled = v) },
                )
                DurationInputRow("缓存粘性窗口（秒）", stickyTtlText, enabled = policyLoaded) { updateDraft(sticky = it) }
                DurationInputRow("慢首字响应阈值（秒，0 为关闭）", slowTtftText, enabled = policyLoaded) { updateDraft(slow = it) }
                MochySettingsPillRow(
                    title = "慢首字处理方式",
                    subtitle = if (serverPrefs.manualChannelSwitch || (slowSec ?: 0) <= 0) {
                        "仅在自动切换且开启慢首字阈值时生效"
                    } else {
                        null
                    },
                    options = listOf(MochyPillOption("prompt", "提示手动切换"), MochyPillOption("auto", "自动切换")),
                    selectedValue = slowAction,
                    onSelect = { updateDraft(action = it) },
                    enabled = policyLoaded && !serverPrefs.manualChannelSwitch && (slowSec ?: 0) > 0,
                )
                DurationInputRow("首字超时红线（秒）", firstFrameText, enabled = policyLoaded) { updateDraft(firstFrame = it) }
            }
        }

        item(key = "privacy_group") {
            MochySettingsGroup(title = "隐私与诊断") {
                MochySettingsSwitchRow(
                    title = "参与体验改进计划",
                    subtitle = "记录匿名诊断指标帮助改进路由与工具稳定性",
                    checked = serverPrefs.experienceImprovementEnabled,
                    enabled = !prefsState.isSaving,
                    onCheckedChange = { v ->
                        preferencesStore.updateServerPreferencesAsync(experienceImprovementEnabled = v)
                    },
                )
            }
        }
    }
}

@Composable
private fun TimeZoneSyncRow(
    deviceZoneId: String,
    syncedZoneId: String,
    isSaving: Boolean,
    onSyncNow: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val inSync = syncedZoneId == deviceZoneId

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 4.dp)
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(horizontal = 12.dp, vertical = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(text = "时区同步", style = typography.body, color = tokens.ink)
            MochyText(
                text = "本机 $deviceZoneId · 服务端 ${syncedZoneId.ifBlank { "未同步" }}",
                style = typography.metaMono,
                color = tokens.ink2,
            )
        }
        MochyButton(
            text = if (inSync) "已同步" else "同步本机",
            onClick = onSyncNow,
            variant = if (inSync) MochyButtonVariant.Ghost else MochyButtonVariant.Quiet,
            size = MochyButtonSize.Sm,
            enabled = !isSaving,
            leadingIcon = {
                MochyHugeicon(
                    name = if (inSync) MochyIconName.Check else MochyIconName.RefreshCw,
                    tint = if (inSync) tokens.okInk else tokens.ink,
                    size = 14.dp,
                )
            },
        )
    }
}

@Composable
private fun DurationInputRow(
    label: String,
    value: String,
    enabled: Boolean = true,
    onValueChange: (String) -> Unit,
) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 8.dp, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        MochyText(text = label, style = MochyTheme.typography.captionMedium, color = MochyTheme.tokens.inkSoft)
        MochySurfaceInput(
            value = value,
            onValueChange = { raw -> onValueChange(raw.filter(Char::isDigit).take(5)) },
            enabled = enabled,
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
        )
    }
}
