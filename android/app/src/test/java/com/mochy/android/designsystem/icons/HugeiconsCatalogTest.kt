package com.mochy.android.designsystem.icons

import com.mochy.android.designsystem.svg.SvgPathParser
import com.mochy.android.designsystem.svg.SvgPathSegment
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class HugeiconsCatalogTest {
    @Test
    fun catalogContainsAll114ExpectedIcons() {
        assertEquals(114, MochyIconName.entries.size)
    }

    @Test
    fun everyOutlineIconHasValidNonEmptyVectorPrimitivesWithin24ViewBox() {
        for (icon in MochyIconName.entries) {
            val primitives = HugeiconsCatalog.primitives(icon, filled = false)
            assertTrue("Expected non-empty primitives for $icon", primitives.isNotEmpty())

            var minX = Float.POSITIVE_INFINITY
            var minY = Float.POSITIVE_INFINITY
            var maxX = Float.NEGATIVE_INFINITY
            var maxY = Float.NEGATIVE_INFINITY

            for (primitive in primitives) {
                assertTrue(
                    "Primitive in $icon must either fill or stroke",
                    primitive.fill || primitive.stroke,
                )
                when (val g = primitive.geometry) {
                    is HugeiconGeometry.SvgPath -> {
                        val segments = SvgPathParser.parseSegments(g.d)
                        assertTrue("Empty SVG path in $icon: '${g.d}'", segments.isNotEmpty())
                        assertAllSegmentsFinite(icon.name, segments)
                    }
                    is HugeiconGeometry.Circle -> assertTrue("Invalid circle radius in $icon", g.r > 0f)
                    is HugeiconGeometry.Ellipse -> assertTrue(
                        "Invalid ellipse radii in $icon",
                        g.rx > 0f && g.ry > 0f,
                    )
                }

                val b = primitive.computeBounds()
                assertNotNull("Expected finite bounds for $icon", b)
                minX = minOf(minX, b!!.minX)
                minY = minOf(minY, b.minY)
                maxX = maxOf(maxX, b.maxX)
                maxY = maxOf(maxY, b.maxY)
            }

            assertTrue("Bounds minX=$minX out of 24x24 tolerance for $icon", minX >= -3.5f)
            assertTrue("Bounds minY=$minY out of 24x24 tolerance for $icon", minY >= -3.5f)
            assertTrue("Bounds maxX=$maxX out of 24x24 tolerance for $icon", maxX <= 27.5f)
            assertTrue("Bounds maxY=$maxY out of 24x24 tolerance for $icon", maxY <= 27.5f)
            assertTrue("Degenerate zero-area icon $icon", (maxX - minX) > 0f || (maxY - minY) > 0f)
        }
    }

    @Test
    fun navigationFilledVariantsProvideValidSolidArtwork() {
        val navIcons = listOf(
            MochyIconName.MessageSquare,
            MochyIconName.Cloud,
            MochyIconName.Server,
            MochyIconName.Settings,
        )
        for (icon in navIcons) {
            val outline = HugeiconsCatalog.primitives(icon, filled = false)
            val solid = HugeiconsCatalog.primitives(icon, filled = true)
            assertTrue("Expected non-empty solid primitives for $icon", solid.isNotEmpty())
            assertTrue("Expected at least one filled primitive for $icon", solid.any { it.fill })
            assertTrue("Solid variant should differ from outline for $icon", solid != outline)
            for (prim in solid) {
                if (prim.geometry is HugeiconGeometry.SvgPath) {
                    val segs = SvgPathParser.parseSegments((prim.geometry as HugeiconGeometry.SvgPath).d)
                    assertTrue("Empty filled path in $icon", segs.isNotEmpty())
                    assertAllSegmentsFinite("${icon.name}(filled)", segs)
                }
                assertNotNull("Expected bounds for filled $icon", prim.computeBounds())
            }
        }
    }

    @Test
    fun customCheckSquareBackgroundLayersAndDeviceOsArtworkAreValid() {
        for (d in listOf(
            CHECK_SQUARE_CLOSURE_D,
            CHECK_SQUARE_MARK_D,
            BackgroundLayersMotion.TOP_D,
            BackgroundLayersMotion.MIDDLE_D,
            BackgroundLayersMotion.BOTTOM_D,
        )) {
            val segs = SvgPathParser.parseSegments(d)
            assertTrue(segs.isNotEmpty())
            assertAllSegmentsFinite("customArtwork", segs)
        }

        val restLayers = BackgroundLayersMotion.evaluate(0f)
        assertEquals(0f, restLayers.shift, 1e-4f)
        assertEquals(1f, restLayers.outgoingAlpha, 1e-4f)
        val midLayers = BackgroundLayersMotion.evaluate(0.55f)
        assertTrue(midLayers.shift in 0.01f..0.99f)
        val endLayers = BackgroundLayersMotion.evaluate(0.90f)
        assertEquals(1f, endLayers.shift, 1e-4f)
        assertEquals(1f, endLayers.incomingAlpha, 1e-4f)

        assertEquals(DeviceOsMark.APPLE, resolveDeviceOsMark("darwin"))
        assertEquals(DeviceOsMark.APPLE, resolveDeviceOsMark("macOS"))
        assertEquals(DeviceOsMark.LINUX, resolveDeviceOsMark("linux"))
        assertEquals(DeviceOsMark.WINDOWS, resolveDeviceOsMark("win32"))
        assertEquals(DeviceOsMark.DOCKER, resolveDeviceOsMark("docker"))
        assertNull(resolveDeviceOsMark("freebsd"))

        assertEquals("macOS · arm64", formatDevicePlatformLabel("darwin", "arm64"))
        assertEquals("Linux · x86_64", formatDevicePlatformLabel("linux", "x86_64"))
        assertEquals("Windows", formatDevicePlatformLabel("windows", ""))
        assertEquals("Docker · amd64", formatDevicePlatformLabel("docker", "amd64"))
    }

    private fun assertAllSegmentsFinite(label: String, segments: List<SvgPathSegment>) {
        for (seg in segments) {
            val ok = when (seg) {
                is SvgPathSegment.MoveTo -> seg.x.isFinite() && seg.y.isFinite()
                is SvgPathSegment.LineTo -> seg.x.isFinite() && seg.y.isFinite()
                is SvgPathSegment.QuadTo ->
                    seg.x1.isFinite() && seg.y1.isFinite() && seg.x.isFinite() && seg.y.isFinite()
                is SvgPathSegment.CubicTo ->
                    seg.x1.isFinite() && seg.y1.isFinite() &&
                        seg.x2.isFinite() && seg.y2.isFinite() &&
                        seg.x.isFinite() && seg.y.isFinite()
                SvgPathSegment.Close -> true
            }
            assertTrue("Non-finite coordinate in $label: $seg", ok)
        }
    }
}
