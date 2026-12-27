package com.mochy.android.designsystem.materials

import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.ClipOp
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.graphics.drawscope.translate
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.Oklch
import kotlin.math.max

/**
 * Hueless shadow and groove elevation tiers matching `--elev-*` in `web/src/shared/theme/palette.ts`.
 *
 * Outer cast tiers (`Elev0`, `Card`, `Elev1`, `Elev2`, `Bubble`, `Notice`, `Peek`) drop to empty
 * when `LocalShowShadow.current == false` (`html.no-shadow`), whereas contact grounding (`Contact`,
 * `Thumb`) and recessed groove bevels (`Well`) remain active.
 */
enum class MochyElevationTier(val isOuterCastShadow: Boolean) {
    /** Slight lift for header glass islands & `PillToggle` active thumb (`--elev-0`). */
    Elev0(isOuterCastShadow = true),
    /** Flat workspace cards (`--elev-card`). */
    Card(isOuterCastShadow = true),
    /** Workspace plates, `.workspace-raised` composer, & `45°` droplet button (`--elev-1`). */
    Elev1(isOuterCastShadow = true),
    /** Floating popovers, bottom dock, & `8.dp`-inset bottom sheets (`--elev-2`). */
    Elev2(isOuterCastShadow = true),
    /** Message bubbles (`--elev-bubble`: halfway between contact and raised). */
    Bubble(isOuterCastShadow = true),
    /** `32.dp` semantic notice capsules (`--elev-notice`). */
    Notice(isOuterCastShadow = true),
    /** Mobile sheet resting over a list (`--elev-peek`). */
    Peek(isOuterCastShadow = true),
    /** Surface-seated controls such as switch knobs (`--elev-contact`). */
    Contact(isOuterCastShadow = false),
    /** Recessed `.glass-thumb` contact shadow inside its groove (`--elev-thumb`). */
    Thumb(isOuterCastShadow = false),
    /** Recessed track groove lit from top-left (`--elev-well`). */
    Well(isOuterCastShadow = false),
}

/** Convenient constant aliases so callers can reference `MochyElevation.Elev2` or `MochyElevation.Bubble`. */
object MochyElevation {
    val Elev0: MochyElevationTier = MochyElevationTier.Elev0
    val Card: MochyElevationTier = MochyElevationTier.Card
    val Elev1: MochyElevationTier = MochyElevationTier.Elev1
    val Elev2: MochyElevationTier = MochyElevationTier.Elev2
    val Bubble: MochyElevationTier = MochyElevationTier.Bubble
    val Notice: MochyElevationTier = MochyElevationTier.Notice
    val Peek: MochyElevationTier = MochyElevationTier.Peek
    val Contact: MochyElevationTier = MochyElevationTier.Contact
    val Thumb: MochyElevationTier = MochyElevationTier.Thumb
    val Well: MochyElevationTier = MochyElevationTier.Well
}

private val LightShadowBase: Color = Oklch(0.20, 0.0, 0.0).toComposeColor()
private val LightBubbleShadowBase: Color = Oklch(0.30, 0.0, 0.0).toComposeColor()

@Composable
fun Modifier.mochyElevation(
    tier: MochyElevationTier,
    shape: Shape = RoundedCornerShape(MochyRadius.Lg),
): Modifier {
    val tokens = MochyTheme.tokens
    val showShadow = MochyTheme.showShadow && tokens.showShadow

    if (tier == MochyElevationTier.Well) {
        return this.mochyRecessedWell(
            shape = shape,
            isDark = tokens.isDark,
            ringColor = if (tokens.isDark) tokens.lineStrong else tokens.line,
        )
    }
    if (tier.isOuterCastShadow && !showShadow) return this
    if (tier == MochyElevationTier.Peek) return this.mochyLeftwardPeekShadow(shape = shape, isDark = tokens.isDark)
    return this.mochyMaskedOuterShadow(tier = tier, shape = shape, isDark = tokens.isDark)
}

internal data class MaskedOuterShadowLayer(
    val offsetYDp: Float,
    val spreadDp: Float,
    val alpha: Float,
)

/**
 * Returns `true` for every outer-cast & contact elevation tier routed through
 * [mochyMaskedOuterShadow] (`ClipOp.Difference` masked outer cast) so translucent surfaces
 * (`RegularMasterGlassNavBar`, `popoverGlass`, `plateGlass`, `noticeGlass`, bubbles, cards,
 * contact knobs, and groove thumbs) receive zero interior shadow bleed.
 */
internal fun usesInteriorMaskedOuterShadow(tier: MochyElevationTier): Boolean = when (tier) {
    MochyElevationTier.Bubble,
    MochyElevationTier.Elev0,
    MochyElevationTier.Card,
    MochyElevationTier.Elev1,
    MochyElevationTier.Elev2,
    MochyElevationTier.Notice,
    MochyElevationTier.Contact,
    MochyElevationTier.Thumb,
    -> true
    MochyElevationTier.Peek,
    MochyElevationTier.Well,
    -> false
}

internal fun resolveMaskedOuterShadowLayers(
    tier: MochyElevationTier,
    isDark: Boolean,
): List<MaskedOuterShadowLayer> = when (tier) {
    MochyElevationTier.Bubble -> listOf(
        MaskedOuterShadowLayer(3.5f, 3.5f, if (isDark) 0.030f else 0.012f),
        MaskedOuterShadowLayer(2.4f, 2.2f, if (isDark) 0.048f else 0.020f),
        MaskedOuterShadowLayer(1.4f, 1.2f, if (isDark) 0.068f else 0.028f),
        MaskedOuterShadowLayer(0.75f, 0.5f, if (isDark) 0.085f else 0.036f),
    )
    MochyElevationTier.Elev0 -> listOf(
        MaskedOuterShadowLayer(2.8f, 3.2f, if (isDark) 0.030f else 0.010f),
        MaskedOuterShadowLayer(2.0f, 2.2f, if (isDark) 0.055f else 0.020f),
        MaskedOuterShadowLayer(1.2f, 1.2f, if (isDark) 0.085f else 0.030f),
        MaskedOuterShadowLayer(0.6f, 0.5f, if (isDark) 0.110f else 0.040f),
    )
    MochyElevationTier.Card -> listOf(
        MaskedOuterShadowLayer(4.8f, 4.5f, if (isDark) 0.028f else 0.010f),
        MaskedOuterShadowLayer(3.2f, 3.0f, if (isDark) 0.052f else 0.018f),
        MaskedOuterShadowLayer(1.8f, 1.6f, if (isDark) 0.075f else 0.026f),
        MaskedOuterShadowLayer(0.8f, 0.6f, if (isDark) 0.095f else 0.032f),
    )
    MochyElevationTier.Elev1 -> listOf(
        MaskedOuterShadowLayer(7.0f, 6.5f, if (isDark) 0.036f else 0.014f),
        MaskedOuterShadowLayer(4.6f, 4.2f, if (isDark) 0.064f else 0.024f),
        MaskedOuterShadowLayer(2.6f, 2.2f, if (isDark) 0.092f else 0.036f),
        MaskedOuterShadowLayer(1.1f, 0.8f, if (isDark) 0.120f else 0.048f),
    )
    MochyElevationTier.Elev2 -> listOf(
        MaskedOuterShadowLayer(10.5f, 9.5f, if (isDark) 0.044f else 0.018f),
        MaskedOuterShadowLayer(6.8f, 6.2f, if (isDark) 0.076f else 0.030f),
        MaskedOuterShadowLayer(3.8f, 3.4f, if (isDark) 0.110f else 0.044f),
        MaskedOuterShadowLayer(1.6f, 1.2f, if (isDark) 0.140f else 0.058f),
    )
    MochyElevationTier.Notice -> listOf(
        MaskedOuterShadowLayer(4.5f, 4.2f, if (isDark) 0.038f else 0.016f),
        MaskedOuterShadowLayer(2.9f, 2.7f, if (isDark) 0.068f else 0.028f),
        MaskedOuterShadowLayer(1.6f, 1.4f, if (isDark) 0.098f else 0.042f),
        MaskedOuterShadowLayer(0.75f, 0.5f, if (isDark) 0.125f else 0.054f),
    )
    MochyElevationTier.Contact -> listOf(
        MaskedOuterShadowLayer(1.5f, 1.5f, if (isDark) 0.045f else 0.010f),
        MaskedOuterShadowLayer(1.0f, 0.9f, if (isDark) 0.075f else 0.018f),
        MaskedOuterShadowLayer(0.5f, 0.4f, if (isDark) 0.100f else 0.024f),
    )
    MochyElevationTier.Thumb -> listOf(
        MaskedOuterShadowLayer(1.6f, 1.6f, if (isDark) 0.055f else 0.015f),
        MaskedOuterShadowLayer(1.0f, 1.0f, if (isDark) 0.100f else 0.030f),
        MaskedOuterShadowLayer(0.5f, 0.4f, if (isDark) 0.140f else 0.045f),
    )
    MochyElevationTier.Peek,
    MochyElevationTier.Well,
    -> emptyList()
}

private data class CachedShadowStep(
    val path: Path,
    val color: Color,
    val offsetYPx: Float,
    val strokeWidthPx: Float,
)

/**
 * GPU hardware-safe interior-masked outer cast shadow. Draws alpha-stepped expanded outlines
 * strictly outside [shape] via [ClipOp.Difference] so translucent hosts receive zero interior
 * shadow bleed across all Android API levels without software-layer fallback.
 */
private fun Modifier.mochyMaskedOuterShadow(
    tier: MochyElevationTier,
    shape: Shape,
    isDark: Boolean,
): Modifier = this.drawWithCache {
    if (size.width <= 0f || size.height <= 0f) return@drawWithCache onDrawWithContent { drawContent() }
    val layers = resolveMaskedOuterShadowLayers(tier = tier, isDark = isDark)
    if (layers.isEmpty()) return@drawWithCache onDrawWithContent { drawContent() }

    val baseColor = when {
        isDark || tier == MochyElevationTier.Thumb -> Color.Black
        tier == MochyElevationTier.Bubble -> LightBubbleShadowBase
        else -> LightShadowBase
    }
    val outline = shape.createOutline(size, layoutDirection, this)
    val interiorMaskPath = Path().apply {
        when (outline) {
            is Outline.Rectangle -> addRect(outline.rect)
            is Outline.Rounded -> addRoundRect(outline.roundRect)
            is Outline.Generic -> addPath(outline.path)
        }
    }
    val steps = layers.map { layer ->
        val s = layer.spreadDp.dp.toPx()
        val dy = layer.offsetYDp.dp.toPx()
        val color = baseColor.copy(alpha = layer.alpha)
        when (outline) {
            is Outline.Rounded -> {
                val rr = outline.roundRect
                val expanded = Path().apply {
                    addRoundRect(
                        RoundRect(
                            rr.left - s, rr.top - s + dy, rr.right + s, rr.bottom + s + dy,
                            CornerRadius(rr.topLeftCornerRadius.x + s, rr.topLeftCornerRadius.y + s),
                            CornerRadius(rr.topRightCornerRadius.x + s, rr.topRightCornerRadius.y + s),
                            CornerRadius(rr.bottomRightCornerRadius.x + s, rr.bottomRightCornerRadius.y + s),
                            CornerRadius(rr.bottomLeftCornerRadius.x + s, rr.bottomLeftCornerRadius.y + s),
                        ),
                    )
                }
                CachedShadowStep(expanded, color, 0f, 0f)
            }
            is Outline.Rectangle -> {
                val r = outline.rect
                val expanded = Path().apply {
                    addRoundRect(RoundRect(r.left - s, r.top - s + dy, r.right + s, r.bottom + s + dy, CornerRadius(s, s)))
                }
                CachedShadowStep(expanded, color, 0f, 0f)
            }
            is Outline.Generic -> CachedShadowStep(outline.path, color, dy, s * 2f)
        }
    }

    onDrawWithContent {
        clipPath(path = interiorMaskPath, clipOp = ClipOp.Difference) {
            steps.forEach { step ->
                if (step.strokeWidthPx > 0f) {
                    translate(top = step.offsetYPx) {
                        drawPath(path = step.path, color = step.color)
                        drawPath(path = step.path, color = step.color, style = Stroke(width = step.strokeWidthPx))
                    }
                } else {
                    drawPath(path = step.path, color = step.color)
                }
            }
        }
        drawContent()
    }
}

private fun Modifier.mochyLeftwardPeekShadow(shape: Shape, isDark: Boolean): Modifier = this.drawWithCache {
    val shadowWidthPx = 32.dp.toPx()
    val shadowAlpha = if (isDark) 0.50f else 0.14f
    val baseColor = if (isDark) Color.Black else LightShadowBase
    val outline = shape.createOutline(size, layoutDirection, this)
    val radiusPx = when (outline) {
        is Outline.Rounded -> outline.roundRect.topLeftCornerRadius.x.coerceAtLeast(0f)
        else -> 0f
    }
    // GPU-friendly soft horizontal alpha gradient cast to the left of the peeking panel.
    val shadowBrush = Brush.horizontalGradient(
        0.0f to Color.Transparent,
        0.45f to baseColor.copy(alpha = shadowAlpha * 0.22f),
        0.78f to baseColor.copy(alpha = shadowAlpha * 0.60f),
        1.0f to baseColor.copy(alpha = shadowAlpha),
        startX = -shadowWidthPx,
        endX = 0f,
    )
    val hairlinePx = 0.5.dp.toPx()
    val edgeColor = baseColor.copy(alpha = shadowAlpha * 0.45f)
    val insetY = (radiusPx * 0.35f).coerceAtMost(size.height * 0.15f)
    val stripHeight = (size.height - insetY * 2f).coerceAtLeast(0f)

    onDrawWithContent {
        if (stripHeight > 0f && shadowWidthPx > 0f) {
            drawRect(shadowBrush, Offset(-shadowWidthPx, insetY), Size(shadowWidthPx, stripHeight))
            drawRect(edgeColor, Offset(-hairlinePx, insetY), Size(hairlinePx, stripHeight))
        }
        drawContent()
    }
}

private fun Modifier.mochyRecessedWell(shape: Shape, isDark: Boolean, ringColor: Color): Modifier = this.drawWithCache {
    val hairlinePx = 0.5.dp.toPx()
    val shadeBandPx = 3.dp.toPx()
    if (size.width <= hairlinePx * 2f || size.height <= hairlinePx * 2f) {
        return@drawWithCache onDrawWithContent { drawContent() }
    }
    val topShade = Color.Black.copy(alpha = if (isDark) 0.38f else 0.12f)
    val bottomLip = Color.White.copy(alpha = if (isDark) 0.08f else 0.68f)
    val innerShadeBrush = Brush.verticalGradient(
        0f to topShade,
        (shadeBandPx / max(size.height, 1f)).coerceIn(0.05f, 0.45f) to Color.Transparent,
        0.85f to Color.Transparent,
        1f to bottomLip,
    )
    val outline = shape.createOutline(size, layoutDirection, this)
    val clipPath = Path().apply {
        when (outline) {
            is Outline.Rectangle -> addRect(outline.rect)
            is Outline.Rounded -> addRoundRect(outline.roundRect)
            is Outline.Generic -> addPath(outline.path)
        }
    }
    val ringPath = when (outline) {
        is Outline.Rounded -> {
            val half = hairlinePx * 0.5f
            val rr = outline.roundRect
            Path().apply {
                addRoundRect(
                    RoundRect(
                        rr.left + half, rr.top + half, rr.right - half, rr.bottom - half,
                        CornerRadius(max(0f, rr.topLeftCornerRadius.x - half), max(0f, rr.topLeftCornerRadius.y - half)),
                        CornerRadius(max(0f, rr.topRightCornerRadius.x - half), max(0f, rr.topRightCornerRadius.y - half)),
                        CornerRadius(max(0f, rr.bottomRightCornerRadius.x - half), max(0f, rr.bottomRightCornerRadius.y - half)),
                        CornerRadius(max(0f, rr.bottomLeftCornerRadius.x - half), max(0f, rr.bottomLeftCornerRadius.y - half)),
                    ),
                )
            }
        }
        else -> clipPath
    }
    val ringStroke = Stroke(width = hairlinePx)

    onDrawWithContent {
        drawContent()
        clipPath(clipPath) {
            drawRect(brush = innerShadeBrush, topLeft = Offset.Zero, size = size)
            drawPath(path = ringPath, color = ringColor, style = ringStroke)
        }
    }
}
