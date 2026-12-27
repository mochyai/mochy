package com.mochy.android.features.environments

import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.rememberScrollableState
import androidx.compose.foundation.gestures.scrollable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.FocusRequester
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.LocalSoftwareKeyboardController
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.IntSize
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.LocalMochyIsCoveredByOverlayMaster
import com.mochy.android.designsystem.tokens.MochyFontFeatureSettings
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.workspace.TerminalProtocolCodec
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.stores.TerminalLineSelectionSnapshot
import com.mochy.android.stores.TerminalScrollState
import com.mochy.android.stores.TerminalSessionUiState
import com.mochy.android.stores.TerminalViewportSnapshot
import com.mochy.android.stores.reconcileTerminalScrollStateForViewport
import com.mochy.android.stores.reconcileTerminalSelectionSnapshot
import kotlin.math.floor
import kotlinx.coroutines.delay

private const val RESIZE_DEBOUNCE_MS: Long = 40L
private const val CURSOR_BLINK_HALF_MS: Int = 530

/**
 * Adjusts a detached scrollback reading offset by newly evicted scrollback lines so the viewport
 * stays anchored to the same historical line while new output streams at the ring-buffer cap.
 */
internal fun adjustDetachedScrollbackOffsetForEviction(
    scrollbackOffsetLines: Float,
    isPinnedToBottom: Boolean,
    previousEvictedLines: Long,
    currentEvictedLines: Long,
    maxScrollLines: Float? = null,
): Float {
    if (isPinnedToBottom || currentEvictedLines <= previousEvictedLines) return scrollbackOffsetLines
    val shifted = (scrollbackOffsetLines - (currentEvictedLines - previousEvictedLines).toFloat()).coerceAtLeast(0f)
    return if (maxScrollLines != null) shifted.coerceAtMost(maxScrollLines.coerceAtLeast(0f)) else shifted
}

/**
 * Pure Compose Canvas VT100/ANSI terminal renderer (`ANDROID-NATIVE-R2-08`, zero WebView).
 * Measures monospace glyph metrics from `MochyTheme.typography.codeSmall`, draws ANSI 16/256 and
 * 24-bit TrueColor cells across scrollback history and active screen rows on fixed dark
 * `tokens.terminal`, emits debounced grid resize callbacks, and bridges Android soft/hardware
 * keyboards (including uncommitted CJK IME composition) through a hidden `BasicTextField`.
 */
@Composable
fun AnsiTerminalCanvas(
    state: TerminalSessionUiState,
    onSendText: (String) -> Boolean,
    onSendRawBytes: (ByteArray) -> Boolean,
    onResize: (cols: Int, rows: Int) -> Unit,
    modifier: Modifier = Modifier,
    initialScrollState: TerminalScrollState = TerminalScrollState(),
    onScrollStateChange: (scrollbackOffsetLines: Float, isPinnedToBottom: Boolean) -> Unit = { _, _ -> },
    onLineSelectionChange: ((TerminalLineSelectionSnapshot?) -> Unit)? = null,
    enabled: Boolean = state.isConnected,
    focusRequester: FocusRequester = remember { FocusRequester() },
    onFocusChanged: (Boolean) -> Unit = {},
) {
    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    val focusManager = LocalFocusManager.current
    val keyboardController = LocalSoftwareKeyboardController.current
    val isCoveredByOverlayMaster = LocalMochyIsCoveredByOverlayMaster.current
    val textMeasurer = rememberTextMeasurer()
    val inputEnabled = enabled && !isCoveredByOverlayMaster

    val codeSmallStyle = MochyTheme.typography.codeSmall
    val baseCodeStyle = remember(codeSmallStyle) { MochyFontFeatureSettings.enforce(codeSmallStyle) }
    val cellMetrics = remember(baseCodeStyle, textMeasurer) {
        val sample = textMeasurer.measure(text = "M", style = baseCodeStyle, maxLines = 1, softWrap = false)
        TerminalCellMetrics(sample.size.width.toFloat().coerceAtLeast(1f), sample.size.height.toFloat().coerceAtLeast(1f))
    }

    val effectiveViewport = remember(state.viewportSnapshot, state.screenSnapshot) {
        if (state.viewportSnapshot.totalLines > 0) state.viewportSnapshot else TerminalViewportSnapshot(screenLines = state.screenSnapshot)
    }
    val restoredScroll = remember(state.environmentId, state.sessionGeneration) {
        reconcileTerminalScrollStateForViewport(initialScrollState, effectiveViewport)
    }
    var canvasPixelSize by remember { mutableStateOf(IntSize.Zero) }
    var isFocused by remember { mutableStateOf(false) }
    var composingPreview by remember { mutableStateOf("") }
    val activeSelection = state.selectedLine?.let { reconcileTerminalSelectionSnapshot(it, effectiveViewport) }
    val maxScrollPx = if (effectiveViewport.isAlternateScreen || canvasPixelSize.height <= 0) 0f
    else (effectiveViewport.totalLines * cellMetrics.heightPx - canvasPixelSize.height).coerceAtLeast(0f)

    var scrollbackOffsetLines by remember(state.environmentId, state.sessionGeneration) { mutableFloatStateOf(restoredScroll.scrollbackOffsetLines) }
    var isPinnedToBottom by remember(state.environmentId, state.sessionGeneration) { mutableStateOf(restoredScroll.isPinnedToBottom) }
    var lastObservedEvictedLines by remember(state.environmentId, state.sessionGeneration) { mutableLongStateOf(restoredScroll.lastObservedEvictedLines) }
    var lastObservedResetGeneration by remember(state.environmentId, state.sessionGeneration) { mutableLongStateOf(restoredScroll.lastObservedResetGeneration) }
    val effectiveScrollOffsetPx = when {
        effectiveViewport.isAlternateScreen || canvasPixelSize.height <= 0 -> 0f
        isPinnedToBottom -> maxScrollPx
        else -> (scrollbackOffsetLines * cellMetrics.heightPx).coerceIn(0f, maxScrollPx)
    }

    val currentMaxScrollPx by rememberUpdatedState(maxScrollPx)
    val currentRowHeightPx by rememberUpdatedState(cellMetrics.heightPx)
    val currentScrollOffsetPx by rememberUpdatedState(effectiveScrollOffsetPx)
    val currentViewport by rememberUpdatedState(effectiveViewport)
    val currentActiveSelection by rememberUpdatedState(activeSelection)
    val currentInputEnabled by rememberUpdatedState(inputEnabled)
    val currentCovered by rememberUpdatedState(isCoveredByOverlayMaster)
    val currentOnScrollStateChange by rememberUpdatedState(onScrollStateChange)
    val currentOnLineSelectionChange by rememberUpdatedState(onLineSelectionChange)
    val updateSelection: (TerminalLineSelectionSnapshot?) -> Unit = { next ->
        currentOnLineSelectionChange?.invoke(next)
    }

    LaunchedEffect(isCoveredByOverlayMaster) {
        if (isCoveredByOverlayMaster) {
            updateSelection(null)
            focusManager.clearFocus(force = true)
            keyboardController?.hide()
        }
    }

    LaunchedEffect(effectiveViewport) {
        if (effectiveViewport.resetGeneration != lastObservedResetGeneration) {
            lastObservedResetGeneration = effectiveViewport.resetGeneration
            lastObservedEvictedLines = effectiveViewport.totalEvictedLines
            if (!isPinnedToBottom || scrollbackOffsetLines != 0f) {
                isPinnedToBottom = true; scrollbackOffsetLines = 0f
                currentOnScrollStateChange(0f, true)
            }
            return@LaunchedEffect
        }
        if (!effectiveViewport.isAlternateScreen) {
            val currentEvicted = effectiveViewport.totalEvictedLines
            if (currentEvicted > lastObservedEvictedLines && !isPinnedToBottom) {
                val maxLines = if (canvasPixelSize.height > 0 && currentRowHeightPx > 0f) currentMaxScrollPx / currentRowHeightPx else null
                val adjusted = adjustDetachedScrollbackOffsetForEviction(
                    scrollbackOffsetLines, false, lastObservedEvictedLines, currentEvicted, maxLines,
                )
                if (adjusted != scrollbackOffsetLines) {
                    scrollbackOffsetLines = adjusted
                    currentOnScrollStateChange(adjusted, false)
                }
            }
            lastObservedEvictedLines = currentEvicted
        }
    }

    val scrollableState = rememberScrollableState { delta ->
        val limit = currentMaxScrollPx
        if (limit <= 0f) return@rememberScrollableState 0f
        val curPx = if (isPinnedToBottom) limit else (scrollbackOffsetLines * currentRowHeightPx).coerceIn(0f, limit)
        val nextPx = (curPx - delta).coerceIn(0f, limit)
        val consumed = curPx - nextPx
        val nextLines = nextPx / currentRowHeightPx
        val nextPinned = (limit - nextPx) <= currentRowHeightPx * 0.5f
        scrollbackOffsetLines = nextLines
        isPinnedToBottom = nextPinned
        currentOnScrollStateChange(nextLines, nextPinned)
        consumed
    }

    val snapToBottom: () -> Unit = {
        val bottomLines = if (currentRowHeightPx > 0f) currentMaxScrollPx / currentRowHeightPx else 0f
        isPinnedToBottom = true
        scrollbackOffsetLines = bottomLines
        currentOnScrollStateChange(bottomLines, true)
    }

    LaunchedEffect(canvasPixelSize, cellMetrics) {
        if (canvasPixelSize.width <= 0 || canvasPixelSize.height <= 0) return@LaunchedEffect
        val computedCols = floor(canvasPixelSize.width / cellMetrics.widthPx).toInt().coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        val computedRows = floor(canvasPixelSize.height / cellMetrics.heightPx).toInt().coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        if (computedCols != state.cols || computedRows != state.rows) {
            delay(RESIZE_DEBOUNCE_MS)
            onResize(computedCols, computedRows)
        }
    }

    val cursorBlinkAlpha = if (isFocused && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "terminal_cursor_blink")
        val anim by infinite.animateFloat(
            initialValue = 1f, targetValue = 0.2f,
            animationSpec = infiniteRepeatable(tween(CURSOR_BLINK_HALF_MS), RepeatMode.Reverse),
            label = "terminal_cursor_alpha",
        )
        anim
    } else {
        0.85f
    }

    val defaultFg = remember { Color(red = 229, green = 231, blue = 235) }
    val cursorColor = remember { Color(red = 147, green = 197, blue = 253) }
    val selectionHighlightColor = remember { Color(red = 51, green = 65, blue = 85) }
    val scrollbarColor = remember(defaultFg) { defaultFg.copy(alpha = 0.28f) }
    val terminalBg = tokens.terminal
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Box(
        modifier = modifier
            .clip(shape)
            .background(terminalBg, shape)
            .scrollable(state = scrollableState, orientation = Orientation.Vertical, enabled = maxScrollPx > 0f && !isCoveredByOverlayMaster)
            .semantics { contentDescription = "交互式终端画布" }
            .padding(horizontal = 8.dp, vertical = 6.dp),
    ) {
        HiddenTerminalKeyboardBridge(
            enabled = inputEnabled,
            focusRequester = focusRequester,
            applicationCursorKeys = state.applicationCursorKeys,
            onFocusChanged = { focused -> isFocused = focused; onFocusChanged(focused) },
            onComposingPreviewChange = { composingPreview = it },
            onSendText = { text -> snapToBottom(); onSendText(text) },
            onSendRawBytes = { bytes -> snapToBottom(); onSendRawBytes(bytes) },
        )

        Canvas(
            modifier = Modifier
                .fillMaxSize()
                .onSizeChanged { canvasPixelSize = it }
                .pointerInput(state.environmentId, state.sessionGeneration) {
                    detectTapGestures(
                        onTap = {
                            if (currentActiveSelection != null) {
                                updateSelection(null)
                            } else if (currentInputEnabled) {
                                focusRequester.requestFocus()
                                keyboardController?.show()
                            }
                        },
                        onLongPress = { offset ->
                            if (currentCovered) return@detectTapGestures
                            val hit = hitTestTerminalLineIndex(offset.y, currentScrollOffsetPx, currentRowHeightPx, currentViewport.totalLines)
                            if (hit != null) {
                                updateSelection(
                                    TerminalLineSelectionSnapshot(
                                        lineIndex = hit,
                                        absoluteLineId = currentViewport.totalEvictedLines + hit.toLong(),
                                        lineTextSnapshot = extractTerminalLineText(currentViewport.lineAt(hit)),
                                        isAlternateScreen = currentViewport.isAlternateScreen,
                                        resetGeneration = currentViewport.resetGeneration,
                                    ),
                                )
                                tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            }
                        },
                    )
                },
        ) {
            drawRect(color = terminalBg)
            drawTerminalViewport(
                viewport = effectiveViewport, scrollOffsetPx = effectiveScrollOffsetPx, metrics = cellMetrics,
                baseStyle = baseCodeStyle, textMeasurer = textMeasurer, defaultFg = defaultFg, defaultBg = terminalBg,
                cursorRow = state.cursorRow, cursorCol = state.cursorCol, cursorVisible = state.cursorVisible,
                cursorColor = cursorColor, isFocused = isFocused && inputEnabled, blinkAlpha = cursorBlinkAlpha,
                scrollbarColor = scrollbarColor, selectedLineIndex = activeSelection?.lineIndex,
                selectionHighlightColor = selectionHighlightColor,
            )
        }

        if (activeSelection != null && !isCoveredByOverlayMaster) {
            TerminalSelectionActionBar(
                onCopyLine = {
                    MediaShareSaver.copyTextToClipboard(context, "终端行", activeSelection.lineTextSnapshot)
                        .onSuccess { tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK) }
                    updateSelection(null)
                },
                onCopyVisible = {
                    val visibleText = extractVisibleViewportText(
                        effectiveViewport, effectiveScrollOffsetPx, canvasPixelSize.height.toFloat(), cellMetrics.heightPx,
                    )
                    MediaShareSaver.copyTextToClipboard(context, "终端内容", visibleText)
                        .onSuccess { tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK) }
                    updateSelection(null)
                },
                onDismiss = { updateSelection(null) },
                modifier = Modifier.align(Alignment.TopEnd).padding(4.dp),
            )
        }

        if (composingPreview.isNotEmpty()) {
            val pillShape = RoundedCornerShape(MochyRadius.Sm)
            Box(
                modifier = Modifier.align(Alignment.BottomEnd).padding(4.dp)
                    .clip(pillShape).background(tokens.raisedSolid, pillShape)
                    .padding(horizontal = 8.dp, vertical = 3.dp),
            ) { MochyText(text = composingPreview, style = codeSmallStyle, color = tokens.ink, maxLines = 1) }
        }
    }
}
