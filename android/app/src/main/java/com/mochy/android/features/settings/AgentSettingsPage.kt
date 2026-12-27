package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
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
import com.mochy.android.designsystem.brands.ModelAvatar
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
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.MemorySectionDescriptor
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.PreferencesStore
import com.mochy.android.stores.SettingsStore

/**
 * Section 6 — Agent presets & custom agents CRUD, system prompt & sparse overrides editor
 * (`AgentEditorSheet`), global Agent memory toggle, memory sections list, and reset confirmation.
 */
@Composable
internal fun AgentSettingsPage(
    agentCatalogStore: AgentCatalogStore,
    preferencesStore: PreferencesStore,
    settingsStore: SettingsStore,
    onOpenEditor: (SettingsEditorRoute) -> Unit,
    modifier: Modifier = Modifier,
) {
    val catalogState by agentCatalogStore.state.collectAsStateWithLifecycle()
    val prefsState by preferencesStore.state.collectAsStateWithLifecycle()
    val settingsState by settingsStore.state.collectAsStateWithLifecycle()
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    var pendingDeleteAgent by remember { mutableStateOf<AgentPreset?>(null) }
    var showResetMemoryDialog by remember { mutableStateOf(false) }

    val availableModels = remember(catalogState.models, settingsState.models) {
        catalogState.models.ifEmpty { settingsState.models }
    }
    val modelsById = remember(availableModels) { availableModels.associateBy { it.id } }
    val memoryEnabled = prefsState.serverSynced.memoryEnabled

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            val statusMsg = catalogState.errorMessage ?: settingsState.errorMessage ?: settingsState.statusMessage
            if (!statusMsg.isNullOrBlank()) {
                item(key = "banner") {
                    SettingsStatusBanner(
                        message = statusMsg,
                        isError = !catalogState.errorMessage.isNullOrBlank() ||
                            !settingsState.errorMessage.isNullOrBlank(),
                        onDismiss = settingsStore::clearMessages,
                    )
                }
            }

            item(key = "agents_header") {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    horizontalArrangement = Arrangement.SpaceBetween,
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = "Agent 预设 (${catalogState.agentPresets.size})",
                        style = typography.caption,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                    MochyButton(
                        text = "新建 Agent",
                        onClick = { onOpenEditor(SettingsEditorRoute.AgentEditor(initialPreset = null)) },
                        variant = MochyButtonVariant.Primary,
                        size = MochyButtonSize.Sm,
                        leadingIcon = { MochyHugeicon(MochyIconName.Plus, tokens.btnPrimaryFg, size = 14.dp) },
                    )
                }
            }

            if (catalogState.agentPresets.isEmpty()) {
                item(key = "agents_empty") {
                    MochyText(
                        text = if (catalogState.isLoading) "正在加载 Agent 预设…" else "暂无自定义 Agent，点击右上角创建。",
                        style = typography.caption,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp),
                    )
                }
            } else {
                items(catalogState.agentPresets, key = { it.id }) { preset ->
                    AgentPresetRow(
                        preset = preset,
                        resolvedModel = modelsById[preset.spec.modelId],
                        onEdit = { onOpenEditor(SettingsEditorRoute.AgentEditor(initialPreset = preset)) },
                        onRequestDelete = { pendingDeleteAgent = preset },
                    )
                }
            }

            item(key = "memory_group") {
                MochySettingsGroup(title = "Agent 记忆") {
                    MochySettingsSwitchRow(
                        title = "启用 Agent 记忆",
                        subtitle = if (prefsState.serverSynced.memoryRetryAt.isNotBlank()) {
                            "记忆整理暂停中，将于 ${prefsState.serverSynced.memoryRetryAt} 自动重试"
                        } else {
                            "允许 Agent 跨会话检索与整理长期记忆分区"
                        },
                        checked = memoryEnabled,
                        onCheckedChange = { enabled ->
                            preferencesStore.updateServerPreferencesAsync(memoryEnabled = enabled)
                        },
                    )

                    if (settingsState.memorySections.isEmpty()) {
                        MochyText(
                            text = if (memoryEnabled) "当前暂无已记录的记忆分区。" else "开启记忆后可查看与管理记忆分区。",
                            style = typography.caption,
                            color = tokens.ink3,
                            modifier = Modifier.padding(horizontal = 8.dp, vertical = 6.dp),
                        )
                    } else {
                        Column(
                            modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp),
                        ) {
                            settingsState.memorySections.forEach { MemorySectionCard(it) }
                        }
                    }

                    MochyButton(
                        text = "清空全部记忆",
                        onClick = { showResetMemoryDialog = true },
                        variant = MochyButtonVariant.Danger,
                        size = MochyButtonSize.Md,
                        enabled = !settingsState.isSaving,
                        leadingIcon = { MochyHugeicon(MochyIconName.Trash2, tokens.dangerInk, size = 15.dp) },
                        modifier = Modifier.padding(top = 10.dp),
                    )
                }
            }
        }

        val delTarget = pendingDeleteAgent
        MochyConfirmDialog(
            visible = delTarget != null,
            title = "删除 Agent「${delTarget?.spec?.name.orEmpty()}」？",
            body = "删除后该预设将从 Agent 菜单移除，历史对话消息不受影响。",
            confirmLabel = "删除 Agent",
            isDanger = true,
            onConfirm = {
                val target = pendingDeleteAgent
                pendingDeleteAgent = null
                if (target != null) agentCatalogStore.deleteCustomAgent(id = target.id, version = target.version)
            },
            onDismissRequest = { pendingDeleteAgent = null },
        )

        MochyConfirmDialog(
            visible = showResetMemoryDialog,
            title = "清空全部记忆？",
            body = "将永久清除当前账户下所有 Agent 记忆分区内容，此操作无法撤销。",
            confirmLabel = "确认清空",
            isDanger = true,
            onConfirm = {
                showResetMemoryDialog = false
                settingsStore.resetMemory()
            },
            onDismissRequest = { showResetMemoryDialog = false },
        )
    }
}

@Composable
private fun AgentPresetRow(
    preset: AgentPreset,
    resolvedModel: ModelCatalogEntry?,
    onEdit: () -> Unit,
    onRequestDelete: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    val modelMissing = resolvedModel == null || !resolvedModel.sendProblem.isNullOrBlank()
    val subtitle = "${resolvedModel?.name ?: preset.spec.modelId.ifBlank { "未选择模型" }} · " +
        "${preset.spec.thinkingTier} · ${preset.spec.tools.size} 个工具"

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
        ModelAvatar(
            modelId = preset.spec.modelId,
            displayName = preset.spec.name,
            isDark = tokens.isDark,
            size = 36.dp,
            isAgent = true,
            reducedMotion = MochyTheme.reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )

        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                MochyText(
                    text = preset.spec.name,
                    style = typography.bodyMedium,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (preset.spec.locksEnvironmentByDefault) MochyBadge(text = "锁定环境", variant = MochyBadgeVariant.Neutral)
                if (modelMissing) MochyBadge(text = "模型不可用", variant = MochyBadgeVariant.Warn)
            }
            MochyText(text = subtitle, style = typography.caption, color = tokens.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (preset.spec.description.isNotBlank()) {
                MochyText(
                    text = preset.spec.description,
                    style = typography.caption,
                    color = tokens.ink3,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }

        MochyIconButton(
            onClick = onRequestDelete,
            contentDescription = "删除 Agent ${preset.spec.name}",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.Trash2, tint = tokens.ink3, size = 16.dp)
        }
    }
}

@Composable
private fun MemorySectionCard(section: MemorySectionDescriptor) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(horizontal = 12.dp, vertical = 9.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        MochyHugeicon(name = MochyIconName.Database, tint = tokens.accentInk, size = 16.dp)
        Column(modifier = Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            MochyText(text = section.title.ifBlank { section.id }, style = typography.bodyMedium, color = tokens.ink)
            if (section.description.isNotBlank()) {
                MochyText(text = section.description, style = typography.caption, color = tokens.ink2)
            }
        }
    }
}
