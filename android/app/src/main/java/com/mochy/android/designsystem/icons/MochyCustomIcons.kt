package com.mochy.android.designsystem.icons

import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathMeasure
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.TransformOrigin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgPathParser
import kotlinx.coroutines.launch
import kotlin.math.min

/** CheckSquare top-right corner closure path from `web/src/shared/icons/checkSquareMarks.ts`. */
const val CHECK_SQUARE_CLOSURE_D: String =
    "M15 2.5C17.56 2.59 19.071 2.853 20.109 3.891C21.275 5.058 21.464 6.821 21.5 10"

/** CheckSquare check stroke through the corner gap from `web/src/shared/icons/checkSquareMarks.ts`. */
const val CHECK_SQUARE_MARK_D: String = "M8.5 10L12 13.5L21 3.5"

/**
 * Phosphor `paper-plane-tilt` Regular send glyph (`web/src/shared/icons/SendIcon.vue`).
 */
@Composable
fun MochySendIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 16.dp,
    strokeWidth: Dp = 1.5.dp,
    contentDescription: String? = null,
) {
    MochyHugeicon(
        name = MochyIconName.Send,
        tint = tint,
        modifier = modifier,
        size = size,
        strokeWidth = strokeWidth,
        contentDescription = contentDescription,
    )
}

@Composable
fun SendIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 16.dp,
    strokeWidth: Dp = 1.5.dp,
    contentDescription: String? = null,
) {
    MochySendIcon(
        tint = tint,
        modifier = modifier,
        size = size,
        strokeWidth = strokeWidth,
        contentDescription = contentDescription,
    )
}

/**
 * MingCute `chat-1-line` conversation bubble shifted up `-0.5` in the `24x24` viewBox
 * (`web/src/shared/icons/ConversationIcon.vue`).
 */
@Composable
fun MochyConversationIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 20.dp,
    filled: Boolean = false,
    strokeScale: Float = 1f,
    contentDescription: String? = null,
) {
    MochyHugeicon(
        name = MochyIconName.MessageSquare,
        tint = tint,
        modifier = modifier,
        size = size,
        strokeWidth = (1.5f * strokeScale).dp,
        filled = filled,
        contentDescription = contentDescription,
    )
}

@Composable
fun ConversationIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 20.dp,
    filled: Boolean = false,
    strokeScale: Float = 1f,
    contentDescription: String? = null,
) {
    MochyConversationIcon(
        tint = tint,
        modifier = modifier,
        size = size,
        filled = filled,
        strokeScale = strokeScale,
        contentDescription = contentDescription,
    )
}

/**
 * Hugeicons `Tick02Icon` checkmark with optional `320ms` stroke-draw + pop spring settle
 * (`web/src/shared/icons/AnimatedCheckIcon.vue`).
 */
@Composable
fun MochyAnimatedCheckIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 16.dp,
    strokeWidth: Dp = 1.5.dp,
    animate: Boolean = false,
    reducedMotion: Boolean = false,
    contentDescription: String? = null,
) {
    val drawProgress = remember { Animatable(if (animate && !reducedMotion) 0f else 1f) }
    val popScale = remember { Animatable(if (animate && !reducedMotion) 0.84f else 1f) }

    LaunchedEffect(animate, reducedMotion) {
        if (!animate || reducedMotion) {
            drawProgress.snapTo(1f)
            popScale.snapTo(1f)
        } else {
            drawProgress.snapTo(0f)
            popScale.snapTo(0.84f)
            launch {
                drawProgress.animateTo(1f, tween(durationMillis = 320, easing = FastOutSlowInEasing))
            }
            launch {
                popScale.animateTo(1f, spring(dampingRatio = 0.78f, stiffness = 420f))
            }
        }
    }

    val fullPath = remember { SvgPathParser.toComposePath("M5 14L8.5 17.5L19 6.5") }
    val trimmedPath = remember { Path() }
    val pathMeasure = remember { PathMeasure() }
    val semanticsMod = if (contentDescription == null) {
        Modifier.clearAndSetSemantics {}
    } else {
        Modifier.semantics { this.contentDescription = contentDescription }
    }

    Canvas(
        modifier = modifier
            .size(size)
            .graphicsLayer {
                scaleX = popScale.value
                scaleY = popScale.value
            }
            .then(semanticsMod),
    ) {
        val minDim = min(this.size.width, this.size.height)
        if (minDim <= 0f) return@Canvas
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f
        val vbStroke = (strokeWidth.toPx() / 24.dp.toPx()) * 24f
        val p = drawProgress.value.coerceIn(0f, 1f)
        val pathToDraw = if (p >= 0.999f) {
            fullPath
        } else {
            trimmedPath.reset()
            pathMeasure.setPath(fullPath, false)
            pathMeasure.getSegment(0f, pathMeasure.length * p, trimmedPath, true)
            trimmedPath
        }

        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
        }) {
            drawPath(
                path = pathToDraw,
                color = tint,
                style = Stroke(width = vbStroke, cap = StrokeCap.Round, join = StrokeJoin.Round),
            )
        }
    }
}

@Composable
fun AnimatedCheckIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 16.dp,
    strokeWidth: Dp = 1.5.dp,
    animate: Boolean = false,
    reducedMotion: Boolean = false,
    contentDescription: String? = null,
) {
    MochyAnimatedCheckIcon(
        tint = tint,
        modifier = modifier,
        size = size,
        strokeWidth = strokeWidth,
        animate = animate,
        reducedMotion = reducedMotion,
        contentDescription = contentDescription,
    )
}

/**
 * Open-corner checkbox frame (`CheckSquareIcon.vue`) with animated closure and checkmark.
 */
@Composable
fun MochyCheckSquareIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    checked: Boolean = false,
    size: Dp = 18.dp,
    strokeWidth: Dp = 1.5.dp,
    reducedMotion: Boolean = false,
) {
    val progress = remember { Animatable(if (checked) 1f else 0f) }
    LaunchedEffect(checked, reducedMotion) {
        val target = if (checked) 1f else 0f
        if (reducedMotion) progress.snapTo(target)
        else progress.animateTo(target, tween(durationMillis = 220, easing = FastOutSlowInEasing))
    }

    val boxPrims = remember { HugeiconsCatalog.primitives(MochyIconName.CheckSquare) }
    val closurePath = remember { SvgPathParser.toComposePath(CHECK_SQUARE_CLOSURE_D) }
    val markPath = remember { SvgPathParser.toComposePath(CHECK_SQUARE_MARK_D) }
    val segPath = remember { Path() }
    val measure = remember { PathMeasure() }

    Canvas(modifier = modifier.size(size).clearAndSetSemantics {}) {
        val vbStroke = (strokeWidth.toPx() / 24.dp.toPx()) * 24f
        drawHugeiconPrimitives(boxPrims, tint, vbStroke)
        val p = progress.value
        if (p <= 0.001f) return@Canvas
        val minDim = min(this.size.width, this.size.height)
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f
        val style = Stroke(width = vbStroke, cap = StrokeCap.Round, join = StrokeJoin.Round)

        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
        }) {
            for (src in listOf(closurePath, markPath)) {
                val drawn = if (p >= 0.999f) {
                    src
                } else {
                    segPath.reset()
                    measure.setPath(src, false)
                    measure.getSegment(0f, measure.length * p, segPath, true)
                    segPath
                }
                drawPath(drawn, tint, style = style)
            }
        }
    }
}

/**
 * Upright sidebar pin (`-45°` rotated Hugeicons `Pin`) with optional `360ms` needle-tip
 * `(50%, 94%)` insertion impact choreography (`ConversationSidebarItem.vue`).
 */
@Composable
fun MochyPinIcon(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 12.dp,
    animateInsert: Boolean = false,
    reducedMotion: Boolean = false,
) {
    val progress = remember { Animatable(if (animateInsert && !reducedMotion) 0f else 1f) }
    LaunchedEffect(animateInsert, reducedMotion) {
        if (!animateInsert || reducedMotion) {
            progress.snapTo(1f)
        } else {
            progress.snapTo(0f)
            progress.animateTo(1f, tween(durationMillis = 360))
        }
    }

    val t = progress.value
    val alphaVal = if (t < 0.15f) (t / 0.15f).coerceIn(0f, 1f) else 1f
    val rotDeg = when {
        t < 0.15f -> -35f
        t < 0.55f -> -35f * (1f - (t - 0.15f) / 0.40f)
        else -> 0f
    }
    val offsetYDp = when {
        t < 0.15f -> -4f
        t < 0.55f -> -4f + 1f * ((t - 0.15f) / 0.40f)
        t < 0.78f -> -3f + 4f * ((t - 0.55f) / 0.23f)
        t < 0.90f -> 1f - 1.5f * ((t - 0.78f) / 0.12f)
        else -> -0.5f * (1f - (t - 0.90f) / 0.10f)
    }
    val scaleXVal = when {
        t < 0.55f -> 1f
        t < 0.78f -> 1f + 0.05f * ((t - 0.55f) / 0.23f)
        t < 0.90f -> 1.05f - 0.06f * ((t - 0.78f) / 0.12f)
        else -> 0.99f + 0.01f * ((t - 0.90f) / 0.10f)
    }
    val scaleYVal = when {
        t < 0.55f -> 1f
        t < 0.78f -> 1f - 0.10f * ((t - 0.55f) / 0.23f)
        t < 0.90f -> 0.90f + 0.12f * ((t - 0.78f) / 0.12f)
        else -> 1.02f - 0.02f * ((t - 0.90f) / 0.10f)
    }
    val pinPrimitives = remember { HugeiconsCatalog.primitives(MochyIconName.Pin) }

    Canvas(
        modifier = modifier
            .size(size)
            .graphicsLayer {
                transformOrigin = TransformOrigin(0.5f, 0.94f)
                alpha = alphaVal
                rotationZ = rotDeg
                translationY = offsetYDp.dp.toPx()
                scaleX = scaleXVal
                scaleY = scaleYVal
            }
            .clearAndSetSemantics {},
    ) {
        withTransform({
            rotate(degrees = -45f, pivot = center)
        }) {
            drawHugeiconPrimitives(pinPrimitives, tint, viewBoxStrokeWidth = 1.8f)
        }
    }
}
