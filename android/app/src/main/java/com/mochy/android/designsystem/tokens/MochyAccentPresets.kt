package com.mochy.android.designsystem.tokens

/**
 * All 9 Web accent presets from `web/src/shared/theme/palette.ts` (`ACCENT_PRESETS`).
 */
enum class AccentPreset(
    val id: String,
    val labelZh: String,
    val hue: Double,
    val fixedLightness: Double? = null,
    val fixedChroma: Double? = null,
    val isNeutral: Boolean = false,
) {
    Violet(id = "violet", labelZh = "紫", hue = 286.0),
    Indigo(id = "indigo", labelZh = "靛蓝", hue = 264.0),
    Steel(id = "steel", labelZh = "钢蓝", hue = 240.0),
    Pine(id = "pine", labelZh = "松绿", hue = 168.0),
    Champagne(
        id = "champagne",
        labelZh = "香槟金",
        hue = 66.0,
        fixedLightness = 0.76,
        fixedChroma = 0.07,
    ),
    Rose(id = "rose", labelZh = "绯红", hue = 10.0),
    Berry(id = "berry", labelZh = "莓红", hue = 345.0),
    Iris(id = "iris", labelZh = "鸢尾", hue = 318.0),
    Graphite(id = "graphite", labelZh = "石墨", hue = 0.0, isNeutral = true),
    ;

    fun toAccentSpec(): AccentSpec = AccentSpec(
        id = id,
        labelZh = labelZh,
        hue = hue,
        fixedLightness = fixedLightness,
        fixedChroma = fixedChroma,
        isNeutral = isNeutral,
    )

    companion object {
        val DEFAULT: AccentPreset = Violet

        fun isPresetId(value: String): Boolean =
            entries.any { it.id == value }

        fun fromId(value: String?): AccentPreset =
            entries.firstOrNull { it.id == value } ?: DEFAULT
    }
}

/**
 * Normalized input descriptor consumed by `MochyPalette.derive` for both built-in presets and
 * user-defined custom OKLCH hues / hex swatches.
 */
data class AccentSpec(
    val id: String,
    val labelZh: String,
    val hue: Double,
    val fixedLightness: Double? = null,
    val fixedChroma: Double? = null,
    val isNeutral: Boolean = false,
)

/**
 * User's active accent choice: either one of the 9 Web presets or a custom hue / hex color
 * routed through the exact same contrast-fitted `MochyPalette` derivation pipeline.
 */
sealed interface AccentSelection {
    val labelZh: String
    fun toAccentSpec(): AccentSpec

    data class Preset(
        val preset: AccentPreset = AccentPreset.DEFAULT,
    ) : AccentSelection {
        override val labelZh: String get() = preset.labelZh
        override fun toAccentSpec(): AccentSpec = preset.toAccentSpec()
    }

    data class Custom(
        val hue: Double,
        val customLightness: Double? = null,
        val customChroma: Double? = null,
        val hexOrHue: String? = null,
        val isNeutral: Boolean = false,
    ) : AccentSelection {

        constructor(hexOrHue: String) : this(
            parsed = parseCustomInput(hexOrHue),
            raw = hexOrHue,
        )

        private constructor(parsed: ParsedCustomAccent, raw: String) : this(
            hue = parsed.hue,
            customLightness = null,
            customChroma = null,
            hexOrHue = raw,
            isNeutral = parsed.isNeutral,
        )

        override val labelZh: String get() = CUSTOM_LABEL_ZH

        override fun toAccentSpec(): AccentSpec = AccentSpec(
            id = hexOrHue ?: "custom-${hue.toInt()}",
            labelZh = CUSTOM_LABEL_ZH,
            hue = normalizeHue(hue),
            fixedLightness = customLightness,
            fixedChroma = customChroma,
            isNeutral = isNeutral,
        )

        companion object {
            const val CUSTOM_LABEL_ZH: String = "自定义"

            fun fromHue(
                hue: Double,
                customLightness: Double? = null,
                customChroma: Double? = null,
            ): Custom = Custom(
                hue = normalizeHue(hue),
                customLightness = customLightness,
                customChroma = customChroma,
            )

            fun fromHex(hex: String): Custom? {
                val rgb = OKLCHMath.hexToRgb(hex) ?: return null
                val oklch = OKLCHMath.rgbToOklch(rgb)
                val achromatic = oklch.c < 1e-4
                return Custom(
                    hue = if (achromatic) 0.0 else normalizeHue(oklch.h),
                    hexOrHue = OKLCHMath.rgbToHex(rgb),
                    isNeutral = achromatic,
                )
            }
        }
    }

    companion object {
        fun parseStored(raw: String?): AccentSelection {
            val trimmed = raw?.trim().orEmpty()
            if (trimmed.isEmpty()) return Preset(AccentPreset.DEFAULT)
            if (AccentPreset.isPresetId(trimmed)) {
                return Preset(AccentPreset.fromId(trimmed))
            }
            return Custom(trimmed)
        }
    }
}

private data class ParsedCustomAccent(
    val hue: Double,
    val isNeutral: Boolean,
)

private fun normalizeHue(hue: Double): Double {
    if (!hue.isFinite()) return AccentPreset.DEFAULT.hue
    val mod = hue % 360.0
    return if (mod < 0.0) mod + 360.0 else mod
}

private fun parseCustomInput(hexOrHue: String): ParsedCustomAccent {
    val trimmed = hexOrHue.trim()
    val numericHue = trimmed.removeSuffix("deg").trim().toDoubleOrNull()
    if (numericHue != null && !trimmed.startsWith("#")) {
        return ParsedCustomAccent(hue = normalizeHue(numericHue), isNeutral = false)
    }
    val rgb = OKLCHMath.hexToRgb(trimmed)
    if (rgb != null) {
        val lch = OKLCHMath.rgbToOklch(rgb)
        val achromatic = lch.c < 1e-4
        return ParsedCustomAccent(
            hue = if (achromatic) 0.0 else normalizeHue(lch.h),
            isNeutral = achromatic,
        )
    }
    return ParsedCustomAccent(hue = AccentPreset.DEFAULT.hue, isNeutral = false)
}
