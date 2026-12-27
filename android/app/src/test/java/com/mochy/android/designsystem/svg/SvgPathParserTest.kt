package com.mochy.android.designsystem.svg

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SvgPathParserTest {
    @Test
    fun parsesAbsoluteMoveImplicitLineHorizontalVerticalAndClose() {
        val segments = SvgPathParser.parseSegments("M 2 3 L 8 3 10 7 H 18 V 15 Z")
        assertEquals(
            listOf(
                SvgPathSegment.MoveTo(2f, 3f),
                SvgPathSegment.LineTo(8f, 3f),
                SvgPathSegment.LineTo(10f, 7f),
                SvgPathSegment.LineTo(18f, 7f),
                SvgPathSegment.LineTo(18f, 15f),
                SvgPathSegment.Close,
            ),
            segments,
        )
    }

    @Test
    fun parsesRelativeCommandsAndResetsCursorToSubpathOriginOnClose() {
        val segments = SvgPathParser.parseSegments("m 1 2 3 4 l 2 -1 h 5 v -2 z m 2 1 l 1 1")
        assertEquals(
            listOf(
                SvgPathSegment.MoveTo(1f, 2f),
                SvgPathSegment.LineTo(4f, 6f),
                SvgPathSegment.LineTo(6f, 5f),
                SvgPathSegment.LineTo(11f, 5f),
                SvgPathSegment.LineTo(11f, 3f),
                SvgPathSegment.Close,
                SvgPathSegment.MoveTo(3f, 3f),
                SvgPathSegment.LineTo(4f, 4f),
            ),
            segments,
        )
    }

    @Test
    fun parsesCubicSmoothCubicQuadraticAndSmoothQuadraticReflections() {
        val segments = SvgPathParser.parseSegments(
            "M 0 0 C 1 2 3 4 5 6 S 9 10 11 12 Q 13 14 15 16 T 19 20",
        )
        assertEquals(5, segments.size)
        assertEquals(SvgPathSegment.MoveTo(0f, 0f), segments[0])
        assertEquals(SvgPathSegment.CubicTo(1f, 2f, 3f, 4f, 5f, 6f), segments[1])
        // Reflected first control point around (5, 6) from previous (3, 4) -> (7, 8).
        assertEquals(SvgPathSegment.CubicTo(7f, 8f, 9f, 10f, 11f, 12f), segments[2])
        assertEquals(SvgPathSegment.QuadTo(13f, 14f, 15f, 16f), segments[3])
        // Reflected quad control point around (15, 16) from previous (13, 14) -> (17, 18).
        assertEquals(SvgPathSegment.QuadTo(17f, 18f, 19f, 20f), segments[4])
    }

    @Test
    fun convertsEllipticalArcsToCubicBeziersAndHandlesDegenerateRadii() {
        val upperArc = SvgPathParser.parseSegments("M 4 12 A 8 8 0 0 1 20 12")
        assertTrue(upperArc.size >= 3)
        val lastUpper = upperArc.last() as SvgPathSegment.CubicTo
        assertEquals(20f, lastUpper.x, 1e-3f)
        assertEquals(12f, lastUpper.y, 1e-3f)
        val upperBounds = SvgPathParser.computeBounds(upperArc)
        assertNotNull(upperBounds)
        assertTrue(upperBounds!!.minY < 12f)

        val lowerArc = SvgPathParser.parseSegments("M 4 12 A 8 8 0 0 0 20 12")
        val lowerBounds = SvgPathParser.computeBounds(lowerArc)
        assertNotNull(lowerBounds)
        assertTrue(lowerBounds!!.maxY > 12f)

        val zeroRadius = SvgPathParser.parseSegments("M 0 0 A 0 5 0 0 1 10 10")
        assertEquals(
            listOf(SvgPathSegment.MoveTo(0f, 0f), SvgPathSegment.LineTo(10f, 10f)),
            zeroRadius,
        )

        val scaledSmallRadius = SvgPathParser.parseSegments("M 0 0 A 1 1 35 1 1 10 0")
        val endScaled = scaledSmallRadius.last() as SvgPathSegment.CubicTo
        assertTrue(endScaled.x.isFinite() && endScaled.y.isFinite())
        assertEquals(10f, endScaled.x, 1e-3f)
        assertEquals(0f, endScaled.y, 1e-3f)
    }

    @Test
    fun tokenizesCompactDecimalsSignsScientificNotationAndPackedArcFlags() {
        val d = "M1.5.3-2-.4e1L1e-1+2.5E+1a.635.635 0 00.006-1.1z"
        val segments = SvgPathParser.parseSegments(d)
        assertTrue(segments.size >= 5)
        assertEquals(SvgPathSegment.MoveTo(1.5f, 0.3f), segments[0])
        assertEquals(SvgPathSegment.LineTo(-2f, -4f), segments[1])
        assertEquals(SvgPathSegment.LineTo(0.1f, 25f), segments[2])
        assertEquals(SvgPathSegment.Close, segments.last())

        val arcEnd = segments[segments.size - 2] as SvgPathSegment.CubicTo
        assertEquals(0.106f, arcEnd.x, 1e-3f)
        assertEquals(23.9f, arcEnd.y, 1e-3f)
    }

    @Test
    fun computesControlPolygonBoundsAndHandlesBlankPaths() {
        assertTrue(SvgPathParser.parseSegments("   \n\t ").isEmpty())
        assertNull(SvgPathParser.computeBounds(emptyList()))

        val bounds = SvgPathParser.computeBounds(SvgPathParser.parseSegments("M 3 4 L 19 4 L 19 21 Z"))
        assertNotNull(bounds)
        assertEquals(3f, bounds!!.minX, 1e-4f)
        assertEquals(4f, bounds.minY, 1e-4f)
        assertEquals(19f, bounds.maxX, 1e-4f)
        assertEquals(21f, bounds.maxY, 1e-4f)
        assertEquals(16f, bounds.width, 1e-4f)
        assertEquals(17f, bounds.height, 1e-4f)
    }
}
