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
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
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
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.state.SettingsBindingDraft

/**
 * Full-screen pushed stack page for model-to-channel failover priority ordering with
 * keyboard-safe scrolling, `MochySaveBar` dirty tracking, and atomic versioned saves.
 */
@OptIn(ExperimentalLayoutApi::class)
@Composable
internal fun BindingEditorPage(
    draft: SettingsBindingDraft,
    model: ModelCatalogEntry,
    channels: List<ChannelConfig>,
    saveController: SettingsSaveController,
    showMasterToggle: Boolean = false,
    onBack: () -> Unit,
    onSaveBindings: (
        modelId: String,
        version: Long,
        priorityEnabled: Boolean,
        initialBindings: List<ModelChannelBinding>,
        orderedBindings: List<ModelChannelBinding>,
    ) -> Unit,
    onDraftChange: (SettingsBindingDraft) -> Unit,
    onDiscardDraft: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current

    val currentOnSaveBindings by rememberUpdatedState(onSaveBindings)
    val currentOnDiscardDraft by rememberUpdatedState(onDiscardDraft)
    val currentModel by rememberUpdatedState(model)
    val channelById = remember(channels) { channels.associateBy { it.id } }
    val isDirty = draft.isDirty

    LaunchedEffect(isDirty, draft, model.id, model.version) {
        saveController.isDirty = isDirty
        if (!saveController.isServerError) saveController.validationError = null
        saveController.onSaveAction = {
            val latest = currentModel
            val reindexed = draft.bindings.mapIndexed { idx, item ->
                item.copy(
                    modelId = latest.id,
                    upstreamModelId = item.upstreamModelId.trim().ifEmpty { latest.id },
                    priority = idx,
                )
            }
            currentOnSaveBindings(latest.id, latest.version, draft.priorityEnabled, draft.initialBindings, reindexed)
        }
        saveController.onDiscardAction = { currentOnDiscardDraft() }
    }

    fun updateField(transform: (SettingsBindingDraft) -> SettingsBindingDraft) {
        saveController.markEdited()
        onDraftChange(transform(draft))
    }

    val boundChannelIds = draft.bindings.map { it.channelId }.toSet()
    val availableToAdd = channels.filter { it.id !in boundChannelIds }
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    val navBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()

    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = "渠道故障转移顺序",
            subtitle = "${model.name} (${model.id})",
            onBack = onBack,
            applyStatusBarPadding = !isRegularShell,
            leadingNavContent = if (showMasterToggle) {
                { RegularCollapsedGlassNavCapsule() }
            } else {
                null
            },
            actions = {
                if (draft.priorityEnabled) {
                    MochyBadge(text = "已单独排序", variant = MochyBadgeVariant.Brand)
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
                MochyPillToggle(
                    options = listOf(
                        MochyPillOption(false, "跟随全局渠道顺序"),
                        MochyPillOption(true, "单独排序"),
                    ),
                    selectedValue = draft.priorityEnabled,
                    onSelect = { next ->
                        tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        updateField { it.copy(priorityEnabled = next) }
                    },
                    style = MochyPillToggleStyle.Standard,
                )

                if (draft.bindings.isEmpty()) {
                    MochyText(
                        text = "当前模型尚未绑定任何渠道，请从下方添加。",
                        style = typography.caption,
                        color = tokens.ink3,
                    )
                } else {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        draft.bindings.forEachIndexed { index, binding ->
                            val channel = channelById[binding.channelId]
                            val vendor = remember(channel) {
                                channel?.let {
                                    ChannelIconResolver.resolve(it.name, it.baseUrl, it.presetId, it.isOfficialEndpoint)
                                }
                            }
                            val rowShape = RoundedCornerShape(MochyRadius.Lg)
                            Column(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .clip(rowShape)
                                    .background(tokens.fill1, rowShape)
                                    .padding(10.dp),
                                verticalArrangement = Arrangement.spacedBy(8.dp),
                            ) {
                                Row(
                                    modifier = Modifier.fillMaxWidth(),
                                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    if (vendor != null) {
                                        BrandMark(vendor = vendor, isDark = tokens.isDark, size = 24.dp, isTile = true, tileLineColor = tokens.line)
                                    }
                                    Column(modifier = Modifier.weight(1f)) {
                                        MochyText(
                                            text = "${index + 1}. ${channel?.name ?: binding.channelId}",
                                            style = typography.bodyMedium,
                                            color = tokens.ink,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis,
                                        )
                                        MochyText(text = binding.requestFormat, style = typography.metaMono, color = tokens.ink3)
                                    }
                                    if (draft.priorityEnabled) {
                                        MochyIconButton(
                                            onClick = {
                                                if (index > 0) {
                                                    tactile?.trigger(TactileBoundary.THINKING_DETENT)
                                                    updateField { it.copy(bindings = it.bindings.swapAt(index, index - 1)) }
                                                }
                                            },
                                            contentDescription = "上移优先级",
                                            size = MochyIconButtonSize.Sm,
                                            enabled = index > 0,
                                        ) {
                                            MochyHugeicon(name = MochyIconName.ChevronUp, tint = tokens.ink2, size = 15.dp)
                                        }
                                        MochyIconButton(
                                            onClick = {
                                                if (index < draft.bindings.lastIndex) {
                                                    tactile?.trigger(TactileBoundary.THINKING_DETENT)
                                                    updateField { it.copy(bindings = it.bindings.swapAt(index, index + 1)) }
                                                }
                                            },
                                            contentDescription = "下移优先级",
                                            size = MochyIconButtonSize.Sm,
                                            enabled = index < draft.bindings.lastIndex,
                                        ) {
                                            MochyHugeicon(name = MochyIconName.ChevronDown, tint = tokens.ink2, size = 15.dp)
                                        }
                                    }
                                    MochyIconButton(
                                        onClick = {
                                            updateField { it.copy(bindings = it.bindings.filterIndexed { i, _ -> i != index }) }
                                        },
                                        contentDescription = "移除渠道绑定",
                                        size = MochyIconButtonSize.Sm,
                                    ) {
                                        MochyHugeicon(name = MochyIconName.X, tint = tokens.dangerInk, size = 15.dp)
                                    }
                                }
                                MochySurfaceInput(
                                    value = binding.upstreamModelId,
                                    onValueChange = { nextUpstream ->
                                        updateField {
                                            it.copy(
                                                bindings = it.bindings.mapIndexed { i, item ->
                                                    if (i == index) item.copy(upstreamModelId = nextUpstream) else item
                                                },
                                            )
                                        }
                                    },
                                    placeholder = "上游模型 ID（如 ${model.id}）",
                                    textStyle = typography.codeSmall,
                                )
                            }
                        }
                    }
                }

                if (availableToAdd.isNotEmpty()) {
                    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        MochyText(text = "快速挂载其他渠道", style = typography.caption, color = tokens.ink3)
                        FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            availableToAdd.forEach { ch ->
                                val chipShape = RoundedCornerShape(MochyRadius.Md)
                                Row(
                                    modifier = Modifier
                                        .clip(chipShape)
                                        .background(tokens.fill1, chipShape)
                                        .mochyClickable(
                                            feedback = MochyPressFeedback.RaisedNeutralFill,
                                            shape = chipShape,
                                            onClick = {
                                                updateField {
                                                    it.copy(
                                                        bindings = it.bindings + ModelChannelBinding(
                                                            channelId = ch.id,
                                                            modelId = model.id,
                                                            upstreamModelId = model.id,
                                                            requestFormat = ch.requestFormats.firstOrNull() ?: "openai",
                                                            priority = it.bindings.size,
                                                        ),
                                                    )
                                                }
                                            },
                                        )
                                        .padding(horizontal = 10.dp, vertical = 6.dp),
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                ) {
                                    MochyHugeicon(name = MochyIconName.Plus, tint = tokens.accentInk, size = 13.dp)
                                    MochyText(text = ch.name, style = typography.captionMedium, color = tokens.ink)
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

@Composable
internal fun BindingLoadingPlaceholder(
    model: ModelCatalogEntry,
    errorMessage: String?,
    showMasterToggle: Boolean = false,
    onBack: () -> Unit,
    onRetry: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = "渠道故障转移顺序",
            subtitle = "${model.name} (${model.id})",
            onBack = onBack,
            applyStatusBarPadding = !isRegularShell,
            leadingNavContent = if (showMasterToggle) {
                { RegularCollapsedGlassNavCapsule() }
            } else {
                null
            },
        )
        Box(
            modifier = Modifier.weight(1f).fillMaxWidth().padding(24.dp),
            contentAlignment = Alignment.Center,
        ) {
            Column(
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                MochyText(
                    text = errorMessage?.takeIf { it.isNotBlank() } ?: "正在加载模型与渠道…",
                    style = typography.caption,
                    color = if (errorMessage.isNullOrBlank()) tokens.ink3 else tokens.dangerInk,
                )
                if (!errorMessage.isNullOrBlank()) {
                    MochyButton(
                        text = "重试",
                        onClick = onRetry,
                        variant = MochyButtonVariant.Quiet,
                        size = MochyButtonSize.Md,
                    )
                }
            }
        }
    }
}

private fun <T> List<T>.swapAt(a: Int, b: Int): List<T> {
    val mutable = toMutableList()
    val tmp = mutable[a]
    mutable[a] = mutable[b]
    mutable[b] = tmp
    return mutable
}
