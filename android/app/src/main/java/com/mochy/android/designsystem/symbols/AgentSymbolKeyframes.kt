package com.mochy.android.designsystem.symbols

import kotlin.math.max
import kotlin.math.min

/**
 * Cubic-bezier timing curves and keyframe tables for [AgentSymbolMotionEngine],
 * ported 1:1 from `web/src/components/chat/agentSymbolMotion.ts`.
 */
enum class AgentCurves {
    LINEAR,
    SNAP,
    SWING,
    SETTLE,
    WHIP,
    EASE,
    STRAIN,
    BREAKAWAY,
    SLIP,
    SEAT,
    SACCADE,
    HEAD,
    CLOSE,
    OPEN,
    MOTION_SETTLE,
    SWAP_IN,
    SWAP_DRAW;

    fun eval(x: Double): Double {
        if (x <= 0.0) return 0.0
        if (x >= 1.0) return 1.0
        return when (this) {
            LINEAR -> x
            SNAP -> bezier(0.2, 0.9, 0.3, 1.0, x)
            SWING -> bezier(0.45, 0.0, 0.3, 1.0, x)
            SETTLE -> bezier(0.3, 0.0, 0.25, 1.0, x)
            WHIP -> bezier(0.2, 0.85, 0.35, 1.0, x)
            EASE -> bezier(0.4, 0.0, 0.4, 1.0, x)
            STRAIN -> bezier(0.55, 0.0, 0.85, 0.45, x)
            BREAKAWAY -> bezier(0.25, 0.55, 0.4, 1.0, x)
            SLIP -> bezier(0.35, 0.45, 0.5, 0.9, x)
            SEAT -> bezier(0.3, 0.11, 0.3, 1.0, x)
            SACCADE -> bezier(0.3, 0.0, 0.15, 1.0, x)
            HEAD -> bezier(0.4, 0.0, 0.2, 1.0, x)
            CLOSE -> bezier(0.4, 0.0, 1.0, 1.0, x)
            OPEN -> bezier(0.0, 0.0, 0.2, 1.0, x)
            MOTION_SETTLE, SWAP_DRAW -> bezier(0.2, 0.8, 0.2, 1.0, x)
            SWAP_IN -> bezier(0.3, 1.35, 0.5, 1.0, x)
        }
    }

    private fun bezier(x1: Double, y1: Double, x2: Double, y2: Double, x: Double): Double {
        var lo = 0.0
        var hi = 1.0
        repeat(16) {
            val m = (lo + hi) * 0.5
            val inv = 1.0 - m
            val bx = 3.0 * inv * inv * m * x1 + 3.0 * inv * m * m * x2 + m * m * m
            if (bx < x) lo = m else hi = m
        }
        val u = (lo + hi) * 0.5
        val inv = 1.0 - u
        return 3.0 * inv * inv * u * y1 + 3.0 * inv * u * u * y2 + u * u * u
    }
}

object AgentSymbolKeyframes {
    data class HeadVal(val x: Double, val y: Double, val r: Double)
    data class VecVal(val x: Double, val y: Double)
    data class Key<V>(val ms: Double, val value: V, val curve: AgentCurves)

    const val WORKING_CYCLE_MS: Double = 11200.0
    const val BREATHING_CYCLE_MS: Double = 3600.0
    const val WAITING_CYCLE_MS: Double = 4800.0
    const val DONE_CYCLE_MS: Double = 7600.0
    const val FAILED_CYCLE_MS: Double = 7200.0

    const val BLINK_SHUT_SCALE: Double = 0.1
    const val BLINK_CLOSE_MS: Double = 70.0
    const val BLINK_HOLD_MS: Double = 30.0
    const val BLINK_OPEN_MS: Double = 90.0

    internal val restHead = HeadVal(0.0, 0.0, 0.0)
    private val cockedHead = HeadVal(0.1, -0.15, 3.0)

    private fun fastPair(t0: Double): List<Key<Double>> = listOf(
        Key(t0, 0.0, AgentCurves.SNAP),
        Key(t0 + 150.0, 22.0, AgentCurves.LINEAR),
        Key(t0 + 190.0, 22.0, AgentCurves.SWING),
        Key(t0 + 370.0, -7.0, AgentCurves.SWING),
        Key(t0 + 540.0, 22.0, AgentCurves.LINEAR),
        Key(t0 + 580.0, 22.0, AgentCurves.SWING),
        Key(t0 + 760.0, -7.0, AgentCurves.SETTLE),
        Key(t0 + 960.0, 0.0, AgentCurves.LINEAR),
    )

    private fun slowStroke(t0: Double): List<Key<Double>> = listOf(
        Key(t0, 0.0, AgentCurves.WHIP),
        Key(t0 + 170.0, -21.5, AgentCurves.EASE),
        Key(t0 + 280.0, -20.0, AgentCurves.LINEAR),
        Key(t0 + 300.0, -20.0, AgentCurves.STRAIN),
        Key(t0 + 440.0, -18.6, AgentCurves.BREAKAWAY),
        Key(t0 + 640.0, -10.2, AgentCurves.LINEAR),
        Key(t0 + 720.0, -9.5, AgentCurves.SLIP),
        Key(t0 + 920.0, -2.6, AgentCurves.SEAT),
        Key(t0 + 1060.0, 0.0, AgentCurves.LINEAR),
    )

    val workingWrench: List<Key<Double>> = buildList {
        addAll(fastPair(0.0))
        addAll(slowStroke(2300.0))
        addAll(slowStroke(3420.0))
        addAll(fastPair(5400.0))
        addAll(slowStroke(8100.0))
        addAll(slowStroke(9220.0))
        add(Key(WORKING_CYCLE_MS, 0.0, AgentCurves.LINEAR))
    }

    private enum class Gaze(val dx: Double, val dy: Double, val tilt: Double) {
        CENTER(0.0, 0.0, 0.0),
        UP_LEFT(-1.3, -1.15, -2.0),
        UP_RIGHT(1.3, -1.15, 2.0),
    }

    private val workingGazePair: Pair<List<Key<VecVal>>, List<Key<HeadVal>>> = run {
        val gazes = listOf(
            1260.0 to Gaze.UP_LEFT,
            1860.0 to Gaze.CENTER,
            6460.0 to Gaze.UP_RIGHT,
            7060.0 to Gaze.UP_LEFT,
            7680.0 to Gaze.CENTER,
        )
        val eyes = mutableListOf(Key(0.0, VecVal(0.0, 0.0), AgentCurves.LINEAR))
        val head = mutableListOf(Key(0.0, restHead, AgentCurves.LINEAR))
        var h = restHead
        var rel = VecVal(0.0, 0.0)
        var prev = Gaze.CENTER
        for ((t, to) in gazes) {
            val sac = if (to == Gaze.CENTER) 150.0 else 130.0
            val turn = when {
                to == Gaze.CENTER -> 240.0
                prev == Gaze.CENTER -> 300.0
                else -> 340.0
            }
            val next = HeadVal(to.dx * 0.4, to.dy * 0.4, to.tilt)
            val landed = VecVal(to.dx - h.x, to.dy - h.y)
            val held = VecVal(to.dx - next.x, to.dy - next.y)
            eyes += Key(t, rel, AgentCurves.SACCADE)
            eyes += Key(t + sac, landed, AgentCurves.HEAD)
            eyes += Key(t + sac + turn, held, AgentCurves.LINEAR)
            head += Key(t + sac, h, AgentCurves.HEAD)
            head += Key(t + sac + turn, next, AgentCurves.LINEAR)
            h = next
            rel = held
            prev = to
        }
        eyes += Key(WORKING_CYCLE_MS, rel, AgentCurves.LINEAR)
        head += Key(WORKING_CYCLE_MS, h, AgentCurves.LINEAR)
        eyes to head
    }

    val workingEyes: List<Key<VecVal>> = workingGazePair.first
    val workingHead: List<Key<HeadVal>> = workingGazePair.second

    private fun blinkAt(b: Double): List<Key<Double>> = listOf(
        Key(b, 1.0, AgentCurves.CLOSE),
        Key(b + BLINK_CLOSE_MS, BLINK_SHUT_SCALE, AgentCurves.LINEAR),
        Key(b + BLINK_CLOSE_MS + BLINK_HOLD_MS, BLINK_SHUT_SCALE, AgentCurves.OPEN),
        Key(b + BLINK_CLOSE_MS + BLINK_HOLD_MS + BLINK_OPEN_MS, 1.0, AgentCurves.LINEAR),
    )

    val workingLids: List<Key<Double>> = run {
        fun squint(from: Double): List<Key<Double>> = listOf(
            Key(from + 300.0, 1.0, AgentCurves.EASE),
            Key(from + 460.0, 0.8, AgentCurves.LINEAR),
            Key(from + 2180.0, 0.8, AgentCurves.EASE),
            Key(from + 2340.0, 1.0, AgentCurves.LINEAR),
        )
        val events = mutableListOf<Pair<Double, List<Key<Double>>>>()
        for (b in listOf(1030.0, 4700.0, 7040.0, 10500.0, 10760.0)) {
            events += b to blinkAt(b)
        }
        for (f in listOf(2300.0, 8100.0)) {
            events += (f + 300.0) to squint(f)
        }
        events.sortBy { it.first }
        buildList {
            add(Key(0.0, 1.0, AgentCurves.LINEAR))
            events.forEach { addAll(it.second) }
            add(Key(WORKING_CYCLE_MS, 1.0, AgentCurves.LINEAR))
        }
    }

    val waitingEyes: List<Key<VecVal>> = listOf(
        Key(0.0, VecVal(0.0, 0.0), AgentCurves.LINEAR),
        Key(1200.0, VecVal(0.0, 0.0), AgentCurves.SACCADE),
        Key(1330.0, VecVal(0.55, -0.6), AgentCurves.LINEAR),
        Key(2300.0, VecVal(0.55, -0.6), AgentCurves.SACCADE),
        Key(2450.0, VecVal(0.0, 0.0), AgentCurves.LINEAR),
        Key(WAITING_CYCLE_MS, VecVal(0.0, 0.0), AgentCurves.LINEAR),
    )

    val waitingHead: List<Key<HeadVal>> = listOf(
        Key(0.0, restHead, AgentCurves.LINEAR),
        Key(1330.0, restHead, AgentCurves.HEAD),
        Key(1630.0, cockedHead, AgentCurves.LINEAR),
        Key(2500.0, cockedHead, AgentCurves.HEAD),
        Key(2840.0, restHead, AgentCurves.LINEAR),
        Key(WAITING_CYCLE_MS, restHead, AgentCurves.LINEAR),
    )

    val waitingQuestion: List<Key<Double>> = listOf(
        Key(0.0, 0.0, AgentCurves.LINEAR),
        Key(1450.0, 0.0, AgentCurves.SNAP),
        Key(1570.0, 10.0, AgentCurves.SWING),
        Key(1750.0, -3.0, AgentCurves.SWING),
        Key(1910.0, 2.0, AgentCurves.SETTLE),
        Key(2070.0, 0.0, AgentCurves.LINEAR),
        Key(2580.0, 0.0, AgentCurves.SNAP),
        Key(2690.0, 6.0, AgentCurves.SWING),
        Key(2850.0, -2.0, AgentCurves.SWING),
        Key(2990.0, 1.0, AgentCurves.SETTLE),
        Key(3130.0, 0.0, AgentCurves.LINEAR),
        Key(WAITING_CYCLE_MS, 0.0, AgentCurves.LINEAR),
    )

    val waitingLids: List<Key<Double>> = buildList {
        add(Key(0.0, 1.0, AgentCurves.LINEAR))
        addAll(blinkAt(3100.0))
        addAll(blinkAt(4300.0))
        add(Key(WAITING_CYCLE_MS, 1.0, AgentCurves.LINEAR))
    }

    private fun dotHop(t0: Double): List<Key<Double>> = listOf(
        Key(0.0, 0.0, AgentCurves.LINEAR),
        Key(t0, 0.0, AgentCurves.WHIP),
        Key(t0 + 110.0, -0.7, AgentCurves.SETTLE),
        Key(t0 + 260.0, 0.0, AgentCurves.LINEAR),
        Key(WAITING_CYCLE_MS, 0.0, AgentCurves.LINEAR),
    )

    val waitingDot0: List<Key<Double>> = dotHop(500.0)
    val waitingDot1: List<Key<Double>> = dotHop(590.0)
    val waitingDot2: List<Key<Double>> = dotHop(680.0)

    val doneHead: List<Key<HeadVal>> = listOf(
        Key(0.0, restHead, AgentCurves.LINEAR),
        Key(2000.0, restHead, AgentCurves.SWING),
        Key(2300.0, HeadVal(0.0, -0.25, -2.5), AgentCurves.SWING),
        Key(2650.0, HeadVal(0.0, -0.1, 2.0), AgentCurves.SETTLE),
        Key(3000.0, restHead, AgentCurves.LINEAR),
        Key(5000.0, restHead, AgentCurves.EASE),
        Key(5080.0, HeadVal(0.0, 0.12, 0.0), AgentCurves.WHIP),
        Key(5220.0, HeadVal(0.0, -0.38, 0.0), AgentCurves.SWING),
        Key(5340.0, HeadVal(0.0, 0.08, 0.0), AgentCurves.WHIP),
        Key(5460.0, HeadVal(0.0, -0.28, 0.0), AgentCurves.SWING),
        Key(5580.0, HeadVal(0.0, 0.06, 0.0), AgentCurves.SETTLE),
        Key(5720.0, restHead, AgentCurves.LINEAR),
        Key(DONE_CYCLE_MS, restHead, AgentCurves.LINEAR),
    )

    val doneJoy: List<Key<Double>> = run {
        fun land(t: Double): List<Key<Double>> = listOf(
            Key(t - 40.0, 1.0, AgentCurves.CLOSE),
            Key(t, 0.85, AgentCurves.OPEN),
            Key(t + 90.0, 1.0, AgentCurves.LINEAR),
        )
        buildList {
            add(Key(0.0, 1.0, AgentCurves.LINEAR))
            add(Key(2000.0, 1.0, AgentCurves.EASE))
            add(Key(2250.0, 0.82, AgentCurves.EASE))
            add(Key(2800.0, 0.82, AgentCurves.EASE))
            add(Key(3050.0, 1.0, AgentCurves.LINEAR))
            addAll(land(5080.0))
            addAll(land(5340.0))
            addAll(land(5580.0))
            add(Key(DONE_CYCLE_MS, 1.0, AgentCurves.LINEAR))
        }
    }

    val failedHead: List<Key<HeadVal>> = listOf(
        Key(0.0, restHead, AgentCurves.LINEAR),
        Key(2400.0, restHead, AgentCurves.EASE),
        Key(3100.0, HeadVal(0.0, 0.35, 1.5), AgentCurves.LINEAR),
        Key(4000.0, HeadVal(0.0, 0.35, 1.5), AgentCurves.EASE),
        Key(4700.0, restHead, AgentCurves.LINEAR),
        Key(FAILED_CYCLE_MS, restHead, AgentCurves.LINEAR),
    )

    val failedEyes: List<Key<VecVal>> = listOf(
        Key(0.0, VecVal(0.0, 0.0), AgentCurves.LINEAR),
        Key(2500.0, VecVal(0.0, 0.0), AgentCurves.EASE),
        Key(3100.0, VecVal(-0.4, 0.25), AgentCurves.LINEAR),
        Key(4000.0, VecVal(-0.4, 0.25), AgentCurves.EASE),
        Key(4600.0, VecVal(0.0, 0.0), AgentCurves.LINEAR),
        Key(FAILED_CYCLE_MS, VecVal(0.0, 0.0), AgentCurves.LINEAR),
    )

    val failedSad: List<Key<Double>> = listOf(
        Key(0.0, 1.0, AgentCurves.LINEAR),
        Key(5400.0, 1.0, AgentCurves.CLOSE),
        Key(5520.0, BLINK_SHUT_SCALE, AgentCurves.LINEAR),
        Key(5600.0, BLINK_SHUT_SCALE, AgentCurves.OPEN),
        Key(5800.0, 1.0, AgentCurves.LINEAR),
        Key(FAILED_CYCLE_MS, 1.0, AgentCurves.LINEAR),
    )

    val doneBeatHead: List<Key<HeadVal>> = listOf(
        Key(0.0, restHead, AgentCurves.LINEAR),
        Key(60.0, restHead, AgentCurves.WHIP),
        Key(200.0, HeadVal(0.0, -0.7, 0.0), AgentCurves.SWING),
        Key(380.0, HeadVal(0.0, 0.12, 0.0), AgentCurves.SETTLE),
        Key(520.0, restHead, AgentCurves.LINEAR),
    )

    val failedBeatHead: List<Key<HeadVal>> = listOf(
        Key(0.0, restHead, AgentCurves.LINEAR),
        Key(60.0, restHead, AgentCurves.SNAP),
        Key(140.0, HeadVal(0.0, 0.0, -4.0), AgentCurves.SWING),
        Key(240.0, HeadVal(0.0, 0.0, 3.5), AgentCurves.SWING),
        Key(340.0, HeadVal(0.0, 0.0, -2.0), AgentCurves.SWING),
        Key(440.0, HeadVal(0.0, 0.0, 0.8), AgentCurves.SETTLE),
        Key(560.0, restHead, AgentCurves.LINEAR),
    )

    internal fun clampUnit(v: Double): Double = min(1.0, max(0.0, v))
}
