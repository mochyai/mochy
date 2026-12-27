package com.mochy.android.designsystem.brands

import androidx.compose.ui.graphics.Color
import kotlin.math.PI
import kotlin.math.cos
import kotlin.math.max
import kotlin.math.min
import kotlin.math.pow
import kotlin.math.roundToInt
import kotlin.math.sin

/** Contrast-safe foreground/background colors derived deterministically in OKLCH space. */
data class AvatarBadgeColors(
    val hue: Float,
    val backgroundColor: Color,
    val foregroundColor: Color,
    val contrastRatio: Double,
)

/**
 * Deterministic OKLCH fallback avatar badge calculator for unrecognized model IDs.
 * Hashes the normalized model ID via FNV-1a + golden-angle spread to produce a stable
 * OKLCH hue `[0, 360)`, then converts contrast-safe OKLCH lightness/chroma pairs to sRGB
 * via Björn Ottosson's Oklab matrix with CSS Color 4 chroma gamut mapping.
 */
object ModelAvatarHasher {
    private const val FNV_OFFSET_BASIS: UInt = 0x811C9DC5u
    private const val FNV_PRIME: UInt = 0x01000193u
    private const val GOLDEN_ANGLE_DEG: Double = 137.50776405003785

    /** Extracts the uppercase first letter or digit of the final `/` path segment. */
    fun initialFor(modelIdOrName: String?): String {
        if (modelIdOrName.isNullOrBlank()) return ""
        val segment = modelIdOrName.substringAfterLast('/').trim()
        for (ch in segment) {
            if (ch.isLetterOrDigit()) {
                return ch.uppercase()
            }
        }
        return ""
    }

    /** Deterministically hashes [seed] to a stable OKLCH hue in `[0f, 360f)`. */
    fun hueFor(seed: String): Float {
        val clean = seed.trim().lowercase()
        if (clean.isEmpty()) return 286f
        var hash = FNV_OFFSET_BASIS
        for (byte in clean.encodeToByteArray()) {
            hash = hash xor (byte.toInt() and 0xFF).toUInt()
            hash *= FNV_PRIME
        }
        val folded = (hash xor (hash shr 16)).toDouble()
        val rawHue = (folded * GOLDEN_ANGLE_DEG) % 360.0
        return (if (rawHue < 0.0) rawHue + 360.0 else rawHue).toFloat()
    }

    /** Produces contrast-safe OKLCH-derived background and foreground colors (`>= 4.5:1`). */
    fun badgeColorsFor(seed: String, isDark: Boolean): AvatarBadgeColors {
        val hue = hueFor(seed)
        val bgRgb = if (isDark) oklchToSrgb(0.28, 0.036, hue.toDouble()) else oklchToSrgb(0.93, 0.028, hue.toDouble())
        val fgRgb = if (isDark) oklchToSrgb(0.85, 0.055, hue.toDouble()) else oklchToSrgb(0.33, 0.062, hue.toDouble())
        val ratio = wcagContrast(bgRgb, fgRgb)
        return AvatarBadgeColors(
            hue = hue,
            backgroundColor = rgbToComposeColor(bgRgb),
            foregroundColor = rgbToComposeColor(fgRgb),
            contrastRatio = ratio,
        )
    }

    private fun oklchToSrgb(l: Double, c: Double, hDeg: Double): DoubleArray {
        val hRad = hDeg * PI / 180.0
        val cosH = cos(hRad)
        val sinH = sin(hRad)

        var lin = oklchToLinearSrgb(l, c * cosH, c * sinH)
        if (lin[0] < 0.0 || lin[0] > 1.0 || lin[1] < 0.0 || lin[1] > 1.0 || lin[2] < 0.0 || lin[2] > 1.0) {
            var lo = 0.0
            var hi = c
            repeat(28) {
                val mid = (lo + hi) * 0.5
                val cand = oklchToLinearSrgb(l, mid * cosH, mid * sinH)
                val inGamut = cand[0] in 0.0..1.0 && cand[1] in 0.0..1.0 && cand[2] in 0.0..1.0
                if (inGamut) lo = mid else hi = mid
            }
            lin = oklchToLinearSrgb(l, lo * cosH, lo * sinH)
        }
        return doubleArrayOf(
            lin[0].coerceIn(0.0, 1.0),
            lin[1].coerceIn(0.0, 1.0),
            lin[2].coerceIn(0.0, 1.0),
        )
    }

    private fun oklchToLinearSrgb(l: Double, a: Double, b: Double): DoubleArray {
        val lPrime = l + 0.3963377774 * a + 0.2158037573 * b
        val mPrime = l - 0.1055613458 * a - 0.0638541728 * b
        val sPrime = l - 0.0894841775 * a - 1.2914855480 * b
        val l3 = lPrime * lPrime * lPrime
        val m3 = mPrime * mPrime * mPrime
        val s3 = sPrime * sPrime * sPrime
        return doubleArrayOf(
            +4.0767416621 * l3 - 3.3077115913 * m3 + 0.2309699292 * s3,
            -1.2684380046 * l3 + 2.6097574011 * m3 - 0.3413193965 * s3,
            -0.0041960863 * l3 - 0.7034186147 * m3 + 1.7076147010 * s3,
        )
    }

    private fun wcagContrast(linA: DoubleArray, linB: DoubleArray): Double {
        val lumA = 0.2126 * linA[0] + 0.7152 * linA[1] + 0.0722 * linA[2]
        val lumB = 0.2126 * linB[0] + 0.7152 * linB[1] + 0.0722 * linB[2]
        return (max(lumA, lumB) + 0.05) / (min(lumA, lumB) + 0.05)
    }

    private fun rgbToComposeColor(lin: DoubleArray): Color {
        fun encode(v: Double): Int {
            val srgb = if (v <= 0.0031308) 12.92 * v else 1.055 * v.pow(1.0 / 2.4) - 0.055
            return (srgb.coerceIn(0.0, 1.0) * 255.0).roundToInt().coerceIn(0, 255)
        }
        return Color(red = encode(lin[0]), green = encode(lin[1]), blue = encode(lin[2]), alpha = 255)
    }
}
