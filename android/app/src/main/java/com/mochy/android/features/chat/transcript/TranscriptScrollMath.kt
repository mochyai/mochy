package com.mochy.android.features.chat.transcript

import com.mochy.android.domain.chat.ChatMessage
import java.util.concurrent.atomic.AtomicReference
import kotlin.math.abs
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.launch

internal const val BOTTOM_OVERFLOW_EPSILON_PX: Float = 0.5f

/**
 * Action chosen by [TranscriptBottomOverflowFollower] for a single layout snapshot.
 */
internal enum class OverflowFollowAction {
    NONE,
    SCROLL_BY_DELTA,
    SCROLL_TO_BOTTOM_EDGE,
}

/**
 * Single guard shared by IME delta injection, overflow following, and message-arrival following
 * so competing scroll mutations never run during an explicit `BackToBottom` animation.
 */
internal fun canAutoFollowBottom(
    isFollowingBottom: Boolean,
    isExplicitScrollInFlight: Boolean,
    totalItemsCount: Int,
): Boolean = isFollowingBottom && !isExplicitScrollInFlight && totalItemsCount > 0

/**
 * Resolves how bottom-following should respond to the latest viewport snapshot.
 *
 * Returns [OverflowFollowAction.SCROLL_TO_BOTTOM_EDGE] when the last item is scrolled out of the
 * viewport (`overflowPx.isNaN()`), preventing tall streaming turns from silently dropping follow.
 */
internal fun resolveOverflowFollowAction(
    isFollowingBottom: Boolean,
    isScrollInProgress: Boolean,
    isExplicitScrollInFlight: Boolean,
    totalItemsCount: Int,
    overflowPx: Float,
    epsilonPx: Float = BOTTOM_OVERFLOW_EPSILON_PX,
): OverflowFollowAction {
    if (!canAutoFollowBottom(isFollowingBottom, isExplicitScrollInFlight, totalItemsCount) ||
        isScrollInProgress
    ) {
        return OverflowFollowAction.NONE
    }
    if (overflowPx.isNaN()) return OverflowFollowAction.SCROLL_TO_BOTTOM_EDGE
    return if (overflowPx > epsilonPx) OverflowFollowAction.SCROLL_BY_DELTA else OverflowFollowAction.NONE
}

/**
 * Clamps a raw scroll delta to the currently available scroll distance in the matching direction.
 * Positive deltas scroll forward (toward bottom); negative deltas scroll backward (toward top).
 */
internal fun clampRawScrollDelta(
    deltaPx: Float,
    availableForwardPx: Float,
    availableBackwardPx: Float,
): Float = when {
    deltaPx > 0f -> deltaPx.coerceAtMost(availableForwardPx.coerceAtLeast(0f))
    deltaPx < 0f -> deltaPx.coerceAtLeast(-availableBackwardPx.coerceAtLeast(0f))
    else -> 0f
}

/**
 * Candidate delta emitted by [ImeDeltaReconciler] before clamping against available scroll range.
 */
internal data class ReconciledImeDelta(
    val deltaPx: Int,
    val fromInsetAhead: Boolean,
    val viewportBackedPx: Int = 0,
)

/**
 * Reconciles bottom-inset changes (`max(ime, navigationBars)`) against viewport height resizes
 * so an inset delta applied ahead of a trailing layout pass is never applied a second time.
 */
internal class ImeDeltaReconciler(
    initialInsetBottomPx: Int = 0,
    initialViewportHeightPx: Int = 0,
) {
    private var lastInsetBottomPx: Int = initialInsetBottomPx
    private var lastViewportHeightPx: Int = initialViewportHeightPx

    /** Net inset delta already dispatched ahead of a matching viewport resize. */
    var pendingInsetDeltaPx: Int = 0
        private set

    fun reset(insetBottomPx: Int, viewportHeightPx: Int) {
        lastInsetBottomPx = insetBottomPx
        lastViewportHeightPx = viewportHeightPx
        pendingInsetDeltaPx = 0
    }

    /**
     * Computes the unapplied scroll delta for updated bottom inset and viewport height metrics.
     * Callers must invoke [commitApplied] with the actual clamped distance dispatched.
     */
    fun onMetricsChanged(insetBottomPx: Int, viewportHeightPx: Int): ReconciledImeDelta {
        val insetDelta = insetBottomPx - lastInsetBottomPx
        val viewportShrink = if (lastViewportHeightPx > 0 && viewportHeightPx > 0) {
            lastViewportHeightPx - viewportHeightPx
        } else {
            0
        }
        lastInsetBottomPx = insetBottomPx
        lastViewportHeightPx = viewportHeightPx

        val unappliedViewport = if (viewportShrink != 0) {
            reconcileViewportShrink(viewportShrink)
        } else {
            0
        }

        if (insetDelta != 0) {
            if (unappliedViewport == 0) {
                return ReconciledImeDelta(
                    deltaPx = insetDelta,
                    fromInsetAhead = true,
                )
            }
            if (sameSign(unappliedViewport, insetDelta) && abs(insetDelta) > abs(unappliedViewport)) {
                return ReconciledImeDelta(
                    deltaPx = insetDelta,
                    fromInsetAhead = true,
                    viewportBackedPx = unappliedViewport,
                )
            }
        }

        return ReconciledImeDelta(
            deltaPx = unappliedViewport,
            fromInsetAhead = false,
            viewportBackedPx = unappliedViewport,
        )
    }

    /**
     * Records the actual clamped pixel distance dispatched for a [ReconciledImeDelta].
     * Only the portion beyond any concurrent viewport shrink is tracked as pending reconciliation.
     */
    fun commitApplied(result: ReconciledImeDelta, appliedPx: Int) {
        if (!result.fromInsetAhead || appliedPx == 0) return
        val aheadApplied = if (result.viewportBackedPx == 0) {
            appliedPx
        } else if (sameSign(appliedPx, result.viewportBackedPx) &&
            abs(appliedPx) > abs(result.viewportBackedPx)
        ) {
            appliedPx - result.viewportBackedPx
        } else {
            0
        }
        pendingInsetDeltaPx += aheadApplied
    }

    private fun reconcileViewportShrink(viewportShrink: Int): Int {
        if (sameSign(pendingInsetDeltaPx, viewportShrink)) {
            if (abs(viewportShrink) <= abs(pendingInsetDeltaPx)) {
                pendingInsetDeltaPx -= viewportShrink
                return 0
            }
            val unapplied = viewportShrink - pendingInsetDeltaPx
            pendingInsetDeltaPx = 0
            return unapplied
        }
        val unapplied = viewportShrink - pendingInsetDeltaPx
        pendingInsetDeltaPx = 0
        return unapplied
    }

    private fun sameSign(a: Int, b: Int): Boolean = (a > 0 && b > 0) || (a < 0 && b < 0)
}

/**
 * Tracks a single active scroll animation [Job] so overlapping triggers or branch switches cancel
 * the prior animation without letting its `finally` block clear a newer job's in-flight state.
 */
internal class SingleScrollJobSlot {
    private val active = AtomicReference<Job?>(null)

    fun launchIn(
        scope: CoroutineScope,
        onStateChange: (inFlight: Boolean) -> Unit,
        block: suspend () -> Unit,
    ): Job {
        val job = scope.launch(start = CoroutineStart.LAZY) {
            val self = currentCoroutineContext()[Job]
            onStateChange(true)
            try {
                block()
            } finally {
                if (active.compareAndSet(self, null)) {
                    onStateChange(false)
                }
            }
        }
        active.getAndSet(job)?.cancel()
        job.start()
        return job
    }

    fun cancel() {
        active.getAndSet(null)?.cancel()
    }
}

/**
 * Counts only newly appended visible tail messages while the viewport is detached from the bottom,
 * excluding initial branch hydration and prepended older-history pagination pages. When seeded
 * with a persisted [initialObservedTailMessageId], messages that arrived while away from the chat
 * tab are counted accurately on the first [observe] call after return.
 */
internal class TranscriptUnreadTracker(
    initialMessages: List<ChatMessage> = emptyList(),
    initialObservedTailMessageId: String? = null,
) {
    private var hasHydrated: Boolean = false
    private var hasSeenNonEmptyMessages: Boolean = false
    private val seenIds = LinkedHashSet<String>()
    private var lastTailId: String? = null
    private var lastTailSeqNo: Long = 0L

    val lastObservedTailMessageId: String?
        get() = lastTailId

    init {
        val restoredTailId = initialObservedTailMessageId?.trim()?.takeIf { it.isNotEmpty() }
        if (restoredTailId != null) {
            hasHydrated = true
            lastTailId = restoredTailId
            seenIds.add(restoredTailId)
        } else {
            seedFrom(initialMessages)
        }
    }

    fun observe(messages: List<ChatMessage>): Int {
        val visible = messages.filter { !it.hidden }
        if (visible.isEmpty()) {
            if (hasSeenNonEmptyMessages) {
                lastTailId = null
                lastTailSeqNo = 0L
            }
            return 0
        }
        hasSeenNonEmptyMessages = true
        if (!hasHydrated) {
            seedFrom(visible)
            return 0
        }
        val prevTailId = lastTailId
        val tailAnchorIndex = if (prevTailId != null) {
            visible.indexOfLast { it.id == prevTailId }
        } else {
            -1
        }
        val newlyAppended = when {
            tailAnchorIndex >= 0 -> {
                var count = 0
                for (i in (tailAnchorIndex + 1) until visible.size) {
                    if (visible[i].id !in seenIds) count++
                }
                count
            }
            lastTailSeqNo > 0L -> visible.count { it.seqNo > lastTailSeqNo && it.id !in seenIds }
            else -> 0
        }
        for (msg in visible) seenIds.add(msg.id)
        val newTail = visible.last()
        lastTailId = newTail.id
        lastTailSeqNo = maxOf(lastTailSeqNo, newTail.seqNo)
        return newlyAppended
    }

    private fun seedFrom(messages: List<ChatMessage>) {
        val visible = messages.filter { !it.hidden }
        if (visible.isEmpty()) return
        hasHydrated = true
        hasSeenNonEmptyMessages = true
        for (msg in visible) seenIds.add(msg.id)
        val tail = visible.last()
        lastTailId = tail.id
        lastTailSeqNo = visible.maxOf { it.seqNo }
    }
}
