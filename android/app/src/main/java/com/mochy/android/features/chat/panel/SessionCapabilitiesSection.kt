package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySwitch
import com.mochy.android.designsystem.components.MochySwitchSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.SkillDescriptor
import com.mochy.android.domain.session.ToolCapabilityDescriptor
import com.mochy.android.domain.session.WorkMode

/**
 * Tool capability switch list with single-open descriptions and inline 2nd-level
 * `"默认画图模型"` drill-down (`PNL-05`).
 */
@Composable
internal fun SessionCapabilitiesSection(
    toolCapabilities: List<ToolCapabilityDescriptor>,
    enabledToolIds: Set<String>,
    models: List<ModelCatalogEntry>,
    defaultImageModelId: String?,
    workMode: WorkMode,
    isSavingImageModel: Boolean,
    imageModelError: String?,
    onToggleTool: (toolId: String, enabled: Boolean) -> Unit,
    onSelectDefaultImageModel: (modelId: String?) -> Unit,
    modifier: Modifier = Modifier,
    hasBoundPreset: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isInteractive = workMode == WorkMode.AGENT && hasBoundPreset
    var showImageModelPicker by remember { mutableStateOf(false) }
    var expandedInfoToolId by remember { mutableStateOf<String?>(null) }
    val imageCapableModels = remember(models) { models.filter { it.enabled && it.outputsImage } }
    val resolvedImageModelName = remember(models, defaultImageModelId) {
        if (defaultImageModelId.isNullOrBlank()) "自动"
        else models.firstOrNull { it.id == defaultImageModelId }?.name ?: defaultImageModelId
    }

    if (showImageModelPicker) {
        DefaultImageModelDrilldown(
            models = imageCapableModels,
            selectedModelId = defaultImageModelId,
            isSaving = isSavingImageModel,
            errorMessage = imageModelError,
            onBack = { showImageModelPicker = false },
            onSelectModel = { modelId -> onSelectDefaultImageModel(modelId); showImageModelPicker = false },
            modifier = modifier,
        )
        return
    }

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (workMode == WorkMode.CHAT) {
            MochyText(text = "Chat 模式只对话，能力开关不生效。", style = typography.meta, color = tokens.ink3)
        } else if (!hasBoundPreset) {
            MochyText(text = "请先选择一个 Agent 预设后再单独调整能力开关。", style = typography.meta, color = tokens.ink3)
        }
        if (toolCapabilities.isEmpty()) {
            EmptySectionPlaceholder("当前没有可配置的能力项。")
            return
        }
        toolCapabilities.forEach { tool ->
            val checked = tool.id in enabledToolIds
            val infoExpanded = expandedInfoToolId == tool.id
            ToolCapabilityRowCard(
                tool = tool,
                checked = checked,
                enabled = isInteractive,
                infoExpanded = infoExpanded,
                defaultImageModelName = if (tool.id == "image" && checked) resolvedImageModelName else null,
                onToggle = { onToggleTool(tool.id, !checked) },
                onToggleInfo = { expandedInfoToolId = if (infoExpanded) null else tool.id },
                onOpenImageModelPicker = { showImageModelPicker = true },
            )
        }
    }
}

@Composable
private fun ToolCapabilityRowCard(
    tool: ToolCapabilityDescriptor,
    checked: Boolean,
    enabled: Boolean,
    infoExpanded: Boolean,
    defaultImageModelName: String?,
    onToggle: () -> Unit,
    onToggleInfo: () -> Unit,
    onOpenImageModelPicker: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val contentAlpha = if (enabled) 1f else 0.45f

    Column(modifier = Modifier.fillMaxWidth().clip(rowShape).background(tokens.fill1, rowShape)) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .defaultMinSize(minHeight = 44.dp)
                .mochyClickable(enabled = enabled, role = Role.Switch, feedback = MochyPressFeedback.RaisedNeutralFill, shape = rowShape, onClick = onToggle)
                .padding(horizontal = 12.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ToolCapabilityIcon(tool.id, if (checked && enabled) tokens.accentInk else tokens.ink2, Modifier.graphicsLayer { alpha = contentAlpha })
            Column(modifier = Modifier.weight(1f).graphicsLayer { alpha = contentAlpha }, verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                    MochyText(
                        text = tool.name.ifBlank { tool.id },
                        style = typography.captionMedium,
                        color = tokens.ink,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (tool.description.isNotBlank()) {
                        Box(
                            modifier = Modifier
                                .size(20.dp)
                                .clip(RoundedCornerShape(MochyRadius.Sm))
                                .mochyClickable(role = Role.Button, feedback = MochyPressFeedback.NeutralFill, onClick = onToggleInfo),
                            contentAlignment = Alignment.Center,
                        ) {
                            MochyHugeicon(name = MochyIconName.Info, tint = if (infoExpanded) tokens.accentInk else tokens.ink3, size = 13.dp)
                        }
                    }
                }
                if (infoExpanded && tool.description.isNotBlank()) {
                    MochyText(text = tool.description, style = typography.meta, color = tokens.ink2)
                }
            }
            MochySwitch(checked = checked, onCheckedChange = null, size = MochySwitchSize.Small, enabled = enabled)
        }

        if (defaultImageModelName != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .mochyClickable(enabled = enabled, role = Role.Button, feedback = MochyPressFeedback.RaisedNeutralFill, onClick = onOpenImageModelPicker)
                    .padding(start = 38.dp, end = 12.dp, top = 4.dp, bottom = 9.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = "默认画图模型 · 全局默认 $defaultImageModelName",
                    style = typography.meta,
                    color = tokens.ink2,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                MochyHugeicon(name = MochyIconName.ChevronRight, tint = tokens.ink3, size = 12.dp)
            }
        }
    }
}

@Composable
private fun ToolCapabilityIcon(toolId: String, tint: Color, modifier: Modifier = Modifier) {
    when (toolId) {
        "agent" -> AgentSymbol(tint = tint, size = 16.dp, state = AgentSymbolState.REST, reducedMotion = MochyTheme.reducedMotion, modifier = modifier)
        "web" -> MochyHugeicon(name = MochyIconName.Globe2, tint = tint, size = 16.dp, modifier = modifier)
        "s3", "cloud_space" -> MochyHugeicon(name = MochyIconName.FileText, tint = tint, size = 16.dp, modifier = modifier)
        "image" -> MochyHugeicon(name = MochyIconName.Image, tint = tint, size = 16.dp, modifier = modifier)
        else -> MochyHugeicon(name = MochyIconName.Code2, tint = tint, size = 16.dp, modifier = modifier)
    }
}

@Composable
private fun DefaultImageModelDrilldown(
    models: List<ModelCatalogEntry>,
    selectedModelId: String?,
    isSaving: Boolean,
    errorMessage: String?,
    onBack: () -> Unit,
    onSelectModel: (String?) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    val autoSelected = selectedModelId.isNullOrBlank()

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(rowShape)
                .mochyClickable(role = Role.Button, feedback = MochyPressFeedback.NeutralFill, shape = rowShape, onClick = onBack)
                .padding(horizontal = 4.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyHugeicon(name = MochyIconName.ArrowLeft, tint = tokens.ink2, size = 15.dp)
            MochyText(text = "默认画图模型", style = typography.captionMedium, color = tokens.ink)
        }

        MochyText(text = "全局默认，所有 Agent 共用；留空则自动选用首个可用模型。", style = typography.meta, color = tokens.ink2)

        ImageModelOptionRow("自动", "自动选用首个可用的画图模型", false, autoSelected, !isSaving, { onSelectModel(null) }) {
            MochyHugeicon(name = MochyIconName.Image, tint = if (autoSelected) tokens.accentInk else tokens.ink2, size = 18.dp)
        }

        if (models.isEmpty()) {
            MochyText(text = "当前没有可用的画图模型。", style = typography.meta, color = tokens.ink3, modifier = Modifier.padding(horizontal = 4.dp, vertical = 6.dp))
        } else {
            models.forEach { model ->
                ImageModelOptionRow(model.name.ifBlank { model.id }, model.sendProblem, true, selectedModelId == model.id, !isSaving, { onSelectModel(model.id) }) {
                    ModelAvatar(
                        modelId = model.id,
                        displayName = model.name,
                        isDark = tokens.isDark,
                        size = 20.dp,
                        accentColor = tokens.accent,
                        accentFillColor = tokens.accentFill1,
                        plateColor = tokens.plateSolid,
                        lampRunColor = tokens.lampRun,
                    )
                }
            }
        }

        if (!errorMessage.isNullOrBlank()) {
            MochyText(text = "保存默认画图模型失败，请重试", style = typography.caption, color = tokens.dangerInk)
        }
    }
}

@Composable
private fun ImageModelOptionRow(
    title: String,
    subtitle: String?,
    subtitleIsWarn: Boolean,
    selected: Boolean,
    enabled: Boolean,
    onClick: () -> Unit,
    leading: @Composable () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowShape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = 44.dp)
            .clip(rowShape)
            .background(if (selected) tokens.accentFill1 else tokens.fill1, rowShape)
            .mochyClickable(enabled = enabled, role = Role.RadioButton, feedback = if (selected) MochyPressFeedback.AccentFill else MochyPressFeedback.RaisedNeutralFill, shape = rowShape, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 8.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        leading()
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(text = title, style = typography.captionMedium, color = if (selected) tokens.accentInk else tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (!subtitle.isNullOrBlank()) {
                MochyText(text = subtitle, style = typography.meta, color = if (subtitleIsWarn) tokens.warnInk else tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        if (selected) MochyHugeicon(name = MochyIconName.Check, tint = tokens.accentInk, size = 14.dp)
    }
}

/**
 * Per-branch Skills toggle list (`PNL-06`), filtering out skills with `disableModelInvocation`.
 */
@Composable
internal fun SessionSkillsSection(
    skills: List<SkillDescriptor>,
    enabledSkillKeys: Set<String>,
    workMode: WorkMode,
    onToggleSkill: (skillKey: String, enabled: Boolean) -> Unit,
    modifier: Modifier = Modifier,
    hasBoundPreset: Boolean = true,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isInteractive = workMode == WorkMode.AGENT && hasBoundPreset
    val selectableSkills = remember(skills) { skills.filter { it.isSelectableForModel } }

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        if (workMode == WorkMode.CHAT) {
            MochyText(text = "Chat 模式只对话，Skills 不生效。", style = typography.meta, color = tokens.ink3)
        } else if (!hasBoundPreset) {
            MochyText(text = "请先选择一个 Agent 预设后再单独调整 Skills。", style = typography.meta, color = tokens.ink3)
        }
        if (selectableSkills.isEmpty()) {
            EmptySectionPlaceholder("还没有可用的 Skill。")
            return
        }
        selectableSkills.forEach { skill ->
            val key = skill.id.ifBlank { skill.name }
            val checked = key in enabledSkillKeys || skill.name in enabledSkillKeys
            val rowShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 44.dp)
                    .clip(rowShape)
                    .background(tokens.fill1, rowShape)
                    .mochyClickable(enabled = isInteractive, role = Role.Switch, feedback = MochyPressFeedback.RaisedNeutralFill, shape = rowShape, onClick = { onToggleSkill(key, !checked) })
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(modifier = Modifier.weight(1f).graphicsLayer { alpha = if (isInteractive) 1f else 0.45f }, verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    MochyText(text = skill.name.ifBlank { key }, style = typography.captionMedium, color = tokens.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    if (skill.description.isNotBlank()) {
                        MochyText(text = skill.description, style = typography.meta, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
                MochySwitch(checked = checked, onCheckedChange = null, size = MochySwitchSize.Small, enabled = isInteractive)
            }
        }
    }
}
