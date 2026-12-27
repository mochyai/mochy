package com.mochy.android.features.settings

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
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.MemorySectionDescriptor
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.SkillDescriptor
import com.mochy.android.domain.session.ToolCapabilityDescriptor
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.state.SettingsAgentDraft

/**
 * Full-screen pushed stack page for creating or editing Agent presets with keyboard-safe
 * scrolling, `MochySaveBar` dirty tracking, and sparse capability overrides.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun AgentEditorPage(
    draft: SettingsAgentDraft,
    models: List<ModelCatalogEntry>,
    toolCapabilities: List<ToolCapabilityDescriptor>,
    skills: List<SkillDescriptor>,
    memorySections: List<MemorySectionDescriptor>,
    memoryEnabled: Boolean,
    saveController: SettingsSaveController,
    showMasterToggle: Boolean = false,
    onBack: () -> Unit,
    onSave: (existingId: String?, version: Long, spec: AgentSpec) -> Unit,
    onDraftChange: (SettingsAgentDraft) -> Unit,
    onDiscardDraft: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val currentOnSave by rememberUpdatedState(onSave)
    val currentOnDraftChange by rememberUpdatedState(onDraftChange)
    val currentOnDiscardDraft by rememberUpdatedState(onDiscardDraft)
    val isEdit = draft.isEdit
    val selectableModels = remember(models) { models.filter { it.supportsAgentTools }.ifEmpty { models } }
    val selectableSkills = remember(skills) { skills.filter { it.isSelectableForModel } }
    val defaultModelId = selectableModels.firstOrNull()?.id.orEmpty()
    val defaultTools = remember(toolCapabilities, isEdit) {
        if (isEdit) emptySet() else toolCapabilities.filter { it.defaultEnabled }.map { it.id }.toSet()
    }

    LaunchedEffect(defaultModelId, defaultTools, draft.isEdit, draft.hasUserEditedModel, draft.hasUserEditedTools) {
        val needsModel = !draft.hasUserEditedModel && draft.initialModelId.isBlank() && defaultModelId.isNotBlank()
        val needsTools = !draft.isEdit && !draft.hasUserEditedTools && draft.initialTools.isEmpty() && defaultTools.isNotEmpty()
        if (needsModel || needsTools) {
            val seeded = draft.copy(
                initialModelId = if (needsModel) defaultModelId else draft.initialModelId,
                modelId = if (needsModel) defaultModelId else draft.modelId,
                initialTools = if (needsTools) defaultTools else draft.initialTools,
                selectedTools = if (needsTools) defaultTools else draft.selectedTools,
            )
            if (seeded != draft) currentOnDraftChange(seeded)
        }
    }

    val isDirty = draft.isDirty
    val validationError = when {
        isDirty && draft.nameInput.isBlank() -> "请输入 Agent 名称"
        isDirty && draft.modelId.isBlank() -> "请选择绑定模型"
        else -> null
    }

    LaunchedEffect(isDirty, validationError, draft) {
        saveController.isDirty = isDirty
        if (!saveController.isServerError || validationError != null) {
            saveController.validationError = validationError
        }
        saveController.onSaveAction = if (validationError == null) {
            {
                currentOnSave(
                    draft.resourceId,
                    draft.resourceVersion ?: 1L,
                    AgentSpec(
                        name = draft.nameInput.trim(),
                        description = draft.descriptionInput.trim(),
                        modelId = draft.modelId,
                        thinkingTier = draft.thinkingTier,
                        systemPrompt = draft.systemPromptInput,
                        tools = draft.selectedTools.toList(),
                        skills = draft.skills,
                        memorySections = draft.selectedMemorySections.toList(),
                        envPolicy = draft.envPolicy,
                    ),
                )
            }
        } else {
            null
        }
        saveController.onDiscardAction = { currentOnDiscardDraft() }
    }

    fun updateField(transform: (SettingsAgentDraft) -> SettingsAgentDraft) {
        saveController.markEdited()
        onDraftChange(transform(draft))
    }

    val activeModel = selectableModels.firstOrNull { it.id == draft.modelId }
    val selectedSkillSet = remember(draft.skills) { draft.skills.toSet() }
    val lockEnv = draft.envPolicy == AgentEnvironmentPolicy.ISOLATED
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    val navBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()

    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = if (isEdit) "编辑 Agent" else "新建 Agent",
            subtitle = draft.initialName.takeIf { isEdit },
            onBack = onBack,
            applyStatusBarPadding = !isRegularShell,
            leadingNavContent = if (showMasterToggle) {
                { RegularCollapsedGlassNavCapsule() }
            } else {
                null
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
                    MochyText(text = "名称", style = typography.captionMedium, color = tokens.inkSoft)
                    MochySurfaceInput(
                        value = draft.nameInput,
                        onValueChange = { next -> updateField { it.copy(nameInput = next) } },
                        placeholder = "例如：代码审查助手",
                    )
                }

                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    MochyText(text = "描述（主 Agent 分派子任务时据此选择）", style = typography.captionMedium, color = tokens.inkSoft)
                    MochySurfaceInput(
                        value = draft.descriptionInput,
                        onValueChange = { next -> updateField { it.copy(descriptionInput = next) } },
                        placeholder = "简述擅长领域与职责",
                    )
                }

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    MochyText(text = "绑定模型（必填）", style = typography.captionMedium, color = tokens.inkSoft)
                    if (selectableModels.isEmpty()) {
                        MochyText(text = "请先在「模型」分区添加可用模型。", style = typography.caption, color = tokens.warnInk)
                    } else {
                        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            selectableModels.forEach { model ->
                                MochySelectableChip(
                                    label = model.name,
                                    selected = model.id == draft.modelId,
                                    onClick = { updateField { it.copy(modelId = model.id, hasUserEditedModel = true) } },
                                )
                            }
                        }
                    }
                }

                ThinkingLadderField(
                    rungs = activeModel?.thinkingLadder ?: listOf("off", "low", "medium", "high"),
                    selectedTier = draft.thinkingTier,
                    onSelectTier = { next -> updateField { it.copy(thinkingTier = next) } },
                    editable = false,
                    allowAuto = true,
                )

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                        MochyText(text = "系统提示词", style = typography.captionMedium, color = tokens.inkSoft)
                        MochyText(text = "${draft.systemPromptInput.length} 字", style = typography.metaMono, color = tokens.ink3)
                    }
                    MochySurfaceInput(
                        value = draft.systemPromptInput,
                        onValueChange = { next -> updateField { it.copy(systemPromptInput = next) } },
                        placeholder = "定义该 Agent 的工作原则、输出风格与边界…",
                        singleLine = false,
                        minLines = 6,
                        maxLines = 14,
                        minHeight = 148.dp,
                    )
                }

                if (toolCapabilities.isNotEmpty()) {
                    OverrideChipGroup(
                        title = "工具覆盖 · 已选 ${draft.selectedTools.size}/${toolCapabilities.size}",
                        items = toolCapabilities.map { it.id to it.name },
                        selectedIds = draft.selectedTools,
                        enabled = true,
                        onToggle = { id ->
                            updateField { it.copy(selectedTools = it.selectedTools.toggleItem(id), hasUserEditedTools = true) }
                        },
                    )
                }

                if (selectableSkills.isNotEmpty()) {
                    OverrideChipGroup(
                        title = "技能覆盖 · 已选 ${selectedSkillSet.size}/${selectableSkills.size}",
                        items = selectableSkills.map { it.id.ifBlank { it.name } to it.name },
                        selectedIds = selectedSkillSet,
                        enabled = true,
                        onToggle = { id ->
                            updateField { it.copy(skills = selectedSkillSet.toggleItem(id).toList()) }
                        },
                    )
                }

                if (memorySections.isNotEmpty()) {
                    OverrideChipGroup(
                        title = "记忆分区 · 已选 ${draft.selectedMemorySections.size}/${memorySections.size}",
                        items = memorySections.map { it.id to it.title.ifBlank { it.id } },
                        selectedIds = draft.selectedMemorySections,
                        enabled = memoryEnabled,
                        onToggle = { id ->
                            updateField { it.copy(selectedMemorySections = it.selectedMemorySections.toggleItem(id)) }
                        },
                    )
                }

                MochySettingsSwitchRow(
                    title = "默认锁定独立执行环境",
                    subtitle = "开启后此 Agent 默认使用隔离沙箱环境",
                    checked = lockEnv,
                    onCheckedChange = { checked ->
                        val nextEnv = if (checked) AgentEnvironmentPolicy.ISOLATED else AgentEnvironmentPolicy.DEFAULT
                        updateField { it.copy(envPolicy = nextEnv) }
                    },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun OverrideChipGroup(
    title: String,
    items: List<Pair<String, String>>,
    selectedIds: Set<String>,
    enabled: Boolean,
    onToggle: (String) -> Unit,
) {
    Column(
        modifier = Modifier.graphicsLayer { alpha = if (enabled) 1f else 0.50f },
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        MochyText(text = title, style = MochyTheme.typography.captionMedium, color = MochyTheme.tokens.inkSoft)
        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            items.forEach { (id, label) ->
                MochySelectableChip(
                    label = label,
                    selected = id in selectedIds,
                    enabled = enabled,
                    onClick = { onToggle(id) },
                )
            }
        }
    }
}

private fun Set<String>.toggleItem(item: String): Set<String> =
    if (item in this) this - item else this + item
