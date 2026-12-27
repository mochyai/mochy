package com.mochy.android.features.environments

import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.clipRect
import androidx.compose.ui.input.key.Key
import androidx.compose.ui.input.key.KeyEvent
import androidx.compose.ui.input.key.KeyEventType
import androidx.compose.ui.input.key.key
import androidx.compose.ui.input.key.type
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.drawText
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import com.mochy.android.domain.workspace.TerminalCell
import com.mochy.android.domain.workspace.TerminalCellStyle
import com.mochy.android.domain.workspace.TerminalColor
import com.mochy.android.stores.TerminalViewportSnapshot
import kotlin.math.floor

internal data class TerminalCellMetrics(
    val widthPx: Float,
    val heightPx: Float,
)

internal fun handleHardwareKeyEvent(
    event: KeyEvent,
    applicationCursorKeys: Boolean,
    onSendRawBytes: (ByteArray) -> Boolean,
): Boolean {
    if (event.type != KeyEventType.KeyDown) return false
    val bytes: ByteArray = when (event.key) {
        Key.Enter, Key.NumPadEnter -> byteArrayOf(13)
        Key.Backspace -> byteArrayOf(127)
        Key.Escape -> byteArrayOf(27)
        Key.Tab -> byteArrayOf(9)
        Key.DirectionUp -> arrowKeyBytes('A', applicationCursorKeys)
        Key.DirectionDown -> arrowKeyBytes('B', applicationCursorKeys)
        Key.DirectionRight -> arrowKeyBytes('C', applicationCursorKeys)
        Key.DirectionLeft -> arrowKeyBytes('D', applicationCursorKeys)
        else -> return false
    }
    onSendRawBytes(bytes)
    return true
}

internal fun arrowKeyBytes(letter: Char, applicationCursorKeys: Boolean): ByteArray {
    val prefix = if (applicationCursorKeys) 'O' else '['
    return byteArrayOf(27, prefix.code.toByte(), letter.code.toByte())
}

internal fun hitTestTerminalLineIndex(
    touchYPx: Float,
    scrollOffsetPx: Float,
    rowHeightPx: Float,
    totalLines: Int,
): Int? {
    if (totalLines <= 0 || rowHeightPx <= 0f || !touchYPx.isFinite() || !scrollOffsetPx.isFinite()) return null
    val rawIdx = floor((scrollOffsetPx + touchYPx.coerceAtLeast(0f)) / rowHeightPx).toInt()
    return rawIdx.coerceIn(0, totalLines - 1)
}

internal fun extractTerminalLineText(line: List<TerminalCell>): String {
    val sb = StringBuilder(line.size)
    for (cell in line) {
        if (!cell.isWideContinuation) sb.append(cell.text)
    }
    return sb.toString().trimEnd(' ')
}

internal fun extractVisibleViewportText(
    viewport: TerminalViewportSnapshot,
    scrollOffsetPx: Float,
    viewportHeightPx: Float,
    rowHeightPx: Float,
): String {
    val totalLines = viewport.totalLines
    if (totalLines <= 0 || rowHeightPx <= 0f || viewportHeightPx <= 0f) return ""
    val maxScrollPx = if (viewport.isAlternateScreen) 0f else (totalLines * rowHeightPx - viewportHeightPx).coerceAtLeast(0f)
    val effectiveOffset = scrollOffsetPx.coerceIn(0f, maxScrollPx)
    val firstLine = floor(effectiveOffset / rowHeightPx).toInt().coerceIn(0, totalLines - 1)
    val lastLine = floor((effectiveOffset + viewportHeightPx - 1f).coerceAtLeast(effectiveOffset) / rowHeightPx)
        .toInt()
        .coerceIn(firstLine, totalLines - 1)
    return (firstLine..lastLine)
        .map { idx -> extractTerminalLineText(viewport.lineAt(idx)) }
        .dropLastWhile { it.isEmpty() }
        .joinToString("\n")
}

internal fun DrawScope.drawTerminalViewport(
    viewport: TerminalViewportSnapshot,
    scrollOffsetPx: Float,
    metrics: TerminalCellMetrics,
    baseStyle: TextStyle,
    textMeasurer: TextMeasurer,
    defaultFg: Color,
    defaultBg: Color,
    cursorRow: Int,
    cursorCol: Int,
    cursorVisible: Boolean,
    cursorColor: Color,
    isFocused: Boolean,
    blinkAlpha: Float,
    scrollbarColor: Color,
    selectedLineIndex: Int? = null,
    selectionHighlightColor: Color = Color.Transparent,
) {
    val totalLines = viewport.totalLines
    if (totalLines <= 0 || size.height <= 0f || size.width <= 0f) return
    val underlineStrokePx = 1.dp.toPx()
    val contentHeightPx = totalLines * metrics.heightPx
    val maxScrollPx = if (viewport.isAlternateScreen) 0f else (contentHeightPx - size.height).coerceAtLeast(0f)
    val effectiveOffset = scrollOffsetPx.coerceIn(0f, maxScrollPx)
    val firstLine = floor(effectiveOffset / metrics.heightPx).toInt().coerceIn(0, totalLines - 1)
    val subLineOffsetPx = effectiveOffset - firstLine * metrics.heightPx

    clipRect {
        for (lineIdx in firstLine until totalLines) {
            val y = (lineIdx - firstLine) * metrics.heightPx - subLineOffsetPx
            if (y >= size.height) break
            if (lineIdx == selectedLineIndex && selectionHighlightColor.alpha > 0f) {
                drawRect(
                    color = selectionHighlightColor,
                    topLeft = Offset(0f, y),
                    size = Size(size.width, metrics.heightPx),
                )
            }
            drawTerminalRow(
                line = viewport.lineAt(lineIdx),
                y = y,
                metrics = metrics,
                baseStyle = baseStyle,
                textMeasurer = textMeasurer,
                defaultFg = defaultFg,
                defaultBg = defaultBg,
                underlineStrokePx = underlineStrokePx,
            )
        }
        if (cursorVisible && cursorRow >= 0 && cursorCol >= 0) {
            val globalCursorRow = viewport.scrollbackLines.size + cursorRow
            val cursorY = globalCursorRow * metrics.heightPx - effectiveOffset
            if (cursorY + metrics.heightPx > 0f && cursorY < size.height) {
                drawTerminalCursorAt(
                    cursorY = cursorY,
                    cursorCol = cursorCol,
                    metrics = metrics,
                    cursorColor = cursorColor,
                    isFocused = isFocused,
                    blinkAlpha = blinkAlpha,
                )
            }
        }
        if (maxScrollPx > 0f) {
            val barWidth = 3.dp.toPx()
            val minThumb = minOf(24.dp.toPx(), size.height)
            val thumbHeight = ((size.height / contentHeightPx) * size.height).coerceIn(minThumb, size.height)
            val thumbTop = (effectiveOffset / maxScrollPx) * (size.height - thumbHeight).coerceAtLeast(0f)
            drawRoundRect(
                color = scrollbarColor,
                topLeft = Offset(size.width - barWidth, thumbTop),
                size = Size(barWidth, thumbHeight),
                cornerRadius = CornerRadius(barWidth / 2f, barWidth / 2f),
            )
        }
    }
}

private fun DrawScope.drawTerminalRow(
    line: List<TerminalCell>,
    y: Float,
    metrics: TerminalCellMetrics,
    baseStyle: TextStyle,
    textMeasurer: TextMeasurer,
    defaultFg: Color,
    defaultBg: Color,
    underlineStrokePx: Float,
) {
    var c = 0
    while (c < line.size) {
        val cell = line[c]
        if (cell.isWideContinuation) {
            c++
            continue
        }
        val x = c * metrics.widthPx
        if (x >= size.width) break

        val (fg, bg) = resolveCellColors(cell.style, defaultFg, defaultBg)
        if (cell.width == 1 && isFastAsciiCell(cell)) {
            val runStart = c
            val sb = StringBuilder()
            while (c < line.size) {
                val cur = line[c]
                if (cur.isWideContinuation || cur.width != 1 || cur.style != cell.style || !isFastAsciiCell(cur)) {
                    break
                }
                sb.append(cur.codePoint.toChar())
                c++
            }
            val runWidth = (c - runStart) * metrics.widthPx
            if (bg != defaultBg) {
                drawRect(color = bg, topLeft = Offset(x, y), size = Size(runWidth, metrics.heightPx))
            }
            val textRun = sb.toString()
            if (textRun.any { it != ' ' }) {
                drawText(
                    textMeasurer = textMeasurer,
                    text = textRun,
                    topLeft = Offset(x, y),
                    style = applyCellTextStyle(baseStyle, cell.style, fg),
                    maxLines = 1,
                    softWrap = false,
                )
            }
            if (cell.style.underline) {
                val uy = y + metrics.heightPx - underlineStrokePx
                drawLine(fg, Offset(x, uy), Offset(x + runWidth, uy), strokeWidth = underlineStrokePx)
            }
        } else {
            val cellWidth = cell.width.coerceAtLeast(1) * metrics.widthPx
            if (bg != defaultBg) {
                drawRect(color = bg, topLeft = Offset(x, y), size = Size(cellWidth, metrics.heightPx))
            }
            val glyph = cell.text
            if (glyph.isNotEmpty() && (cell.codePoint != TerminalCell.SPACE_CODE_POINT || cell.combiningMarks.isNotEmpty())) {
                drawText(
                    textMeasurer = textMeasurer,
                    text = glyph,
                    topLeft = Offset(x, y),
                    style = applyCellTextStyle(baseStyle, cell.style, fg),
                    maxLines = 1,
                    softWrap = false,
                )
            }
            if (cell.style.underline) {
                val uy = y + metrics.heightPx - underlineStrokePx
                drawLine(fg, Offset(x, uy), Offset(x + cellWidth, uy), strokeWidth = underlineStrokePx)
            }
            c++
        }
    }
}

private fun DrawScope.drawTerminalCursorAt(
    cursorY: Float,
    cursorCol: Int,
    metrics: TerminalCellMetrics,
    cursorColor: Color,
    isFocused: Boolean,
    blinkAlpha: Float,
) {
    val x = cursorCol * metrics.widthPx
    if (x >= size.width) return
    val rectSize = Size(metrics.widthPx, metrics.heightPx)
    if (isFocused) {
        drawRect(
            color = cursorColor.copy(alpha = 0.72f * blinkAlpha),
            topLeft = Offset(x, cursorY),
            size = rectSize,
        )
    } else {
        drawRect(
            color = cursorColor.copy(alpha = 0.55f),
            topLeft = Offset(x, cursorY),
            size = rectSize,
            style = Stroke(width = 1.dp.toPx()),
        )
    }
}

private fun isFastAsciiCell(cell: TerminalCell): Boolean =
    cell.codePoint in 32..126 && cell.combiningMarks.isEmpty()

private fun applyCellTextStyle(
    baseStyle: TextStyle,
    style: TerminalCellStyle,
    fg: Color,
): TextStyle = baseStyle.copy(
    color = fg,
    fontWeight = if (style.bold) FontWeight.Bold else FontWeight.Normal,
    fontStyle = if (style.italic) FontStyle.Italic else FontStyle.Normal,
)

private fun resolveCellColors(
    style: TerminalCellStyle,
    defaultFg: Color,
    defaultBg: Color,
): Pair<Color, Color> {
    val rawFg = resolveTerminalColor(style.foreground, defaultFg)
    val rawBg = resolveTerminalColor(style.background, defaultBg)
    val fg = if (style.inverse) rawBg else rawFg
    val bg = if (style.inverse) rawFg else rawBg
    val finalFg = if (style.dim) fg.copy(alpha = fg.alpha * 0.6f) else fg
    return finalFg to bg
}

private fun resolveTerminalColor(color: TerminalColor, fallback: Color): Color = when (color) {
    TerminalColor.Default -> fallback
    is TerminalColor.Ansi16 -> rgb24ToColor(TerminalColor.Indexed256(color.index).toRgb24())
    is TerminalColor.Indexed256 -> rgb24ToColor(color.toRgb24())
    is TerminalColor.TrueColor -> Color(red = color.r, green = color.g, blue = color.b)
}

private fun rgb24ToColor(rgb24: Int): Color = Color(
    red = (rgb24 shr 16) and 255,
    green = (rgb24 shr 8) and 255,
    blue = rgb24 and 255,
)
