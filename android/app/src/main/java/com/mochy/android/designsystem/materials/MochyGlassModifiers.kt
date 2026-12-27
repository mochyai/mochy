package com.mochy.android.designsystem.materials

import android.graphics.ColorMatrix
import android.graphics.ColorMatrixColorFilter
import android.graphics.RenderEffect
import android.graphics.Shader
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.asComposeRenderEffect
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Canonical backdrop blur + saturation profiles from `web/docs/design-system.md` §5.
 * Business screens must use these four material tiers rather than ad-hoc `blur(...)` values.
 */
enum class MochyGlassBlurTier(
    val blurRadius: Dp,
    val lightSaturation: Float,
    val darkSaturation: Float,
) {
    /** Tier 1 & 2 (`textGlass`, `islandGlass`): `blur(10px) saturate(1.70 / 1.55)`. */
    Island(blurRadius = 10.dp, lightSaturation = 1.70f, darkSaturation = 1.55f),

    /** Tier 3 (`popoverGlass`, `FloatingGlassDock`, `MochySheetScaffold`): `blur(20px) saturate(1.25 / 1.15)`. */
    Popover(blurRadius = 20.dp, lightSaturation = 1.25f, darkSaturation = 1.15f),

    /** Tier 4 (`plateGlass` workspace panes): `blur(20px) saturate(1.08 / 1.04)`. */
    Plate(blurRadius = 20.dp, lightSaturation = 1.08f, darkSaturation = 1.04f),

    /** Sibling modal scrim (`dialogBackdrop`): `blur(4px)`. */
    Scrim(blurRadius = 4.dp, lightSaturation = 1.0f, darkSaturation = 1.0f),
}

internal fun buildMochyBlurRenderEffect(
    radiusPx: Float,
    saturation: Float,
): androidx.compose.ui.graphics.RenderEffect {
    val blur = RenderEffect.createBlurEffect(radiusPx, radiusPx, Shader.TileMode.CLAMP)
    return if (saturation != 1.0f) {
        val matrix = ColorMatrix().apply { setSaturation(saturation) }
        RenderEffect.createChainEffect(RenderEffect.createColorFilterEffect(ColorMatrixColorFilter(matrix)), blur)
            .asComposeRenderEffect()
    } else {
        blur.asComposeRenderEffect()
    }
}

/**
 * Applies Android 15/16 GPU `RenderEffect` blur + saturation boost onto a background/backdrop
 * layer (`GraphicsLayer` / sibling scrim), automatically disabling itself when
 * `LocalReducedTransparency.current == true`. Never attach directly to a foreground text container.
 */
@Composable
fun Modifier.mochyBackdropBlurEffect(
    tier: MochyGlassBlurTier,
    enabled: Boolean = true,
): Modifier {
    if (!enabled || MochyTheme.reducedTransparency) return this
    val isDark = MochyTheme.tokens.isDark
    val density = LocalDensity.current
    val radiusPx = with(density) { tier.blurRadius.toPx() }
    if (!radiusPx.isFinite() || radiusPx <= 0f) return this
    val saturation = if (isDark) tier.darkSaturation else tier.lightSaturation
    val composeEffect = remember(radiusPx, saturation) {
        buildMochyBlurRenderEffect(radiusPx, saturation)
    }

    return this.graphicsLayer {
        renderEffect = composeEffect
    }
}

/**
 * Tier 1 — Frameless feathered text glass (`.text-glass`) for bare labels over scrolling messages.
 * Falls back to opaque `tokens.plateSolid` (`alpha = 1.0f`, plus `1.dp tokens.lineStrong` contour in
 * dark mode) when `LocalReducedTransparency.current == true`.
 */
@Composable
fun Modifier.textGlass(
    shape: Shape = RoundedCornerShape(22.dp),
    featherAlpha: Float = 1f,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val clampedAlpha = featherAlpha.coerceIn(0f, 1f)

    if (reducedTransparency) {
        return this
            .clip(shape)
            .background(tokens.plateSolid.copy(alpha = 1f), shape)
            .mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
    }

    val centerTint = tokens.plate.copy(alpha = (tokens.plate.alpha * 0.45f * clampedAlpha).coerceIn(0f, 1f))
    return this.drawBehind {
        if (size.width > 0f && size.height > 0f && clampedAlpha > 0f) {
            val brush = Brush.radialGradient(
                0.0f to centerTint,
                0.65f to centerTint.copy(alpha = centerTint.alpha * 0.55f),
                1.0f to Color.Transparent,
                center = Offset(size.width * 0.5f, size.height * 0.5f),
                radius = maxOf(size.width, size.height) * 0.55f,
            )
            drawRect(brush = brush)
        }
    }
}

/**
 * Tier 2 — Floating capsule / circular glass island (`.workspace-island`, `44.dp` chat header modules).
 * Samples the live sibling backdrop with GPU blur + saturation when available. Falls back to opaque
 * `tokens.islandActiveSolid` / `tokens.raisedSolid` (`alpha = 1.0f`, plus `1.dp tokens.lineStrong` in
 * dark mode) under reduced transparency.
 */
@Composable
fun Modifier.islandGlass(
    shape: Shape = CircleShape,
    active: Boolean = false,
    hovered: Boolean = false,
    drawRim: Boolean = true,
    elevation: MochyElevationTier? = MochyElevation.Elev0,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val fill = when {
        reducedTransparency && active -> tokens.islandActiveSolid.copy(alpha = 1f)
        reducedTransparency -> tokens.raisedSolid.copy(alpha = 1f)
        active -> tokens.islandActive
        hovered -> tokens.islandHover
        else -> tokens.island
    }
    return this
        .let { mod -> if (elevation != null) mod.mochyElevation(elevation, shape) else mod }
        .mochySampledBackdrop(shape = shape, tier = MochyGlassBlurTier.Island)
        .clip(shape)
        .background(fill, shape)
        .let { mod ->
            if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Standard, enabled = drawRim)
            }
        }
}

/**
 * Tier 3 — Multi-line readable floating popover / bottom dock / `8.dp`-inset bottom sheet (`.workspace-popover`).
 * Samples the live sibling backdrop with GPU blur + saturation when available. When
 * `highOcclusionModal == true` (overlay master drawers, confirm/input dialogs) or under reduced
 * transparency, fills with 100% opaque `tokens.raisedSolid` (`alpha = 1.0f`) to eliminate ghosting.
 */
@Composable
fun Modifier.popoverGlass(
    shape: Shape = RoundedCornerShape(MochyRadius.Lg),
    highOcclusionModal: Boolean = false,
    drawRim: Boolean = true,
    elevation: MochyElevationTier? = MochyElevation.Elev2,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val fill = when {
        reducedTransparency || highOcclusionModal -> tokens.raisedSolid.copy(alpha = 1f)
        else -> tokens.popoverGlass
    }
    return this
        .let { mod -> if (elevation != null) mod.mochyElevation(elevation, shape) else mod }
        .let { mod ->
            if (!highOcclusionModal) mod.mochySampledBackdrop(shape = shape, tier = MochyGlassBlurTier.Popover) else mod
        }
        .clip(shape)
        .background(fill, shape)
        .let { mod ->
            if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Standard, enabled = drawRim)
            }
        }
}

/**
 * Tier 4 — Workspace pane glass plate (`.workspace-material`, `tokens.plate` `0.72f / 0.72f`).
 * Samples the live sibling backdrop when outside the recording host. Falls back to opaque
 * `tokens.plateSolid` (`alpha = 1.0f`, plus `1.dp tokens.lineStrong` in dark mode) under reduced transparency.
 */
@Composable
fun Modifier.plateGlass(
    shape: Shape = RoundedCornerShape(MochyRadius.Xxl),
    drawRim: Boolean = true,
    elevation: MochyElevationTier? = MochyElevation.Elev1,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val fill = if (reducedTransparency) tokens.plateSolid.copy(alpha = 1f) else tokens.plate
    return this
        .let { mod -> if (elevation != null) mod.mochyElevation(elevation, shape) else mod }
        .mochySampledBackdrop(shape = shape, tier = MochyGlassBlurTier.Plate)
        .clip(shape)
        .background(fill, shape)
        .let { mod ->
            if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Standard, enabled = drawRim)
            }
        }
}

/**
 * Non-blurred `.workspace-raised` composer surface (`0.94f` opacity, NEVER blurred so anchored
 * popovers above it never inherit a nested backdrop root). Focused state switches the 135° rim
 * to `1.dp tokens.mark` + `3.dp tokens.fill1` outer halo.
 */
@Composable
fun Modifier.workspaceRaised(
    shape: Shape = RoundedCornerShape(MochyRadius.Xl),
    focused: Boolean = false,
    drawRim: Boolean = true,
    elevation: MochyElevationTier? = MochyElevation.Elev1,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val fill = if (reducedTransparency) tokens.raisedSolid.copy(alpha = 1f) else tokens.raised
    return this
        .let { mod -> if (elevation != null) mod.mochyElevation(elevation, shape) else mod }
        .let { mod -> if (focused) mod.mochyOuterFocusHalo(shape = shape, haloColor = tokens.fill1, haloWidth = 3.dp) else mod }
        .clip(shape)
        .background(fill, shape)
        .let { mod ->
            if (focused) {
                mod.border(width = 1.dp, color = tokens.mark, shape = shape)
            } else if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Standard, enabled = drawRim)
            }
        }
}

/**
 * Tinted semantic `ChatHeaderNotice` capsule (`noticeGlass` + semantic `*Soft` + top-left `Notice` rim + `Elev.Notice`).
 * Under reduced transparency, falls back to opaque `tokens.plateSolid` (`alpha = 1.0f`) with a crisp
 * `1.dp tokens.lineStrong` contour in dark mode.
 */
@Composable
fun Modifier.noticeGlass(
    statusSoftColor: Color,
    shape: Shape = CircleShape,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val baseFill = if (reducedTransparency) tokens.plateSolid.copy(alpha = 1f) else tokens.noticeGlass
    return this
        .mochyElevation(MochyElevation.Notice, shape)
        .mochySampledBackdrop(shape = shape, tier = MochyGlassBlurTier.Island)
        .clip(shape)
        .background(baseFill, shape)
        .background(statusSoftColor, shape)
        .let { mod ->
            if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Notice)
            }
        }
}

private fun Modifier.mochyDarkOpaqueContour(
    shape: Shape,
    isDark: Boolean,
    color: Color,
): Modifier = if (isDark) border(width = 1.dp, color = color, shape = shape) else this

/**
 * Recessed hueless selector groove (`tokens.glassTrack` + `MochyElevation.Well` top-left inner bevel).
 */
@Composable
fun Modifier.glassTrack(
    shape: Shape = CircleShape,
): Modifier {
    val tokens = MochyTheme.tokens
    return this
        .clip(shape)
        .background(tokens.glassTrack, shape)
        .mochyElevation(MochyElevation.Well, shape)
}

/**
 * Frosted `.glass-thumb` seated flush inside a `glassTrack` (`tokens.glassThumb` / `glassThumbHover` +
 * `Thumb` 135° fading specular chamfer + `MochyElevation.Thumb`). Falls back to `tokens.raisedSolid`
 * under reduced transparency.
 */
@Composable
fun Modifier.glassThumb(
    shape: Shape = CircleShape,
    hovered: Boolean = false,
): Modifier {
    val tokens = MochyTheme.tokens
    val reducedTransparency = MochyTheme.reducedTransparency
    val fill = when {
        reducedTransparency -> tokens.raisedSolid.copy(alpha = 1f)
        hovered -> tokens.glassThumbHover
        else -> tokens.glassThumb
    }
    return this
        .mochyElevation(MochyElevation.Thumb, shape)
        .clip(shape)
        .background(fill, shape)
        .let { mod ->
            if (reducedTransparency) {
                mod.mochyDarkOpaqueContour(shape = shape, isDark = tokens.isDark, color = tokens.lineStrong)
            } else {
                mod.mochySpecularRim(shape = shape, style = MochyRimStyle.Thumb)
            }
        }
}

internal fun Modifier.mochyOuterFocusHalo(
    shape: Shape,
    haloColor: Color,
    haloWidth: Dp = 3.dp,
): Modifier = this.drawBehind {
    val strokePx = haloWidth.toPx()
    if (strokePx <= 0f || size.width <= 0f || size.height <= 0f) return@drawBehind
    val half = strokePx * 0.5f
    val outline = shape.createOutline(size, layoutDirection, this)
    when (outline) {
        is Outline.Rectangle -> drawRect(
            color = haloColor,
            topLeft = Offset(-half, -half),
            size = Size(size.width + strokePx, size.height + strokePx),
            style = Stroke(width = strokePx),
        )
        is Outline.Rounded -> {
            val rr = outline.roundRect
            val path = Path().apply {
                addRoundRect(
                    RoundRect(
                        left = rr.left - half,
                        top = rr.top - half,
                        right = rr.right + half,
                        bottom = rr.bottom + half,
                        topLeftCornerRadius = CornerRadius(rr.topLeftCornerRadius.x + half, rr.topLeftCornerRadius.y + half),
                        topRightCornerRadius = CornerRadius(rr.topRightCornerRadius.x + half, rr.topRightCornerRadius.y + half),
                        bottomRightCornerRadius = CornerRadius(rr.bottomRightCornerRadius.x + half, rr.bottomRightCornerRadius.y + half),
                        bottomLeftCornerRadius = CornerRadius(rr.bottomLeftCornerRadius.x + half, rr.bottomLeftCornerRadius.y + half),
                    ),
                )
            }
            drawPath(path = path, color = haloColor, style = Stroke(width = strokePx))
        }
        is Outline.Generic -> drawPath(path = outline.path, color = haloColor, style = Stroke(width = strokePx * 2f))
    }
}
