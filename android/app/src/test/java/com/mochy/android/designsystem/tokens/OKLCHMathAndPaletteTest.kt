package com.mochy.android.designsystem.tokens

import com.mochy.android.domain.session.LightStyle

import com.mochy.android.designsystem.components.MochySliderMath
import kotlin.math.abs
import kotlin.math.min
import kotlin.math.roundToLong
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Pure JVM verification of Ottosson [OKLCHMath], all 9 [AccentPreset] definitions + custom
 * hues/hex swatches, WCAG 2.1 contrast invariants across every composited glass/pane surface,
 * `CLEAR` vs `CLASSIC` window lighting, and `withPromotedQuietInk()` promotion (`palette.test.ts`).
 */
class OKLCHMathAndPaletteTest {

    private data class SurfaceMap(
        val canvas: Rgb,
        val pane: Rgb,
        val card: Rgb,
        val inspectorSheet: Rgb,
        val popover: Rgb,
        val field: Rgb,
    ) {
        fun allEntries(): List<Pair<String, Rgb>> = listOf(
            "canvas" to canvas,
            "pane" to pane,
            "card" to card,
            "inspectorSheet" to inspectorSheet,
            "popover" to popover,
            "field" to field,
        )
    }

    private fun surfacesOf(raw: MochyRawPalette): SurfaceMap {
        val canvas = raw.canvasRgb
        val pane = raw.plateRgb
        return SurfaceMap(
            canvas = canvas,
            pane = pane,
            card = raw.cardRgb,
            inspectorSheet = OKLCHMath.over(raw.inspectorSheet, pane),
            popover = raw.raisedRgb,
            field = OKLCHMath.over(raw.field, pane),
        )
    }

    private fun hslHue(rgb: Rgb): Double {
        val maxC = maxOf(rgb.r, rgb.g, rgb.b)
        val d = maxC - minOf(rgb.r, rgb.g, rgb.b)
        if (d < 1e-6) return 0.0
        val h = when (maxC) {
            rgb.r -> ((rgb.g - rgb.b) / d) % 6.0
            rgb.g -> (rgb.b - rgb.r) / d + 2.0
            else -> (rgb.r - rgb.g) / d + 4.0
        }
        return ((h * 60.0) + 360.0) % 360.0
    }

    private fun luma8(rgb: Rgb): Double =
        (0.2126 * rgb.r + 0.7152 * rgb.g + 0.0722 * rgb.b) * 255.0

    private fun allTestSelections(): List<AccentSelection> = buildList {
        AccentPreset.entries.forEach { add(AccentSelection.Preset(it)) }
        listOf(0.0, 35.0, 80.0, 135.0, 200.0, 250.0, 310.0).forEach { hue ->
            add(AccentSelection.Custom.fromHue(hue))
        }
        add(AccentSelection.Custom("#3b82f6"))
        add(AccentSelection.Custom("#eab308"))
        add(AccentSelection.Custom("#808080"))
    }

    @Test
    fun oklchMathRoundTripsGammaHexAndLayerInversionAccurately() {
        for (preset in AccentPreset.entries) {
            val l = preset.fixedLightness ?: 0.62
            val c = if (preset.isNeutral) 0.0 else (preset.fixedChroma ?: (OKLCHMath.maxChroma(l, preset.hue) * 0.7))
            val original = Oklch(l = l, c = c, h = preset.hue)
            val srgb = OKLCHMath.toSrgb(original)
            val roundTripped = OKLCHMath.rgbToOklch(srgb)
            assertEquals("Lightness round-trip for ${preset.id}", original.l, roundTripped.l, 1e-4)
            assertEquals("Chroma round-trip for ${preset.id}", original.c, roundTripped.c, 1e-4)
            if (!preset.isNeutral && original.c > 1e-4) {
                val hueDiff = abs(original.h - roundTripped.h).let { min(it, 360.0 - it) }
                assertTrue("Hue round-trip drift for ${preset.id}: $hueDiff", hueDiff < 0.05)
            }
        }

        val parsed = OKLCHMath.hexToRgb("#3B82F6")
        assertNotNull(parsed)
        assertEquals("#3b82f6", OKLCHMath.rgbToHex(parsed!!))
        assertEquals("#ffffff", OKLCHMath.rgbToHex(OKLCHMath.hexToRgb("#fff")!!))
        assertNull(OKLCHMath.hexToRgb("not-a-hex"))

        // Inverse translucent layer reconstruction: overRgb(layer(target, back, a), a, back) == target
        val back = Rgb(0.95, 0.95, 0.96)
        val target = Rgb(0.88, 0.86, 0.94)
        val solved = OKLCHMath.layer(target = target, back = back, alpha = 0.30)
        val composited = OKLCHMath.overRgb(top = solved, alpha = 0.30, back = back)
        assertEquals(target.r, composited.r, 1e-6)
        assertEquals(target.g, composited.g, 1e-6)
        assertEquals(target.b, composited.b, 1e-6)
    }

    @Test
    fun allNineWebPresetsMatchIdsLabelsAndFallbackBehavior() {
        assertEquals(9, AccentPreset.entries.size)
        val expected = listOf(
            Triple("violet", "紫", 286.0),
            Triple("indigo", "靛蓝", 264.0),
            Triple("steel", "钢蓝", 240.0),
            Triple("pine", "松绿", 168.0),
            Triple("champagne", "香槟金", 66.0),
            Triple("rose", "绯红", 10.0),
            Triple("berry", "莓红", 345.0),
            Triple("iris", "鸢尾", 318.0),
            Triple("graphite", "石墨", 0.0),
        )
        AccentPreset.entries.zip(expected).forEach { (preset, spec) ->
            assertEquals(spec.first, preset.id)
            assertEquals(spec.second, preset.labelZh)
            assertEquals(spec.third, preset.hue, 1e-6)
        }
        assertEquals(0.76, AccentPreset.Champagne.fixedLightness!!, 1e-6)
        assertEquals(0.07, AccentPreset.Champagne.fixedChroma!!, 1e-6)
        assertTrue(AccentPreset.Graphite.isNeutral)
        assertTrue(AccentPreset.isPresetId("champagne"))
        assertFalse(AccentPreset.isPresetId("neon"))
        assertEquals(AccentPreset.Violet, AccentPreset.fromId("neon"))
        assertEquals("自定义", AccentSelection.Custom("#6366f1").labelZh)
    }

    @Test
    fun allPresetsAndCustomHuesMeetWcagContrastAcrossAllSurfacesAndModes() {
        val selections = allTestSelections()
        val modes = listOf(
            false to LightStyle.CLEAR,
            false to LightStyle.CLASSIC,
            true to LightStyle.CLEAR,
            true to LightStyle.CLASSIC,
        )

        for (selection in selections) {
            val spec = selection.toAccentSpec()
            for ((isDark, style) in modes) {
                val raw = MochyPalette.deriveRaw(spec = spec, isDark = isDark, lightStyle = style)
                val surfaces = surfacesOf(raw)
                val tag = "${spec.id} dark=$isDark style=${style.id}"

                // 1. Neutral ink perceptual tier spacing (`palette.test.ts`: >= 0.08 & >= 0.05)
                assertTrue("$tag ink/ink2 step", abs(raw.ink.l - raw.ink2.l) >= 0.08 - 1e-9)
                assertTrue("$tag ink2/ink3 step", abs(raw.ink2.l - raw.ink3.l) >= 0.08 - 1e-9)
                assertTrue("$tag ink/inkSoft step", abs(raw.ink.l - raw.inkSoft.l) >= 0.05 - 1e-9)
                assertTrue("$tag inkSoft/ink2 step", abs(raw.inkSoft.l - raw.ink2.l) >= 0.05 - 1e-9)

                // 2. Neutral inks & accentInk across every composited surface including lit & shaded corners
                val inkRgb = OKLCHMath.toSrgb(raw.ink)
                val ink2Rgb = OKLCHMath.toSrgb(raw.ink2)
                val ink3Rgb = OKLCHMath.toSrgb(raw.ink3)
                val accentInkRgb = OKLCHMath.toSrgb(raw.accentInk)

                for ((surfaceName, backRgb) in surfaces.allEntries()) {
                    assertTrue("$tag ink on $surfaceName", OKLCHMath.contrastRgb(inkRgb, backRgb) >= 11.4)
                    assertTrue("$tag ink2 on $surfaceName", OKLCHMath.contrastRgb(ink2Rgb, backRgb) >= 6.0)
                    assertTrue("$tag ink3 on $surfaceName", OKLCHMath.contrastRgb(ink3Rgb, backRgb) >= 4.5)
                    assertTrue("$tag accentInk on $surfaceName", OKLCHMath.contrastRgb(accentInkRgb, backRgb) >= 4.5)
                }

                // 3. Exact `accentInk >= 4.65:1` across all 6 `inkBacks` (including worstPaneRgb) & `mark >= 3.15:1`
                val baseRgb = if (isDark) raw.raisedRgb else raw.canvasRgb
                val sixInkBacks = listOf(
                    "base" to baseRgb,
                    "accentFill1OnBase" to OKLCHMath.over(raw.accentFill1, baseRgb),
                    "accentFill1OnPane" to OKLCHMath.over(raw.accentFill1, surfaces.pane),
                    "accentFill1OnCard" to OKLCHMath.over(raw.accentFill1, surfaces.card),
                    "selectedRow" to OKLCHMath.over(raw.fill2, if (isDark) surfaces.pane else raw.canvasRgb),
                    "worstPaneCorner" to raw.worstPaneRgb,
                )
                for ((backName, backRgb) in sixInkBacks) {
                    val ratio = OKLCHMath.contrastRgb(accentInkRgb, backRgb)
                    assertTrue("$tag accentInk on $backName = $ratio (< 4.65)", ratio >= 4.65 - 1e-6)
                }
                val markRatio = OKLCHMath.contrastRgb(OKLCHMath.toSrgb(raw.mark), baseRgb)
                assertTrue("$tag mark on base = $markRatio (< 3.15)", markRatio >= 3.15 - 1e-6)

                // 4. Accent chroma ceiling (`<= 0.142` light, `<= 0.100` dark)
                assertTrue("$tag accent chroma cap", raw.accent.c <= (if (isDark) 0.100 else 0.142) + 1e-9)

                // 5. Recessed selector track & thumb luminance staircase
                val trackOnComposer = OKLCHMath.overRgb(raw.trackRgb, raw.trackAlpha, raw.raisedRgb)
                val thumbOnTrack = OKLCHMath.overRgb(raw.thumbRgb, raw.thumbAlpha, trackOnComposer)
                val thumbHoverOnTrack = OKLCHMath.overRgb(raw.thumbRgb, raw.thumbHoverAlpha, trackOnComposer)
                assertTrue("$tag track < thumb", OKLCHMath.rgbLuminance(trackOnComposer) < OKLCHMath.rgbLuminance(thumbOnTrack))
                assertTrue("$tag thumb < thumbHover", OKLCHMath.rgbLuminance(thumbOnTrack) < OKLCHMath.rgbLuminance(thumbHoverOnTrack))
                assertTrue("$tag thumbHover < composer", OKLCHMath.rgbLuminance(thumbHoverOnTrack) < OKLCHMath.rgbLuminance(raw.raisedRgb))
                assertTrue("$tag ink3 on track", OKLCHMath.contrastRgb(ink3Rgb, trackOnComposer) >= 4.5)
                assertTrue("$tag inkSoft on thumb", OKLCHMath.contrastRgb(OKLCHMath.toSrgb(raw.inkSoft), thumbOnTrack) >= 4.5)
            }
        }
    }

    @Test
    fun statusInksClearWcagOnEverySurfaceSoftFillAndNoticeCapsule() {
        for (isDark in listOf(false, true)) {
            val status = if (isDark) MochySemanticTokenSpecs.DarkStatus else MochySemanticTokenSpecs.LightStatus
            val pairs = listOf(
                Triple("ok", status.okInk, status.okSoft),
                Triple("run", status.runInk, status.runSoft),
                Triple("warn", status.warnInk, status.warnSoft),
                Triple("danger", status.dangerInk, status.dangerSoft),
            )
            for (preset in AccentPreset.entries) {
                val raw = MochyPalette.deriveRaw(preset.toAccentSpec(), isDark = isDark)
                val surfaces = surfacesOf(raw)
                for ((name, statusInk, statusSoft) in pairs) {
                    val statusInkRgb = OKLCHMath.toSrgb(statusInk)
                    for ((surfName, back) in surfaces.allEntries()) {
                        assertTrue(
                            "${preset.id} dark=$isDark $name on $surfName",
                            OKLCHMath.contrastRgb(statusInkRgb, back) >= 4.5,
                        )
                    }
                    for (back in listOf(surfaces.pane, surfaces.card, surfaces.popover)) {
                        val softOver = OKLCHMath.over(statusSoft, back)
                        assertTrue(
                            "${preset.id} dark=$isDark $name on soft",
                            OKLCHMath.contrastRgb(statusInkRgb, softOver) >= 4.5,
                        )
                    }
                    for (back in listOf(surfaces.canvas, surfaces.pane)) {
                        val noticeBack = OKLCHMath.overRgb(raw.noticeGlassRgb, raw.noticeGlassAlpha, back)
                        val noticePlusSoft = OKLCHMath.over(statusSoft, noticeBack)
                        assertTrue(
                            "${preset.id} dark=$isDark $name on noticeGlass",
                            OKLCHMath.contrastRgb(statusInkRgb, noticePlusSoft) >= 4.5,
                        )
                    }
                }
            }
        }
    }

    @Test
    fun goldenWebHexValuesGlassDepthAndPromotedQuietInkMatchWebExactly() {
        // Exact themeColor & user bubble golden hex values from `web/src/shared/theme/palette.test.ts`
        assertEquals("#ededf1", MochyPalette.themeColorHex(AccentPreset.Violet, isDark = false))
        assertEquals("#0d0d0e", MochyPalette.themeColorHex(AccentPreset.Violet, isDark = true))

        fun cssQuantize(c: Oklch): Oklch = Oklch(
            l = (c.l * 1000.0).roundToLong() / 1000.0,
            c = (c.c * 10000.0).roundToLong() / 10000.0,
            h = (c.h * 10.0).roundToLong() / 10.0,
            alpha = c.alpha,
        )

        fun bubbleHexOnPane(preset: AccentPreset, isDark: Boolean): String {
            val raw = MochyPalette.deriveRaw(preset.toAccentSpec(), isDark = isDark)
            val cssPane = OKLCHMath.over(cssQuantize(raw.plate), OKLCHMath.toSrgb(cssQuantize(raw.canvas)))
            return OKLCHMath.rgbToHex(OKLCHMath.over(cssQuantize(raw.bubbleUser), cssPane))
        }
        assertEquals("#e7e4f9", bubbleHexOnPane(AccentPreset.Violet, isDark = false))
        assertEquals("#26253a", bubbleHexOnPane(AccentPreset.Violet, isDark = true))
        assertEquals("#f1e5d8", bubbleHexOnPane(AccentPreset.Champagne, isDark = false))
        assertEquals("#312519", bubbleHexOnPane(AccentPreset.Champagne, isDark = true))
        assertEquals("#e7e7e7", bubbleHexOnPane(AccentPreset.Graphite, isDark = false))
        assertEquals("#282828", bubbleHexOnPane(AccentPreset.Graphite, isDark = true))

        for (preset in AccentPreset.entries) {
            val lightRaw = MochyPalette.deriveRaw(preset.toAccentSpec(), isDark = false, lightStyle = LightStyle.CLEAR)
            val classicRaw = MochyPalette.deriveRaw(preset.toAccentSpec(), isDark = false, lightStyle = LightStyle.CLASSIC)
            val darkRaw = MochyPalette.deriveRaw(preset.toAccentSpec(), isDark = true)

            // Light checked switch thumb is always pure white `#fdfdfd` (including Champagne)
            assertEquals("#fdfdfd", OKLCHMath.rgbToHex(OKLCHMath.toSrgb(lightRaw.switchThumbOn)))
            assertEquals(darkRaw.onAccent, darkRaw.switchThumbOn)

            // User bubble preserves exact HSL hue (`<= 0.5 deg` drift)
            if (!preset.isNeutral) {
                val bubbleOnPane = OKLCHMath.over(lightRaw.bubbleUser, lightRaw.plateRgb)
                val drift = abs(hslHue(bubbleOnPane) - hslHue(OKLCHMath.toSrgb(lightRaw.accent)))
                assertTrue("${preset.id} bubble hue drift", min(drift, 360.0 - drift) <= 0.5)
                assertTrue("${preset.id} classic >= clear canvas chroma", classicRaw.canvas.c >= lightRaw.canvas.c - 1e-9)
            } else {
                assertEquals(0.0, lightRaw.canvas.c, 1e-9)
                assertEquals(0.0, lightRaw.bubbleUser.c, 1e-9)
                assertEquals(0.0, lightRaw.ink.c, 1e-9)
            }

            // Uniform distant-light canvas: worst-case pane background equals composited pane center.
            val lightSurf = surfacesOf(lightRaw)
            val darkSurf = surfacesOf(darkRaw)
            assertEquals(lightRaw.plateRgb, lightRaw.worstPaneRgb)
            assertEquals(darkRaw.plateRgb, darkRaw.worstPaneRgb)

            // Dark mode outline-free lightness staircase: >= 0.04 per tier
            val canvasL = OKLCHMath.rgbToOklch(darkSurf.canvas).l
            val paneL = OKLCHMath.rgbToOklch(darkSurf.pane).l
            val cardL = OKLCHMath.rgbToOklch(darkSurf.card).l
            val raisedL = OKLCHMath.rgbToOklch(OKLCHMath.over(darkRaw.raised, darkSurf.pane)).l
            assertTrue(paneL - canvasL >= 0.04 - 1e-4)
            assertTrue(cardL - paneL >= 0.04 - 1e-4)
            assertTrue(raisedL - cardL >= 0.04 - 1e-4)

            // Watermark == ink @ 6% alpha, and `withPromotedQuietInk()` promotes `ink3 == ink2` (>= 5.5:1)
            for (isDark in listOf(false, true)) {
                val tokens = MochyPalette.derive(preset, isDark = isDark)
                assertEquals(tokens.ink.red, tokens.watermark.red, 1e-4f)
                assertEquals(tokens.ink.green, tokens.watermark.green, 1e-4f)
                assertEquals(tokens.ink.blue, tokens.watermark.blue, 1e-4f)
                assertEquals(0.06f, tokens.watermark.alpha, 0.005f)
                assertEquals(tokens.fill2, tokens.selectedSurface)

                val promoted = tokens.withPromotedQuietInk()
                assertEquals(tokens.ink2, promoted.ink3)

                val raw = if (isDark) darkRaw else lightRaw
                val surf = if (isDark) darkSurf else lightSurf
                val reply = OKLCHMath.over(raw.bubbleAssistant, surf.pane)
                val promotedInkRgb = OKLCHMath.toSrgb(raw.ink2)
                for (tintedBack in listOf(
                    OKLCHMath.over(raw.fill2, surf.pane),
                    reply,
                    OKLCHMath.over(raw.surfaceCode, reply),
                    OKLCHMath.over(raw.bubbleUser, surf.pane),
                )) {
                    assertTrue(OKLCHMath.contrastRgb(promotedInkRgb, tintedBack) >= 5.5)
                }
            }
        }
    }

    @Test
    fun motionSpringsAndSliderSweetSpotSnapFollowWebPhysics() {
        assertEquals(0.0, MochyMotion.springProgress(MochyMotion.PopToken, 0.0), 1e-6)
        assertTrue("Pop overshoots 1.0 slightly", MochyMotion.springProgress(MochyMotion.PopToken, 210.0) > 1.0)
        assertEquals(1.0, MochyMotion.springProgress(MochyMotion.LayoutToken, 383.0), 2e-3)
        assertEquals(0.96f, MochyMotion.sinkScaleForExtentDp(120f), 1e-5f)

        // ±3% magnetic sweet-spot snap in MochySliderMath
        val snapped = MochySliderMath.resolveValueFromFraction(
            rawFraction = 0.52f,
            valueRange = 0f..1000f,
            sweetSpotValue = 500f,
            sweetSpotSnapTolerance = 0.03f,
        )
        assertEquals(500f, snapped, 1e-4f)

        val unsnapped = MochySliderMath.resolveValueFromFraction(
            rawFraction = 0.55f,
            valueRange = 0f..1000f,
            sweetSpotValue = 500f,
            sweetSpotSnapTolerance = 0.03f,
        )
        assertEquals(550f, unsnapped, 1e-4f)
    }
}
