package com.mochy.android.designsystem.symbols

import kotlin.math.max
import kotlin.math.min

/**
 * Per-frame vertical offsets, opacities, and bottom-line dash offset for [CompactSymbol],
 * ported 1:1 from `web/src/components/chat/compactSymbolMotion.ts`.
 */
data class CompactSymbolFrame(
    val topY: Float,
    val topOpacity: Float,
    val middleY: Float,
    val middleOpacity: Float,
    val bottomY: Float,
    val bottomOpacity: Float,
    val bottomDashOffset: Float,
    val arrowY: Float,
) {
    companion object {
        val Rest: CompactSymbolFrame = CompactSymbolFrame(
            topY = 0f,
            topOpacity = 1f,
            middleY = 0f,
            middleOpacity = 1f,
            bottomY = 0f,
            bottomOpacity = 1f,
            bottomDashOffset = 0.3f,
            arrowY = 0f,
        )

        fun lerp(a: CompactSymbolFrame, b: CompactSymbolFrame, t: Float): CompactSymbolFrame {
            val u = t.coerceIn(0f, 1f)
            return CompactSymbolFrame(
                topY = a.topY + (b.topY - a.topY) * u,
                topOpacity = a.topOpacity + (b.topOpacity - a.topOpacity) * u,
                middleY = a.middleY + (b.middleY - a.middleY) * u,
                middleOpacity = a.middleOpacity + (b.middleOpacity - a.middleOpacity) * u,
                bottomY = a.bottomY + (b.bottomY - a.bottomY) * u,
                bottomOpacity = a.bottomOpacity + (b.bottomOpacity - a.bottomOpacity) * u,
                bottomDashOffset = a.bottomDashOffset + (b.bottomDashOffset - a.bottomDashOffset) * u,
                arrowY = a.arrowY + (b.arrowY - a.arrowY) * u,
            )
        }
    }
}

/**
 * Fritsch-Carlson monotone cubic Hermite spline (`smoothPath` in `compactSymbolMotion.ts`).
 * Preserves monotonicity and continuous non-zero velocity across interior strained knots.
 */
class MonotoneCubicSpline(rawKnots: List<Pair<Double, Double>>) {
    data class Knot(val t: Double, val d: Double)

    val knots: List<Knot> = rawKnots.map { Knot(it.first, it.second) }
    val tangents: DoubleArray

    init {
        val n = knots.size
        val m = DoubleArray(n)
        if (n >= 3) {
            fun slope(i: Int): Double = (knots[i + 1].d - knots[i].d) / (knots[i + 1].t - knots[i].t)
            for (i in 1 until n - 1) {
                val a = slope(i - 1)
                val b = slope(i)
                if (a * b <= 0.0) {
                    m[i] = 0.0
                } else {
                    val h0 = knots[i].t - knots[i - 1].t
                    val h1 = knots[i + 1].t - knots[i].t
                    val w1 = 2.0 * h1 + h0
                    val w2 = h1 + 2.0 * h0
                    m[i] = (w1 + w2) / (w1 / a + w2 / b)
                }
            }
        }
        tangents = m
    }

    fun evaluate(t: Double): Double {
        if (knots.isEmpty()) return 0.0
        val first = knots.first()
        val last = knots.last()
        if (t <= first.t) return first.d
        if (t >= last.t) return last.d
        var i = 0
        while (i < knots.size - 2 && t >= knots[i + 1].t) i++
        val k0 = knots[i]
        val k1 = knots[i + 1]
        val h = k1.t - k0.t
        val x = (t - k0.t) / h
        val x2 = x * x
        val x3 = x2 * x
        return (2.0 * x3 - 3.0 * x2 + 1.0) * k0.d +
            (x3 - 2.0 * x2 + x) * h * tangents[i] +
            (-2.0 * x3 + 3.0 * x2) * k1.d +
            (x3 - x2) * h * tangents[i + 1]
    }
}

/**
 * `2600ms` context-compaction press-and-scroll motion evaluator ported from
 * `web/src/components/chat/compactSymbolMotion.ts`.
 */
object CompactSymbolMotion {
    const val CYCLE_MS: Double = 2600.0
    const val PITCH: Double = 3.0
    const val SHORT_OFFSET: Double = 0.3
    const val SWAP_MS: Double = 1440.0
    const val SETTLED_MS: Double = 1940.0
    const val SETTLE_DURATION_MS: Double = 236.0

    val arrowPress: MonotoneCubicSpline = MonotoneCubicSpline(
        listOf(280.0 to 0.0, 740.0 to 2.45, 900.0 to 3.0, 1300.0 to 6.9),
    )

    val bottomPress: MonotoneCubicSpline = MonotoneCubicSpline(
        listOf(340.0 to 0.0, 780.0 to 1.55, 940.0 to 1.95, 1320.0 to 6.0),
    )

    val middlePress: MonotoneCubicSpline = MonotoneCubicSpline(
        listOf(400.0 to 0.0, 800.0 to 0.72, 960.0 to 0.92, 1340.0 to 3.0),
    )

    /** Opacity ramp by distance to the line above: opaque above `2.1`, invisible at `1.2`. */
    fun visibleAt(gap: Double): Float = min(1.0, max(0.0, (gap - 1.2) / 0.9)).toFloat()

    fun sample(elapsedMs: Double, reducedMotion: Boolean = false): CompactSymbolFrame {
        if (reducedMotion) return CompactSymbolFrame.Rest
        var t = elapsedMs % CYCLE_MS
        if (t < 0.0) t += CYCLE_MS

        if (t < SWAP_MS) {
            val m = middlePress.evaluate(t)
            val b = bottomPress.evaluate(t)
            val a = arrowPress.evaluate(t)
            return CompactSymbolFrame(
                topY = 0f,
                topOpacity = 1f,
                middleY = normalizeZero((-m).toFloat()),
                middleOpacity = visibleAt(PITCH - m),
                bottomY = normalizeZero((-b).toFloat()),
                bottomOpacity = visibleAt(PITCH - (b - m)),
                bottomDashOffset = SHORT_OFFSET.toFloat(),
                arrowY = normalizeZero((-a).toFloat()),
            )
        }

        if (t < SETTLED_MS) {
            val u = (t - SWAP_MS) / (SETTLED_MS - SWAP_MS)
            val e = releaseEase(u)
            val arrowStart = -arrowPress.evaluate(SWAP_MS)
            val topStart = -2.0 * PITCH
            val yVal = normalizeZero((topStart * (1.0 - e)).toFloat())
            val alphaVal = e.coerceIn(0.0, 1.0).toFloat()
            return CompactSymbolFrame(
                topY = yVal,
                topOpacity = alphaVal,
                middleY = yVal,
                middleOpacity = alphaVal,
                bottomY = yVal,
                bottomOpacity = 1f,
                bottomDashOffset = (SHORT_OFFSET * e).coerceIn(0.0, 1.0).toFloat(),
                arrowY = normalizeZero((arrowStart * (1.0 - e)).toFloat()),
            )
        }

        return CompactSymbolFrame.Rest
    }

    private fun normalizeZero(value: Float): Float = if (value == 0f) 0f else value

    /** `cubic-bezier(0.2, 0.8, 0.3, 1.2)` (`RELEASE` in `compactSymbolMotion.ts`). */
    fun releaseEase(t: Double): Double = evalCubicBezier(0.2, 0.8, 0.3, 1.2, t)

    /** `cubic-bezier(0.29, 0.489, 0.032, 0.999)` (`MOTION.fade.easing`). */
    fun fadeEase(t: Double): Double = evalCubicBezier(0.29, 0.489, 0.032, 0.999, t)

    private fun evalCubicBezier(x1: Double, y1: Double, x2: Double, y2: Double, x: Double): Double {
        if (x <= 0.0) return 0.0
        if (x >= 1.0) return 1.0
        var lo = 0.0
        var hi = 1.0
        repeat(18) {
            val mid = (lo + hi) * 0.5
            val inv = 1.0 - mid
            val bx = 3.0 * inv * inv * mid * x1 + 3.0 * inv * mid * mid * x2 + mid * mid * mid
            if (bx < x) lo = mid else hi = mid
        }
        val u = (lo + hi) * 0.5
        val inv = 1.0 - u
        return 3.0 * inv * inv * u * y1 + 3.0 * inv * u * u * y2 + u * u * u
    }
}
