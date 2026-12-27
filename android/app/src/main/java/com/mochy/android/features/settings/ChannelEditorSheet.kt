package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.asPaddingValues
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.BrandMark
import com.mochy.android.designsystem.brands.ChannelIconResolver
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelPreset
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.state.SettingsChannelDraft

private val SUPPORTED_REQUEST_FORMATS: List<Pair<String, String>> = listOf(
    "openai" to "OpenAI Chat",
    "openairesponses" to "OpenAI Responses",
    "anthropic" to "Anthropic",
    "google" to "Gemini",
    "ollama" to "Ollama",
    "newapi" to "New API",
    "openrouter" to "OpenRouter",
)

/**
 * Full-screen pushed stack page for creating or editing provider channels with keyboard-safe
 * scrolling, `MochySaveBar` dirty tracking, and live connectivity probing.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun ChannelEditorPage(
    draft: SettingsChannelDraft,
    initialChannel: ChannelConfig?,
    preset: ChannelPreset?,
    probeResult: ChannelProbeResult?,
    isSaving: Boolean,
    isProbing: Boolean,
    saveController: SettingsSaveController,
    showMasterToggle: Boolean = false,
    onBack: () -> Unit,
    onProbe: (ChannelProbeRequest, targetKey: String, draftInstanceId: String) -> Unit,
    onSave: (
        request: ChannelMutationRequest,
        channelId: String?,
        submittedApiKey: String?,
        selectedRemoteModels: Set<String>,
    ) -> Unit,
    onDraftChange: (SettingsChannelDraft) -> Unit,
    onDiscardDraft: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val currentOnSave by rememberUpdatedState(onSave)
    val currentOnDiscardDraft by rememberUpdatedState(onDiscardDraft)
    val isEdit = draft.isEdit
    val readOnlyManaged = draft.readOnlyManaged

    val isDirty = !readOnlyManaged && (
        draft.isDirty ||
            (!draft.isEdit && (draft.nameInput.isNotBlank() || draft.baseUrlInput.isNotBlank()))
        )
    val validationError = when {
        readOnlyManaged -> null
        isDirty && draft.nameInput.isBlank() -> "请输入渠道名称"
        isDirty && draft.baseUrlInput.isBlank() -> "请输入接口地址（Base URL）"
        else -> null
    }

    LaunchedEffect(isDirty, validationError, draft) {
        saveController.isDirty = isDirty
        if (!saveController.isServerError || validationError != null) {
            saveController.validationError = validationError
        }
        saveController.onSaveAction = if (!readOnlyManaged && validationError == null) {
            {
                currentOnSave(
                    ChannelMutationRequest(
                        name = draft.nameInput.trim(),
                        baseUrl = draft.baseUrlInput.trim(),
                        formats = draft.selectedFormats,
                        apiKey = draft.apiKeyInput.trim().takeIf { it.isNotEmpty() },
                        inlineImages = draft.inlineImages,
                        version = draft.resourceVersion,
                    ),
                    draft.resourceId,
                    draft.apiKeyInput.takeIf { it.isNotEmpty() },
                    draft.selectedRemoteModels,
                )
            }
        } else {
            null
        }
        saveController.onDiscardAction = { currentOnDiscardDraft() }
    }

    fun updateField(transform: (SettingsChannelDraft) -> SettingsChannelDraft) {
        saveController.markEdited()
        onDraftChange(transform(draft))
    }

    val previewVendor = remember(draft.nameInput, draft.baseUrlInput, initialChannel, preset) {
        ChannelIconResolver.resolve(
            name = draft.nameInput,
            baseUrl = draft.baseUrlInput,
            presetId = initialChannel?.presetId ?: preset?.id,
            isOfficial = initialChannel?.isOfficialEndpoint == true,
        )
    }
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    val navBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()

    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = if (isEdit) "编辑渠道" else "新建渠道",
            subtitle = if (readOnlyManaged) "服务端托管配置（只读）" else draft.initialBaseUrl.takeIf { isEdit },
            onBack = onBack,
            applyStatusBarPadding = !isRegularShell,
            leadingNavContent = if (showMasterToggle) {
                { RegularCollapsedGlassNavCapsule() }
            } else {
                null
            },
            leadingContent = previewVendor?.let { vendor ->
                {
                    BrandMark(
                        vendor = vendor,
                        isDark = tokens.isDark,
                        size = 24.dp,
                        isTile = true,
                        tileLineColor = tokens.line,
                    )
                }
            },
        )

        Box(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .imePadding()
                .verticalScroll(rememberScrollState()),
            contentAlignment = Alignment.TopCenter,
        ) {
            Column(
                modifier = Modifier
                    .padding(horizontal = SETTINGS_CONTENT_HORIZONTAL_PADDING)
                    .widthIn(max = SETTINGS_CONTENT_MAX_WIDTH)
                    .fillMaxWidth()
                    .padding(top = 8.dp, bottom = navBottom + 112.dp),
                verticalArrangement = Arrangement.spacedBy(16.dp),
            ) {
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    MochyText(text = "渠道名称", style = typography.captionMedium, color = tokens.inkSoft)
                    MochySurfaceInput(
                        value = draft.nameInput,
                        onValueChange = { next -> updateField { it.copy(nameInput = next) } },
                        placeholder = "例如：OpenRouter",
                        readOnly = readOnlyManaged,
                    )
                }

                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    MochyText(text = "接口地址（Base URL）", style = typography.captionMedium, color = tokens.inkSoft)
                    MochySurfaceInput(
                        value = draft.baseUrlInput,
                        onValueChange = { next -> updateField { it.copy(baseUrlInput = next) } },
                        placeholder = "https://api.example.com/v1",
                        readOnly = readOnlyManaged,
                        textStyle = typography.codeSmall,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, autoCorrectEnabled = false),
                    )
                }

                if (!readOnlyManaged) {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        MochyText(
                            text = if (isEdit) "API Key（留空保持不变）" else "API Key",
                            style = typography.captionMedium,
                            color = tokens.inkSoft,
                        )
                        MochySurfaceInput(
                            value = draft.apiKeyInput,
                            onValueChange = { next -> updateField { it.copy(apiKeyInput = next) } },
                            placeholder = "sk-...",
                            textStyle = typography.codeSmall,
                            visualTransformation = if (draft.showApiKey) VisualTransformation.None else PasswordVisualTransformation(),
                            trailingIcon = {
                                MochyIconButton(
                                    onClick = { onDraftChange(draft.copy(showApiKey = !draft.showApiKey)) },
                                    contentDescription = if (draft.showApiKey) "隐藏密钥" else "显示密钥",
                                    size = MochyIconButtonSize.Sm,
                                ) {
                                    MochyHugeicon(
                                        name = if (draft.showApiKey) MochyIconName.EyeOff else MochyIconName.Eye,
                                        tint = tokens.ink3,
                                        size = 15.dp,
                                    )
                                }
                            },
                        )
                    }
                }

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    MochyText(text = "请求协议格式", style = typography.captionMedium, color = tokens.inkSoft)
                    FlowRow(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        SUPPORTED_REQUEST_FORMATS.forEach { (id, label) ->
                            val active = id in draft.selectedFormats
                            val chipShape = RoundedCornerShape(MochyRadius.Md)
                            Row(
                                modifier = Modifier
                                    .clip(chipShape)
                                    .background(if (active) tokens.accentFill1 else tokens.fill1, chipShape)
                                    .mochyClickable(
                                        enabled = !readOnlyManaged,
                                        feedback = MochyPressFeedback.NeutralFill,
                                        shape = chipShape,
                                        onClick = {
                                            val next = if (active && draft.selectedFormats.size > 1) draft.selectedFormats - id
                                            else if (!active) draft.selectedFormats + id
                                            else draft.selectedFormats
                                            if (next != draft.selectedFormats) {
                                                updateField { it.copy(selectedFormats = next) }
                                            }
                                        },
                                    )
                                    .padding(horizontal = 10.dp, vertical = 8.dp),
                                verticalAlignment = Alignment.CenterVertically,
                            ) {
                                MochyText(
                                    text = label,
                                    style = typography.captionMedium,
                                    color = if (active) tokens.accentInk else tokens.ink2,
                                )
                            }
                        }
                    }
                }

                MochySettingsSwitchRow(
                    title = "图片内联发送",
                    subtitle = "以 Base64 内联方式向该渠道传递图片附件",
                    checked = draft.inlineImages,
                    enabled = !readOnlyManaged,
                    onCheckedChange = { checked -> updateField { it.copy(inlineImages = checked) } },
                )

                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyButton(
                        text = if (isProbing) "探测中…" else "测试连通性",
                        onClick = {
                            onProbe(draft.buildProbeRequest(), draft.probeKey, draft.draftInstanceId)
                        },
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Md,
                        enabled = !isProbing && !isSaving && (draft.resourceId != null || draft.baseUrlInput.isNotBlank()),
                        leadingIcon = { MochyHugeicon(name = MochyIconName.Activity, tint = tokens.accentInk, size = 15.dp) },
                    )
                    if (probeResult != null) ChannelProbeBadge(probeResult)
                }

                val discoveredModels = draft.selectableProbeModels(probeResult, initialChannel)
                if (discoveredModels.isNotEmpty()) {
                    val allSelected = discoveredModels.all { it in draft.selectedRemoteModels }
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyText(
                                text = "选择要绑定的模型 · 已选 ${draft.selectedRemoteModels.size}/${discoveredModels.size}",
                                style = typography.captionMedium,
                                color = tokens.inkSoft,
                            )
                            MochyTextLink(
                                text = if (allSelected) "清空" else "全选",
                                enabled = !isSaving,
                                onClick = {
                                    updateField {
                                        it.copy(
                                            selectedRemoteModels = if (allSelected) emptySet() else discoveredModels.toSet(),
                                        )
                                    }
                                },
                            )
                        }
                        FlowRow(
                            horizontalArrangement = Arrangement.spacedBy(6.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            discoveredModels.forEach { remoteId ->
                                val selected = remoteId in draft.selectedRemoteModels
                                MochySelectableChip(
                                    label = remoteId,
                                    selected = selected,
                                    enabled = !isSaving,
                                    onClick = {
                                        updateField {
                                            val next = if (selected) it.selectedRemoteModels - remoteId
                                            else it.selectedRemoteModels + remoteId
                                            it.copy(selectedRemoteModels = next)
                                        }
                                    },
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun ChannelPresetPill(preset: ChannelPreset, onClick: () -> Unit) {
    val tokens = MochyTheme.tokens
    val vendor = remember(preset) { ChannelIconResolver.resolve(preset.name, preset.defaultBaseUrl, preset.id) }
    val chipShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier
            .clip(chipShape)
            .background(tokens.fill1, chipShape)
            .mochyClickable(feedback = MochyPressFeedback.RaisedNeutralFill, shape = chipShape, onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 7.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (vendor != null) BrandMark(vendor, tokens.isDark, size = 18.dp, isTile = true, tileLineColor = tokens.line)
        MochyText(text = preset.name, style = MochyTheme.typography.captionMedium, color = tokens.ink)
    }
}

@Composable
internal fun ChannelProbeBadge(result: ChannelProbeResult) {
    val label = when {
        !result.reachable -> result.unreadReason ?: "连接失败"
        !result.isAuthValid -> "鉴权失败"
        result.latencyMs != null -> "连通 ${result.latencyMs}ms · ${result.remoteModels.size} 模型"
        else -> "已连通 · ${result.remoteModels.size} 模型"
    }
    MochyBadge(text = label, variant = if (!result.reachable || !result.isAuthValid) MochyBadgeVariant.Danger else MochyBadgeVariant.Ok)
}
