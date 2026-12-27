package com.mochy.android.shared.markdown

import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.designsystem.tokens.MochyTypography

private class TableGridMetrics {
    var colWidths: IntArray = IntArray(0)
    var rowHeights: IntArray = IntArray(0)
    var totalWidth: Int = 0
    var totalHeight: Int = 0
}

/**
 * Horizontally scrollable GFM table with single-owner `0.5.dp` `tokens.line` grid dividers so
 * translucent interior borders never double-stroke at cell intersections.
 */
@Composable
internal fun MarkdownTableBlock(
    table: MarkdownBlock.Table,
    textColor: Color,
    onLinkClick: (String) -> Unit,
    modifier: Modifier = Modifier,
    clickableLinks: Boolean = true,
) {
    val colCount = table.headers.size
    if (colCount == 0) return

    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rowCount = 1 + table.rows.size
    val shape = RoundedCornerShape(MochyRadius.Md)
    val metrics = remember(table) { TableGridMetrics() }

    Box(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState()),
    ) {
        Layout(
            modifier = Modifier
                .clip(shape)
                .drawBehind {
                    val cols = metrics.colWidths
                    val rows = metrics.rowHeights
                    if (cols.isEmpty() || rows.isEmpty()) return@drawBehind

                    val totalW = metrics.totalWidth.toFloat()
                    val totalH = metrics.totalHeight.toFloat()
                    val borderPx = 0.5.dp.toPx()
                    val halfBorder = borderPx / 2f

                    var yOffset = 0f
                    for (r in rows.indices) {
                        val rowH = rows[r].toFloat()
                        if (r == 0) {
                            drawRect(
                                color = tokens.fill1,
                                topLeft = Offset(0f, yOffset),
                                size = Size(totalW, rowH),
                            )
                        } else if (r % 2 == 0) {
                            drawRect(
                                color = tokens.fill1.copy(alpha = 0.6f),
                                topLeft = Offset(0f, yOffset),
                                size = Size(totalW, rowH),
                            )
                        }
                        yOffset += rowH
                    }

                    var rowY = 0f
                    for (r in 0..rows.size) {
                        val drawY = when (r) {
                            0 -> halfBorder
                            rows.size -> totalH - halfBorder
                            else -> rowY
                        }
                        drawLine(
                            color = tokens.line,
                            start = Offset(0f, drawY),
                            end = Offset(totalW, drawY),
                            strokeWidth = borderPx,
                        )
                        if (r < rows.size) rowY += rows[r]
                    }

                    var colX = 0f
                    for (c in 0..cols.size) {
                        val drawX = when (c) {
                            0 -> halfBorder
                            cols.size -> totalW - halfBorder
                            else -> colX
                        }
                        drawLine(
                            color = tokens.line,
                            start = Offset(drawX, 0f),
                            end = Offset(drawX, totalH),
                            strokeWidth = borderPx,
                        )
                        if (c < cols.size) colX += cols[c]
                    }
                },
            content = {
                for (c in 0 until colCount) {
                    val alignment = table.alignments.getOrElse(c) { TableAlignment.NONE }
                    TableCellContainer(
                        inlines = table.headers[c],
                        style = typography.captionMedium,
                        color = textColor,
                        alignment = alignment,
                        tokens = tokens,
                        typography = typography,
                        onLinkClick = onLinkClick,
                        clickableLinks = clickableLinks,
                    )
                }
                for (row in table.rows) {
                    for (c in 0 until colCount) {
                        val alignment = table.alignments.getOrElse(c) { TableAlignment.NONE }
                        TableCellContainer(
                            inlines = row.getOrElse(c) { emptyList() },
                            style = typography.caption,
                            color = textColor,
                            alignment = alignment,
                            tokens = tokens,
                            typography = typography,
                            onLinkClick = onLinkClick,
                            clickableLinks = clickableLinks,
                        )
                    }
                }
            },
        ) { measurables, _ ->
            val minColPx = 56.dp.roundToPx()
            val maxColPx = 260.dp.roundToPx()
            val colWidths = IntArray(colCount) { minColPx }

            for (r in 0 until rowCount) {
                for (c in 0 until colCount) {
                    val idx = r * colCount + c
                    if (idx < measurables.size) {
                        val intrinsic = measurables[idx].maxIntrinsicWidth(Int.MAX_VALUE)
                        val clamped = intrinsic.coerceIn(minColPx, maxColPx)
                        if (clamped > colWidths[c]) {
                            colWidths[c] = clamped
                        }
                    }
                }
            }

            val placeables = Array(measurables.size) { idx ->
                val colW = colWidths[idx % colCount]
                measurables[idx].measure(Constraints(minWidth = colW, maxWidth = colW))
            }

            val rowHeights = IntArray(rowCount)
            for (r in 0 until rowCount) {
                var maxH = 0
                for (c in 0 until colCount) {
                    val idx = r * colCount + c
                    if (idx < placeables.size && placeables[idx].height > maxH) {
                        maxH = placeables[idx].height
                    }
                }
                rowHeights[r] = maxH
            }

            val totalWidth = colWidths.sum()
            val totalHeight = rowHeights.sum()
            metrics.colWidths = colWidths
            metrics.rowHeights = rowHeights
            metrics.totalWidth = totalWidth
            metrics.totalHeight = totalHeight

            layout(totalWidth, totalHeight) {
                var y = 0
                for (r in 0 until rowCount) {
                    var x = 0
                    for (c in 0 until colCount) {
                        val idx = r * colCount + c
                        if (idx < placeables.size) {
                            placeables[idx].placeRelative(x = x, y = y)
                        }
                        x += colWidths[c]
                    }
                    y += rowHeights[r]
                }
            }
        }
    }
}

@Composable
private fun TableCellContainer(
    inlines: List<MarkdownInline>,
    style: TextStyle,
    color: Color,
    alignment: TableAlignment,
    tokens: MochyTokens,
    typography: MochyTypography,
    onLinkClick: (String) -> Unit,
    clickableLinks: Boolean,
) {
    val textAlign = when (alignment) {
        TableAlignment.CENTER -> TextAlign.Center
        TableAlignment.RIGHT -> TextAlign.End
        TableAlignment.LEFT, TableAlignment.NONE -> TextAlign.Start
    }
    val boxAlignment = when (alignment) {
        TableAlignment.CENTER -> Alignment.Center
        TableAlignment.RIGHT -> Alignment.CenterEnd
        TableAlignment.LEFT, TableAlignment.NONE -> Alignment.CenterStart
    }
    Box(
        modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp),
        contentAlignment = boxAlignment,
    ) {
        MochyText(
            text = buildMarkdownInlineAnnotatedString(inlines, tokens, typography, onLinkClick, clickableLinks),
            style = style,
            color = color,
            textAlign = textAlign,
            modifier = Modifier.fillMaxWidth(),
        )
    }
}
