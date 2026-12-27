package com.mochy.android.features.chat.panel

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
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyModalActionButtons
import com.mochy.android.designsystem.components.MochyModalCardHost
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.stores.PendingSaveAgentDraft

private const val MAX_AGENT_NAME_LENGTH = 40

/**
 * Save target when an existing [AgentPreset] is already bound to the active conversation (`PNL-11`).
 */
enum class SaveAgentMode {
    SaveAsNew,
    UpdateExisting,
}

/**
 * High-occlusion Layer-3 modal hosted via [MochyModalCardHost] (with Tabletop fold avoidance,
 * safe insets, and vertical scroll) allowing the user to save the active conversation's
 * configuration as a reusable custom [AgentSpec] (`PNL-11`).
 */
@Composable
fun SaveAgentDialog(
    visible: Boolean,
    baseSpec: AgentSpec,
    modelDisplayName: String,
    existingPreset: AgentPreset?,
    onSaveNew: (AgentSpec) -> Unit,
    onUpdateExisting: (id: String, version: Long, spec: AgentSpec) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    draft: PendingSaveAgentDraft? = null,
    onDraftChange: ((PendingSaveAgentDraft) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    val effectiveTargetId = draft?.targetPresetId ?: existingPreset?.id
    val effectiveTargetVersion = draft?.targetPresetVersion ?: existingPreset?.version
    val hasUpdateTarget = !effectiveTargetId.isNullOrBlank() && effectiveTargetVersion != null
    val effectiveMode = if (draft?.saveAsNew != false || !hasUpdateTarget) {
        SaveAgentMode.SaveAsNew
    } else {
        SaveAgentMode.UpdateExisting
    }
    val effectiveIsSaving = draft?.isSubmitting == true
    val effectiveError = draft?.errorMessage
    val nameInput = draft?.name ?: baseSpec.name
    val trimmedName = nameInput.trim()
    val mappedError = remember(effectiveError) { mapSaveAgentError(effectiveError) }
    val canSubmit = trimmedName.isNotEmpty() && !effectiveIsSaving
    val confirmLabel = when {
        effectiveIsSaving -> "正在保存…"
        effectiveMode == SaveAgentMode.UpdateExisting && hasUpdateTarget -> "更新当前 Agent"
        else -> "保存为新 Agent"
    }
    val modalTitle = if (hasUpdateTarget) "保存 Agent 配置" else "保存为 Agent"

    fun submit() {
        if (!canSubmit) return
        val resolvedSpec = baseSpec.copy(name = trimmedName)
        if (effectiveMode == SaveAgentMode.UpdateExisting && effectiveTargetId != null && effectiveTargetVersion != null) {
            onUpdateExisting(effectiveTargetId, effectiveTargetVersion, resolvedSpec)
        } else {
            onSaveNew(resolvedSpec)
        }
    }

    MochyModalCardHost(
        visible = visible,
        title = modalTitle,
        onDismissRequest = onDismiss,
        dismissEnabled = !effectiveIsSaving,
        maxCardWidthDp = 400.dp,
        cardContentSpacing = 12.dp,
        modifier = modifier,
    ) {
        MochyText(
            text = modalTitle,
            style = typography.heading,
            color = tokens.ink,
        )

        SaveAgentConfigSummaryCard(
            spec = baseSpec,
            modelDisplayName = modelDisplayName,
            hasUpdateTarget = hasUpdateTarget,
            mode = effectiveMode,
            onModeChange = { nextMode ->
                if (effectiveIsSaving || draft == null || onDraftChange == null) return@SaveAgentConfigSummaryCard
                onDraftChange(
                    draft.copy(
                        saveAsNew = nextMode == SaveAgentMode.SaveAsNew,
                        errorMessage = null,
                    ),
                )
            },
        )

        MochySurfaceInput(
            value = nameInput,
            onValueChange = { updated ->
                if (effectiveIsSaving || draft == null || onDraftChange == null) return@MochySurfaceInput
                onDraftChange(draft.copy(name = updated.take(MAX_AGENT_NAME_LENGTH), errorMessage = null))
            },
            placeholder = "输入 Agent 名称（最多 40 字）",
            enabled = !effectiveIsSaving,
            isError = mappedError != null,
            singleLine = true,
            keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
            keyboardActions = KeyboardActions(onDone = { submit() }),
        )

        if (mappedError != null) {
            MochyText(
                text = mappedError,
                style = typography.caption,
                color = tokens.dangerInk,
            )
        }

        MochyModalActionButtons(
            confirmLabel = confirmLabel,
            cancelLabel = "取消",
            isDanger = false,
            confirmEnabled = canSubmit,
            cancelEnabled = !effectiveIsSaving,
            onConfirm = { submit() },
            onCancel = { if (!effectiveIsSaving) onDismiss() },
            modifier = Modifier.padding(top = 4.dp),
        )
    }
}

@Composable
internal fun SaveAgentConfigSummaryCard(
    spec: AgentSpec,
    modelDisplayName: String,
    hasUpdateTarget: Boolean,
    mode: SaveAgentMode,
    onModeChange: (SaveAgentMode) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Lg)

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (hasUpdateTarget) {
            MochyPillToggle(
                options = listOf(
                    MochyPillOption(value = SaveAgentMode.UpdateExisting, label = "更新当前"),
                    MochyPillOption(value = SaveAgentMode.SaveAsNew, label = "另存为新"),
                ),
                selectedValue = mode,
                onSelect = onModeChange,
                style = MochyPillToggleStyle.Standard,
                equalWeight = true,
                modifier = Modifier.fillMaxWidth(),
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(cardShape)
                .background(tokens.fill1, cardShape)
                .padding(12.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ModelAvatar(
                modelId = spec.modelId,
                displayName = modelDisplayName,
                isDark = tokens.isDark,
                size = 28.dp,
                isAgent = true,
                accentColor = tokens.accent,
                accentFillColor = tokens.accentFill1,
                plateColor = tokens.plateSolid,
                lampRunColor = tokens.lampRun,
            )
            Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                MochyText(
                    text = modelDisplayName.ifBlank { spec.modelId },
                    style = typography.captionMedium,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                MochyText(
                    text = buildAgentSummaryLine(spec),
                    style = typography.meta,
                    color = tokens.ink2,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

private fun buildAgentSummaryLine(spec: AgentSpec): String {
    val parts = mutableListOf<String>()
    if (spec.thinkingTier.isNotBlank()) parts += "思考：${spec.thinkingTier}"
    parts += "工具：${spec.tools.size} 项"
    if (spec.skills.isNotEmpty()) parts += "Skills：${spec.skills.size} 个"
    if (spec.locksEnvironmentByDefault) parts += "默认锁定环境"
    return parts.joinToString(" · ")
}

private fun mapSaveAgentError(rawError: String?): String? {
    val msg = rawError?.trim()?.takeIf { it.isNotEmpty() } ?: return null
    val lower = msg.lowercase()
    return when {
        "name_taken" in lower -> "已有同名 Agent，请换一个名称。"
        "preset_not_found" in lower || "404" in lower -> "原 Agent 已被删除，请改用「另存为新 Agent」。"
        "conflict" in lower || "409" in lower -> "该 Agent 在其他设备已被修改，请刷新后重试。"
        else -> msg
    }
}
