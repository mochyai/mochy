package com.mochy.android.designsystem.brands

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.svg.SvgPathParser
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlin.math.min

/**
 * Renders any of Mochy's 18 AI vendor or channel brand SVGs on Compose [Canvas], matching
 * `web/src/shared/ui/BrandMark.vue` and `web/src/assets/styles/tokens/brand-tokens.css`:
 * - Uses `tileViewBox` when [isTile] is true (channel rounded squares: `24/6`, `32/8`, `48/12.dp`)
 *   and draws a `0.5.dp` inner hairline edge on shared paper in light mode only.
 * - Uses `avatarViewBox` when [isTile] is false (circular model/agent avatars) with zero border.
 * - Applies dark-mode brightened color stops when [isDark] is true.
 */
@Composable
fun BrandMark(
    vendor: ModelVendor,
    isDark: Boolean,
    modifier: Modifier = Modifier,
    size: Dp = 32.dp,
    isTile: Boolean = false,
    tileCornerRadius: Dp = size / 4,
    tileLineColor: Color = MochyTheme.tokens.line,
    contentDescription: String? = null,
) {
    val spec = remember(vendor, isDark) { BrandSvgCatalog.spec(vendor, isDark) }
    val shape = if (isTile) RoundedCornerShape(tileCornerRadius) else CircleShape
    val semanticsModifier = if (contentDescription == null) {
        Modifier.clearAndSetSemantics {}
    } else {
        Modifier.semantics { this.contentDescription = contentDescription }
    }

    Canvas(
        modifier = modifier
            .size(size)
            .clip(shape)
            .then(semanticsModifier),
    ) {
        drawRect(color = spec.groundColor)

        val vb = if (isTile) spec.tileViewBox else spec.avatarViewBox
        if (vb.width > 0f && vb.height > 0f) {
            val s = min(this.size.width / vb.width, this.size.height / vb.height)
            val dx = (this.size.width - vb.width * s) * 0.5f - vb.minX * s
            val dy = (this.size.height - vb.height * s) * 0.5f - vb.minY * s

            withTransform({
                translate(left = dx, top = dy)
                scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
            }) {
                for (layer in spec.layers) {
                    val fillType = if (layer.evenOdd) PathFillType.EvenOdd else PathFillType.NonZero
                    val path = SvgPathParser.toComposePath(layer.d, fillType)
                    when (val paint = layer.paint) {
                        is BrandPaint.Solid -> {
                            drawPath(path = path, color = paint.color, style = Fill)
                        }
                        is BrandPaint.LinearGradient -> {
                            val brush = Brush.linearGradient(
                                colorStops = paint.stops.toTypedArray(),
                                start = Offset(paint.startX, paint.startY),
                                end = Offset(paint.endX, paint.endY),
                            )
                            drawPath(path = path, brush = brush, style = Fill)
                        }
                        is BrandPaint.RadialGradient -> {
                            val brush = Brush.radialGradient(
                                colorStops = paint.stops.toTypedArray(),
                                center = Offset(paint.centerX, paint.centerY),
                                radius = paint.radius,
                            )
                            drawPath(path = path, brush = brush, style = Fill)
                        }
                    }
                }
            }
        }

        if (isTile && !spec.hasOwnGround && !isDark) {
            val strokePx = 0.5.dp.toPx()
            val half = strokePx * 0.5f
            val r = (tileCornerRadius.toPx() - half).coerceAtLeast(0f)
            drawRoundRect(
                color = tileLineColor,
                topLeft = Offset(half, half),
                size = Size(
                    width = (this.size.width - strokePx).coerceAtLeast(0f),
                    height = (this.size.height - strokePx).coerceAtLeast(0f),
                ),
                cornerRadius = CornerRadius(r, r),
                style = Stroke(width = strokePx),
            )
        }
    }
}
