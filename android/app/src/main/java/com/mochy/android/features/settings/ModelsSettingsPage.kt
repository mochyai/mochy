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
import com.mochy.android.designsystem.components.MochyChip
import com.mochy.android.designsystem.components.MochyConfirmDialog
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.stores.SettingsStore

private enum class ModelFilterTab { CHAT, IMAGE }

/**
 * Section 4 — Enabled models catalog with `ModelAvatar`, capability badges, search/filter,
 * create/edit/delete model sheet (`ModelEditorSheet`), and failover priority `BindingSheet`.
 */
@Composable
internal fun ModelsSettingsPage(
    settingsStore: SettingsStore,
    onOpenEditor: (SettingsEditorRoute) -> Unit,
    modifier: Modifier = Modifier,
) {
    val state by settingsStore.state.collectAsStateWithLifecycle()
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    var searchQuery by remember { mutableStateOf("") }
    var filterTab by remember { mutableStateOf(ModelFilterTab.CHAT) }
    var pendingDelete by remember { mutableStateOf<ModelCatalogEntry?>(null) }

    val hasChat = state.models.any { !it.outputsImage }
    val hasImage = state.models.any { it.outputsImage }
    val filteredModels = remember(state.models, searchQuery, filterTab, hasChat, hasImage) {
        val q = searchQuery.trim().lowercase()
        state.models.filter { entry ->
            val matchesQuery = q.isEmpty() ||
                entry.name.lowercase().contains(q) ||
                entry.id.lowercase().contains(q)
            val matchesTab = if (q.isNotEmpty() || !(hasChat && hasImage)) {
                true
            } else {
                when (filterTab) {
                    ModelFilterTab.CHAT -> !entry.outputsImage
                    ModelFilterTab.IMAGE -> entry.outputsImage
                }
            }
            matchesQuery && matchesTab
        }
    }

    Box(modifier = modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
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

            item(key = "controls") {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        MochySurfaceInput(
                            value = searchQuery,
                            onValueChange = { searchQuery = it },
                            placeholder = "搜索模型名称或 ID…",
                            leadingIcon = {
                                MochyHugeicon(name = MochyIconName.Search, tint = tokens.ink3, size = 15.dp)
                            },
                            modifier = Modifier.weight(1f),
                        )
                        MochyButton(
                            text = "添加模型",
                            onClick = { onOpenEditor(SettingsEditorRoute.ModelEditor(initialModel = null)) },
                            variant = MochyButtonVariant.Primary,
                            size = MochyButtonSize.Md,
                            leadingIcon = {
                                MochyHugeicon(
                                    name = MochyIconName.Plus,
                                    tint = tokens.btnPrimaryFg,
                                    size = 15.dp,
                                )
                            },
                        )
                    }

                    if (hasChat && hasImage) {
                        MochyPillToggle(
                            options = listOf(
                                MochyPillOption(
                                    value = ModelFilterTab.CHAT,
                                    label = "对话",
                                    trailingCount = state.models.count { !it.outputsImage }.toString(),
                                ),
                                MochyPillOption(
                                    value = ModelFilterTab.IMAGE,
                                    label = "画图",
                                    trailingCount = state.models.count { it.outputsImage }.toString(),
                                ),
                            ),
                            selectedValue = filterTab,
                            onSelect = { filterTab = it },
                            style = MochyPillToggleStyle.Standard,
                        )
                    }
                }
            }

            if (filteredModels.isEmpty()) {
                item(key = "empty") {
                    MochyText(
                        text = if (state.isLoading) "正在加载模型目录…" else "暂无匹配的模型，点击右上角添加。",
                        style = typography.caption,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 4.dp, vertical = 16.dp),
                    )
                }
            } else {
                items(filteredModels, key = { it.id }) { model ->
                    ModelCatalogRow(
                        model = model,
                        onEdit = { onOpenEditor(SettingsEditorRoute.ModelEditor(initialModel = model)) },
                        onOpenBindings = { onOpenEditor(SettingsEditorRoute.BindingEditor(model)) },
                        onRequestDelete = { pendingDelete = model },
                    )
                }
            }
        }

        val delTarget = pendingDelete
        MochyConfirmDialog(
            visible = delTarget != null,
            title = "删除模型「${delTarget?.name.orEmpty()}」？",
            body = "删除后该模型将从模型目录移除，已关联渠道上的上游模型会转为未关联状态。",
            confirmLabel = "删除模型",
            isDanger = true,
            onConfirm = {
                val target = pendingDelete
                pendingDelete = null
                if (target != null) {
                    settingsStore.deleteModel(target.id, target.version)
                }
            },
            onDismissRequest = { pendingDelete = null },
        )
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun ModelCatalogRow(
    model: ModelCatalogEntry,
    onEdit: () -> Unit,
    onOpenBindings: () -> Unit,
    onRequestDelete: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .mochyClickable(
                feedback = MochyPressFeedback.RaisedNeutralFill,
                shape = shape,
                onClick = onEdit,
            )
            .padding(start = 12.dp, end = 6.dp, top = 10.dp, bottom = 10.dp),
        horizontalArrangement = Arrangement.spacedBy(10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        ModelAvatar(
            modelId = model.id,
            displayName = model.name,
            isDark = tokens.isDark,
            size = 36.dp,
            reducedMotion = MochyTheme.reducedMotion,
            accentColor = tokens.accent,
            accentFillColor = tokens.accentFill1,
            plateColor = tokens.plateSolid,
            lampRunColor = tokens.lampRun,
        )

        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            Row(
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = model.name,
                    style = typography.bodyMedium,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                MochyChip(text = model.formattedContextWindowLabel)
            }

            FlowRow(
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (model.supportsAgentTools) {
                    MochyBadge(text = "工具", variant = MochyBadgeVariant.Neutral)
                }
                if (model.supportsThinking) {
                    MochyBadge(
                        text = "思考 ${model.thinkingLadder.count { it != "off" }} 档",
                        variant = MochyBadgeVariant.Brand,
                    )
                }
                if (model.outputsImage) {
                    MochyBadge(text = "画图", variant = MochyBadgeVariant.Ok)
                }
                if (model.customRouteOrder) {
                    MochyBadge(text = "已单独排序", variant = MochyBadgeVariant.Brand)
                }
                if (!model.sendProblem.isNullOrBlank()) {
                    MochyBadge(text = model.sendProblem, variant = MochyBadgeVariant.Warn)
                }
            }
        }

        MochyIconButton(
            onClick = onOpenBindings,
            contentDescription = "渠道绑定与故障转移顺序",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.Link, tint = tokens.ink2, size = 16.dp)
        }

        MochyIconButton(
            onClick = onRequestDelete,
            contentDescription = "删除模型 ${model.name}",
            size = MochyIconButtonSize.Sm,
        ) {
            MochyHugeicon(name = MochyIconName.Trash2, tint = tokens.ink3, size = 16.dp)
        }
    }
}
