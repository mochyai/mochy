package com.mochy.android.designsystem.symbols

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathMeasure
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgPathParser
import kotlin.math.abs
import kotlin.math.max
import kotlin.math.min

/**
 * Hand-drawn `24x24` pill-bot agent symbol ported 1:1 from
 * `web/src/components/chat/AgentSymbol.vue` and `agentSymbolMotion.ts`.
 */
@Composable
fun AgentSymbol(
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 18.dp,
    state: AgentSymbolState = AgentSymbolState.REST,
    dangerColor: Color = Color(0xFFE5484D),
    strokeScale: Float = 1f,
    absoluteStrokeWidth: Float? = null,
    paused: Boolean = false,
    reducedMotion: Boolean = false,
    contentDescription: String? = null,
) {
    var renderedState by remember { mutableStateOf(state) }
    var currentFrame by remember { mutableStateOf(AgentSymbolFrame.rest(state)) }
    var breathPhase by remember { mutableFloatStateOf(0f) }

    LaunchedEffect(state, paused, reducedMotion) {
        if (reducedMotion) {
            renderedState = state
            currentFrame = AgentSymbolFrame.rest(state)
            breathPhase = 0f
            return@LaunchedEffect
        }
        val prevState = renderedState
        renderedState = state

        var transition: AgentSymbolTransition? = null
        if (prevState != state && !paused) {
            val candidate = AgentSymbolTransition(
                fromFrame = currentFrame,
                fromState = prevState,
                toState = state,
            )
            if (candidate.totalDurationMs > 0.0) {
                transition = candidate
            }
        }
        if (paused) {
            if (prevState != state) {
                currentFrame = AgentSymbolFrame.rest(state)
            }
            return@LaunchedEffect
        }
        if (transition == null && !state.hasLoop) {
            currentFrame = AgentSymbolFrame.rest(state)
            return@LaunchedEffect
        }

        var originNanos = -1L
        var loopOriginNanos = -1L
        while (true) {
            var done = false
            withFrameNanos { now ->
                if (originNanos < 0L) {
                    originNanos = now
                    val trDurNanos = ((transition?.totalDurationMs ?: 0.0) * 1_000_000.0).toLong()
                    loopOriginNanos = now + trDurNanos
                }
                val activeTr = transition
                if (activeTr != null) {
                    val trElapsedMs = ((now - originNanos) / 1_000_000.0).coerceAtLeast(0.0)
                    if (trElapsedMs < activeTr.totalDurationMs) {
                        currentFrame = activeTr.evaluate(trElapsedMs)
                    } else {
                        transition = null
                        if (!state.hasLoop) {
                            currentFrame = AgentSymbolFrame.rest(state)
                            done = true
                        }
                    }
                }
                if (transition == null && !done) {
                    if (!state.hasLoop) {
                        currentFrame = AgentSymbolFrame.rest(state)
                        breathPhase = 0f
                        done = true
                    } else {
                        val loopMs = ((now - loopOriginNanos) / 1_000_000.0).coerceAtLeast(0.0)
                        currentFrame = AgentSymbolMotionEngine.evaluateLoop(state, loopMs)
                        breathPhase = AgentSymbolMotionEngine.evaluateBreathing(loopMs, reducedMotion)
                    }
                }
            }
            if (done) break
        }
    }

    val outlinePath = remember { SvgPathParser.toComposePath(OUTLINE_D) }
    val joyPath = remember { SvgPathParser.toComposePath(JOY_EYES_D) }
    val sadPath = remember { SvgPathParser.toComposePath(SAD_EYES_D) }
    val wincePath = remember { SvgPathParser.toComposePath(WINCE_EYES_D) }
    val questionHookPath = remember { SvgPathParser.toComposePath(QUESTION_HOOK_D) }
    val wrenchPath = remember { SvgPathParser.toComposePath(WRENCH_D) }
    val checkPath = remember { SvgPathParser.toComposePath(CHECK_D) }
    val scratchPath = remember { Path() }
    val pathMeasure = remember { PathMeasure() }

    val semanticsMod = if (contentDescription == null) {
        Modifier.clearAndSetSemantics {}
    } else {
        Modifier.semantics { this.contentDescription = contentDescription }
    }

    val isTiny = size <= 12.dp
    val outlineWidth = absoluteStrokeWidth ?: ((if (isTiny) 1.8f else 1.4f) * strokeScale)
    val faceWidth = absoluteStrokeWidth ?: ((if (isTiny) 2.1f else 1.8f) * strokeScale)
    val glyphWidth = absoluteStrokeWidth ?: ((if (isTiny) 2.1f else 1.6f) * strokeScale)
    val askWidth = absoluteStrokeWidth ?: ((if (isTiny) 1.8f else 1.3f) * strokeScale)
    val dotRadius = if (isTiny) 1.05f else 0.9f
    val frame = if (reducedMotion) AgentSymbolFrame.rest(state) else currentFrame

    Canvas(
        modifier = modifier
            .size(size)
            .then(semanticsMod),
    ) {
        val minDim = min(this.size.width, this.size.height)
        if (minDim <= 0f) return@Canvas
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f

        val breathScale = if (reducedMotion) 1f else 1f + 0.022f * breathPhase
        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s * breathScale, scaleY = s * breathScale, pivot = Offset(12f * s, 12f * s))
        }) {
            // 1. Head group (outline + eyes + waiting question mark), pivoting about (12, 12).
            withTransform({
                if (frame.headOffsetX != 0f || frame.headOffsetY != 0f || frame.headAngleDeg != 0f) {
                    translate(left = frame.headOffsetX, top = frame.headOffsetY)
                    if (frame.headAngleDeg != 0f) {
                        rotate(degrees = frame.headAngleDeg, pivot = Offset(12f, 12f))
                    }
                }
            }) {
                val drawnOutline = trimSingleContour(outlinePath, frame.outlineTrim, scratchPath, pathMeasure)
                drawPath(
                    path = drawnOutline,
                    color = tint,
                    style = Stroke(width = outlineWidth, cap = StrokeCap.Round, join = StrokeJoin.Round),
                )

                drawAgentEyes(
                    frame = frame,
                    tint = tint,
                    faceStroke = Stroke(width = faceWidth, cap = StrokeCap.Round, join = StrokeJoin.Round),
                    joyPath = joyPath,
                    sadPath = sadPath,
                    wincePath = wincePath,
                )

                if (frame.question.opacity > 0.001f) {
                    val qColor = tint.copy(alpha = tint.alpha * frame.question.opacity)
                    withTransform({
                        if (frame.question.angleDeg != 0f) {
                            rotate(degrees = frame.question.angleDeg, pivot = QUESTION_PIVOT)
                        }
                        if (frame.question.scale != 1f) {
                            scale(scaleX = frame.question.scale, scaleY = frame.question.scale, pivot = QUESTION_PIVOT)
                        }
                    }) {
                        val hookFrac = (frame.question.drawFraction / 0.85f).coerceIn(0f, 1f)
                        if (hookFrac > 0.001f) {
                            val hook = trimSingleContour(questionHookPath, hookFrac, scratchPath, pathMeasure)
                            drawPath(
                                path = hook,
                                color = qColor,
                                style = Stroke(width = askWidth, cap = StrokeCap.Round, join = StrokeJoin.Round),
                            )
                        }
                        if (frame.question.drawFraction > 0.85f) {
                            drawCircle(color = qColor, radius = askWidth * 0.5f, center = QUESTION_PIVOT)
                        }
                    }
                }
            }

            // 2. Corner slot glyphs pivoting around the wrench nut center (20.6, 15.4).
            if (frame.wrench.opacity > 0.001f) {
                withSlotTransform(frame.wrench) {
                    drawPath(
                        path = wrenchPath,
                        color = tint.copy(alpha = tint.alpha * frame.wrench.opacity),
                        style = Fill,
                    )
                }
            }

            if (frame.dots.opacity > 0.001f) {
                val dotColor = tint.copy(alpha = tint.alpha * frame.dots.opacity)
                withSlotTransform(frame.dots) {
                    DOT_XS.forEachIndexed { idx, cx ->
                        val lift = frame.dotLifts.getOrElse(idx) { 0f }
                        drawCircle(color = dotColor, radius = dotRadius, center = Offset(cx, 18.6f + lift))
                    }
                }
            }

            if (frame.check.opacity > 0.001f && frame.check.drawFraction > 0.001f) {
                val checkColor = tint.copy(alpha = tint.alpha * frame.check.opacity)
                withSlotTransform(frame.check) {
                    val drawnCheck = trimSingleContour(checkPath, frame.check.drawFraction, scratchPath, pathMeasure)
                    drawPath(
                        path = drawnCheck,
                        color = checkColor,
                        style = Stroke(width = glyphWidth, cap = StrokeCap.Round, join = StrokeJoin.Round),
                    )
                }
            }

            if (frame.cross.opacity > 0.001f && frame.cross.drawFraction > 0.001f) {
                val crossColor = dangerColor.copy(alpha = dangerColor.alpha * frame.cross.opacity)
                withSlotTransform(frame.cross) {
                    val frac = frame.cross.drawFraction.coerceIn(0f, 1f)
                    val s1 = (frac / 0.5f).coerceIn(0f, 1f)
                    drawLine(
                        color = crossColor,
                        start = Offset(17.55f, 16.85f),
                        end = Offset(17.55f + 3.7f * s1, 16.85f + 3.7f * s1),
                        strokeWidth = glyphWidth,
                        cap = StrokeCap.Round,
                    )
                    if (frac > 0.5f) {
                        val s2 = ((frac - 0.5f) / 0.5f).coerceIn(0f, 1f)
                        drawLine(
                            color = crossColor,
                            start = Offset(21.25f, 16.85f),
                            end = Offset(21.25f - 3.7f * s2, 16.85f + 3.7f * s2),
                            strokeWidth = glyphWidth,
                            cap = StrokeCap.Round,
                        )
                    }
                }
            }
        }
    }
}

private inline fun DrawScope.withSlotTransform(
    transform: AgentGlyphTransform,
    crossinline block: DrawScope.() -> Unit,
) {
    if (transform.angleDeg != 0f || transform.scale != 1f) {
        withTransform({
            if (transform.angleDeg != 0f) {
                rotate(degrees = transform.angleDeg, pivot = NUT_PIVOT)
            }
            if (transform.scale != 1f) {
                scale(scaleX = transform.scale, scaleY = transform.scale, pivot = NUT_PIVOT)
            }
        }) {
            block()
        }
    } else {
        block()
    }
}

private fun DrawScope.drawAgentEyes(
    frame: AgentSymbolFrame,
    tint: Color,
    faceStroke: Stroke,
    joyPath: Path,
    sadPath: Path,
    wincePath: Path,
) {
    withTransform({
        if (frame.eyeOffsetX != 0f || frame.eyeOffsetY != 0f) {
            translate(left = frame.eyeOffsetX, top = frame.eyeOffsetY)
        }
    }) {
        if (frame.lids.opacity > 0.001f) {
            val lidColor = tint.copy(alpha = tint.alpha * frame.lids.opacity)
            val h = max(0.55f, 5.5f * frame.lids.scaleY)
            val topY = 11.5f - h * 0.5f
            val r = min(1.1f, h * 0.5f)
            for (x in LID_XS) {
                drawRoundRect(
                    color = lidColor,
                    topLeft = Offset(x, topY),
                    size = Size(2.2f, h),
                    cornerRadius = CornerRadius(r, r),
                )
            }
        }
        drawStrokedEyeSet(frame.joy, joyPath, 11.75f, tint, faceStroke)
        drawStrokedEyeSet(frame.sad, sadPath, 11.8f, tint, faceStroke)
        drawStrokedEyeSet(frame.wince, wincePath, 11.5f, tint, faceStroke)
    }
}

private fun DrawScope.drawStrokedEyeSet(
    track: AgentEyeTrack,
    path: Path,
    centerY: Float,
    tint: Color,
    stroke: Stroke,
) {
    if (track.opacity <= 0.001f) return
    val color = tint.copy(alpha = tint.alpha * track.opacity)
    if (abs(track.scaleY - 1f) > 0.001f) {
        withTransform({
            scale(scaleX = 1f, scaleY = track.scaleY, pivot = Offset(12f, centerY))
        }) {
            drawPath(path = path, color = color, style = stroke)
        }
    } else {
        drawPath(path = path, color = color, style = stroke)
    }
}

private fun trimSingleContour(
    fullPath: Path,
    fraction: Float,
    scratch: Path,
    measure: PathMeasure,
): Path {
    val clamped = fraction.coerceIn(0f, 1f)
    if (clamped >= 0.999f) return fullPath
    scratch.reset()
    measure.setPath(fullPath, false)
    measure.getSegment(0f, measure.length * clamped, scratch, true)
    return scratch
}

private val NUT_PIVOT = Offset(20.6f, 15.4f)
private val QUESTION_PIVOT = Offset(20.49f, 6.56f)
private val LID_XS = floatArrayOf(8.1f, 13.7f)
private val DOT_XS = floatArrayOf(16.4f, 19.0f, 21.6f)

internal const val OUTLINE_D: String =
    "M11.5 21H10.5C5.5 21 2.5 17.8 2.5 13V11C2.5 6.2 5.5 3 10.5 3H13.5C18.5 3 21.5 6.2 21.5 11"
internal const val JOY_EYES_D: String = "M7.7 12.7Q9.2 8.9 10.7 12.7M13.3 12.7Q14.8 8.9 16.3 12.7"
internal const val SAD_EYES_D: String = "M7.8 10.9L9.2 12.7L10.6 10.9M13.4 10.9L14.8 12.7L16.2 10.9"
internal const val WINCE_EYES_D: String = "M7.9 9.6L10.4 11.5L7.9 13.4M16.1 9.6L13.6 11.5L16.1 13.4"
internal const val QUESTION_HOOK_D: String =
    "M20.2 2.01C20.5 1.1 21.35 0.79 22.19 1.06C23.03 1.33 23.54 2.09 23.29 2.85C22.97 3.84 21.47 3.52 21.1 4.66"
internal const val WRENCH_D: String =
    "M15.84 21.56L18.57 18.89C20.83 19.83 22.76 18.18 22.81 16.39Q22.77 16.2 22.59 16.06L22.29 15.72Q22.16 15.57 22.01 15.7L20.66 16.92Q20.51 17.05 20.38 16.91L19.08 15.46Q18.95 15.31 19.09 15.18L20.44 13.96Q20.59 13.83 20.46 13.69L20.15 13.35Q20.02 13.2 19.84 13.2C17.78 13.04 16.36 15.45 17.53 17.73L14.53 20.11A0.975 0.975 0 0 0 15.84 21.56Z"
internal const val CHECK_D: String = "M15.3 17.7L17.4 19.8L21.3 15.7"
