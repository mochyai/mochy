package com.mochy.android.designsystem.symbols

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.cos
import kotlin.math.max
import kotlin.math.min

/**
 * Three-phase state transition choreography from `web/src/components/chat/AgentSymbol.vue`
 * and `agentSymbolMotion.ts`:
 * 1. Smoothly settles active offsets/rotations back to neutral (`260ms`).
 * 2. Counter-twists the leaving slot glyph (`-30°`, `scale(0.4)`) into the nut (`140ms`).
 * 3. Pops/draws in the arriving glyph and outline opening (`220ms`) while changing eye shape
 *    inside a blink (plus watched `DONE` hop or `FAILED` `><` wince-and-shake beat).
 */
class AgentSymbolTransition(
    val fromFrame: AgentSymbolFrame,
    val fromState: AgentSymbolState,
    val toState: AgentSymbolState,
    val startTimeMs: Long = 0L,
) {
    enum class BeatKind { DONE, FAILED }

    val beat: BeatKind?
    val settleMs: Double
    val totalDurationMs: Double

    init {
        val watched = fromState == AgentSymbolState.WORKING || fromState == AgentSymbolState.WAITING
        beat = when {
            watched && toState == AgentSymbolState.DONE -> BeatKind.DONE
            watched && toState == AgentSymbolState.FAILED -> BeatKind.FAILED
            else -> null
        }

        val needsSettle = abs(fromFrame.headOffsetX) > 0.01f ||
            abs(fromFrame.headOffsetY) > 0.01f ||
            abs(fromFrame.headAngleDeg) > 0.05f ||
            abs(fromFrame.eyeOffsetX) > 0.01f ||
            abs(fromFrame.eyeOffsetY) > 0.01f ||
            abs(fromFrame.wrench.angleDeg) > 0.05f ||
            abs(fromFrame.question.angleDeg) > 0.05f
        settleMs = if (needsSettle) MOTION_SETTLE_MS else 0.0

        val fromPose = AgentPose.forState(fromState)
        val toPose = AgentPose.forState(toState)
        var endMs = settleMs
        if (fromPose.glyph != toPose.glyph) {
            endMs = max(endMs, settleMs + SWAP_OUT_MS + SWAP_IN_MS)
        }
        if (toPose.asks && !fromPose.asks) {
            endMs = max(endMs, settleMs + SWAP_OUT_MS + SWAP_IN_MS * 2.0)
        } else if (fromPose.asks && !toPose.asks) {
            endMs = max(endMs, settleMs + SWAP_OUT_MS + SWAP_IN_MS)
        }
        if (fromPose.eyes != toPose.eyes || beat != null) {
            val eyeDur = when (beat) {
                BeatKind.DONE -> 520.0
                BeatKind.FAILED -> 1080.0
                null -> 160.0
            }
            endMs = max(endMs, settleMs + eyeDur)
        }
        totalDurationMs = endMs
    }

    fun evaluate(elapsedMs: Double): AgentSymbolFrame {
        if (elapsedMs >= totalDurationMs) return AgentSymbolFrame.rest(toState)
        val fromPose = AgentPose.forState(fromState)
        val toPose = AgentPose.forState(toState)

        // Phase one: ease active motion smoothly back to neutral pose (260ms).
        if (settleMs > 0.0 && elapsedMs < settleMs) {
            val rem = (1.0 - AgentCurves.MOTION_SETTLE.eval(elapsedMs / settleMs)).toFloat()
            return fromFrame.copy(
                headOffsetX = fromFrame.headOffsetX * rem,
                headOffsetY = fromFrame.headOffsetY * rem,
                headAngleDeg = fromFrame.headAngleDeg * rem,
                eyeOffsetX = fromFrame.eyeOffsetX * rem,
                eyeOffsetY = fromFrame.eyeOffsetY * rem,
                wrench = fromFrame.wrench.copy(angleDeg = fromFrame.wrench.angleDeg * rem),
                question = fromFrame.question.copy(angleDeg = fromFrame.question.angleDeg * rem),
                dotLifts = fromFrame.dotLifts.map { it * rem },
            )
        }

        val dt = max(0.0, elapsedMs - settleMs)
        var frame = AgentSymbolFrame.rest(toState)

        // Phase two & three: slot glyph counter-twist departure (0..140ms) and arrival (140..360ms).
        if (fromPose.glyph != toPose.glyph) {
            frame = frame
                .withGlyph(fromPose.glyph, AgentGlyphTransform(opacity = 0f))
                .withGlyph(toPose.glyph, AgentGlyphTransform(opacity = 0f))
            frame = if (dt < SWAP_OUT_MS) {
                val u = AgentCurves.CLOSE.eval(dt / SWAP_OUT_MS).toFloat()
                frame.withGlyph(
                    fromPose.glyph,
                    AgentGlyphTransform(
                        opacity = 1f - u,
                        scale = 1f - 0.6f * u,
                        angleDeg = -30f * u,
                        drawFraction = 1f,
                    ),
                )
            } else {
                val raw = min(1.0, (dt - SWAP_OUT_MS) / SWAP_IN_MS)
                val isDrawn = toPose.glyph == AgentSlotGlyph.CHECK || toPose.glyph == AgentSlotGlyph.CROSS
                frame.withGlyph(
                    toPose.glyph,
                    AgentGlyphTransform(
                        opacity = min(1.0, raw * 1.4).toFloat(),
                        scale = (0.4 + 0.6 * AgentCurves.SWAP_IN.eval(raw)).toFloat(),
                        angleDeg = 0f,
                        drawFraction = if (isDrawn) AgentCurves.SWAP_DRAW.eval(raw).toFloat() else 1f,
                    ),
                )
            }
        }

        val fromTrim = if (fromPose.asks) AgentPose.ASK_OPENING else 1f
        val toTrim = if (toPose.asks) AgentPose.ASK_OPENING else 1f
        if (fromTrim != toTrim) {
            val raw = AgentSymbolKeyframes.clampUnit((dt - SWAP_OUT_MS) / SWAP_IN_MS)
            val eased = AgentCurves.MOTION_SETTLE.eval(raw).toFloat()
            frame = frame.copy(outlineTrim = fromTrim + (toTrim - fromTrim) * eased)
        }

        if (fromPose.asks && !toPose.asks) {
            val q = if (dt < SWAP_OUT_MS) {
                val u = AgentCurves.CLOSE.eval(dt / SWAP_OUT_MS).toFloat()
                AgentGlyphTransform(opacity = 1f - u, scale = 1f - 0.6f * u, angleDeg = -30f * u)
            } else {
                AgentGlyphTransform(opacity = 0f)
            }
            frame = frame.copy(question = q)
        } else if (!fromPose.asks && toPose.asks) {
            val qDelay = SWAP_OUT_MS + SWAP_IN_MS
            val q = if (dt < qDelay) {
                AgentGlyphTransform(opacity = 0f)
            } else {
                val raw = min(1.0, (dt - qDelay) / SWAP_IN_MS)
                AgentGlyphTransform(
                    opacity = min(1.0, raw * 1.4).toFloat(),
                    scale = (0.4 + 0.6 * AgentCurves.SWAP_IN.eval(raw)).toFloat(),
                    angleDeg = 0f,
                    drawFraction = AgentCurves.SWAP_DRAW.eval(raw).toFloat(),
                )
            }
            frame = frame.copy(question = q)
        }

        if (fromPose.eyes != toPose.eyes || beat != null) {
            frame = frame.copy(
                lids = AgentEyeTrack(),
                joy = AgentEyeTrack(),
                sad = AgentEyeTrack(),
                wince = AgentEyeTrack(),
            )
            val shut = AgentSymbolKeyframes.BLINK_CLOSE_MS
            val open = AgentSymbolKeyframes.BLINK_OPEN_MS
            val reopen = if (beat == BeatKind.FAILED) shut + open + 760.0 else 0.0

            frame = when {
                dt <= shut -> {
                    val u = AgentCurves.CLOSE.eval(dt / shut)
                    frame.withEye(fromPose.eyes, AgentEyeTrack(scaleY = (1.0 - 0.9 * u).toFloat(), opacity = 1f))
                }
                beat == BeatKind.FAILED && dt <= reopen + shut -> {
                    val winceScale = when {
                        dt <= shut + open -> 0.1 + 0.9 * AgentCurves.OPEN.eval((dt - shut) / open)
                        dt <= reopen -> 1.0
                        else -> 1.0 - 0.9 * AgentCurves.CLOSE.eval((dt - reopen) / shut)
                    }
                    frame.withEye(AgentEyeSet.WINCE, AgentEyeTrack(scaleY = winceScale.toFloat(), opacity = 1f))
                }
                else -> {
                    val raw = AgentSymbolKeyframes.clampUnit((dt - (reopen + shut)) / open)
                    val s = (0.1 + 0.9 * AgentCurves.OPEN.eval(raw)).toFloat()
                    frame.withEye(toPose.eyes, AgentEyeTrack(scaleY = s, opacity = 1f))
                }
            }

            if (beat == BeatKind.DONE) {
                val h = AgentSymbolMotionEngine.sampleHead(AgentSymbolKeyframes.doneBeatHead, dt)
                frame = frame.copy(headOffsetX = h.x.toFloat(), headOffsetY = h.y.toFloat(), headAngleDeg = h.r.toFloat())
            } else if (beat == BeatKind.FAILED) {
                val h = AgentSymbolMotionEngine.sampleHead(AgentSymbolKeyframes.failedBeatHead, dt)
                frame = frame.copy(headOffsetX = h.x.toFloat(), headOffsetY = h.y.toFloat(), headAngleDeg = h.r.toFloat())
            }
        }
        return frame
    }

    companion object {
        const val MOTION_SETTLE_MS: Double = 260.0
        const val SWAP_OUT_MS: Double = 140.0
        const val SWAP_IN_MS: Double = 220.0
    }
}

object AgentSymbolMotionEngine {
    fun evaluateLoop(
        state: AgentSymbolState,
        elapsedMs: Double,
        reducedMotion: Boolean = false,
    ): AgentSymbolFrame {
        if (reducedMotion || !state.hasLoop) {
            return AgentSymbolFrame.rest(state)
        }
        return when (state) {
            AgentSymbolState.REST, AgentSymbolState.CANCELLED -> AgentSymbolFrame.rest(state)
            AgentSymbolState.WORKING -> {
                val t = wrap(elapsedMs, AgentSymbolKeyframes.WORKING_CYCLE_MS)
                val base = AgentSymbolFrame.rest(AgentSymbolState.WORKING)
                val h = sampleHead(AgentSymbolKeyframes.workingHead, t)
                val e = sampleVec(AgentSymbolKeyframes.workingEyes, t)
                base.copy(
                    headOffsetX = h.x.toFloat(),
                    headOffsetY = h.y.toFloat(),
                    headAngleDeg = h.r.toFloat(),
                    eyeOffsetX = e.x.toFloat(),
                    eyeOffsetY = e.y.toFloat(),
                    lids = base.lids.copy(scaleY = sampleScalar(AgentSymbolKeyframes.workingLids, t).toFloat()),
                    wrench = base.wrench.copy(angleDeg = sampleScalar(AgentSymbolKeyframes.workingWrench, t).toFloat()),
                )
            }
            AgentSymbolState.WAITING -> {
                val t = wrap(elapsedMs, AgentSymbolKeyframes.WAITING_CYCLE_MS)
                val base = AgentSymbolFrame.rest(AgentSymbolState.WAITING)
                val h = sampleHead(AgentSymbolKeyframes.waitingHead, t)
                val e = sampleVec(AgentSymbolKeyframes.waitingEyes, t)
                base.copy(
                    headOffsetX = h.x.toFloat(),
                    headOffsetY = h.y.toFloat(),
                    headAngleDeg = h.r.toFloat(),
                    eyeOffsetX = e.x.toFloat(),
                    eyeOffsetY = e.y.toFloat(),
                    lids = base.lids.copy(scaleY = sampleScalar(AgentSymbolKeyframes.waitingLids, t).toFloat()),
                    question = base.question.copy(angleDeg = sampleScalar(AgentSymbolKeyframes.waitingQuestion, t).toFloat()),
                    dotLifts = listOf(
                        sampleScalar(AgentSymbolKeyframes.waitingDot0, t).toFloat(),
                        sampleScalar(AgentSymbolKeyframes.waitingDot1, t).toFloat(),
                        sampleScalar(AgentSymbolKeyframes.waitingDot2, t).toFloat(),
                    ),
                )
            }
            AgentSymbolState.DONE -> {
                val t = wrap(elapsedMs, AgentSymbolKeyframes.DONE_CYCLE_MS)
                val base = AgentSymbolFrame.rest(AgentSymbolState.DONE)
                val h = sampleHead(AgentSymbolKeyframes.doneHead, t)
                base.copy(
                    headOffsetX = h.x.toFloat(),
                    headOffsetY = h.y.toFloat(),
                    headAngleDeg = h.r.toFloat(),
                    joy = base.joy.copy(scaleY = sampleScalar(AgentSymbolKeyframes.doneJoy, t).toFloat()),
                )
            }
            AgentSymbolState.FAILED -> {
                val t = wrap(elapsedMs, AgentSymbolKeyframes.FAILED_CYCLE_MS)
                val base = AgentSymbolFrame.rest(AgentSymbolState.FAILED)
                val h = sampleHead(AgentSymbolKeyframes.failedHead, t)
                val e = sampleVec(AgentSymbolKeyframes.failedEyes, t)
                base.copy(
                    headOffsetX = h.x.toFloat(),
                    headOffsetY = h.y.toFloat(),
                    headAngleDeg = h.r.toFloat(),
                    eyeOffsetX = e.x.toFloat(),
                    eyeOffsetY = e.y.toFloat(),
                    sad = base.sad.copy(scaleY = sampleScalar(AgentSymbolKeyframes.failedSad, t).toFloat()),
                )
            }
        }
    }

    /** Normalized `[0f, 1f]` `3600ms` sinusoidal breathing pulse (`0f` at `0ms`, `1f` at `1800ms`). */
    fun evaluateBreathing(elapsedMs: Double, reducedMotion: Boolean = false): Float {
        if (reducedMotion) return 0f
        val phase = wrap(elapsedMs, AgentSymbolKeyframes.BREATHING_CYCLE_MS) / AgentSymbolKeyframes.BREATHING_CYCLE_MS
        return (0.5 * (1.0 - cos(2.0 * PI * phase))).toFloat()
    }

    private fun wrap(ms: Double, cycle: Double): Double {
        val r = ms % cycle
        return if (r < 0.0) r + cycle else r
    }

    internal fun sampleScalar(keys: List<AgentSymbolKeyframes.Key<Double>>, t: Double): Double {
        if (keys.isEmpty()) return 0.0
        val first = keys.first()
        val last = keys.last()
        if (t <= first.ms) return first.value
        if (t >= last.ms) return last.value
        var i = 0
        while (i < keys.size - 2 && t >= keys[i + 1].ms) i++
        val a = keys[i]
        val b = keys[i + 1]
        val u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return a.value + (b.value - a.value) * u
    }

    internal fun sampleVec(
        keys: List<AgentSymbolKeyframes.Key<AgentSymbolKeyframes.VecVal>>,
        t: Double,
    ): AgentSymbolKeyframes.VecVal {
        if (keys.isEmpty()) return AgentSymbolKeyframes.VecVal(0.0, 0.0)
        val first = keys.first()
        val last = keys.last()
        if (t <= first.ms) return first.value
        if (t >= last.ms) return last.value
        var i = 0
        while (i < keys.size - 2 && t >= keys[i + 1].ms) i++
        val a = keys[i]
        val b = keys[i + 1]
        val u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return AgentSymbolKeyframes.VecVal(
            x = a.value.x + (b.value.x - a.value.x) * u,
            y = a.value.y + (b.value.y - a.value.y) * u,
        )
    }

    internal fun sampleHead(
        keys: List<AgentSymbolKeyframes.Key<AgentSymbolKeyframes.HeadVal>>,
        t: Double,
    ): AgentSymbolKeyframes.HeadVal {
        if (keys.isEmpty()) return AgentSymbolKeyframes.restHead
        val first = keys.first()
        val last = keys.last()
        if (t <= first.ms) return first.value
        if (t >= last.ms) return last.value
        var i = 0
        while (i < keys.size - 2 && t >= keys[i + 1].ms) i++
        val a = keys[i]
        val b = keys[i + 1]
        val u = a.curve.eval((t - a.ms) / max(1e-6, b.ms - a.ms))
        return AgentSymbolKeyframes.HeadVal(
            x = a.value.x + (b.value.x - a.value.x) * u,
            y = a.value.y + (b.value.y - a.value.y) * u,
            r = a.value.r + (b.value.r - a.value.r) * u,
        )
    }
}
