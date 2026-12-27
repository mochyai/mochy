package com.mochy.android.designsystem.svg

import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathFillType
import java.util.concurrent.ConcurrentHashMap
import kotlin.math.abs

/**
 * Thread-safe SVG 1.1 path data (`d`) parser supporting absolute and relative commands
 * (`M/m`, `L/l`, `H/h`, `V/v`, `C/c`, `S/s`, `Q/q`, `T/t`, `A/a`, `Z/z`), scientific notation,
 * compact sign/decimal separators (`1.5.3-2`), and packed arc flags (`a.635.635 0 00.006-1.1`).
 */
object SvgPathParser {
    private data class PathCacheKey(val d: String, val fillType: PathFillType)

    private val segmentCache = ConcurrentHashMap<String, List<SvgPathSegment>>()
    private val composePathCache = ConcurrentHashMap<PathCacheKey, Path>()

    fun parseSegments(d: String): List<SvgPathSegment> {
        if (d.isBlank()) return emptyList()
        segmentCache[d]?.let { return it }
        val parsed = decodeSegments(d)
        segmentCache[d] = parsed
        return parsed
    }

    fun computeBounds(segments: List<SvgPathSegment>): SvgBounds? {
        var minX = Float.POSITIVE_INFINITY
        var minY = Float.POSITIVE_INFINITY
        var maxX = Float.NEGATIVE_INFINITY
        var maxY = Float.NEGATIVE_INFINITY
        var hasPoint = false

        fun include(x: Float, y: Float) {
            if (!x.isFinite() || !y.isFinite()) return
            hasPoint = true
            if (x < minX) minX = x
            if (y < minY) minY = y
            if (x > maxX) maxX = x
            if (y > maxY) maxY = y
        }

        for (seg in segments) {
            when (seg) {
                is SvgPathSegment.MoveTo -> include(seg.x, seg.y)
                is SvgPathSegment.LineTo -> include(seg.x, seg.y)
                is SvgPathSegment.QuadTo -> {
                    include(seg.x1, seg.y1)
                    include(seg.x, seg.y)
                }
                is SvgPathSegment.CubicTo -> {
                    include(seg.x1, seg.y1)
                    include(seg.x2, seg.y2)
                    include(seg.x, seg.y)
                }
                SvgPathSegment.Close -> Unit
            }
        }
        return if (hasPoint) SvgBounds(minX, minY, maxX, maxY) else null
    }

    fun toComposePath(d: String, fillType: PathFillType = PathFillType.NonZero): Path {
        val key = PathCacheKey(d, fillType)
        composePathCache[key]?.let { return it }
        val built = segmentsToComposePath(parseSegments(d), fillType)
        composePathCache[key] = built
        return built
    }

    fun segmentsToComposePath(
        segments: List<SvgPathSegment>,
        fillType: PathFillType = PathFillType.NonZero,
    ): Path {
        val path = Path()
        path.fillType = fillType
        var curX = 0f
        var curY = 0f
        var startX = 0f
        var startY = 0f

        for (seg in segments) {
            when (seg) {
                is SvgPathSegment.MoveTo -> {
                    path.moveTo(seg.x, seg.y)
                    curX = seg.x
                    curY = seg.y
                    startX = seg.x
                    startY = seg.y
                }
                is SvgPathSegment.LineTo -> {
                    path.lineTo(seg.x, seg.y)
                    curX = seg.x
                    curY = seg.y
                }
                is SvgPathSegment.QuadTo -> {
                    val c1x = curX + (2f / 3f) * (seg.x1 - curX)
                    val c1y = curY + (2f / 3f) * (seg.y1 - curY)
                    val c2x = seg.x + (2f / 3f) * (seg.x1 - seg.x)
                    val c2y = seg.y + (2f / 3f) * (seg.y1 - seg.y)
                    path.cubicTo(c1x, c1y, c2x, c2y, seg.x, seg.y)
                    curX = seg.x
                    curY = seg.y
                }
                is SvgPathSegment.CubicTo -> {
                    path.cubicTo(seg.x1, seg.y1, seg.x2, seg.y2, seg.x, seg.y)
                    curX = seg.x
                    curY = seg.y
                }
                SvgPathSegment.Close -> {
                    path.close()
                    curX = startX
                    curY = startY
                }
            }
        }
        return path
    }

    private fun decodeSegments(d: String): List<SvgPathSegment> {
        val scanner = Scanner(d)
        val out = ArrayList<SvgPathSegment>(16)
        var curX = 0f
        var curY = 0f
        var startX = 0f
        var startY = 0f
        var lastCubicX = Float.NaN
        var lastCubicY = Float.NaN
        var lastQuadX = Float.NaN
        var lastQuadY = Float.NaN
        var cmd = '\u0000'

        while (scanner.skipSeparators()) {
            val nextCmd = scanner.peekCommand()
            if (nextCmd != '\u0000') {
                scanner.advance()
                cmd = nextCmd
            } else if (cmd == '\u0000') {
                break
            }

            val isRel = cmd in 'a'..'z'
            when (cmd.uppercaseChar()) {
                'M' -> {
                    val rx = scanner.readNumber() ?: return out
                    val ry = scanner.readNumber() ?: return out
                    curX = if (isRel) curX + rx else rx
                    curY = if (isRel) curY + ry else ry
                    startX = curX
                    startY = curY
                    out += SvgPathSegment.MoveTo(curX, curY)
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                    cmd = if (isRel) 'l' else 'L'
                }
                'L' -> {
                    val rx = scanner.readNumber() ?: return out
                    val ry = scanner.readNumber() ?: return out
                    curX = if (isRel) curX + rx else rx
                    curY = if (isRel) curY + ry else ry
                    out += SvgPathSegment.LineTo(curX, curY)
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                }
                'H' -> {
                    val rx = scanner.readNumber() ?: return out
                    curX = if (isRel) curX + rx else rx
                    out += SvgPathSegment.LineTo(curX, curY)
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                }
                'V' -> {
                    val ry = scanner.readNumber() ?: return out
                    curY = if (isRel) curY + ry else ry
                    out += SvgPathSegment.LineTo(curX, curY)
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                }
                'C' -> {
                    val x1 = scanner.readNumber() ?: return out
                    val y1 = scanner.readNumber() ?: return out
                    val x2 = scanner.readNumber() ?: return out
                    val y2 = scanner.readNumber() ?: return out
                    val x = scanner.readNumber() ?: return out
                    val y = scanner.readNumber() ?: return out
                    val c1x = if (isRel) curX + x1 else x1
                    val c1y = if (isRel) curY + y1 else y1
                    val c2x = if (isRel) curX + x2 else x2
                    val c2y = if (isRel) curY + y2 else y2
                    val ex = if (isRel) curX + x else x
                    val ey = if (isRel) curY + y else y
                    out += SvgPathSegment.CubicTo(c1x, c1y, c2x, c2y, ex, ey)
                    lastCubicX = c2x
                    lastCubicY = c2y
                    lastQuadX = Float.NaN
                    curX = ex
                    curY = ey
                }
                'S' -> {
                    val x2 = scanner.readNumber() ?: return out
                    val y2 = scanner.readNumber() ?: return out
                    val x = scanner.readNumber() ?: return out
                    val y = scanner.readNumber() ?: return out
                    val c1x = if (lastCubicX.isNaN()) curX else 2f * curX - lastCubicX
                    val c1y = if (lastCubicX.isNaN()) curY else 2f * curY - lastCubicY
                    val c2x = if (isRel) curX + x2 else x2
                    val c2y = if (isRel) curY + y2 else y2
                    val ex = if (isRel) curX + x else x
                    val ey = if (isRel) curY + y else y
                    out += SvgPathSegment.CubicTo(c1x, c1y, c2x, c2y, ex, ey)
                    lastCubicX = c2x
                    lastCubicY = c2y
                    lastQuadX = Float.NaN
                    curX = ex
                    curY = ey
                }
                'Q' -> {
                    val x1 = scanner.readNumber() ?: return out
                    val y1 = scanner.readNumber() ?: return out
                    val x = scanner.readNumber() ?: return out
                    val y = scanner.readNumber() ?: return out
                    val cx = if (isRel) curX + x1 else x1
                    val cy = if (isRel) curY + y1 else y1
                    val ex = if (isRel) curX + x else x
                    val ey = if (isRel) curY + y else y
                    out += SvgPathSegment.QuadTo(cx, cy, ex, ey)
                    lastQuadX = cx
                    lastQuadY = cy
                    lastCubicX = Float.NaN
                    curX = ex
                    curY = ey
                }
                'T' -> {
                    val x = scanner.readNumber() ?: return out
                    val y = scanner.readNumber() ?: return out
                    val cx = if (lastQuadX.isNaN()) curX else 2f * curX - lastQuadX
                    val cy = if (lastQuadX.isNaN()) curY else 2f * curY - lastQuadY
                    val ex = if (isRel) curX + x else x
                    val ey = if (isRel) curY + y else y
                    out += SvgPathSegment.QuadTo(cx, cy, ex, ey)
                    lastQuadX = cx
                    lastQuadY = cy
                    lastCubicX = Float.NaN
                    curX = ex
                    curY = ey
                }
                'A' -> {
                    val rx = scanner.readNumber() ?: return out
                    val ry = scanner.readNumber() ?: return out
                    val rot = scanner.readNumber() ?: return out
                    val largeArc = scanner.readFlag() ?: return out
                    val sweep = scanner.readFlag() ?: return out
                    val x = scanner.readNumber() ?: return out
                    val y = scanner.readNumber() ?: return out
                    val ex = if (isRel) curX + x else x
                    val ey = if (isRel) curY + y else y
                    SvgArcConverter.appendArcAsCubics(
                        out, curX, curY, ex, ey, abs(rx), abs(ry), rot, largeArc, sweep,
                    )
                    curX = ex
                    curY = ey
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                }
                'Z' -> {
                    out += SvgPathSegment.Close
                    curX = startX
                    curY = startY
                    lastCubicX = Float.NaN
                    lastQuadX = Float.NaN
                    cmd = '\u0000'
                }
                else -> return out
            }
        }
        return out
    }

    private class Scanner(private val src: String) {
        private var idx: Int = 0

        fun skipSeparators(): Boolean {
            while (idx < src.length) {
                val c = src[idx]
                if (c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',') idx++ else break
            }
            return idx < src.length
        }

        fun peekCommand(): Char {
            if (idx >= src.length) return '\u0000'
            val c = src[idx]
            return if (c in 'A'..'Z' || c in 'a'..'z') c else '\u0000'
        }

        fun advance() {
            idx++
        }

        fun readFlag(): Boolean? {
            if (!skipSeparators()) return null
            val c = src[idx]
            if (c != '0' && c != '1') return null
            idx++
            return c == '1'
        }

        fun readNumber(): Float? {
            if (!skipSeparators()) return null
            val start = idx
            if (idx < src.length && (src[idx] == '+' || src[idx] == '-')) idx++
            var hasDigits = false
            while (idx < src.length && src[idx] in '0'..'9') {
                hasDigits = true
                idx++
            }
            if (idx < src.length && src[idx] == '.') {
                idx++
                while (idx < src.length && src[idx] in '0'..'9') {
                    hasDigits = true
                    idx++
                }
            }
            if (!hasDigits) {
                idx = start
                return null
            }
            if (idx < src.length && (src[idx] == 'e' || src[idx] == 'E')) {
                val expStart = idx
                idx++
                if (idx < src.length && (src[idx] == '+' || src[idx] == '-')) idx++
                var expDigits = false
                while (idx < src.length && src[idx] in '0'..'9') {
                    expDigits = true
                    idx++
                }
                if (!expDigits) idx = expStart
            }
            return src.substring(start, idx).toFloatOrNull()
        }
    }
}
