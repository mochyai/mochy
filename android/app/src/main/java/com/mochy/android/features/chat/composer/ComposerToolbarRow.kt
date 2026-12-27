package com.mochy.android.features.chat.composer

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.content.ReceiveContentListener
import androidx.compose.foundation.content.contentReceiver
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.TextFieldState
import androidx.compose.foundation.text.input.clearText
import androidx.compose.foundation.text.input.setTextAndPlaceCursorAtEnd
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.focus.focusRequester
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.isAltPressed
import androidx.compose.ui.input.key.isCtrlPressed
import androidx.compose.ui.input.key.isMetaPressed
import androidx.compose.ui.input.key.isShiftPressed
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.onPreviewKeyEvent
import androidx.compose.ui.input.key.type
import androidx.compose.ui.input.pointer.PointerIcon
import androidx.compose.ui.input.pointer.pointerHoverIcon
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.LocalMochyIsCoveredByOverlayMaster
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ThinkingLadderRules
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment

/**
 * Handles hardware keyboard shortcuts for the composer strictly on [KeyEventType.KeyDown] and
 * only when no CJK IME composition span is active (`hasActiveComposition == false`) and the
 * detail pane is not covered by an overlay master drawer (`isCoveredByOverlayMaster == false`).
 *
 * - `Ctrl/Meta+Enter`: sends (or enqueues while streaming) when [canSubmit] is true.
 * - `Ctrl/Meta+.`: stops the active streaming run when [isStreaming] is true.
 */
internal fun handleComposerShortcutKeyEvent(
    event: KeyEvent,
    hasActiveComposition: Boolean,
    canSubmit: Boolean,
    isStreaming: Boolean,
    onPrimarySend: () -> Unit,
    onStopRun: () -> Unit,
    isCoveredByOverlayMaster: Boolean = false,
): Boolean {
    if (event.type != KeyEventType.KeyDown || hasActiveComposition || isCoveredByOverlayMaster) return false
    if (event.nativeKeyEvent.repeatCount > 0) return false
    val hasPrimaryModifier = event.isCtrlPressed || event.isMetaPressed
    // Never intercept Shift+Enter or Alt combinations so multiline newline input stays intact.
    if (!hasPrimaryModifier || event.isAltPressed || event.isShiftPressed) return false
    return when (event.key) {
        Key.Enter, Key.NumPadEnter -> {
            if (canSubmit) {
                onPrimarySend()
                true
            } else {
                false
            }
        }
        Key.Period -> {
            if (isStreaming) {
                onStopRun()
                true
            } else {
                false
            }
        }
        else -> false
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun ComposerMessageInput(
    textFieldState: TextFieldState,
    focusRequester: FocusRequester,
    pasteListener: ReceiveContentListener,
    textStyle: TextStyle,
    maxInputHeight: Dp,
    maxInputLines: Int,
    placeholderText: String,
    canSubmit: Boolean,
    hasActiveComposition: Boolean,
    isStreaming: Boolean,
    onFocusChange: (Boolean) -> Unit,
    onPrimarySend: () -> Unit,
    onStopRun: () -> Unit,
) {
    val tokens = MochyTheme.tokens
    val focusManager = LocalFocusManager.current
    val keyboardController = LocalSoftwareKeyboardController.current
    val isCoveredByOverlayMaster = LocalMochyIsCoveredByOverlayMaster.current
    val currentIsImeComposing by rememberUpdatedState(LocalMochyIsImeComposing.current)
    val currentIsCoveredByOverlayMaster by rememberUpdatedState(isCoveredByOverlayMaster)
    val currentOnFocusChange by rememberUpdatedState(onFocusChange)
    val guardedPasteListener = remember(pasteListener) {
        ReceiveContentListener { content ->
            if (currentIsCoveredByOverlayMaster) content else pasteListener.onReceive(content)
        }
    }

    LaunchedEffect(isCoveredByOverlayMaster) {
        if (isCoveredByOverlayMaster) {
            focusManager.clearFocus(force = true)
            keyboardController?.hide()
            currentOnFocusChange(false)
        }
    }

    BasicTextField(
        state = textFieldState,
        enabled = !isCoveredByOverlayMaster,
        readOnly = isCoveredByOverlayMaster,
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 30.dp, max = maxInputHeight)
            .focusRequester(focusRequester)
            .onFocusChanged { state ->
                if (currentIsCoveredByOverlayMaster && state.isFocused) {
                    focusManager.clearFocus(force = true)
                    currentOnFocusChange(false)
                } else {
                    currentOnFocusChange(state.isFocused && !currentIsCoveredByOverlayMaster)
                }
            }
            .onPreviewKeyEvent { event ->
                handleComposerShortcutKeyEvent(
                    event = event,
                    hasActiveComposition = textFieldState.composition != null || currentIsImeComposing,
                    isCoveredByOverlayMaster = currentIsCoveredByOverlayMaster,
                    canSubmit = canSubmit,
                    isStreaming = isStreaming,
                    onPrimarySend = onPrimarySend,
                    onStopRun = onStopRun,
                )
            }
            .let { mod -> if (isCoveredByOverlayMaster) mod else mod.contentReceiver(guardedPasteListener) },
        textStyle = textStyle,
        cursorBrush = SolidColor(tokens.accent),
        lineLimits = TextFieldLineLimits.MultiLine(minHeightInLines = 1, maxHeightInLines = maxInputLines),
        keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
        onKeyboardAction = { performDefaultAction ->
            if (currentIsCoveredByOverlayMaster) return@BasicTextField
            if (canSubmit && !hasActiveComposition && !currentIsImeComposing) {
                onPrimarySend()
            } else {
                performDefaultAction()
            }
        },
        decorator = { innerTextField ->
            Box(contentAlignment = Alignment.CenterStart) {
                if (textFieldState.text.isEmpty()) {
                    MochyText(
                        text = placeholderText,
                        style = MochyTheme.typography.body,
                        color = tokens.ink3,
                        maxLines = 1,
                    )
                }
                innerTextField()
            }
        },
    )
}

@Composable
internal fun ComposerToolbarRow(
    activeSheet: ActiveComposerSheet,
    activeAgent: AgentPreset?,
    activeModel: ModelCatalogEntry?,
    requestedThinkingLevel: String?,
    selectedEnvironmentId: String?,
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    workMode: WorkMode,
    environmentLocked: Boolean,
    pairingEnabled: Boolean,
    isStreaming: Boolean,
    hasSendableContent: Boolean,
    canSubmit: Boolean,
    hasActiveComposition: Boolean,
    isUltraNarrow: Boolean,
    onActiveSheetChange: (ActiveComposerSheet) -> Unit,
    onPrimarySend: () -> Unit,
    onStopRun: () -> Unit,
    onToggleWorkMode: ((WorkMode) -> Unit)? = null,
) {
    val isCoveredByOverlayMaster = LocalMochyIsCoveredByOverlayMaster.current
    BoxWithConstraints(
        modifier = Modifier
            .fillMaxWidth()
            .padding(
                start = if (isUltraNarrow) 4.dp else 10.dp,
                end = if (isUltraNarrow) 4.dp else 6.dp,
            ),
    ) {
        val toolbarWidth = maxWidth
        val isExtremelyNarrow = toolbarWidth < 296.dp
        val isDualActionSqueezed = isStreaming && hasSendableContent && toolbarWidth < 268.dp
        val activeTier = ThinkingLadderRules.snapTierToLadder(
            requestedTier = requestedThinkingLevel ?: activeAgent?.spec?.thinkingTier ?: "auto",
            ladder = activeModel?.thinkingLadder.orEmpty(),
        )
        val showThinking = activeModel?.supportsThinking != false && !isDualActionSqueezed
        val showEnvironment = workMode == WorkMode.AGENT &&
            (sandboxes.isNotEmpty() || pairedMachines.isNotEmpty() || pairingEnabled)

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .height(40.dp),
            horizontalArrangement = Arrangement.spacedBy(2.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier.weight(1f),
                horizontalArrangement = Arrangement.spacedBy(if (isExtremelyNarrow) 2.dp else 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                ComposerResponderGroovePill(
                    responderName = activeAgent?.spec?.name ?: activeModel?.name ?: "选择模型",
                    modelId = activeModel?.id ?: activeAgent?.spec?.modelId,
                    workMode = workMode,
                    isAgent = activeAgent != null || workMode == WorkMode.AGENT,
                    onOpenResponderSheet = { onActiveSheetChange(ActiveComposerSheet.RESPONDER) },
                    onToggleWorkMode = onToggleWorkMode,
                    compact = isExtremelyNarrow,
                    showChevron = !isExtremelyNarrow,
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .widthIn(min = 84.dp)
                        .pointerHoverIcon(PointerIcon.Hand),
                )

                if (showThinking) {
                    Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                        ThinkingTriggerPill(
                            tier = activeTier,
                            isMaxTier = activeModel != null &&
                                activeTier != "auto" &&
                                activeTier != "off" &&
                                activeTier == activeModel.thinkingLadder.lastOrNull(),
                            compact = isExtremelyNarrow,
                            onClick = { onActiveSheetChange(ActiveComposerSheet.THINKING) },
                        )
                    }
                }

                if (showEnvironment) {
                    ComposerEnvironmentChip(
                        selectedEnvironmentId = selectedEnvironmentId,
                        sandboxes = sandboxes,
                        pairedMachines = pairedMachines,
                        availableWidthDp = if (isUltraNarrow) 0.dp else toolbarWidth,
                        environmentLocked = environmentLocked,
                        active = activeSheet == ActiveComposerSheet.ENVIRONMENT,
                        compact = isExtremelyNarrow,
                        onClick = { onActiveSheetChange(ActiveComposerSheet.ENVIRONMENT) },
                        modifier = Modifier.pointerHoverIcon(PointerIcon.Hand),
                    )
                }

                Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                    ComposerToolbarIconButton(
                        icon = MochyIconName.Plus,
                        contentDescription = "添加附件",
                        compact = isExtremelyNarrow,
                        onClick = { onActiveSheetChange(ActiveComposerSheet.ATTACH) },
                    )
                }
            }

            if (isStreaming) {
                Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                    StopRunCircleButton(compact = isExtremelyNarrow, onClick = onStopRun)
                }
            }
            if (!isStreaming || hasSendableContent) {
                Box(modifier = Modifier.pointerHoverIcon(PointerIcon.Hand)) {
                    SendActionCircleButton(
                        enabled = canSubmit && !hasActiveComposition && !isCoveredByOverlayMaster,
                        isEnqueue = isStreaming,
                        compact = isExtremelyNarrow,
                        onClick = onPrimarySend,
                    )
                }
            }
        }
    }
}

@Composable
internal fun ComposerDraftSyncEffects(
    textFieldState: TextFieldState,
    draftSlotId: Int,
    draftText: String,
    draftVersion: Long,
    draftSyncTracker: ComposerDraftSyncTracker,
    onTextChange: (String) -> Unit,
    onImeComposingChange: ((Boolean) -> Unit)?,
) {
    val currentDraftText by rememberUpdatedState(draftText)
    val currentOnTextChange by rememberUpdatedState(onTextChange)
    val currentOnImeComposingChange by rememberUpdatedState(onImeComposingChange)

    LaunchedEffect(textFieldState, draftSlotId) {
        var lastReportedComposing = false
        snapshotFlow { textFieldState.text.toString() to (textFieldState.composition != null) }
            .distinctUntilChanged()
            .collect { (editorText, hasComposition) ->
                if (hasComposition != lastReportedComposing) {
                    lastReportedComposing = hasComposition
                    currentOnImeComposingChange?.invoke(hasComposition)
                }
                val deferred = draftSyncTracker.consumeDeferredIfReady(editorText, hasComposition)
                if (deferred != null) {
                    if (deferred.isEmpty()) textFieldState.clearText()
                    else textFieldState.setTextAndPlaceCursorAtEnd(deferred)
                    if (deferred != currentDraftText) {
                        draftSyncTracker.onLocalTextChanged(deferred)
                        currentOnTextChange(deferred)
                    }
                    return@collect
                }
                if (editorText != currentDraftText) {
                    draftSyncTracker.onLocalTextChanged(editorText)
                    currentOnTextChange(editorText)
                }
            }
    }

    LaunchedEffect(draftText, draftVersion, draftSlotId) {
        val editorText = textFieldState.text.toString()
        val hasComposition = textFieldState.composition != null
        when (draftSyncTracker.onExternalDraftObserved(draftText, editorText, hasComposition, draftVersion = draftVersion)) {
            ExternalDraftSyncDecision.APPLY_NOW -> {
                if (draftText.isEmpty()) textFieldState.clearText()
                else textFieldState.setTextAndPlaceCursorAtEnd(draftText)
            }
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION, -> Unit
        }
    }
}
