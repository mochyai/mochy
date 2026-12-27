package com.mochy.android.designsystem.materials

import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.RoundRect
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Outline
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipPath
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens
import kotlin.math.max

/**
 * Directional `1.dp` specular chamfer profiles matching `workspace-material.css` and `palette.ts`.
 */
enum class MochyRimStyle {
    /** Continuous 135° glass cut-edge (`specStart` 0% -> `specMid` 45% -> `rimFar` 100%). */
    Standard,

    /** Recessed `.glass-thumb` 135° bevel fading toward bottom-right so the thumb sits flush. */
    Thumb,

    /** `ChatHeaderNotice` top-left specular highlight fading to `0f` by 48% (`--notice-rim`). */
    Notice,
}

/**
 * Paints an inset `1.dp` continuous directional specular rim on top of the surface content
 * (mirroring CSS `::after` `padding: 1px; mask-composite: exclude` without shifting layout or
 * exposing a double outer contour).
 */
@Composable
fun Modifier.mochySpecularRim(
    shape: Shape,
    style: MochyRimStyle = MochyRimStyle.Standard,
    strokeWidth: Dp = 1.dp,
    enabled: Boolean = true,
): Modifier {
    if (!enabled) return this
    val tokens = MochyTheme.tokens

    return this.drawWithCache {
        val strokePx = strokeWidth.toPx()
        val w = size.width
        val h = size.height
        if (w <= strokePx || h <= strokePx || strokePx <= 0f) {
            return@drawWithCache onDrawWithContent { drawContent() }
        }

        val brush = buildRimBrush(style = style, tokens = tokens, width = w, height = h)
        val outline = shape.createOutline(size = size, layoutDirection = layoutDirection, density = this)
        val half = strokePx * 0.5f

        when (outline) {
            is Outline.Rectangle -> {
                val topLeft = Offset(half, half)
                val rectSize = Size(w - strokePx, h - strokePx)
                val stroke = Stroke(width = strokePx)
                onDrawWithContent {
                    drawContent()
                    drawRect(brush = brush, topLeft = topLeft, size = rectSize, style = stroke)
                }
            }
            is Outline.Rounded -> {
                val rr = outline.roundRect
                val insetRect = RoundRect(
                    left = rr.left + half,
                    top = rr.top + half,
                    right = rr.right - half,
                    bottom = rr.bottom - half,
                    topLeftCornerRadius = rr.topLeftCornerRadius.insetBy(half),
                    topRightCornerRadius = rr.topRightCornerRadius.insetBy(half),
                    bottomRightCornerRadius = rr.bottomRightCornerRadius.insetBy(half),
                    bottomLeftCornerRadius = rr.bottomLeftCornerRadius.insetBy(half),
                )
                val rimPath = Path().apply { addRoundRect(insetRect) }
                val stroke = Stroke(width = strokePx)
                onDrawWithContent {
                    drawContent()
                    drawPath(path = rimPath, brush = brush, style = stroke)
                }
            }
            is Outline.Generic -> {
                val clip = outline.path
                val stroke = Stroke(width = strokePx * 2f)
                onDrawWithContent {
                    drawContent()
                    clipPath(clip) {
                        drawPath(path = clip, brush = brush, style = stroke)
                    }
                }
            }
        }
    }
}

private fun buildRimBrush(
    style: MochyRimStyle,
    tokens: MochyTokens,
    width: Float,
    height: Float,
): Brush {
    // Exact CSS `135deg` projection endpoints so (0, 0) sits at 0% and (width, height) sits at 100%.
    val spanQuarter = (width + height) * 0.25f
    val start135 = Offset(width * 0.5f - spanQuarter, height * 0.5f - spanQuarter)
    val end135 = Offset(width * 0.5f + spanQuarter, height * 0.5f + spanQuarter)
    val transparentWhite = Color.White.copy(alpha = 0f)

    return when (style) {
        MochyRimStyle.Standard -> Brush.linearGradient(
            0.00f to tokens.specularTop,
            0.45f to tokens.specularMid,
            1.00f to tokens.specularBottom,
            start = start135,
            end = end135,
        )
        MochyRimStyle.Thumb -> if (tokens.isDark) {
            Brush.linearGradient(
                0.00f to tokens.specularTop,
                0.42f to Color.White.copy(alpha = 0.045f),
                0.76f to transparentWhite,
                1.00f to transparentWhite,
                start = start135,
                end = end135,
            )
        } else {
            Brush.linearGradient(
                0.00f to tokens.specularTop,
                0.36f to Color.White.copy(alpha = 0.24f),
                0.70f to Color.Black.copy(alpha = 0.03f),
                1.00f to Color.Black.copy(alpha = 0.07f),
                start = start135,
                end = end135,
            )
        }
        MochyRimStyle.Notice -> Brush.linearGradient(
            0.00f to tokens.noticeRim,
            0.22f to tokens.noticeRimMid,
            0.48f to transparentWhite,
            1.00f to transparentWhite,
            start = Offset.Zero,
            end = Offset(width, height),
        )
    }
}

private fun CornerRadius.insetBy(delta: Float): CornerRadius = CornerRadius(
    x = max(0f, x - delta),
    y = max(0f, y - delta),
)
