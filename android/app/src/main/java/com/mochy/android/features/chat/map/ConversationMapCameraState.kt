package com.mochy.android.features.chat.map

import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.geometry.Offset
import com.mochy.android.domain.chat.ConversationMapConstants
import com.mochy.android.domain.chat.ConversationMapLayout
import com.mochy.android.domain.chat.ConversationMapLayoutEngine
import com.mochy.android.domain.chat.ConversationTreeNode
import kotlin.math.hypot
import kotlin.math.ln
import kotlin.math.pow
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch

/**
 * 120Hz 2D camera controller for [ConversationMapCanvas] (`MAP-08`, `ANDROID-NATIVE-R2-07`).
 *
 * Coordinates are stored in logical dp:
 * `screenDp = worldDp * zoom + cameraDp`.
 * Zoom is clamped strictly to `[0.60f, 1.70f]`, and release momentum coasts on `withFrameNanos`
 * with exponential decay `GLIDE_DECAY = 0.998f` per millisecond until remaining travel `< 0.5dp`.
 */
@Stable
class ConversationMapCameraState(
    initialX: Float = 0f,
    initialY: Float = 0f,
    initialZoom: Float = 1.0f,
) {
    var cameraX: Float by mutableFloatStateOf(initialX)
        private set

    var cameraY: Float by mutableFloatStateOf(initialY)
        private set

    var zoom: Float by mutableFloatStateOf(
        initialZoom.coerceIn(ConversationMapConstants.MIN_ZOOM, ConversationMapConstants.MAX_ZOOM),
    )
        private set

    var isInteracting: Boolean by mutableStateOf(false)
        internal set

    private var coastJob: Job? = null

    fun applyPan(deltaPx: Offset, densityPx: Float) {
        if (densityPx <= 0f) return
        cameraX += deltaPx.x / densityPx
        cameraY += deltaPx.y / densityPx
    }

    /**
     * Zooms smoothly around the live screen-space [centroidPx], keeping the world point beneath the
     * pinch centroid stationary even when clamping against `[0.60f, 1.70f]`.
     */
    fun applyPinchZoom(zoomChange: Float, centroidPx: Offset, densityPx: Float) {
        if (densityPx <= 0f || !zoomChange.isFinite() || zoomChange <= 0f) return
        val oldZoom = zoom
        val newZoom = (oldZoom * zoomChange).coerceIn(
            ConversationMapConstants.MIN_ZOOM,
            ConversationMapConstants.MAX_ZOOM,
        )
        if (newZoom == oldZoom) return
        val cxDp = centroidPx.x / densityPx
        val cyDp = centroidPx.y / densityPx
        val worldX = (cxDp - cameraX) / oldZoom
        val worldY = (cyDp - cameraY) / oldZoom
        zoom = newZoom
        cameraX = cxDp - worldX * newZoom
        cameraY = cyDp - worldY * newZoom
    }

    fun zoomByFactor(factor: Float, viewportWidthDp: Float, viewportHeightDp: Float) {
        stopCoast()
        val oldZoom = zoom
        val newZoom = (oldZoom * factor).coerceIn(
            ConversationMapConstants.MIN_ZOOM,
            ConversationMapConstants.MAX_ZOOM,
        )
        if (newZoom == oldZoom) return
        val cxDp = viewportWidthDp * 0.5f
        val cyDp = viewportHeightDp * 0.5f
        val worldX = (cxDp - cameraX) / oldZoom
        val worldY = (cyDp - cameraY) / oldZoom
        zoom = newZoom
        cameraX = cxDp - worldX * newZoom
        cameraY = cyDp - worldY * newZoom
    }

    fun recenter(
        layout: ConversationMapLayout,
        activeNodeId: String,
        viewportWidthDp: Float,
        viewportHeightDp: Float,
    ) {
        stopCoast()
        val center = ConversationMapLayoutEngine.computeInitialViewport(
            layout = layout,
            activeId = activeNodeId,
            viewportWidthDp = viewportWidthDp,
            viewportHeightDp = viewportHeightDp,
        )
        cameraX = center.cameraX
        cameraY = center.cameraY
        zoom = center.zoom.coerceIn(ConversationMapConstants.MIN_ZOOM, ConversationMapConstants.MAX_ZOOM)
    }

    fun centerOnWorldPoint(
        worldX: Float,
        worldY: Float,
        viewportWidthDp: Float,
        viewportHeightDp: Float,
    ) {
        stopCoast()
        cameraX = viewportWidthDp * 0.5f - worldX * zoom
        cameraY = viewportHeightDp * 0.5f - worldY * zoom
    }

    fun stopCoast() {
        coastJob?.cancel()
        coastJob = null
    }

    /**
     * Launches exponential coast momentum (`0.998 / ms`) synced to display vsync via `withFrameNanos`.
     * Immediately stops when remaining travel drops below `0.5dp` or another pointer touches down.
     */
    fun startCoast(
        scope: CoroutineScope,
        velocityDpPerMsX: Float,
        velocityDpPerMsY: Float,
        reducedMotion: Boolean,
    ) {
        stopCoast()
        if (reducedMotion) return
        val initialSpeed = hypot(velocityDpPerMsX, velocityDpPerMsY)
        if (!initialSpeed.isFinite() || initialSpeed < MIN_COAST_VELOCITY_DP_PER_MS) return

        val negInvLnDecay = -1.0 / ln(GLIDE_DECAY.toDouble())
        coastJob = scope.launch {
            var vx = velocityDpPerMsX.toDouble()
            var vy = velocityDpPerMsY.toDouble()
            var lastNanos = -1L
            while (true) {
                var keepGoing = true
                withFrameNanos { frameNanos ->
                    if (lastNanos < 0L) {
                        lastNanos = frameNanos
                        return@withFrameNanos
                    }
                    val dtMs = ((frameNanos - lastNanos) / 1_000_000.0).coerceIn(0.0, 40.0)
                    lastNanos = frameNanos
                    if (dtMs <= 0.0) return@withFrameNanos

                    val decay = GLIDE_DECAY.toDouble().pow(dtMs)
                    val travelFactor = (1.0 - decay) * negInvLnDecay
                    cameraX += (vx * travelFactor).toFloat()
                    cameraY += (vy * travelFactor).toFloat()
                    vx *= decay
                    vy *= decay

                    val remainingDist = hypot(vx, vy) * negInvLnDecay
                    if (remainingDist < STOP_REMAINING_DP) {
                        keepGoing = false
                    }
                }
                if (!keepGoing) break
            }
        }
    }

    /**
     * Hit-tests a screen-space tap [screenOffsetPx] against rendered node cards (including stack
     * offset bounds), returning the top-most matching [ConversationTreeNode].
     */
    fun hitTestNode(
        screenOffsetPx: Offset,
        layout: ConversationMapLayout,
        densityPx: Float,
    ): ConversationTreeNode? {
        if (densityPx <= 0f || zoom <= 0f) return null
        val worldX = (screenOffsetPx.x / densityPx - cameraX) / zoom
        val worldY = (screenOffsetPx.y / densityPx - cameraY) / zoom

        for (node in layout.nodes.asReversed()) {
            val pos = layout.positions[node.id] ?: continue
            val halfW = pos.widthDp * 0.5f
            val stackShift = pos.visibleStackLayers * ConversationMapConstants.STACK_LAYER_OFFSET_DP
            val left = pos.x - halfW - stackShift
            val right = pos.x + halfW
            val top = pos.y
            val bottom = pos.y + pos.heightDp + stackShift
            if (worldX in left..right && worldY in top..bottom) {
                return node
            }
        }
        return null
    }

    companion object {
        const val GLIDE_DECAY: Float = 0.998f
        private const val STOP_REMAINING_DP: Double = 0.5
        private const val MIN_COAST_VELOCITY_DP_PER_MS: Float = 0.03f
    }
}
