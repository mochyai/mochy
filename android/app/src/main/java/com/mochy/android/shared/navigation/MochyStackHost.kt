package com.mochy.android.shared.navigation

import androidx.compose.animation.core.Animatable
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.saveable.SaveableStateHolder
import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithContent
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.materials.MochyElevation
import com.mochy.android.designsystem.materials.mochyElevation
import com.mochy.android.designsystem.tokens.MochyMotion
import com.mochy.android.designsystem.tokens.MochyTheme

private const val UNDERLAY_PARALLAX_FRACTION = 0.20f
private const val UNDERLAY_SCRIM_ALPHA = 0.14f
private const val TOP_MIN_BACK_SCALE = 0.92f
private val TOP_BACK_CORNER_RADIUS = 24.dp
private val TOP_BACK_EDGE_SHIFT = 24.dp
private val PEEK_STATIC_SHAPE = RoundedCornerShape(TOP_BACK_CORNER_RADIUS)

@Stable
private class StackTransitionState<T : Any>(
    keys: List<Any>,
    topEntry: T,
    topKey: Any,
) {
    var lastKeys by mutableStateOf(keys)
    var lastTopEntry by mutableStateOf(topEntry)
    var lastTopKey by mutableStateOf(topKey)
    var predictiveCompletedKey by mutableStateOf<Any?>(null)
    var lastActiveBackVisual: PredictiveBackVisualState = PredictiveBackVisualState()
}

private data class ExitingStackEntry<T : Any>(
    val entry: T,
    val key: Any,
)

/**
 * Dual-layer Compose navigation stack implementing:
 * - Mochy `layout` spring horizontal push and non-gesture pop transitions with zero frame-1 flash.
 * - Observable transition state and unconditional animation reads so pushed pages never stall.
 * - Opaque `tokens.canvas` surface on each layer so pages never bleed through during transitions.
 * - Android 15/16 dual-layer predictive back with `-20% -> 0%` parallax, fading scrim, `1.0 -> 0.92`
 *   scaling, `24.dp` rounded corners, and leftward peek shadow.
 * - Per-entry [SaveableStateHolder] retention with unique layer keys and deferred cleanup.
 */
@Composable
fun <T : Any> MochyStackHost(
    entries: List<T>,
    keyOf: (T) -> Any,
    onPop: () -> Unit,
    modifier: Modifier = Modifier,
    backEnabled: Boolean = true,
    skipTransition: Boolean = false,
    stateHolder: SaveableStateHolder = rememberSaveableStateHolder(),
    content: @Composable (entry: T, isTop: Boolean) -> Unit,
) {
    if (entries.isEmpty()) return

    val tokens = MochyTheme.tokens
    val reducedMotion = MochyTheme.reducedMotion

    val currentKeys = entries.map(keyOf)
    val currentKeySet = remember(currentKeys) { currentKeys.toSet() }
    val latestKeys by rememberUpdatedState(currentKeys)
    val topEntry = entries.last()
    val topKey = currentKeys.last()
    val underEntry = if (entries.size >= 2) entries[entries.lastIndex - 1] else null
    val underKey = if (currentKeys.size >= 2) currentKeys[currentKeys.lastIndex - 1] else null

    var widthPx by remember { mutableFloatStateOf(0f) }
    var backVisual by remember { mutableStateOf(PredictiveBackVisualState()) }
    val enterAnim = remember { Animatable(1f) }
    val exitAnim = remember { Animatable(0f) }
    var exiting by remember { mutableStateOf<ExitingStackEntry<T>?>(null) }

    val transitionState = remember {
        StackTransitionState(
            keys = currentKeys,
            topEntry = topEntry,
            topKey = topKey,
        )
    }

    // Read animations unconditionally so Compose always observes animation updates during transitions.
    val rawEnter = enterAnim.value
    val rawExit = exitAnim.value

    // Clear predictiveCompletedKey and retained transform if a pop request is vetoed.
    val completedKey = transitionState.predictiveCompletedKey
    LaunchedEffect(completedKey) {
        val target = completedKey ?: return@LaunchedEffect
        withFrameNanos { }
        withFrameNanos { }
        if (transitionState.predictiveCompletedKey == target && topKey == target) {
            transitionState.predictiveCompletedKey = null
            transitionState.lastActiveBackVisual = PredictiveBackVisualState()
            backVisual = PredictiveBackVisualState()
        }
    }
    LaunchedEffect(backVisual.isActive, completedKey) {
        if (!backVisual.isActive && completedKey == null) {
            transitionState.lastActiveBackVisual = PredictiveBackVisualState()
        }
    }

    // Detect push/pop synchronously from observable state before frame 1 draws.
    val keyChanged = topKey != transitionState.lastTopKey
    val pendingPush = !skipTransition && !reducedMotion &&
        keyChanged && currentKeys.size > transitionState.lastKeys.size
    val pendingPop = !skipTransition && !reducedMotion &&
        keyChanged && currentKeys.size < transitionState.lastKeys.size &&
        transitionState.lastTopKey != transitionState.predictiveCompletedKey

    LaunchedEffect(currentKeys, skipTransition, reducedMotion) {
        val prevKeys = transitionState.lastKeys
        val prevTopEntry = transitionState.lastTopEntry
        val prevTopKey = transitionState.lastTopKey
        val wasPredictivePop = prevTopKey == transitionState.predictiveCompletedKey
        if (topKey != prevTopKey || reducedMotion) {
            transitionState.predictiveCompletedKey = null
            transitionState.lastActiveBackVisual = PredictiveBackVisualState()
            backVisual = PredictiveBackVisualState()
        }

        val removedKeys = prevKeys.filter { it !in currentKeySet }

        transitionState.lastKeys = currentKeys
        transitionState.lastTopEntry = topEntry
        transitionState.lastTopKey = topKey

        if (skipTransition || reducedMotion || topKey == prevTopKey) {
            exiting = null
            enterAnim.snapTo(1f)
            exitAnim.snapTo(0f)
            removedKeys.forEach { stateHolder.removeState(it) }
            return@LaunchedEffect
        }

        when {
            currentKeys.size > prevKeys.size -> {
                exiting?.let { prev ->
                    if (prev.key !in latestKeys) stateHolder.removeState(prev.key)
                }
                exiting = null
                exitAnim.snapTo(0f)
                removedKeys.forEach { stateHolder.removeState(it) }
                enterAnim.snapTo(0f)
                enterAnim.animateTo(1f, animationSpec = MochyMotion.layoutSpec(reducedMotion = false))
            }
            currentKeys.size < prevKeys.size && !wasPredictivePop -> {
                val exitingItem = ExitingStackEntry(entry = prevTopEntry, key = prevTopKey)
                exiting = exitingItem
                enterAnim.snapTo(1f)
                exitAnim.snapTo(0f)
                removedKeys.filterNot { it == prevTopKey }.forEach { stateHolder.removeState(it) }
                try {
                    exitAnim.animateTo(1f, animationSpec = MochyMotion.layoutSpec(reducedMotion = false))
                } finally {
                    if (exiting?.key == exitingItem.key) {
                        exiting = null
                    }
                    if (exitingItem.key !in latestKeys) {
                        stateHolder.removeState(exitingItem.key)
                    }
                }
            }
            else -> {
                exiting = null
                enterAnim.snapTo(1f)
                exitAnim.snapTo(0f)
                removedKeys.forEach { stateHolder.removeState(it) }
            }
        }
    }

    MochyPredictiveBackHandler(
        enabled = backEnabled && entries.size > 1,
        onProgressChanged = { visual ->
            if (visual.isActive && visual.progress > 0f) {
                transitionState.lastActiveBackVisual = visual
                backVisual = visual
            } else if (transitionState.predictiveCompletedKey != topKey) {
                backVisual = PredictiveBackVisualState()
            }
        },
        onBackCompleted = {
            transitionState.predictiveCompletedKey = topKey
            val releaseVisual = transitionState.lastActiveBackVisual
            if (releaseVisual.isActive && releaseVisual.progress > 0f) {
                backVisual = releaseVisual
            }
            transitionState.lastActiveBackVisual = PredictiveBackVisualState()
            onPop()
        },
    )

    val effectiveBackVisual = if (completedKey != null && topKey != completedKey) {
        PredictiveBackVisualState()
    } else {
        backVisual
    }
    val candidateExiting = exiting ?: if (pendingPop) {
        ExitingStackEntry(entry = transitionState.lastTopEntry, key = transitionState.lastTopKey)
    } else {
        null
    }
    // Never render an exiting key that is already back in the active stack to avoid duplicate providers.
    val activeExiting = candidateExiting?.takeIf { it.key !in currentKeySet }
    val isPopping = activeExiting != null && !reducedMotion
    val isPeeking = !isPopping && underEntry != null &&
        effectiveBackVisual.isActive && effectiveBackVisual.progress > 0f && !reducedMotion
    val effectiveEnter = if (pendingPush) 0f else rawEnter
    val isPushing = !isPopping && underEntry != null && effectiveEnter < 0.999f && !reducedMotion

    val displayTopEntry: T = activeExiting?.entry ?: topEntry
    val displayTopKey: Any = activeExiting?.key ?: topKey
    val rawUnderEntry: T? = when {
        isPopping -> topEntry
        isPeeking || isPushing -> underEntry
        else -> null
    }
    val rawUnderKey: Any? = when {
        isPopping -> topKey
        isPeeking || isPushing -> underKey
        else -> null
    }
    val displayUnderEntry: T? = rawUnderEntry?.takeIf { rawUnderKey != null && rawUnderKey != displayTopKey }
    val displayUnderKey: Any? = rawUnderKey?.takeIf { it != displayTopKey }
    val effectiveExit = if (pendingPop && exiting == null) 0f else rawExit

    val revealProgress = when {
        isPopping -> effectiveExit.coerceIn(0f, 1f)
        isPeeking -> effectiveBackVisual.progress.coerceIn(0f, 1f)
        isPushing -> (1f - effectiveEnter).coerceIn(0f, 1f)
        else -> 1f
    }

    Box(
        modifier = modifier
            .fillMaxSize()
            .onSizeChanged { sz ->
                if (sz.width > 0) widthPx = sz.width.toFloat()
            },
    ) {
        if (displayUnderEntry != null && displayUnderKey != null) {
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .graphicsLayer {
                        val direction = if (isPeeking &&
                            effectiveBackVisual.swipeEdge == PredictiveBackVisualState.EDGE_RIGHT
                        ) {
                            1f
                        } else {
                            -1f
                        }
                        translationX = direction * widthPx * UNDERLAY_PARALLAX_FRACTION * (1f - revealProgress)
                    }
                    .background(tokens.canvas),
            ) {
                stateHolder.SaveableStateProvider(key = displayUnderKey) {
                    content(displayUnderEntry, isPopping)
                }
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .graphicsLayer { alpha = UNDERLAY_SCRIM_ALPHA * (1f - revealProgress) }
                        .background(tokens.ink),
                )
            }
        }

        val peekClipPath = remember { Path() }
        val isRightEdge = isPeeking && effectiveBackVisual.swipeEdge == PredictiveBackVisualState.EDGE_RIGHT
        val showPeekShadow = isPeeking || isPushing || isPopping

        // Outer transformed wrapper encloses both the peek shadow and clipped content so the
        // shadow moves and scales with the page edge (mirrored to the right edge for EDGE_RIGHT).
        Box(
            modifier = Modifier
                .fillMaxSize()
                .graphicsLayer {
                    clip = false
                    when {
                        isPeeking -> {
                            val p = effectiveBackVisual.progress.coerceIn(0f, 1f)
                            val scale = 1f - (1f - TOP_MIN_BACK_SCALE) * p
                            val dir = if (isRightEdge) -1f else 1f
                            scaleX = scale
                            scaleY = scale
                            translationX = dir * TOP_BACK_EDGE_SHIFT.toPx() * p
                            transformOrigin = TransformOrigin.Center
                        }
                        isPushing -> translationX = widthPx * (1f - effectiveEnter)
                        isPopping -> translationX = widthPx * effectiveExit
                    }
                },
        ) {
            if (showPeekShadow) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .graphicsLayer {
                            scaleX = if (isRightEdge) -1f else 1f
                            transformOrigin = TransformOrigin.Center
                        }
                        .mochyElevation(
                            tier = MochyElevation.Peek,
                            shape = if (isPeeking) PEEK_STATIC_SHAPE else RectangleShape,
                        ),
                )
            }

            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .drawWithContent {
                        val radiusPx = if (isPeeking) {
                            TOP_BACK_CORNER_RADIUS.toPx() * effectiveBackVisual.progress.coerceIn(0f, 1f)
                        } else {
                            0f
                        }
                        if (radiusPx > 0.5f) {
                            peekClipPath.reset()
                            peekClipPath.addRoundRect(
                                RoundRect(
                                    left = 0f,
                                    top = 0f,
                                    right = size.width,
                                    bottom = size.height,
                                    cornerRadius = CornerRadius(radiusPx, radiusPx),
                                ),
                            )
                            clipPath(peekClipPath) {
                                this@drawWithContent.drawContent()
                            }
                        } else {
                            drawContent()
                        }
                    }
                    .background(tokens.canvas),
            ) {
                stateHolder.SaveableStateProvider(key = displayTopKey) {
                    content(displayTopEntry, !isPopping)
                }
            }
        }
    }
}
