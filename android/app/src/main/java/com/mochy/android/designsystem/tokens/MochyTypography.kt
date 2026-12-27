package com.mochy.android.designsystem.tokens

import androidx.compose.runtime.Immutable
import androidx.compose.ui.text.ExperimentalTextApi
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.Font
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontVariation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import com.mochy.android.R

/**
 * Bundled self-hosted Plus Jakarta Sans Variable typography scale (`W200..W800` normal & true italic)
 * with mandatory ligature suppression (`liga 0, clig 0, calt 0`) across every single `TextStyle`.
 */
object MochyFontFeatureSettings {
    const val NO_LIGATURES: String = "liga 0, clig 0, calt 0"
    const val NO_LIGATURES_TABULAR: String = "liga 0, clig 0, calt 0, tnum 1"

    fun enforce(style: TextStyle, tabularNums: Boolean = false): TextStyle {
        val current = style.fontFeatureSettings.orEmpty()
        val wantsTabular = tabularNums || current.contains("tnum")
        val target = if (wantsTabular) NO_LIGATURES_TABULAR else NO_LIGATURES
        return if (style.fontFeatureSettings == target) style else style.copy(fontFeatureSettings = target)
    }
}

const val NO_LIGATURES: String = MochyFontFeatureSettings.NO_LIGATURES
const val NO_LIGATURES_TABULAR: String = MochyFontFeatureSettings.NO_LIGATURES_TABULAR

private val VARIABLE_WEIGHTS: List<FontWeight> = listOf(
    FontWeight.W200,
    FontWeight.W300,
    FontWeight.W400,
    FontWeight.W500,
    FontWeight.W600,
    FontWeight.W700,
    FontWeight.W800,
)

/**
 * Self-hosted ligature-stripped Plus Jakarta Sans variable font family (`200..800` + true Italic).
 * Missing CJK glyphs automatically fall back to Android's system Noto Sans CJK SC (`400/500/600`).
 */
@OptIn(ExperimentalTextApi::class)
val PlusJakartaSansFamily: FontFamily = FontFamily(
    VARIABLE_WEIGHTS.flatMap { weight ->
        val settings = FontVariation.Settings(FontVariation.weight(weight.weight))
        listOf(
            Font(
                resId = R.font.plus_jakarta_sans_variable,
                weight = weight,
                style = FontStyle.Normal,
                variationSettings = settings,
            ),
            Font(
                resId = R.font.plus_jakarta_sans_italic_variable,
                weight = weight,
                style = FontStyle.Italic,
                variationSettings = settings,
            ),
        )
    },
)

/**
 * Complete Mochy typography hierarchy matching `web/src/assets/styles/tokens/design-tokens.css`
 * and `docs/android-ui-spec.md` §3.1. Intermediate weights (such as 450) are never used.
 */
@Immutable
data class MochyTypography(
    /** `24.sp / 32.sp`, SemiBold 600 — large display numbers & Markdown H1. */
    val display2XL: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.SemiBold,
        fontSize = 24.sp,
        lineHeight = 32.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `20.sp / 28.sp`, SemiBold 600 — sidebar top title (`-0.5.sp` tracking at callsite) & Markdown H2. */
    val displayXL: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.SemiBold,
        fontSize = 20.sp,
        lineHeight = 28.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `18.sp / 26.sp`, Medium 500 — `52.dp` `MochyPageHeader` page title. */
    val pageTitle: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 18.sp,
        lineHeight = 26.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `16.sp / 24.sp`, Medium 500 — dialogs, sheets, drawers, session panel & section titles. */
    val heading: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 16.sp,
        lineHeight = 24.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `16.sp / 24.sp`, SemiBold 600 — Markdown H3. */
    val headingSemiBold: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.SemiBold,
        fontSize = 16.sp,
        lineHeight = 24.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `14.sp / 22.sp`, Normal 400 — chat bubble prose, composer input, settings row labels, compact sidebar rows. */
    val body: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Normal,
        fontSize = 14.sp,
        lineHeight = 22.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `14.sp / 22.sp`, Medium 500 — buttons, standard sidebar titles, chat header capsule title, base-12 block titles. */
    val bodyMedium: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 14.sp,
        lineHeight = 22.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `13.sp / 20.sp`, Normal 400, Monospace — inline code identifiers optically sized to match `14.sp` prose. */
    val code: TextStyle = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Normal,
        fontSize = 13.sp,
        lineHeight = 20.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `12.sp / 18.sp`, Normal 400, Monospace — `.tool-code-well`, unified diffs, and fenced code blocks. */
    val codeSmall: TextStyle = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Normal,
        fontSize = 12.sp,
        lineHeight = 18.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `12.sp / 16.sp`, Normal 400 — base-14 row subtitles/previews and base-12 tool/reasoning/popover body. */
    val caption: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Normal,
        fontSize = 12.sp,
        lineHeight = 16.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `12.sp / 16.sp`, Medium 500 — header islands, `MochyPillToggle`, `.ms-link`, sender & responder labels. */
    val captionMedium: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 12.sp,
        lineHeight = 16.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `11.sp / 16.sp`, Normal 400 — base-12 auxiliary notes, badges/chips, unselected dock labels. */
    val meta: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Normal,
        fontSize = 11.sp,
        lineHeight = 16.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `11.sp / 16.sp`, Medium 500 — selected dock labels and compact status pills. */
    val metaMedium: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 11.sp,
        lineHeight = 16.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `11.sp / 12.sp`, Normal 400 — compact floating glass dock unselected label. */
    val dockLabel: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Normal,
        fontSize = 11.sp,
        lineHeight = 12.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `11.sp / 12.sp`, Medium 500 — compact floating glass dock selected label. */
    val dockLabelMedium: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 11.sp,
        lineHeight = 12.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
    /** `11.sp / 16.sp`, Normal 400, Monospace, `0.22.sp` tracking, tabular digits — tool elapsed timers & usage figures. */
    val metaMono: TextStyle = TextStyle(
        fontFamily = FontFamily.Monospace,
        fontWeight = FontWeight.Normal,
        fontSize = 11.sp,
        lineHeight = 16.sp,
        letterSpacing = 0.22.sp,
        fontFeatureSettings = NO_LIGATURES_TABULAR,
    ),
    /** `10.sp / 16.sp`, Medium 500 — compact tags next to icons, `"N枝"` branch chips, and popover sub-status lines. */
    val labelSm: TextStyle = TextStyle(
        fontFamily = PlusJakartaSansFamily,
        fontWeight = FontWeight.Medium,
        fontSize = 10.sp,
        lineHeight = 16.sp,
        fontFeatureSettings = NO_LIGATURES,
    ),
) {
    /**
     * Empty-screen poster greeting title (`text-display`): interpolates linearly from `32.sp/40.sp`
     * at `<= 390.dp` to `44.sp/52.sp` at `>= 690.dp`, keeping `lineHeight = fontSize + 8.sp` and Medium 500.
     */
    fun displayPoster(containerWidthDp: Float): TextStyle {
        val t = ((containerWidthDp - 390f) / 300f).coerceIn(0f, 1f)
        val sizeSp = 32f + 12f * t
        return TextStyle(
            fontFamily = PlusJakartaSansFamily,
            fontWeight = FontWeight.Medium,
            fontSize = sizeSp.sp,
            lineHeight = (sizeSp + 8f).sp,
            fontFeatureSettings = NO_LIGATURES,
        )
    }

    /** Enumerates every static and representative dynamic `TextStyle` for contract testing. */
    fun allNamedStyles(): List<Pair<String, TextStyle>> = listOf(
        "displayPoster(390)" to displayPoster(390f),
        "displayPoster(540)" to displayPoster(540f),
        "displayPoster(690)" to displayPoster(690f),
        "display2XL" to display2XL,
        "displayXL" to displayXL,
        "pageTitle" to pageTitle,
        "heading" to heading,
        "headingSemiBold" to headingSemiBold,
        "body" to body,
        "bodyMedium" to bodyMedium,
        "code" to code,
        "codeSmall" to codeSmall,
        "caption" to caption,
        "captionMedium" to captionMedium,
        "meta" to meta,
        "metaMedium" to metaMedium,
        "dockLabel" to dockLabel,
        "dockLabelMedium" to dockLabelMedium,
        "metaMono" to metaMono,
        "labelSm" to labelSm,
    )

    companion object {
        val Default: MochyTypography = MochyTypography()
    }
}
