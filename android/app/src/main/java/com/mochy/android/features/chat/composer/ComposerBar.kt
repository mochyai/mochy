package com.mochy.android.features.chat.composer

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInWindow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextRange
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.workspaceRaised
import com.mochy.android.designsystem.tokens.LocalMochyAdaptiveMetrics
import com.mochy.android.designsystem.tokens.LocalMochyImeComposingReporter
import com.mochy.android.designsystem.tokens.LocalMochyIsCoveredByOverlayMaster
import com.mochy.android.designsystem.tokens.LocalMochyIsImeComposing
import com.mochy.android.designsystem.tokens.MochyFontFeatureSettings
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.UsageSnapshot
import com.mochy.android.domain.layout.HorizontalClearInsetDp
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.workspace.PairedMachine
import com.mochy.android.domain.workspace.SandboxEnvironment
import com.mochy.android.features.chat.resolveReadingColumnHorizontalInsets
import com.mochy.android.shared.feedback.LocalAmbientSoundEngine
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.stores.DraftUiState

/**
 * Unified `.workspace-raised` (`0.94f`, strictly zero blur) `16.dp`-radius IM composer sitting
 * above `max(WindowInsets.ime, WindowInsets.navigationBars)`.
 *
 * - Uses Compose Foundation's [BasicTextField] `TextFieldState` overload so `commitContent` rich
 *   image paste via [contentReceiver] works natively on Android 15/16.
 * - Guards external Store `draft.text` syncs via [ComposerDraftSyncTracker] so stale echoes never
 *   clobber active CJK IME composition spans or jump the cursor.
 * - Locks [ComposerSendGuard] until real draft/submission state changes (no blind timer).
 */
@OptIn(ExperimentalFoundationApi::class)
@Composable
fun ComposerBar(
    draft: DraftUiState,
    queuedTurns: List<QueuedTurn>,
    models: List<ModelCatalogEntry>,
    agentPresets: List<AgentPreset>,
    sandboxes: List<SandboxEnvironment>,
    pairedMachines: List<PairedMachine>,
    workMode: WorkMode,
    isStreaming: Boolean,
    activeSheet: ActiveComposerSheet,
    onActiveSheetChange: (ActiveComposerSheet) -> Unit,
    onTextChange: (String) -> Unit,
    onSend: () -> Unit,
    onStopRun: () -> Unit,
    onEnqueueTurn: () -> Unit,
    onUpdateQueuedDeliveryMode: (turnId: String, mode: QueuedDeliveryMode) -> Unit,
    onWithdrawQueuedTurn: (QueuedTurn) -> Unit,
    onAddAttachment: (DraftAttachment) -> Unit,
    onRemoveAttachment: (String) -> Unit,
    onRemoveSpaceRef: (String) -> Unit,
    onClearQuote: () -> Unit,
    modifier: Modifier = Modifier,
    focusRequester: FocusRequester = remember { FocusRequester() },
    activeSelection: BranchAgentSelection? = null,
    branchId: String? = null,
    runPhase: RunPhase = if (isStreaming) RunPhase.STREAMING else RunPhase.IDLE,
    isCompacting: Boolean = false,
    activeToolLabel: String? = null,
    contextUsage: UsageSnapshot? = null,
    focusedEnvironmentId: String? = draft.selectedEnvironmentId,
    environmentLocked: Boolean = false,
    pairingEnabled: Boolean = true,
    sendEnabled: Boolean = true,
    sendResultSeq: Long = 0L,
    sendInFlight: Boolean = false,
    onRetryAttachmentUpload: ((DraftAttachment) -> Unit)? = null,
    onRetryUncertainQueuedTurn: ((QueuedTurn) -> Unit)? = null,
    onAttachmentError: ((String) -> Unit)? = null,
    onToggleWorkMode: ((WorkMode) -> Unit)? = null,
    isBoundedTabletopLower: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val metrics = LocalMochyAdaptiveMetrics.current
    val imeReporter = LocalMochyImeComposingReporter.current
    val isGlobalImeComposing = LocalMochyIsImeComposing.current
    val isCoveredByOverlayMaster = LocalMochyIsCoveredByOverlayMaster.current
    val density = LocalDensity.current
    val tactile = LocalTactileEngine.current
    val ambientSound = LocalAmbientSoundEngine.current

    var isFocused by remember { mutableStateOf(false) }
    var paneOriginWindowXDp by remember { mutableFloatStateOf(0f) }
    val draftSlotTracker = remember { ComposerDraftSlotTracker(branchId) }
    val draftSlotId = remember(branchId) { draftSlotTracker.resolveSlotId(branchId) }
    val textFieldState = key(draftSlotId) {
        rememberTextFieldState(initialText = draft.text, initialSelection = TextRange(draft.text.length))
    }
    val draftSyncTracker = remember(draftSlotId) { ComposerDraftSyncTracker() }
    val sendGuard = remember { ComposerSendGuard() }
    val imeSourceKey = remember { Any() }
    val reportImeComposing: (Boolean) -> Unit = remember(imeReporter, imeSourceKey) {
        { composing -> imeReporter?.reportComposing(imeSourceKey, composing) }
    }

    SideEffect { imeReporter?.reportComposing(imeSourceKey, textFieldState.composition != null) }

    DisposableEffect(draftSlotId, imeReporter) {
        onDispose {
            sendGuard.release()
            imeReporter?.reportComposing(imeSourceKey, false)
        }
    }

    ComposerDraftSyncEffects(
        textFieldState = textFieldState,
        draftSlotId = draftSlotId,
        draftText = draft.text,
        draftVersion = draft.version,
        draftSyncTracker = draftSyncTracker,
        onTextChange = onTextChange,
        onImeComposingChange = reportImeComposing,
    )

    val currentSnapshot = SendGuardSnapshot(
        branchKey = branchId ?: draft.activeBranchKey,
        draftVersion = draft.version,
        text = textFieldState.text.toString(),
        attachmentIds = draft.attachments.map { it.id },
        quotedSpaceRefs = draft.quotedSpaceRefs,
        quotedMessagePreview = draft.quotedMessagePreview,
        queuedCount = queuedTurns.size,
        isStreaming = isStreaming,
        sendResultSeq = sendResultSeq,
        sendInFlight = sendInFlight,
    )
    LaunchedEffect(currentSnapshot, draft.hasSendableContent) {
        if (sendGuard.shouldRelease(currentSnapshot, draft.hasSendableContent)) {
            sendGuard.release()
        }
    }

    val modelLimits = remember(draft, models, agentPresets, activeSelection) {
        resolveComposerModelLimits(draft, models, agentPresets, activeSelection)
    }
    val activeAgent = modelLimits.activeAgent
    val activeModel = modelLimits.activeModel
    val hasPendingOrFailedUploads = draft.attachments.any { it.isUploading || !it.uploadError.isNullOrBlank() }
    val hasActiveComposition = textFieldState.composition != null || isGlobalImeComposing
    val canSubmit = sendEnabled && !isCoveredByOverlayMaster && draft.hasSendableContent && !hasPendingOrFailedUploads

    val pasteListener = rememberImagePasteListener(
        remainingImages = modelLimits.remainingImages,
        onAddAttachment = onAddAttachment,
        onError = { msg -> onAttachmentError?.invoke(msg) },
        branchKey = branchId,
        draftAttachments = draft.attachments,
    )

    val triggerPrimarySend: () -> Unit = {
        if (canSubmit && !hasActiveComposition && !isCoveredByOverlayMaster && sendGuard.tryAcquire(currentSnapshot)) {
            draftSyncTracker.onSubmissionStarted(currentSnapshot.text, currentSnapshot.draftVersion)
            tactile?.trigger(TactileBoundary.SEND_LANDING)
            ambientSound?.playSendPop()
            if (isStreaming) onEnqueueTurn() else onSend()
        }
    }

    val cardShape = RoundedCornerShape(MochyRadius.Xl)
    val resolvedTextStyle = MochyFontFeatureSettings.enforce(MochyTheme.typography.body.copy(color = tokens.ink))
    val isUltraNarrow = metrics.isUltraNarrowCompact
    val imeBottomPx = WindowInsets.ime.getBottom(density)
    val imeBottomDp = with(density) { imeBottomPx.toDp().value }
    val isConstrainedImeViewport = imeBottomPx > 0 &&
        (metrics.isShortLandscapeCompact || (metrics.heightDp - imeBottomDp) < 320f)
    val triggerStopRun: () -> Unit = {
        tactile?.trigger(TactileBoundary.MODE_TOGGLE)
        onStopRun()
    }

    BoxWithConstraints(
        modifier = modifier
            .fillMaxWidth()
            .onGloballyPositioned { coords ->
                val xDp = with(density) { coords.positionInWindow().x.toDp().value }
                if (xDp != paneOriginWindowXDp) paneOriginWindowXDp = xDp
            }
            .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars)),
        contentAlignment = Alignment.Center,
    ) {
        val isBoundedHeight = maxHeight != Dp.Infinity
        val isTightHeight = isComposerTightHeight(maxHeight.value, imeBottomDp, metrics.heightDp)
        val useBoundedAuxScroll = shouldUseBoundedComposerAuxScroll(
            maxHeightDp = maxHeight.value,
            imeBottomDp = imeBottomDp,
            windowHeightDp = metrics.heightDp,
            isBoundedTabletopLower = isBoundedTabletopLower,
        )
        val auxMaxHeightDp = resolveComposerAuxMaxHeightDp(
            maxHeightDp = maxHeight.value,
            imeBottomDp = imeBottomDp,
            windowHeightDp = metrics.heightDp,
            isBoundedTabletopLower = isBoundedTabletopLower,
        ).dp
        val compactChrome = isTightHeight || isConstrainedImeViewport
        val outerVerticalPadding = if (compactChrome) 4.dp else 8.dp
        val maxInputHeight = when {
            isTightHeight -> 44.dp
            isConstrainedImeViewport -> 64.dp
            isBoundedTabletopLower || metrics.isShortLandscapeCompact -> 96.dp
            else -> 160.dp
        }
        val maxInputLines = when {
            isTightHeight || isConstrainedImeViewport -> 2
            isBoundedTabletopLower || metrics.isShortLandscapeCompact -> 3
            else -> 6
        }
        val hingeClearance = if (maxWidth.value > 0f) {
            val paneStartInRootDp = paneOriginWindowXDp - metrics.windowOriginXDp
            metrics.resolveVerticalHingeAvoidanceInsets(paneStartInRootDp, paneStartInRootDp + maxWidth.value, includeSeparating = true)
        } else HorizontalClearInsetDp()
        val effectiveUltraNarrow = isUltraNarrow ||
            (maxWidth.value - hingeClearance.startDp - hingeClearance.endDp) < 360f
        val outerHorizontalGutterDp = if (effectiveUltraNarrow) 6f else 12f
        val readingInsets = resolveReadingColumnHorizontalInsets(
            paneWidthDp = maxWidth.value,
            hingeClearance = hingeClearance,
            outerGutterDp = outerHorizontalGutterDp,
            maxReadingWidthDp = metrics.chatReadingMaxWidthDp,
        )
        val itemGap = if (compactChrome) 4.dp else 8.dp

        val attachmentStripSlot: @Composable (Modifier) -> Unit = { stripModifier ->
            ComposerAttachmentStrip(
                attachments = draft.attachments,
                quotedSpaceRefs = draft.quotedSpaceRefs,
                quotedMessagePreview = draft.quotedMessagePreview,
                onRemoveAttachment = onRemoveAttachment,
                onRemoveSpaceRef = onRemoveSpaceRef,
                onClearQuote = onClearQuote,
                imageCapabilities = activeModel?.imageCapabilities,
                imageGenParams = draft.imageGenParams,
                onOpenImageParamsSheet = activeModel?.imageCapabilities?.let {
                    { onActiveSheetChange(ActiveComposerSheet.IMAGE_PARAMS) }
                },
                onRetryAttachmentUpload = onRetryAttachmentUpload,
                modifier = stripModifier,
            )
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(
                    start = readingInsets.startDp.dp,
                    end = readingInsets.endDp.dp,
                    top = outerVerticalPadding,
                    bottom = outerVerticalPadding,
                ),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(itemGap),
        ) {
            val topAuxModifier = when {
                useBoundedAuxScroll && isBoundedHeight ->
                    Modifier.weight(1f, fill = false).heightIn(max = auxMaxHeightDp).fillMaxWidth().verticalScroll(rememberScrollState())
                useBoundedAuxScroll ->
                    Modifier.heightIn(max = auxMaxHeightDp).fillMaxWidth().verticalScroll(rememberScrollState())
                else -> Modifier.fillMaxWidth()
            }
            Column(modifier = topAuxModifier, verticalArrangement = Arrangement.spacedBy(itemGap)) {
                QueuedTurnsStrip(
                    queuedTurns = queuedTurns,
                    onUpdateDeliveryMode = onUpdateQueuedDeliveryMode,
                    onWithdrawToDraft = onWithdrawQueuedTurn,
                    onRetryUncertain = onRetryUncertainQueuedTurn,
                    modifier = if (!useBoundedAuxScroll) {
                        Modifier.heightIn(max = auxMaxHeightDp).verticalScroll(rememberScrollState())
                    } else {
                        Modifier
                    },
                )
                ComposerDockStatusRow(
                    runPhase = runPhase,
                    branchId = branchId,
                    isCompacting = isCompacting,
                    actorName = activeAgent?.spec?.name ?: activeModel?.name,
                    activeToolLabel = activeToolLabel,
                    usage = contextUsage,
                    fallbackContextWindow = activeModel?.contextWindow?.toLong(),
                    compactionThresholdTokens = activeModel?.compactionThresholdTokens?.toLong(),
                    compact = compactChrome,
                )
                if (useBoundedAuxScroll) attachmentStripSlot(Modifier)
            }

            // Unweighted bottom slot guarantees the input field and Send/Stop toolbar are measured
            // first so bounded tabletop lower panes or queued turns never push them off-screen.
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .workspaceRaised(shape = cardShape, focused = isFocused && !isCoveredByOverlayMaster, drawRim = true, elevation = MochyElevation.Elev1)
                    .padding(top = if (compactChrome) 6.dp else 10.dp, bottom = if (compactChrome) 2.dp else 6.dp),
                verticalArrangement = Arrangement.spacedBy(if (compactChrome) 2.dp else 4.dp),
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(
                            start = if (effectiveUltraNarrow) 10.dp else 16.dp,
                            end = if (effectiveUltraNarrow) 8.dp else 10.dp,
                        ),
                    verticalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    if (!useBoundedAuxScroll) {
                        attachmentStripSlot(
                            if (isConstrainedImeViewport) {
                                Modifier.heightIn(max = 56.dp).verticalScroll(rememberScrollState())
                            } else {
                                Modifier
                            },
                        )
                    }
                    ComposerMessageInput(
                        textFieldState = textFieldState,
                        focusRequester = focusRequester,
                        pasteListener = pasteListener,
                        textStyle = resolvedTextStyle,
                        maxInputHeight = maxInputHeight,
                        maxInputLines = maxInputLines,
                        placeholderText = if (activeModel?.outputsImage == true) "描述你想生成的图片" else "输入消息",
                        canSubmit = canSubmit,
                        hasActiveComposition = hasActiveComposition,
                        isStreaming = isStreaming,
                        onFocusChange = { isFocused = it },
                        onPrimarySend = triggerPrimarySend,
                        onStopRun = triggerStopRun,
                    )
                }
                ComposerToolbarRow(
                    activeSheet = activeSheet,
                    activeAgent = activeAgent,
                    activeModel = activeModel,
                    requestedThinkingLevel = modelLimits.effectiveThinkingTier,
                    selectedEnvironmentId = focusedEnvironmentId,
                    sandboxes = sandboxes,
                    pairedMachines = pairedMachines,
                    workMode = workMode,
                    environmentLocked = environmentLocked,
                    pairingEnabled = pairingEnabled,
                    isStreaming = isStreaming,
                    hasSendableContent = draft.hasSendableContent,
                    canSubmit = canSubmit,
                    hasActiveComposition = hasActiveComposition,
                    isUltraNarrow = effectiveUltraNarrow,
                    onActiveSheetChange = onActiveSheetChange,
                    onPrimarySend = triggerPrimarySend,
                    onStopRun = triggerStopRun,
                    onToggleWorkMode = onToggleWorkMode,
                )
            }
        }
    }
}
