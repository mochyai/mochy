package com.mochy.android.designsystem.tokens

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.colorspace.ColorSpaces
import kotlin.math.atan2
import kotlin.math.cbrt
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.sin

/**
 * Perceptual OKLCH color coordinate (`l` in `0..1`, `c >= 0`, `h` in `0..360` degrees, `alpha` in `0..1`).
 */
data class Oklch(
    val l: Double,
    val c: Double,
    val h: Double,
    val alpha: Double = 1.0,
) {
    fun withAlpha(newAlpha: Double): Oklch = copy(alpha = newAlpha.coerceIn(0.0, 1.0))

    fun toComposeColor(alphaOverride: Float = alpha.toFloat()): Color =
        OKLCHMath.toSrgb(this).toComposeColor(alpha = alphaOverride)

    fun toDisplayP3ComposeColor(alphaOverride: Float = alpha.toFloat()): Color =
        OKLCHMath.oklchToDisplayP3Color(l = l, c = c, h = h, alpha = alphaOverride.toDouble())
}

/**
 * Three-channel RGB triplet (either linear sRGB or gamma-encoded sRGB depending on function contract).
 */
data class Rgb(
    val r: Double,
    val g: Double,
    val b: Double,
) {
    fun toComposeColor(alpha: Float = 1f): Color = Color(
        red = OKLCHMath.clamp01(r).toFloat(),
        green = OKLCHMath.clamp01(g).toFloat(),
        blue = OKLCHMath.clamp01(b).toFloat(),
        alpha = alpha.coerceIn(0f, 1f),
    )
}

/**
 * Exact 1:1 pure Kotlin port of Ottosson OKLCH color math from `web/src/shared/theme/palette.ts`.
 */
object OKLCHMath {

    fun clamp01(x: Double): Double = min(1.0, max(0.0, x))

    /** Linear sRGB channel `[0..1]` -> gamma-encoded sRGB channel `[0..1]`. */
    fun srgbEncode(x: Double): Double =
        if (x <= 0.0031308) 12.92 * x else 1.055 * x.pow(1.0 / 2.4) - 0.055

    /** Gamma-encoded sRGB channel `[0..1]` -> linear sRGB channel `[0..1]`. */
    fun srgbDecode(x: Double): Double =
        if (x <= 0.04045) x / 12.92 else ((x + 0.055) / 1.055).pow(2.4)

    /**
     * Converts OKLCH `(l, c, h)` to unclamped linear sRGB using Björn Ottosson's OKLab matrices.
     * Channels outside `[0, 1]` indicate out-of-gamut sRGB coordinates.
     */
    fun oklchToLinearSrgb(l: Double, c: Double, h: Double): Rgb {
        val rad = (h * Math.PI) / 180.0
        val a = c * cos(rad)
        val b = c * sin(rad)
        val lRoot = l + 0.3963377774 * a + 0.2158037573 * b
        val mRoot = l - 0.1055613458 * a - 0.0638541728 * b
        val sRoot = l - 0.0894841775 * a - 1.291485548 * b
        val l3 = lRoot * lRoot * lRoot
        val m3 = mRoot * mRoot * mRoot
        val s3 = sRoot * sRoot * sRoot
        return Rgb(
            r = 4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3,
            g = -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3,
            b = -0.0041960863 * l3 - 0.7034186147 * m3 + 1.707614701 * s3,
        )
    }

    /**
     * 28-step binary search for the highest chroma at `(l, h)` that stays inside the sRGB cube.
     */
    fun maxChroma(l: Double, h: Double): Double {
        var lo = 0.0
        var hi = 0.4
        val minBound = -1e-4
        val maxBound = 1.0 + 1e-4
        repeat(28) {
            val mid = (lo + hi) * 0.5
            val lin = oklchToLinearSrgb(l, mid, h)
            val inGamut = lin.r in minBound..maxBound &&
                lin.g in minBound..maxBound &&
                lin.b in minBound..maxBound
            if (inGamut) {
                lo = mid
            } else {
                hi = mid
            }
        }
        return lo
    }

    /** WCAG 2.1 relative luminance for an OKLCH coordinate after clamping linear sRGB to `[0, 1]`. */
    fun luminance(l: Double, c: Double, h: Double): Double {
        val lin = oklchToLinearSrgb(l, c, h)
        return 0.2126 * clamp01(lin.r) + 0.7152 * clamp01(lin.g) + 0.0722 * clamp01(lin.b)
    }

    /** WCAG 2.1 relative luminance for a gamma-encoded sRGB color. */
    fun rgbLuminance(rgb: Rgb): Double {
        val r = srgbDecode(rgb.r)
        val g = srgbDecode(rgb.g)
        val b = srgbDecode(rgb.b)
        return 0.2126 * r + 0.7152 * g + 0.0722 * b
    }

    /** WCAG 2.1 contrast ratio between two relative luminances `>= 1.0`. */
    fun contrast(a: Double, b: Double): Double =
        (max(a, b) + 0.05) / (min(a, b) + 0.05)

    /** WCAG 2.1 contrast ratio between two gamma-encoded sRGB colors. */
    fun contrastRgb(a: Rgb, b: Rgb): Double =
        contrast(rgbLuminance(a), rgbLuminance(b))

    /** Converts OKLCH to clamped gamma-encoded sRGB, matching CSS alpha compositing space. */
    fun toSrgb(oklch: Oklch): Rgb = toSrgb(oklch.l, oklch.c, oklch.h)

    fun toSrgb(l: Double, c: Double, h: Double): Rgb {
        val lin = oklchToLinearSrgb(l, c, h)
        return Rgb(
            r = srgbEncode(clamp01(lin.r)),
            g = srgbEncode(clamp01(lin.g)),
            b = srgbEncode(clamp01(lin.b)),
        )
    }

    /** Alpha-composites translucent `top` OKLCH over opaque gamma-sRGB `back`. */
    fun over(top: Oklch, back: Rgb): Rgb =
        overRgb(toSrgb(top), top.alpha, back)

    /** Alpha-composites gamma-sRGB `top` at `alpha` over opaque gamma-sRGB `back`. */
    fun overRgb(top: Rgb, alpha: Double, back: Rgb): Rgb {
        val a = clamp01(alpha)
        val inv = 1.0 - a
        return Rgb(
            r = top.r * a + back.r * inv,
            g = top.g * a + back.g * inv,
            b = top.b * a + back.b * inv,
        )
    }

    /** Converts gamma-encoded sRGB `[0..1]` to perceptual OKLCH `(l, c, h)`. */
    fun rgbToOklch(rgb: Rgb): Oklch {
        val r = srgbDecode(rgb.r)
        val g = srgbDecode(rgb.g)
        val b = srgbDecode(rgb.b)
        val l = cbrt(0.4122214708 * r + 0.5363015887 * g + 0.0514459929 * b)
        val m = cbrt(0.2119034982 * r + 0.6806995451 * g + 0.1073969566 * b)
        val s = cbrt(0.0883024619 * r + 0.2817188376 * g + 0.6299787005 * b)
        val okA = 1.9779984951 * l - 2.428592205 * m + 0.4505937099 * s
        val okB = 0.0259040371 * l + 0.7827717662 * m - 0.808675766 * s
        val chroma = hypot(okA, okB)
        val lightness = 0.2104542553 * l + 0.793617785 * m - 0.0040720468 * s
        val hue = if (chroma < 1e-6) {
            0.0
        } else {
            (((atan2(okB, okA) * 180.0) / Math.PI) + 360.0) % 360.0
        }
        return Oklch(l = lightness, c = chroma, h = hue, alpha = 1.0)
    }

    /** Solves the translucent layer at `alpha` that composites to `target` over `back`. */
    fun layer(target: Rgb, back: Rgb, alpha: Double): Rgb = Rgb(
        r = clamp01(back.r + (target.r - back.r) / alpha),
        g = clamp01(back.g + (target.g - back.g) / alpha),
        b = clamp01(back.b + (target.b - back.b) / alpha),
    )

    /**
     * 40-step bisection solving `k * accent + b` per gamma channel at perceptual lightness `targetL`,
     * preserving exact channel ratios and HSL hue without drift.
     */
    fun tintFromAccent(accent: Rgb, k: Double, targetL: Double): Rgb {
        var lo = -1.0
        var hi = 1.0
        repeat(40) {
            val mid = (lo + hi) * 0.5
            val candidate = Rgb(
                r = clamp01(k * accent.r + mid),
                g = clamp01(k * accent.g + mid),
                b = clamp01(k * accent.b + mid),
            )
            if (rgbToOklch(candidate).l < targetL) {
                lo = mid
            } else {
                hi = mid
            }
        }
        val bias = (lo + hi) * 0.5
        return Rgb(
            r = clamp01(k * accent.r + bias),
            g = clamp01(k * accent.g + bias),
            b = clamp01(k * accent.b + bias),
        )
    }

    /** Converts OKLCH into wide-gamut `ColorSpaces.DisplayP3` via D65 linear sRGB -> Display P3 matrix. */
    fun oklchToDisplayP3Color(l: Double, c: Double, h: Double, alpha: Double = 1.0): Color {
        val lin = oklchToLinearSrgb(l, c, h)
        val rP3 = 0.8224621 * lin.r + 0.1775380 * lin.g
        val gP3 = 0.0331941 * lin.r + 0.9668058 * lin.g
        val bP3 = 0.0170827 * lin.r + 0.0723974 * lin.g + 0.9105199 * lin.b
        return Color(
            red = srgbEncode(clamp01(rP3)).toFloat(),
            green = srgbEncode(clamp01(gP3)).toFloat(),
            blue = srgbEncode(clamp01(bP3)).toFloat(),
            alpha = clamp01(alpha).toFloat(),
            colorSpace = ColorSpaces.DisplayP3,
        )
    }

    private const val HEX_DIGITS: String = "0123456789abcdef"

    /** Formats gamma-encoded sRGB `[0..1]` as `#rrggbb` without locale-dependent `String.format`. */
    fun rgbToHex(rgb: Rgb): String {
        val r8 = (clamp01(rgb.r) * 255.0).roundToInt().coerceIn(0, 255)
        val g8 = (clamp01(rgb.g) * 255.0).roundToInt().coerceIn(0, 255)
        val b8 = (clamp01(rgb.b) * 255.0).roundToInt().coerceIn(0, 255)
        return charArrayOf(
            '#',
            HEX_DIGITS[r8 ushr 4],
            HEX_DIGITS[r8 and 0x0F],
            HEX_DIGITS[g8 ushr 4],
            HEX_DIGITS[g8 and 0x0F],
            HEX_DIGITS[b8 ushr 4],
            HEX_DIGITS[b8 and 0x0F],
        ).concatToString()
    }

    /** Parses `#RGB`, `#RRGGBB`, or `#AARRGGBB` (with or without leading `#`) into gamma sRGB. */
    fun hexToRgb(raw: String): Rgb? {
        val cleaned = raw.trim().removePrefix("#")
        if (cleaned.isEmpty() || !cleaned.all { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' }) {
            return null
        }
        return when (cleaned.length) {
            3 -> {
                val r = hexDigit(cleaned[0]) * 17
                val g = hexDigit(cleaned[1]) * 17
                val b = hexDigit(cleaned[2]) * 17
                Rgb(r / 255.0, g / 255.0, b / 255.0)
            }
            6 -> Rgb(
                r = hexByte(cleaned[0], cleaned[1]) / 255.0,
                g = hexByte(cleaned[2], cleaned[3]) / 255.0,
                b = hexByte(cleaned[4], cleaned[5]) / 255.0,
            )
            8 -> Rgb(
                r = hexByte(cleaned[2], cleaned[3]) / 255.0,
                g = hexByte(cleaned[4], cleaned[5]) / 255.0,
                b = hexByte(cleaned[6], cleaned[7]) / 255.0,
            )
            else -> null
        }
    }

    private fun hexByte(hi: Char, lo: Char): Int = (hexDigit(hi) shl 4) or hexDigit(lo)

    private fun hexDigit(ch: Char): Int = when (ch) {
        in '0'..'9' -> ch - '0'
        in 'a'..'f' -> ch - 'a' + 10
        in 'A'..'F' -> ch - 'A' + 10
        else -> 0
    }
}
