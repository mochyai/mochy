package com.mochy.android.features.chat.composer

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyInputSurfaceStyle
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochySheetScaffold
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyConversationIcon
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelRoutePlan
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary

/**
 * Layer-3 `MochySheetScaffold` responder picker listing Agents + Models with all 18 AI vendor
 * brand icons, live search filter, capability tags (vision/thinking/image), and channel route
 * health summary.
 */
@Composable
fun ComposerResponderMenu(
    visible: Boolean,
    workMode: WorkMode,
    models: List<ModelCatalogEntry>,
    agentPresets: List<AgentPreset>,
    selectedModelId: String?,
    selectedAgentId: String?,
    onSelectModel: (ModelCatalogEntry) -> Unit,
    onSelectAgent: (AgentPreset) -> Unit,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    routePlan: ModelRoutePlan? = null,
    onSelectWorkMode: ((WorkMode) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val tactile = LocalTactileEngine.current
    var searchQuery by remember(visible) { mutableStateOf("") }

    val enabledModels = remember(models) { models.filter { it.enabled } }
    val normalizedQuery = searchQuery.trim().lowercase()
    val filteredAgents = remember(agentPresets, normalizedQuery) {
        if (normalizedQuery.isEmpty()) {
            agentPresets
        } else {
            agentPresets.filter { preset ->
                preset.spec.name.lowercase().contains(normalizedQuery) ||
                    preset.spec.modelId.lowercase().contains(normalizedQuery) ||
                    preset.spec.description.lowercase().contains(normalizedQuery)
            }
        }
    }
    val filteredModels = remember(enabledModels, normalizedQuery) {
        if (normalizedQuery.isEmpty()) {
            enabledModels
        } else {
            enabledModels.filter { model ->
                model.name.lowercase().contains(normalizedQuery) ||
                    model.id.lowercase().contains(normalizedQuery) ||
                    model.description.lowercase().contains(normalizedQuery)
            }
        }
    }

    MochySheetScaffold(
        visible = visible,
        onDismissRequest = onDismiss,
        modifier = modifier,
        sheetTitle = "选择回答者",
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(text = "选择回答者", style = MochyTheme.typography.heading, color = tokens.ink)

                if (onSelectWorkMode != null) {
                    MochyPillToggle(
                        options = listOf(
                            MochyPillOption(
                                value = WorkMode.AGENT,
                                label = "Agent",
                                leadingIcon = {
                                    AgentSymbol(
                                        tint = if (workMode == WorkMode.AGENT) tokens.ink else tokens.ink3,
                                        size = 13.dp,
                                        reducedMotion = MochyTheme.reducedMotion,
                                    )
                                },
                            ),
                            MochyPillOption(
                                value = WorkMode.CHAT,
                                label = "对话",
                                leadingIcon = {
                                    MochyConversationIcon(
                                        tint = if (workMode == WorkMode.CHAT) tokens.ink else tokens.ink3,
                                        size = 12.dp,
                                    )
                                },
                            ),
                        ),
                        selectedValue = workMode,
                        onSelect = { nextMode ->
                            tactile?.trigger(TactileBoundary.MODE_TOGGLE)
                            onSelectWorkMode(nextMode)
                        },
                        style = MochyPillToggleStyle.RecessedGlass,
                    )
                }
            }

            MochySurfaceInput(
                value = searchQuery,
                onValueChange = { searchQuery = it },
                placeholder = "搜索 Agent 或模型名称",
                surfaceStyle = MochyInputSurfaceStyle.QuietFill,
                leadingIcon = {
                    MochyHugeicon(name = MochyIconName.Search, tint = tokens.ink3, size = 15.dp)
                },
                trailingIcon = if (searchQuery.isNotEmpty()) {
                    {
                        MochyHugeicon(
                            name = MochyIconName.X,
                            tint = tokens.ink3,
                            size = 14.dp,
                            modifier = Modifier.mochyClickable(
                                role = Role.Button,
                                feedback = MochyPressFeedback.None,
                                onClickLabel = "清空搜索",
                                onClick = { searchQuery = "" },
                            ),
                        )
                    }
                } else {
                    null
                },
            )

            val routeSummary = routePlan?.formatDraftRouteHint()
            if (routePlan != null && !routeSummary.isNullOrBlank()) {
                val hasIssue = routePlan.viaChannelId == null
                val bannerShape = RoundedCornerShape(MochyRadius.Md)
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(bannerShape)
                        .background(if (hasIssue) tokens.warnSoft else tokens.fill1, bannerShape)
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyHugeicon(
                        name = if (hasIssue) MochyIconName.AlertCircle else MochyIconName.Activity,
                        tint = if (hasIssue) tokens.warnInk else tokens.ink2,
                        size = 13.dp,
                    )
                    MochyText(
                        text = routeSummary,
                        style = MochyTheme.typography.caption,
                        color = if (hasIssue) tokens.warnInk else tokens.ink2,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
        }

        LazyColumn(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 420.dp)
                .padding(start = 12.dp, end = 12.dp, bottom = 16.dp),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (filteredAgents.isNotEmpty()) {
                item(key = "header_agents") { ResponderSectionCaption("Agent 预设 (${filteredAgents.size})") }
                items(items = filteredAgents, key = { "agent_${it.id}" }) { preset ->
                    AgentResponderRow(
                        preset = preset,
                        selected = preset.id == selectedAgentId,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onSelectAgent(preset)
                            onDismiss()
                        },
                    )
                }
            }

            if (filteredModels.isNotEmpty()) {
                item(key = "header_models") { ResponderSectionCaption("模型目录 (${filteredModels.size})") }
                items(items = filteredModels, key = { "model_${it.id}" }) { model ->
                    ModelResponderRow(
                        model = model,
                        selected = selectedAgentId == null && model.id == selectedModelId,
                        onClick = {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            onSelectModel(model)
                            onDismiss()
                        },
                    )
                }
            }

            if (filteredAgents.isEmpty() && filteredModels.isEmpty()) {
                item(key = "empty_responders") {
                    MochyText(
                        text = if (normalizedQuery.isEmpty()) "暂无可用回答者" else "未找到匹配的 Agent 或模型",
                        style = MochyTheme.typography.body,
                        color = tokens.ink3,
                        modifier = Modifier.padding(horizontal = 12.dp, vertical = 20.dp),
                    )
                }
            }
        }
    }
}
