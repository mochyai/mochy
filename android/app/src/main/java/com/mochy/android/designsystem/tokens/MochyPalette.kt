package com.mochy.android.designsystem.tokens

import com.mochy.android.domain.session.LightStyle

import kotlin.math.cos
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.roundToLong
import kotlin.math.sqrt

/**
 * High-precision intermediate OKLCH/RGB palette output prior to 32-bit `Color` packing,
 * mirroring `derivePalette` in `web/src/shared/theme/palette.ts` for deterministic unit testing.
 */
data class MochyRawPalette(
    val isDark: Boolean,
    val spec: AccentSpec,
    val lightStyle: LightStyle,
    val canvas: Oklch,
    val canvasRgb: Rgb,
    val plate: Oklch,
    val plateRgb: Rgb,
    val plateSolid: Oklch,
    val tray: Oklch,
    val traySolid: Oklch,
    val surface: Oklch,
    val cardRgb: Rgb,
    val surfaceSubtle: Oklch,
    val surfaceCode: Oklch,
    val inspectorSheet: Oklch,
    val raised: Oklch,
    val raisedSolid: Oklch,
    val raisedRgb: Rgb,
    val field: Oklch,
    val fill1: Oklch,
    val fill2: Oklch,
    val line: Oklch,
    val lineStrong: Oklch,
    val edge: Oklch,
    val ink: Oklch,
    val inkSoft: Oklch,
    val ink2: Oklch,
    val ink3: Oklch,
    val watermark: Oklch,
    val accent: Oklch,
    val accentHover: Oklch,
    val onAccent: Oklch,
    val switchThumbOn: Oklch,
    val mark: Oklch,
    val accentInk: Oklch,
    val accentFill1: Oklch,
    val accentFill2: Oklch,
    val worstPaneRgb: Rgb,
    val bubbleUser: Oklch,
    val bubbleAssistant: Oklch,
    val trackRgb: Rgb,
    val trackAlpha: Double,
    val thumbRgb: Rgb,
    val thumbAlpha: Double,
    val thumbHoverAlpha: Double,
    val noticeGlassRgb: Rgb,
    val noticeGlassAlpha: Double,
)

/**
 * Exact 1:1 port of `derivePalette` from `web/src/shared/theme/palette.ts`.
 * One hue in, every color token out.
 */
object MochyPalette {
    const val CANVAS_LIGHT: Double = 0.948
    const val CANVAS_DARK: Double = 0.158
    const val ACCENT_L_LIGHT: Double = 0.52
    const val ACCENT_L_DARK: Double = 0.75
    const val ACCENT_SHARE: Double = 0.80
    const val ACCENT_CHROMA_CAP_LIGHT: Double = 0.142
    const val ACCENT_CHROMA_CAP_DARK: Double = 0.100
    const val ON_LIGHT: Double = 0.995
    const val ON_DARK: Double = 0.195
    const val USER_BUBBLE_K_LIGHT: Double = 0.22
    const val USER_BUBBLE_L_LIGHT: Double = 0.927
    const val USER_BUBBLE_K_DARK: Double = 0.30
    const val USER_BUBBLE_L_DARK: Double = 0.275
    const val TINT_ALPHA: Double = 0.30

    fun derive(
        preset: AccentPreset,
        isDark: Boolean,
        lightStyle: LightStyle = LightStyle.CLEAR,
        showShadow: Boolean = true,
        wideGamutLamps: Boolean = true,
    ): MochyTokens = derive(
        selection = AccentSelection.Preset(preset),
        isDark = isDark,
        lightStyle = lightStyle,
        showShadow = showShadow,
        wideGamutLamps = wideGamutLamps,
    )

    fun derive(
        selection: AccentSelection,
        isDark: Boolean,
        lightStyle: LightStyle = LightStyle.CLEAR,
        showShadow: Boolean = true,
        wideGamutLamps: Boolean = true,
    ): MochyTokens {
        val raw = deriveRaw(selection.toAccentSpec(), isDark = isDark, lightStyle = lightStyle)
        val semantic = MochySemanticTokenSpecs.resolve(isDark = isDark, wideGamutLamps = wideGamutLamps)
        val h = raw.spec.hue
        val k = if (raw.spec.isNeutral) 0.0 else 1.0

        val btnPrimaryFg = if (isDark) {
            Oklch(0.155, surfaceChroma(raw.spec, isDark = true, l = 0.155, scale = 0.8), h)
        } else {
            Oklch(0.995, 0.0, 0.0)
        }
        val btnPrimaryHover = if (isDark) Oklch(0.875, k * 0.0045 * 0.4, h) else Oklch(0.335, k * 0.0045 * 0.7, h)
        val tagBg = Oklch(if (isDark) 0.92 else 0.22, k * 0.0045 * 0.5, h)
        val tagFgL = if (isDark) 0.18 else 0.99
        val tagFg = Oklch(tagFgL, surfaceChroma(raw.spec, isDark = isDark, l = tagFgL, scale = 0.5), h)

        return MochyTokens.fromRaw(
            selection = selection,
            lightStyle = lightStyle,
            showShadow = showShadow,
            raw = raw,
            semantic = semantic,
            btnPrimaryFg = btnPrimaryFg,
            btnPrimaryHover = btnPrimaryHover,
            tagBg = tagBg,
            tagFg = tagFg,
        )
    }

    fun themeColorHex(
        preset: AccentPreset,
        isDark: Boolean,
        lightStyle: LightStyle = LightStyle.CLEAR,
    ): String = OKLCHMath.rgbToHex(deriveRaw(preset.toAccentSpec(), isDark = isDark, lightStyle = lightStyle).canvasRgb)

    fun deriveRaw(
        spec: AccentSpec,
        isDark: Boolean,
        lightStyle: LightStyle = LightStyle.CLEAR,
    ): MochyRawPalette {
        val h = spec.hue
        val k = if (spec.isNeutral) 0.0 else 1.0
        val canvasL = if (isDark) CANVAS_DARK else CANVAS_LIGHT

        val warm = 80.0
        val warmth = cos(((h - warm) * Math.PI) / 180.0)
        val strength = if (lightStyle == LightStyle.CLASSIC) 1.0 else 0.4 + 0.6 * ((1.0 - warmth) * 0.5).pow(2)
        val gain = if (isDark) 1.0 else if (spec.isNeutral) 0.0 else strength

        fun materialChroma(level: Double): Double =
            if (isDark) surfaceChroma(spec, true, level) else roundTo4Decimals(surfaceChroma(spec, false, level)) * gain

        val canvas = Oklch(l = canvasL, c = materialChroma(canvasL), h = h)

        fun m(l: Double, a: Double = 1.0, scale: Double = 1.0): Oklch =
            Oklch(l = l, c = surfaceChroma(spec, isDark = isDark, l = l, scale = scale), h = h, alpha = a)

        fun inkColor(l: Double, cScale: Double = 1.0): Oklch = Oklch(l = l, c = k * 0.0045 * cScale, h = h)

        val chromaCap = if (isDark) ACCENT_CHROMA_CAP_DARK else ACCENT_CHROMA_CAP_LIGHT
        fun accC(l: Double): Double =
            k * minOf(spec.fixedChroma ?: Double.POSITIVE_INFINITY, chromaCap, ACCENT_SHARE * OKLCHMath.maxChroma(l, h))
        fun acc(l: Double): Oklch = Oklch(l = l, c = accC(l), h = h)

        var accL = if (spec.isNeutral) {
            if (isDark) 0.93 else 0.22
        } else {
            spec.fixedLightness ?: if (isDark) ACCENT_L_DARK else ACCENT_L_LIGHT
        }
        val onLightY = OKLCHMath.luminance(ON_LIGHT, 0.0, 0.0)
        val onDarkY = OKLCHMath.luminance(ON_DARK, 0.0, 0.0)
        if (!isDark && k > 0.0 && spec.fixedLightness == null) {
            while (OKLCHMath.contrast(OKLCHMath.luminance(accL, accC(accL), h), onLightY) < 4.8) accL -= 0.005
        }
        val accent = acc(accL)
        val hoverL = if (isDark) min(0.96, accL + 0.04) else if (accL < 0.35) accL + 0.06 else accL - 0.045
        val accentY = OKLCHMath.luminance(accent.l, accent.c, accent.h)
        val onAccent = if (OKLCHMath.contrast(accentY, onLightY) >= OKLCHMath.contrast(accentY, onDarkY)) {
            inkColor(ON_LIGHT, 0.0)
        } else {
            inkColor(ON_DARK, 0.5)
        }
        val switchThumbOn = if (isDark) onAccent else inkColor(ON_LIGHT, 0.0)

        val (fillA1, fillA2) = when {
            spec.isNeutral -> if (isDark) 0.105 to 0.165 else 0.095 to 0.155
            spec.fixedLightness != null -> 0.14 to 0.22
            else -> if (isDark) 0.14 to 0.22 else 0.08 to 0.145
        }
        fun accentFill(alpha: Double): Oklch =
            if (spec.isNeutral && !isDark) Oklch(0.32, 0.0, h, alpha) else accent.withAlpha(alpha)
        val accentFill1 = accentFill(fillA1)
        val accentFill2 = accentFill(fillA2)

        val plate = if (isDark) {
            Oklch(0.215, if (k > 0.0) min(0.004, OKLCHMath.maxChroma(0.215, h) * 0.8) else 0.0, h, 0.72)
        } else {
            Oklch(0.99, min(0.002 * gain, OKLCHMath.maxChroma(0.99, h) * 0.8), h, 0.72)
        }
        val tray = if (isDark) m(0.172, 0.72, 0.9) else m(0.946, 0.62, 0.9)
        val traySolid = if (isDark) m(0.181, 1.0, 0.9) else m(0.958, 1.0, 0.85)
        val surface = if (isDark) m(0.246, 1.0, 0.9) else Oklch(1.0, 0.0, h)
        val surfaceSubtle = if (isDark) m(0.222, 1.0, 0.9) else m(0.98, 1.0, 0.7)
        val surfaceCode = if (isDark) Oklch(0.0, 0.0, 0.0, 0.18) else m(0.32, 0.045, 0.45)
        val inspectorSheet = if (isDark) m(0.258, 0.84, 0.9) else Oklch(1.0, 0.0, h, 0.78)
        val raised = if (isDark) m(0.294, 0.94, 0.9) else Oklch(0.996, 0.0, h, 0.94)
        val raisedSolid = if (isDark) m(0.294, 1.0, 0.9) else Oklch(1.0, 0.0, h)
        val field = if (isDark) m(0.30, 0.5) else Oklch(1.0, 0.0, h, 0.56)
        val fill1 = if (isDark) m(0.92, 0.06, 0.35) else m(0.32, 0.048, 0.45)
        val fill2 = if (isDark) m(0.85, 0.09, 0.35) else m(0.45, 0.10, 0.45)
        val line = if (isDark) m(0.95, 0.08, 0.3) else m(0.24, 0.07, 0.4)
        val lineStrong = if (isDark) m(0.95, 0.15, 0.3) else m(0.24, 0.145, 0.4)
        val edge = if (isDark) m(0.95, 0.06, 0.3) else m(0.24, 0.055, 0.4)
        val ink = if (isDark) inkColor(0.938, 0.4) else inkColor(0.265, 0.7)
        val inkSoft = if (isDark) inkColor(0.845, 0.7) else inkColor(0.395, 0.95)
        val ink2 = if (isDark) inkColor(0.78, 0.95) else inkColor(0.45, 1.0)
        val ink3 = if (isDark) inkColor(0.70, 0.95) else inkColor(0.53, 0.95)
        val bubbleAssistant = if (isDark) m(0.92, 0.042, 0.35) else m(0.32, 0.052, 0.45)

        val canvasRgb = OKLCHMath.toSrgb(canvas)
        val paneRgb = OKLCHMath.over(plate, canvasRgb)
        val paneLch = OKLCHMath.rgbToOklch(paneRgb)
        val plateSolid = if (spec.isNeutral) Oklch(paneLch.l, 0.0, 0.0) else Oklch(paneLch.l, min(paneLch.c, materialChroma(paneLch.l)), h)
        val cardRgb = OKLCHMath.toSrgb(surface)
        val raisedRgb = OKLCHMath.toSrgb(raisedSolid)

        // Flat uniform distant-light canvas: worst-case pane background equals composited pane center.
        val worstPaneRgb = paneRgb

        val bubbleK = if (isDark) USER_BUBBLE_K_DARK else USER_BUBBLE_K_LIGHT
        val bubbleTargetL = if (isDark) USER_BUBBLE_L_DARK else USER_BUBBLE_L_LIGHT
        val share = if (!isDark && accent.c > 0.0) bubbleK * sqrt(ACCENT_CHROMA_CAP_LIGHT / accent.c) else bubbleK
        val bubbleTarget = OKLCHMath.tintFromAccent(OKLCHMath.toSrgb(accent), share, bubbleTargetL)
        val bubbleLayer = OKLCHMath.rgbToOklch(OKLCHMath.layer(bubbleTarget, paneRgb, TINT_ALPHA))
        val bubbleUser = if (spec.isNeutral) Oklch(bubbleLayer.l, 0.0, 0.0, TINT_ALPHA) else bubbleLayer.withAlpha(TINT_ALPHA)

        val inkBacks = listOf(
            if (isDark) raisedRgb else canvasRgb,
            OKLCHMath.over(accentFill1, if (isDark) raisedRgb else canvasRgb),
            OKLCHMath.over(accentFill1, paneRgb),
            OKLCHMath.over(accentFill1, cardRgb),
            OKLCHMath.over(fill2, if (isDark) paneRgb else canvasRgb),
            worstPaneRgb,
        ).map(OKLCHMath::rgbLuminance)

        fun fit(targetContrast: Double, backs: List<Double>): Oklch {
            var l = accL
            while (backs.any { y -> OKLCHMath.contrast(OKLCHMath.luminance(l, accC(l), h), y) < targetContrast } && l > 0.14 && l < 0.96) {
                l += if (isDark) 0.005 else -0.005
            }
            return acc(l)
        }

        return MochyRawPalette(
            isDark = isDark, spec = spec, lightStyle = lightStyle,
            canvas = canvas, canvasRgb = canvasRgb, plate = plate, plateRgb = paneRgb, plateSolid = plateSolid,
            tray = tray, traySolid = traySolid, surface = surface, cardRgb = cardRgb,
            surfaceSubtle = surfaceSubtle, surfaceCode = surfaceCode, inspectorSheet = inspectorSheet,
            raised = raised, raisedSolid = raisedSolid, raisedRgb = raisedRgb, field = field,
            fill1 = fill1, fill2 = fill2, line = line, lineStrong = lineStrong, edge = edge,
            ink = ink, inkSoft = inkSoft, ink2 = ink2, ink3 = ink3, watermark = ink.withAlpha(0.06),
            accent = accent, accentHover = acc(hoverL), onAccent = onAccent, switchThumbOn = switchThumbOn,
            mark = fit(3.15, inkBacks.take(1)), accentInk = fit(4.65, inkBacks),
            accentFill1 = accentFill1, accentFill2 = accentFill2,
            worstPaneRgb = worstPaneRgb,
            bubbleUser = bubbleUser, bubbleAssistant = bubbleAssistant,
            trackRgb = OKLCHMath.toSrgb(if (isDark) 0.173 else 0.943, 0.0, 0.0), trackAlpha = 0.82,
            thumbRgb = raisedRgb, thumbAlpha = 0.45, thumbHoverAlpha = 0.72,
            noticeGlassRgb = paneRgb, noticeGlassAlpha = if (isDark) 0.20 else 0.22,
        )
    }

    private fun surfaceChroma(spec: AccentSpec, isDark: Boolean, l: Double, scale: Double = 1.0): Double {
        if (spec.isNeutral) return 0.0
        val gamutBound = OKLCHMath.maxChroma(l, spec.hue) * 0.8
        return if (isDark) minOf(0.018 * l * scale, 0.005, gamutBound) else minOf(0.095 * max(0.0, 1.0 - l) * scale, 0.006, gamutBound)
    }

    private fun roundTo4Decimals(value: Double): Double = (value * 10000.0).roundToLong() / 10000.0
}
