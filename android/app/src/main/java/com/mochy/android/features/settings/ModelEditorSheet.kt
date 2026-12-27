package com.mochy.android.features.settings

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyButton
import com.mochy.android.designsystem.components.MochyButtonSize
import com.mochy.android.designsystem.components.MochyButtonVariant
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochySlider
import com.mochy.android.designsystem.components.MochySurfaceInput
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.CompactionThresholdMode
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.domain.session.ThinkingLadderRules
import com.mochy.android.domain.session.ThinkingLevelsPatch
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.RegularCollapsedGlassNavCapsule
import com.mochy.android.stores.state.SettingsModelDraft
import kotlin.math.roundToInt

/**
 * Full-screen pushed stack page for creating or editing catalog models with `MochySlider`
 * sweet-spot compaction threshold, [ThinkingLadderField], keyboard-safe scrolling, and `MochySaveBar`.
 */
@Composable
internal fun ModelEditorPage(
    draft: SettingsModelDraft,
    initialModel: ModelCatalogEntry?,
    saveController: SettingsSaveController,
    showMasterToggle: Boolean = false,
    onBack: () -> Unit,
    onSave: (ModelMutationRequest, modelId: String?) -> Unit,
    onDraftChange: (SettingsModelDraft) -> Unit,
    onDiscardDraft: () -> Unit,
    onRequestDelete: ((ModelCatalogEntry) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val currentOnSave by rememberUpdatedState(onSave)
    val currentOnDiscardDraft by rememberUpdatedState(onDiscardDraft)
    val isEdit = draft.isEdit

    val parsedWindow = (draft.contextWindowText.toIntOrNull() ?: 128_000).coerceAtLeast(4_000)
    val defaultSweetSpot = initialModel?.sweetSpotTokens ?: ((parsedWindow * 0.72f).roundToInt())

    val isDirty = draft.isDirty
    val validationError = if (isDirty && draft.nameInput.isBlank()) "请输入模型名称" else null

    LaunchedEffect(isDirty, validationError, draft, initialModel?.outputsImage) {
        saveController.isDirty = isDirty
        if (!saveController.isServerError || validationError != null) {
            saveController.validationError = validationError
        }
        saveController.onSaveAction = if (validationError == null) {
            {
                val modeSlug = when (draft.compactionMode) {
                    CompactionThresholdMode.SWEET_SPOT -> "sweet"
                    CompactionThresholdMode.FULL_WINDOW -> "full"
                    CompactionThresholdMode.CUSTOM -> "custom"
                }
                val threshold = when (draft.compactionMode) {
                    CompactionThresholdMode.SWEET_SPOT, CompactionThresholdMode.FULL_WINDOW -> 0
                    CompactionThresholdMode.CUSTOM -> draft.customThresholdTokens.coerceIn(4_000, parsedWindow)
                }
                val ladderPatch = if (initialModel?.outputsImage == true) {
                    ThinkingLevelsPatch.Unchanged
                } else {
                    draft.thinkingPatch
                }
                currentOnSave(
                    ModelMutationRequest(
                        key = draft.keyInput.trim().takeIf { it.isNotEmpty() },
                        name = draft.nameInput.trim(),
                        description = draft.descInput.trim(),
                        contextWindow = parsedWindow,
                        compactionMode = modeSlug,
                        compactionThreshold = threshold,
                        thinkingLevels = ladderPatch,
                        instructions = draft.instructionsInput,
                        version = draft.resourceVersion,
                    ),
                    draft.resourceId,
                )
            }
        } else {
            null
        }
        saveController.onDiscardAction = { currentOnDiscardDraft() }
    }

    fun updateField(transform: (SettingsModelDraft) -> SettingsModelDraft) {
        saveController.markEdited()
        onDraftChange(transform(draft))
    }

    val isRegularShell = LocalMochyAdaptiveMetrics.current.isRegularShell
    val navBottom = if (isRegularShell) 0.dp else WindowInsets.navigationBars.asPaddingValues().calculateBottomPadding()

    Column(modifier = Modifier.fillMaxSize()) {
        MochyPageHeader(
            title = if (isEdit) "编辑模型" else "添加模型",
            subtitle = initialModel?.name,
            onBack = onBack,
            applyStatusBarPadding = !isRegularShell,
            leadingNavContent = if (showMasterToggle) {
                { RegularCollapsedGlassNavCapsule() }
            } else {
                null
            },
            actions = {
                if (initialModel != null && onRequestDelete != null) {
                    MochyButton(
                        text = "删除",
                        onClick = { onRequestDelete(initialModel) },
                        variant = MochyButtonVariant.GhostDanger,
                        size = MochyButtonSize.Sm,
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
                LabeledModelInput("模型名称", draft.nameInput, "例如：Claude Sonnet") { next ->
                    updateField { it.copy(nameInput = next) }
                }
                LabeledModelInput(
                    label = "模型 ID",
                    value = draft.keyInput,
                    placeholder = "例如：claude-sonnet-4",
                    readOnly = isEdit,
                    onValueChange = { next -> updateField { it.copy(keyInput = next) } },
                )
                LabeledModelInput("简介（可选）", draft.descInput, "一句话描述模型定位") { next ->
                    updateField { it.copy(descInput = next) }
                }
                LabeledModelInput(
                    label = "上下文窗口（Tokens）",
                    value = draft.contextWindowText,
                    placeholder = "128000",
                    keyboardType = KeyboardType.Number,
                    onValueChange = { raw ->
                        val digits = raw.filter(Char::isDigit).take(8)
                        updateField { it.copy(contextWindowText = digits) }
                    },
                )

                if (initialModel?.outputsImage != true) {
                    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            MochyText(text = "上下文压缩阈值", style = typography.bodyMedium, color = tokens.ink)
                            if (draft.compactionMode == CompactionThresholdMode.SWEET_SPOT || draft.snappedToSweetSpot) {
                                MochyBadge(text = "推荐甜点", variant = MochyBadgeVariant.Brand)
                            }
                        }

                        MochyPillToggle(
                            options = listOf(
                                MochyPillOption(CompactionThresholdMode.SWEET_SPOT, "推荐甜点"),
                                MochyPillOption(CompactionThresholdMode.FULL_WINDOW, "跑满窗口"),
                                MochyPillOption(CompactionThresholdMode.CUSTOM, "自定义"),
                            ),
                            selectedValue = draft.compactionMode,
                            onSelect = { next -> updateField { it.copy(compactionMode = next) } },
                            style = MochyPillToggleStyle.Standard,
                        )

                        if (draft.compactionMode == CompactionThresholdMode.CUSTOM) {
                            val clamped = draft.customThresholdTokens.coerceIn(4_000, parsedWindow)
                            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                                MochyText(text = "触发压缩", style = typography.caption, color = tokens.ink2)
                                MochyText(
                                    text = "${clamped / 1000}K / ${parsedWindow / 1000}K",
                                    style = typography.metaMono,
                                    color = if (draft.snappedToSweetSpot) tokens.accentInk else tokens.ink,
                                )
                            }
                            MochySlider(
                                value = clamped.toFloat(),
                                onValueChange = { raw ->
                                    val (resolved, didSnap) = ThinkingLadderRules.snapToSweetSpotIfClose(
                                        candidateTokens = raw.roundToInt(),
                                        contextWindow = parsedWindow,
                                        sweetSpotTokens = defaultSweetSpot,
                                    )
                                    if (didSnap && !draft.snappedToSweetSpot) tactile?.trigger(TactileBoundary.THINKING_DETENT)
                                    updateField { it.copy(customThresholdTokens = resolved, snappedToSweetSpot = didSnap) }
                                },
                                valueRange = 4_000f..parsedWindow.toFloat().coerceAtLeast(8_000f),
                                sweetSpotValue = defaultSweetSpot.toFloat().coerceIn(4_000f, parsedWindow.toFloat()),
                                sweetSpotSnapTolerance = ThinkingLadderRules.SWEET_SPOT_MAGNET_TOLERANCE,
                                onDetentSnapped = { tactile?.trigger(TactileBoundary.THINKING_DETENT) },
                            )
                        }
                    }

                    val defaultLadder = listOf("off", "low", "medium", "high")
                    ThinkingLadderField(
                        rungs = draft.thinkingRungs,
                        selectedTier = draft.selectedTier,
                        onSelectTier = { tier -> onDraftChange(draft.copy(selectedTier = tier)) },
                        editable = true,
                        onRungsChange = { next ->
                            updateField { it.copy(thinkingRungs = next, thinkingPatch = ThinkingLevelsPatch.Custom(next)) }
                        },
                        showResetToDefault = draft.thinkingPatch != ThinkingLevelsPatch.ResetToDefault &&
                            (draft.thinkingRungs != defaultLadder || draft.thinkingPatch is ThinkingLevelsPatch.Custom || isEdit),
                        onResetToDefault = {
                            updateField {
                                it.copy(
                                    thinkingRungs = defaultLadder,
                                    thinkingPatch = ThinkingLevelsPatch.ResetToDefault,
                                    selectedTier = ThinkingLadderRules.snapTierToLadder(it.selectedTier, defaultLadder),
                                )
                            }
                        },
                    )
                }

                Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                    MochyText(text = "补充指令（Developer Prompt）", style = typography.captionMedium, color = tokens.inkSoft)
                    MochySurfaceInput(
                        value = draft.instructionsInput,
                        onValueChange = { next -> updateField { it.copy(instructionsInput = next) } },
                        placeholder = "附加在该模型请求前的开发者指令…",
                        singleLine = false,
                        minLines = 4,
                        maxLines = 8,
                        minHeight = 104.dp,
                    )
                }
            }
        }
    }
}

@Composable
private fun LabeledModelInput(
    label: String,
    value: String,
    placeholder: String,
    readOnly: Boolean = false,
    keyboardType: KeyboardType = KeyboardType.Text,
    onValueChange: (String) -> Unit,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        MochyText(text = label, style = typography.captionMedium, color = tokens.inkSoft)
        MochySurfaceInput(
            value = value,
            onValueChange = onValueChange,
            placeholder = placeholder,
            readOnly = readOnly,
            keyboardOptions = KeyboardOptions(keyboardType = keyboardType),
        )
    }
}
