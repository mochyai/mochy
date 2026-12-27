package com.mochy.android.designsystem.brands

import androidx.compose.ui.graphics.Color

/** Normalized SVG `viewBox` (`minX minY width height`) for either `tile` or `avatar` framing. */
data class BrandViewBox(
    val minX: Float,
    val minY: Float,
    val width: Float,
    val height: Float,
)

/** Fill paint for a single SVG layer in user-space coordinates. */
sealed interface BrandPaint {
    data class Solid(val color: Color) : BrandPaint

    data class LinearGradient(
        val startX: Float,
        val startY: Float,
        val endX: Float,
        val endY: Float,
        val stops: List<Pair<Float, Color>>,
    ) : BrandPaint

    data class RadialGradient(
        val centerX: Float,
        val centerY: Float,
        val radius: Float,
        val stops: List<Pair<Float, Color>>,
    ) : BrandPaint
}

/** One vector layer inside a [BrandSvgSpec]. */
data class BrandLayer(
    val d: String,
    val paint: BrandPaint,
    val evenOdd: Boolean = false,
)

/**
 * Complete theme-resolved brand vector specification for one [ModelVendor]
 * (`web/src/assets/logo_*.svg` + `web/src/assets/styles/tokens/brand-tokens.css`).
 */
data class BrandSvgSpec(
    val vendor: ModelVendor,
    val tileViewBox: BrandViewBox,
    val avatarViewBox: BrandViewBox,
    val groundColor: Color,
    val hasOwnGround: Boolean,
    val layers: List<BrandLayer>,
)

/**
 * Exact Ottosson OKLCH -> sRGB brand palette constants from
 * `web/src/assets/styles/tokens/brand-tokens.css`.
 */
internal object BrandColorTokens {
    val PaperLight = Color(0xFFFFFFFF)
    val PaperDark = Color(0xFF303030)

    val MonoFgLight = Color(0xFF151516)
    val MonoFgDark = Color(0xFFF4F4F6)

    val White = Color(0xFFFFFFFF)
    val Black = Color(0xFF000000)

    val MochyGroundLight = Color(0xFF111113)
    /** Exact sRGB conversion of `--brand-zhipu-ground: oklch(0.2931 0 0)`. */
    val ZhipuGroundLight = Color(0xFF2C2C2C)
    val XiaomiGround = Color(0xFFFF6900)
    val OpenRouterGroundLight = Color(0xFF03080A)
    val OpenRouterFg = Color(0xFFC8FF04)
    val AiHubMixGround = Color(0xFF006FFB)

    val ClaudeFgLight = Color(0xFFD97757)
    val ClaudeFgDark = Color(0xFFEB8A6B)

    val DeepseekFgLight = Color(0xFF4D6BFE)
    val DeepseekFgDark = Color(0xFF819FFE)

    val QwenFgLight = Color(0xFF082DFF)
    val QwenFgDark = Color(0xFF78A1FD)

    val ZhipuFgLight = Color(0xFF3859FF)
    val ZhipuFgDark = Color(0xFF7EA0FE)

    val SiliconFlowFgLight = Color(0xFF6E29F5)
    val SiliconFlowFgDark = Color(0xFFA193FE)

    fun paper(isDark: Boolean): Color = if (isDark) PaperDark else PaperLight
    fun monoFg(isDark: Boolean): Color = if (isDark) MonoFgDark else MonoFgLight
}

object BrandSvgCatalog {
    fun spec(vendor: ModelVendor, isDark: Boolean): BrandSvgSpec =
        BrandSvgPathsA.spec(vendor, isDark)
            ?: BrandSvgPathsB.spec(vendor, isDark)
            ?: BrandSvgPathsC.spec(vendor, isDark)
            ?: error("Missing BrandSvgSpec for $vendor")
}
