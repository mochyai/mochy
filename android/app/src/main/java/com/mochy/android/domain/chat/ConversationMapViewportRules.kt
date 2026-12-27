package com.mochy.android.domain.chat

import kotlin.math.min

/**
 * Camera viewport framing (`0.60x..1.70x`) and `3000ms` observed-running terminal placeholder hold rules
 * for the 2D conversation tree map (`MAP-05`, `MAP-08`).
 */
object ConversationMapViewportRules {

    /**
     * Computes initial camera center and zoom (`0.60f..1.70f`) framing the active node or full tree.
     */
    fun computeInitialViewport(
        layout: ConversationMapLayout,
        activeId: String,
        viewportWidthDp: Float,
        viewportHeightDp: Float,
        paddingDp: Float = 48f,
    ): MapViewportCenter {
        if (layout.positions.isEmpty() || viewportWidthDp <= 0f || viewportHeightDp <= 0f) {
            return MapViewportCenter(cameraX = 0f, cameraY = 0f, zoom = 1.0f)
        }
        val box = layout.boundingBox
        val paddedW = (box.width + paddingDp * 2f).coerceAtLeast(1f)
        val paddedH = (box.height + paddingDp * 2f).coerceAtLeast(1f)
        val fitZoom = min(viewportWidthDp / paddedW, viewportHeightDp / paddedH)
            .coerceIn(ConversationMapConstants.MIN_ZOOM, 1.0f)

        val activePos = layout.positions[activeId]
        val centerX = activePos?.x ?: box.centerX
        val centerY = if (activePos != null && box.height * fitZoom > viewportHeightDp) {
            activePos.y + activePos.heightDp / 2f
        } else {
            box.centerY
        }
        return MapViewportCenter(
            cameraX = viewportWidthDp / 2f - centerX * fitZoom,
            cameraY = viewportHeightDp / 2f - centerY * fitZoom,
            zoom = fitZoom,
        )
    }

    /**
     * Updates the `3000ms` observed-running terminal hold tracker.
     * Historical runs opened directly in a terminal state are never added to [ObservedRunHoldTracker.holdUntilEpochMs].
     */
    fun updateObservedRunHold(
        tracker: ObservedRunHoldTracker,
        runId: String,
        status: LiveRunNodeStatus,
        nowEpochMs: Long,
    ): ObservedRunHoldTracker {
        if (runId.isBlank()) return tracker
        if (status == LiveRunNodeStatus.RUNNING) {
            return tracker.copy(
                witnessedRunningIds = tracker.witnessedRunningIds + runId,
                holdUntilEpochMs = tracker.holdUntilEpochMs - runId,
            )
        }
        if (runId !in tracker.witnessedRunningIds) {
            return tracker
        }
        if (runId in tracker.holdUntilEpochMs) {
            return tracker
        }
        val expiry = nowEpochMs + ConversationMapConstants.OBSERVED_RUNNING_HOLD_MS
        return tracker.copy(
            holdUntilEpochMs = tracker.holdUntilEpochMs + (runId to expiry),
        )
    }

    fun isRunPlaceholderVisible(
        tracker: ObservedRunHoldTracker,
        runId: String,
        status: LiveRunNodeStatus,
        nowEpochMs: Long,
    ): Boolean {
        if (status == LiveRunNodeStatus.RUNNING) return true
        val holdUntil = tracker.holdUntilEpochMs[runId] ?: return false
        return nowEpochMs < holdUntil
    }
}
