package com.mochy.android.features.chat.map

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.keyframes
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.calculateCentroid
import androidx.compose.foundation.gestures.calculatePan
import androidx.compose.foundation.gestures.calculateZoom
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.systemGestureExclusion
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.ClipOp
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChanged
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ConversationMapLayout
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.LiveRunNodeStatus
import com.mochy.android.domain.chat.MapEdgeKind
import com.mochy.android.domain.chat.MapWorkStatus
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlin.math.hypot

private const val SELECTED_LIFT_DP = 4f
private const val TAP_SLOP_DP = 6f
private const val VELOCITY_WINDOW_MS = 100L
private const val VELOCITY_PAUSE_CUTOFF_MS = 50L
private const val POINTER_ROCK_CYCLE_MS = 900
private val EDGE_GESTURE_EXCLUSION_WIDTH_DP = 48.dp
private val EDGE_GESTURE_EXCLUSION_BAND_HEIGHT_DP = 200.dp

private data class DragVelocitySample(val timeMs: Long, val deltaDpX: Float, val deltaDpY: Float)

/**
 * 120Hz Compose `Canvas` rendering [ConversationMapLayout] directly over Layer-0 window light
 * (`MAP-02`..`MAP-08`, `ANDROID-NATIVE-R2-07`).
 *
 * Implements:
 * - `20x20.dp` dot grid clipped via `ClipOp.Difference` around every node and `2.5.dp x 3` tool stack
 * - 3-state cubic Bezier edges (active spine, running highlight, preview dash, inactive lineStrong)
 * - `244.dp` work cards and `180.dp` user/assistant/stacked-tool cards with `PathOperation.Union`
 * - `900ms` rocking pen pointer on running live nodes
 * - `awaitEachGesture` pan, `0.6f..1.7f` centroid pinch-zoom, `0.998/ms` coast momentum, tap hit-test
 */
@Composable
fun ConversationMapCanvas(
    layout: ConversationMapLayout,
    cameraState: ConversationMapCameraState,
    selectedNodeId: String?,
    activeBranchId: String?,
    onNodeTap: (ConversationTreeNode) -> Unit,
    onBackgroundTap: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val density = LocalDensity.current
    val densityPx = density.density
    val textMeasurer = rememberTextMeasurer()
    val scope = rememberCoroutineScope()
    val tactile = LocalTactileEngine.current

    val currentLayout by rememberUpdatedState(layout)
    val currentOnNodeTap by rememberUpdatedState(onNodeTap)
    val currentOnBackgroundTap by rememberUpdatedState(onBackgroundTap)

    val hasRunningNode = remember(layout.nodes) {
        layout.nodes.any { node ->
            node.live?.status == LiveRunNodeStatus.RUNNING || node.work?.status == MapWorkStatus.RUNNING
        }
    }

    val pointerRockDeg = if (hasRunningNode && !reducedMotion) {
        val infinite = rememberInfiniteTransition(label = "map_pen_pointer_rock")
        val deg by infinite.animateFloat(
            initialValue = -7f,
            targetValue = -7f,
            animationSpec = infiniteRepeatable(
                animation = keyframes {
                    durationMillis = POINTER_ROCK_CYCLE_MS
                    (-7f) at 0 using LinearEasing
                    5f at 225 using LinearEasing
                    (-4f) at 450 using LinearEasing
                    6f at 675 using LinearEasing
                    (-7f) at POINTER_ROCK_CYCLE_MS using LinearEasing
                },
                repeatMode = RepeatMode.Restart,
            ),
            label = "pen_rock_deg",
        )
        deg
    } else {
        0f
    }

    val nodeById = remember(layout.nodes) { layout.nodes.associateBy { it.id } }
    val parentIds = remember(layout.nodes) { layout.nodes.mapNotNull { it.parentId }.toHashSet() }
    val tapSlopPx = with(density) { TAP_SLOP_DP.dp.toPx() }
    val exclusionWidthPx = with(density) { EDGE_GESTURE_EXCLUSION_WIDTH_DP.toPx() }
    val exclusionBandHeightPx = with(density) { EDGE_GESTURE_EXCLUSION_BAND_HEIGHT_DP.toPx() }

    Canvas(
        modifier = modifier
            .fillMaxSize()
            // Exclude centered 200.dp left/right vertical bands (Android's per-edge quota) so
            // horizontal map panning never collides with system edge-back gestures.
            .systemGestureExclusion { coords ->
                val w = coords.size.width.toFloat()
                val h = coords.size.height.toFloat()
                val bandW = minOf(exclusionWidthPx, w * 0.25f)
                val bandH = minOf(exclusionBandHeightPx, h)
                val top = ((h - bandH) * 0.5f).coerceAtLeast(0f)
                Rect(left = 0f, top = top, right = bandW, bottom = top + bandH)
            }
            .systemGestureExclusion { coords ->
                val w = coords.size.width.toFloat()
                val h = coords.size.height.toFloat()
                val bandW = minOf(exclusionWidthPx, w * 0.25f)
                val bandH = minOf(exclusionBandHeightPx, h)
                val top = ((h - bandH) * 0.5f).coerceAtLeast(0f)
                Rect(left = (w - bandW).coerceAtLeast(0f), top = top, right = w, bottom = top + bandH)
            }
            .pointerInput(cameraState, densityPx, reducedMotion) {
                awaitEachGesture {
                    val down = awaitFirstDown(requireUnconsumed = false)
                    cameraState.stopCoast()
                    cameraState.isInteracting = true
                    var totalTravelPx = 0f
                    var multiTouchUsed = false
                    var lastEventUptimeMs = down.uptimeMillis
                    val samples = ArrayDeque<DragVelocitySample>()

                    while (true) {
                        val event = awaitPointerEvent()
                        event.changes.firstOrNull()?.let { lastEventUptimeMs = it.uptimeMillis }
                        val pressedChanges = event.changes.filter { it.pressed }
                        if (pressedChanges.isEmpty()) break

                        val zoomChange = event.calculateZoom()
                        val panChange = event.calculatePan()
                        val centroid = event.calculateCentroid(useCurrent = true)
                        if (pressedChanges.size > 1) multiTouchUsed = true

                        if (zoomChange != 1f && centroid != Offset.Unspecified) {
                            cameraState.applyPinchZoom(zoomChange, centroid, densityPx)
                        }
                        if (panChange != Offset.Zero) {
                            totalTravelPx += hypot(panChange.x, panChange.y)
                            cameraState.applyPan(panChange, densityPx)
                            val nowMs = event.changes.first().uptimeMillis
                            samples.addLast(
                                DragVelocitySample(
                                    timeMs = nowMs,
                                    deltaDpX = panChange.x / densityPx,
                                    deltaDpY = panChange.y / densityPx,
                                ),
                            )
                            while (samples.isNotEmpty() && nowMs - samples.first().timeMs > VELOCITY_WINDOW_MS) {
                                samples.removeFirst()
                            }
                        }

                        event.changes.forEach { change ->
                            if (change.positionChanged()) change.consume()
                        }
                    }

                    cameraState.isInteracting = false
                    if (!multiTouchUsed && totalTravelPx < tapSlopPx) {
                        val hit = cameraState.hitTestNode(down.position, currentLayout, densityPx)
                        if (hit != null) {
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                            currentOnNodeTap(hit)
                        } else {
                            currentOnBackgroundTap()
                        }
                    } else if (!multiTouchUsed && samples.size >= 2) {
                        val lastTime = samples.last().timeMs
                        val firstTime = samples.first().timeMs
                        val spanMs = (lastTime - firstTime).coerceAtLeast(1L)
                        val pauseGap = (lastEventUptimeMs - lastTime).coerceAtLeast(0L)
                        if (pauseGap <= VELOCITY_PAUSE_CUTOFF_MS) {
                            val sumDx = samples.sumOf { it.deltaDpX.toDouble() }.toFloat()
                            val sumDy = samples.sumOf { it.deltaDpY.toDouble() }.toFloat()
                            cameraState.startCoast(
                                scope = scope,
                                velocityDpPerMsX = sumDx / spanMs.toFloat(),
                                velocityDpPerMsY = sumDy / spanMs.toFloat(),
                                reducedMotion = reducedMotion,
                            )
                        }
                    }
                }
            },
    ) {
        val camX = cameraState.cameraX
        val camY = cameraState.cameraY
        val zoom = cameraState.zoom
        val scale = zoom * densityPx

        // 1. 20x20.dp dot grid clipped via ClipOp.Difference around every node & tool stack
        val cutout = ConversationMapGeometry.buildDotCutoutPath(
            layout = layout,
            cameraX = camX,
            cameraY = camY,
            zoom = zoom,
            densityPx = densityPx,
            selectedNodeId = selectedNodeId,
            selectedLiftDp = SELECTED_LIFT_DP,
        )
        clipPath(path = cutout, clipOp = ClipOp.Difference) {
            drawMapDotGrid(
                cameraX = camX,
                cameraY = camY,
                zoom = zoom,
                densityPx = densityPx,
                dotColor = tokens.ink3.copy(alpha = 0.20f),
            )
        }

        // 2. 3-state cubic Bezier edges (inactive, preview dashed, active spine, running)
        val dashPx = 4.dp.toPx()
        val previewEffect = PathEffect.dashPathEffect(floatArrayOf(dashPx, dashPx))
        for (edge in layout.edges) {
            val targetNode = nodeById[edge.toId]
            val targetRunning = targetNode?.live?.status == LiveRunNodeStatus.RUNNING ||
                targetNode?.work?.status == MapWorkStatus.RUNNING
            val edgePath = ConversationMapGeometry.buildBezierEdgePath(edge, camX, camY, zoom, densityPx)
            val (color, widthPx, effect) = when {
                targetRunning -> Triple(tokens.runInk, 2.5.dp.toPx(), null)
                edge.kind == MapEdgeKind.ACTIVE_SPINE -> Triple(tokens.accentInk, 2.5.dp.toPx(), null)
                edge.kind == MapEdgeKind.PREVIEW -> Triple(tokens.accent.copy(alpha = 0.55f), 1.5.dp.toPx(), previewEffect)
                else -> Triple(tokens.lineStrong, 1.5.dp.toPx(), null)
            }
            drawPath(
                path = edgePath,
                color = color,
                style = Stroke(width = widthPx, cap = StrokeCap.Round, pathEffect = effect),
            )
        }

        // 3. Node cards (`244.dp` work cards & `180.dp` message / stacked tool cards) + pen pointer
        for (node in layout.nodes) {
            val pos = layout.positions[node.id] ?: continue
            val isSelected = node.id == selectedNodeId
            val liftDp = if (isSelected) SELECTED_LIFT_DP else 0f
            val worldRect = ConversationMapGeometry.nodeWorldRect(pos, liftDp = liftDp)
            val screenRect = ConversationMapGeometry.worldRectToScreen(worldRect, camX, camY, zoom, densityPx)
            if (screenRect.right < -60f || screenRect.left > size.width + 60f ||
                screenRect.bottom < -60f || screenRect.top > size.height + 60f
            ) {
                continue
            }

            drawMapNodeCard(
                node = node,
                screenRect = screenRect,
                stackLayers = pos.visibleStackLayers,
                isSelected = isSelected,
                isLeaf = node.id !in parentIds,
                isActiveBranch = node.branchId != null && node.branchId == activeBranchId,
                scale = scale,
                pointerRockDeg = pointerRockDeg,
                tokens = tokens,
                typography = typography,
                textMeasurer = textMeasurer,
            )
        }
    }
}
