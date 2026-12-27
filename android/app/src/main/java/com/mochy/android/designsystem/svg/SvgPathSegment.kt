package com.mochy.android.designsystem.svg

import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.acos
import kotlin.math.ceil
import kotlin.math.cos
import kotlin.math.max
import kotlin.math.min
import kotlin.math.sin
import kotlin.math.sqrt
import kotlin.math.tan

/**
 * Pure JVM-testable vector path command emitted by [SvgPathParser].
 * Elliptical arcs (`A`/`a`) and horizontal/vertical lines (`H`/`h`/`V`/`v`) normalize
 * into [CubicTo] and [LineTo] segments with absolute 2D coordinates.
 */
sealed interface SvgPathSegment {
    data class MoveTo(val x: Float, val y: Float) : SvgPathSegment
    data class LineTo(val x: Float, val y: Float) : SvgPathSegment
    data class QuadTo(val x1: Float, val y1: Float, val x: Float, val y: Float) : SvgPathSegment
    data class CubicTo(
        val x1: Float,
        val y1: Float,
        val x2: Float,
        val y2: Float,
        val x: Float,
        val y: Float,
    ) : SvgPathSegment
    data object Close : SvgPathSegment
}

/** Axis-aligned control-polygon bounding box of a parsed SVG path. */
data class SvgBounds(
    val minX: Float,
    val minY: Float,
    val maxX: Float,
    val maxY: Float,
) {
    val width: Float get() = maxX - minX
    val height: Float get() = maxY - minY
}

/**
 * W3C SVG 1.1 Appendix F.6.5/F.6.6 endpoint-to-center elliptical arc converter,
 * decomposing each SVG arc into cubic Bezier segments of at most 90 degrees each.
 */
internal object SvgArcConverter {
    fun appendArcAsCubics(
        out: MutableList<SvgPathSegment>,
        x1: Float,
        y1: Float,
        x2: Float,
        y2: Float,
        rawRx: Float,
        rawRy: Float,
        xAxisRotationDeg: Float,
        largeArc: Boolean,
        sweep: Boolean,
    ) {
        if (x1 == x2 && y1 == y2) return
        if (rawRx < 1e-6f || rawRy < 1e-6f) {
            out += SvgPathSegment.LineTo(x2, y2)
            return
        }
        val phi = xAxisRotationDeg.toDouble() * PI / 180.0
        val cosPhi = cos(phi)
        val sinPhi = sin(phi)
        val dx2 = (x1 - x2).toDouble() * 0.5
        val dy2 = (y1 - y2).toDouble() * 0.5
        val x1p = cosPhi * dx2 + sinPhi * dy2
        val y1p = -sinPhi * dx2 + cosPhi * dy2

        var rx = rawRx.toDouble()
        var ry = rawRy.toDouble()
        val lambda = (x1p * x1p) / (rx * rx) + (y1p * y1p) / (ry * ry)
        if (lambda > 1.0) {
            val scale = sqrt(lambda)
            rx *= scale
            ry *= scale
        }

        val rx2 = rx * rx
        val ry2 = ry * ry
        val x1p2 = x1p * x1p
        val y1p2 = y1p * y1p
        val num = max(0.0, rx2 * ry2 - rx2 * y1p2 - ry2 * x1p2)
        val den = rx2 * y1p2 + ry2 * x1p2
        val signCoef = if (largeArc == sweep) -1.0 else 1.0
        val coef = signCoef * if (den > 1e-12) sqrt(num / den) else 0.0
        val cxp = coef * (rx * y1p / ry)
        val cyp = coef * -(ry * x1p / rx)

        val cx = cosPhi * cxp - sinPhi * cyp + (x1 + x2).toDouble() * 0.5
        val cy = sinPhi * cxp + cosPhi * cyp + (y1 + y2).toDouble() * 0.5

        val ux = (x1p - cxp) / rx
        val uy = (y1p - cyp) / ry
        val vx = (-x1p - cxp) / rx
        val vy = (-y1p - cyp) / ry
        val theta1 = vectorAngle(1.0, 0.0, ux, uy)
        var dTheta = vectorAngle(ux, uy, vx, vy)
        if (!sweep && dTheta > 0.0) dTheta -= 2.0 * PI
        if (sweep && dTheta < 0.0) dTheta += 2.0 * PI

        val segments = max(1, ceil(abs(dTheta) / (PI * 0.5)).toInt())
        val delta = dTheta / segments.toDouble()
        val alpha = (4.0 / 3.0) * tan(delta * 0.25)

        var t = theta1
        repeat(segments) {
            val t2 = t + delta
            val cos1 = cos(t)
            val sin1 = sin(t)
            val cos2 = cos(t2)
            val sin2 = sin(t2)
            val e1x = cos1 - alpha * sin1
            val e1y = sin1 + alpha * cos1
            val e2x = cos2 + alpha * sin2
            val e2y = sin2 - alpha * cos2
            out += SvgPathSegment.CubicTo(
                x1 = (cx + cosPhi * e1x * rx - sinPhi * e1y * ry).toFloat(),
                y1 = (cy + sinPhi * e1x * rx + cosPhi * e1y * ry).toFloat(),
                x2 = (cx + cosPhi * e2x * rx - sinPhi * e2y * ry).toFloat(),
                y2 = (cy + sinPhi * e2x * rx + cosPhi * e2y * ry).toFloat(),
                x = (cx + cosPhi * cos2 * rx - sinPhi * sin2 * ry).toFloat(),
                y = (cy + sinPhi * cos2 * rx + cosPhi * sin2 * ry).toFloat(),
            )
            t = t2
        }
    }

    private fun vectorAngle(ux: Double, uy: Double, vx: Double, vy: Double): Double {
        val dot = ux * vx + uy * vy
        val mag = sqrt((ux * ux + uy * uy) * (vx * vx + vy * vy))
        val cosVal = min(1.0, max(-1.0, if (mag > 1e-12) dot / mag else 1.0))
        val sign = if (ux * vy - uy * vx < 0.0) -1.0 else 1.0
        return sign * acos(cosVal)
    }
}
