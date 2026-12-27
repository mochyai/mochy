package com.mochy.android.features.chat.transcript

import androidx.compose.foundation.gestures.animateScrollBy
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.scrollBy
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.snapshotFlow
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.stores.state.ChatSessionUiState
import kotlin.coroutines.cancellation.CancellationException
import kotlin.math.roundToInt
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.isActive

internal data class TranscriptDerivedMeta(
    val toolOutputsByCallId: Map<String, MessagePart.ToolOutput>,
    val troubleTargetMessageId: String?,
    val streamContentSignature: Int,
)

@Composable
internal fun rememberTranscriptDerivedMeta(uiState: ChatSessionUiState): TranscriptDerivedMeta {
    val toolOutputsByCallId = remember(uiState.messages) {
        buildMap<String, MessagePart.ToolOutput> {
            for (msg in uiState.messages) {
                for (part in msg.parts) {
                    if (part is MessagePart.ToolOutput) put(part.toolCallId, part)
                }
            }
        }
    }
    val troubleTargetMessageId = remember(uiState.messages, uiState.runPhase, uiState.isStreaming) {
        val isTrouble = !uiState.isStreaming &&
            (uiState.runPhase == RunPhase.FAILED ||
                uiState.runPhase == RunPhase.INTERRUPTED ||
                uiState.runPhase == RunPhase.CANCELLED)
        if (isTrouble) {
            uiState.messages.lastOrNull { !it.hidden && it.role == MessageRole.ASSISTANT }?.id
        } else {
            null
        }
    }
    val streamContentSignature = remember(uiState.messages, uiState.pendingQuestions, uiState.pendingGates) {
        val last = uiState.messages.lastOrNull()
        (uiState.messages.size * 31) +
            (last?.plainText?.length ?: 0) +
            (last?.thinkingText?.length ?: 0) +
            (last?.toolCalls?.size ?: 0) * 17 +
            uiState.pendingQuestions.size * 7 +
            uiState.pendingGates.size * 11
    }
    return TranscriptDerivedMeta(toolOutputsByCallId, troubleTargetMessageId, streamContentSignature)
}

internal val TRANSCRIPT_REATTACH_SLACK_DP: Dp = 48.dp

private const val LAST_ITEM_SCROLL_OFFSET_CAP: Int = 1_000_000

/**
 * Returns the pixel overflow of the last item below the visible viewport bottom edge
 * (excluding `afterContentPadding`). Returns `Float.NaN` when the last item is not yet laid out.
 */
internal fun LazyListState.bottomOverflowPx(): Float {
    val layout = layoutInfo
    val total = layout.totalItemsCount
    if (total == 0) return 0f
    val lastVisible = layout.visibleItemsInfo.lastOrNull() ?: return 0f
    if (lastVisible.index < total - 1) return Float.NaN
    val effectiveBottom = layout.viewportEndOffset - layout.afterContentPadding
    return (lastVisible.offset + lastVisible.size - effectiveBottom).toFloat()
}

/**
 * Estimates total scrollable distance remaining below the visible viewport edge in pixels.
 */
internal fun LazyListState.distanceFromBottomPx(): Float {
    val layout = layoutInfo
    val total = layout.totalItemsCount
    if (total == 0) return 0f
    val visible = layout.visibleItemsInfo
    val lastVisible = visible.lastOrNull() ?: return 0f
    val effectiveBottom = layout.viewportEndOffset - layout.afterContentPadding
    val lastOverflow = (lastVisible.offset + lastVisible.size - effectiveBottom).coerceAtLeast(0).toFloat()
    if (lastVisible.index >= total - 1) return lastOverflow
    val avgItemHeight = visible.sumOf { it.size }.toFloat() / visible.size.coerceAtLeast(1)
    val hiddenAfter = (total - 1 - lastVisible.index).coerceAtLeast(0)
    return lastOverflow + hiddenAfter * avgItemHeight
}

/**
 * Estimates total scrollable distance above the visible viewport edge in pixels.
 */
internal fun LazyListState.scrolledFromTopPx(): Float {
    val layout = layoutInfo
    val visible = layout.visibleItemsInfo
    val first = visible.firstOrNull() ?: return 0f
    val effectiveTop = layout.viewportStartOffset - layout.beforeContentPadding
    val firstScrolled = (effectiveTop - first.offset).coerceAtLeast(0).toFloat()
    if (first.index == 0) return firstScrolled
    val avgItemHeight = visible.sumOf { it.size }.toFloat() / visible.size.coerceAtLeast(1)
    return firstScrolled + first.index * avgItemHeight
}

/**
 * True only when the last item is laid out and its bottom edge sits within [slackPx] of the
 * visible viewport bottom edge.
 */
internal fun LazyListState.isWithinBottomSlack(slackPx: Float): Boolean {
    val overflow = bottomOverflowPx()
    return !overflow.isNaN() && overflow <= slackPx
}

/**
 * Scrolls to the bottom edge of the last item using pixel-delta scrolling when the last item is
 * already laid out, avoiding top-snapping jumps on tall streaming assistant messages.
 */
internal suspend fun LazyListState.scrollToBottomEdge() {
    val total = layoutInfo.totalItemsCount
    if (total == 0) return
    val overflow = bottomOverflowPx()
    if (!overflow.isNaN()) {
        if (overflow > BOTTOM_OVERFLOW_EPSILON_PX) {
            scrollBy(overflow)
        }
        return
    }
    scrollToItem(total - 1, scrollOffset = LAST_ITEM_SCROLL_OFFSET_CAP)
    withFrameNanos { }
    val postOverflow = bottomOverflowPx()
    if (!postOverflow.isNaN() && postOverflow > BOTTOM_OVERFLOW_EPSILON_PX) {
        scrollBy(postOverflow)
    }
}

/**
 * Animates smoothly to the bottom edge of the last item. When the last item is already laid out
 * (including tall streaming messages), scrolls directly by the remaining bottom overflow pixels
 * instead of jumping to the item's top edge first.
 */
internal suspend fun LazyListState.animateScrollToBottomEdge() {
    val total = layoutInfo.totalItemsCount
    if (total == 0) return
    val overflow = bottomOverflowPx()
    if (!overflow.isNaN()) {
        if (overflow > BOTTOM_OVERFLOW_EPSILON_PX) {
            animateScrollBy(overflow)
        }
        scrollToBottomEdge()
        return
    }
    animateScrollToItem(total - 1)
    withFrameNanos { }
    val postOverflow = bottomOverflowPx()
    if (!postOverflow.isNaN() && postOverflow > BOTTOM_OVERFLOW_EPSILON_PX) {
        animateScrollBy(postOverflow)
    }
    scrollToBottomEdge()
}

private data class OverflowFollowSnapshot(
    val overflowPx: Float,
    val isScrollInProgress: Boolean,
    val isExplicitScrollInFlight: Boolean,
    val totalItemsCount: Int,
)

/**
 * Frame-couples bottom inset (`max(ime, navigationBars)`) and viewport-bottom resize deltas into
 * [LazyListState.dispatchRawDelta] while following the bottom edge. Reconciles inset-ahead deltas
 * against subsequent viewport shrinks to prevent double-scrolling and clamps raw deltas to
 * available scroll distance.
 */
@Composable
internal fun TranscriptImeDeltaCoupling(
    listState: LazyListState,
    branchKey: Any?,
    isFollowingBottom: () -> Boolean,
    isExplicitScrollInFlight: () -> Boolean = { false },
) {
    val density = LocalDensity.current
    val imeInsets = WindowInsets.ime
    val navBarInsets = WindowInsets.navigationBars
    val currentFollowing by rememberUpdatedState(isFollowingBottom)
    val currentExplicitScroll by rememberUpdatedState(isExplicitScrollInFlight)

    val reconciler = remember(branchKey) {
        ImeDeltaReconciler(
            initialInsetBottomPx = maxOf(imeInsets.getBottom(density), navBarInsets.getBottom(density)),
            initialViewportHeightPx = listState.layoutInfo.viewportSize.height,
        )
    }

    LaunchedEffect(listState, imeInsets, navBarInsets, density, branchKey) {
        reconciler.reset(
            insetBottomPx = maxOf(imeInsets.getBottom(density), navBarInsets.getBottom(density)),
            viewportHeightPx = listState.layoutInfo.viewportSize.height,
        )
        var wasExplicitInFlight = currentExplicitScroll()
        snapshotFlow {
            val bottomInset = maxOf(imeInsets.getBottom(density), navBarInsets.getBottom(density))
            Triple(bottomInset, listState.layoutInfo.viewportSize.height, currentExplicitScroll())
        }.collect { (bottomInset, viewportHeight, explicitInFlight) ->
            if (explicitInFlight) {
                reconciler.onMetricsChanged(bottomInset, viewportHeight)
                wasExplicitInFlight = true
                return@collect
            }
            if (wasExplicitInFlight) {
                wasExplicitInFlight = false
                reconciler.reset(bottomInset, viewportHeight)
                return@collect
            }
            val reconciled = reconciler.onMetricsChanged(bottomInset, viewportHeight)
            if (reconciled.deltaPx == 0 ||
                !canAutoFollowBottom(currentFollowing(), false, listState.layoutInfo.totalItemsCount)
            ) {
                return@collect
            }
            val forwardAvail = listState.bottomOverflowPx().let { overflow ->
                if (!overflow.isNaN()) overflow.coerceAtLeast(0f) else listState.distanceFromBottomPx().coerceAtLeast(0f)
            }
            val backwardAvail = listState.scrolledFromTopPx().coerceAtLeast(0f)
            val clamped = clampRawScrollDelta(reconciled.deltaPx.toFloat(), forwardAvail, backwardAvail)
            if (clamped != 0f) {
                val consumed = listState.dispatchRawDelta(clamped)
                reconciler.commitApplied(reconciled, consumed.roundToInt())
            }
        }
    }
}

/**
 * Continuously follows bottom pixel overflow while streaming or content expands, without ever
 * snapping tall messages back to their top edge. Survives user touch interruptions
 * (`MutationInterruptedException` / scoped `CancellationException`) and pauses during explicit
 * [BackToBottomButton] animations.
 */
@Composable
internal fun TranscriptBottomOverflowFollower(
    listState: LazyListState,
    branchKey: Any?,
    isFollowingBottom: () -> Boolean,
    isExplicitScrollInFlight: () -> Boolean = { false },
) {
    val currentFollowing by rememberUpdatedState(isFollowingBottom)
    val currentExplicitScroll by rememberUpdatedState(isExplicitScrollInFlight)

    LaunchedEffect(listState, branchKey) {
        snapshotFlow {
            OverflowFollowSnapshot(
                overflowPx = listState.bottomOverflowPx(),
                isScrollInProgress = listState.isScrollInProgress,
                isExplicitScrollInFlight = currentExplicitScroll(),
                totalItemsCount = listState.layoutInfo.totalItemsCount,
            )
        }.collect { snap ->
            val action = resolveOverflowFollowAction(
                isFollowingBottom = currentFollowing(),
                isScrollInProgress = snap.isScrollInProgress,
                isExplicitScrollInFlight = snap.isExplicitScrollInFlight,
                totalItemsCount = snap.totalItemsCount,
                overflowPx = snap.overflowPx,
            )
            if (action == OverflowFollowAction.NONE) return@collect
            try {
                when (action) {
                    OverflowFollowAction.SCROLL_BY_DELTA -> listState.scrollBy(snap.overflowPx)
                    OverflowFollowAction.SCROLL_TO_BOTTOM_EDGE -> listState.scrollToBottomEdge()
                    OverflowFollowAction.NONE -> Unit
                }
            } catch (e: CancellationException) {
                // MutatorMutex interrupts scroll calls with a CancellationException subclass when
                // the user touches the list; rethrow only if this LaunchedEffect itself is ending.
                if (!currentCoroutineContext().isActive) throw e
            }
        }
    }
}

/**
 * Tracks sticky-bottom attachment strictly from user-driven scroll input so layout shrinks
 * never silently re-attach the viewport.
 */
@Composable
internal fun rememberTranscriptStickyScrollConnection(
    listState: LazyListState,
    reattachSlackPx: Float,
    isFollowingBottom: () -> Boolean,
    isUserScrollingDown: () -> Boolean,
    onDetach: () -> Unit,
    onUserScrollDownChange: (Boolean) -> Unit,
    onReattach: () -> Unit,
    onUserScrollStart: () -> Unit,
): NestedScrollConnection {
    val currentFollowing by rememberUpdatedState(isFollowingBottom)
    val currentScrollingDown by rememberUpdatedState(isUserScrollingDown)
    val currentOnDetach by rememberUpdatedState(onDetach)
    val currentOnScrollDownChange by rememberUpdatedState(onUserScrollDownChange)
    val currentOnReattach by rememberUpdatedState(onReattach)
    val currentOnScrollStart by rememberUpdatedState(onUserScrollStart)

    return remember(listState, reattachSlackPx) {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (source == NestedScrollSource.UserInput && available.y != 0f) {
                    currentOnScrollStart()
                    if (available.y > 0f) {
                        currentOnDetach()
                        currentOnScrollDownChange(false)
                    } else {
                        currentOnScrollDownChange(true)
                    }
                }
                return Offset.Zero
            }

            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (source == NestedScrollSource.UserInput && consumed.y < 0f &&
                    !currentFollowing() && listState.isWithinBottomSlack(reattachSlackPx)
                ) {
                    currentOnScrollDownChange(false)
                    currentOnReattach()
                }
                return Offset.Zero
            }

            override suspend fun onPostFling(consumed: Velocity, available: Velocity): Velocity {
                if (!currentFollowing() && currentScrollingDown() && listState.isWithinBottomSlack(reattachSlackPx)) {
                    currentOnReattach()
                }
                currentOnScrollDownChange(false)
                return Velocity.Zero
            }
        }
    }
}

/**
 * Clears active message text selection on any unconsumed tap outside the selected text container.
 */
@Composable
internal fun Modifier.clearSelectionOnTapOutside(
    activeMessageId: String?,
    slopPx: Float,
    onClear: () -> Unit,
): Modifier {
    val currentOnClear by rememberUpdatedState(onClear)
    if (activeMessageId == null) return this
    return pointerInput(activeMessageId, slopPx) {
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Main)
            val downPos = down.position
            var moved = false
            while (true) {
                val event = awaitPointerEvent(PointerEventPass.Final)
                val change = event.changes.firstOrNull { it.id == down.id } ?: break
                if ((change.position - downPos).getDistance() > slopPx) moved = true
                if (!change.pressed) {
                    if (!moved && !change.isConsumed) currentOnClear()
                    break
                }
            }
        }
    }
}
