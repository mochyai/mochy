package com.mochy.android.domain.workspace

/**
 * Dual-buffer (primary + alternate `?1049h/l`) VT100 cell grid, scrollback ring, cursor state,
 * scroll-region shifting, wide-glyph boundary sanitizer, and resize clamping backing [AnsiVtBuffer].
 */
internal class AnsiVtGridScreen(
    initialCols: Int,
    initialRows: Int,
    private val maxScrollbackLines: Int,
) {
    private data class SavedCursor(
        val row: Int = 0,
        val col: Int = 0,
        val style: TerminalCellStyle = TerminalCellStyle(),
    )

    var cols: Int = initialCols.coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        private set

    var rows: Int = initialRows.coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        private set

    var cursorRow: Int = 0
    var cursorCol: Int = 0
    var autoWrapMode: Boolean = true
    var isAlternateScreen: Boolean = false
        private set

    var currentStyle: TerminalCellStyle = TerminalCellStyle()
    var scrollTop: Int = 0
        private set
    var scrollBottom: Int = rows - 1
        private set
    var wrapPending: Boolean = false

    private var primaryGrid: Array<Array<TerminalCell>> = allocateGrid(rows, cols)
    private var alternateGrid: Array<Array<TerminalCell>> = allocateGrid(rows, cols)
    private val scrollback = ArrayDeque<List<TerminalCell>>()

    private var primarySavedCursor = SavedCursor()
    private var alternateSavedCursor = SavedCursor()
    private var preAltCursor = SavedCursor()

    val scrollbackLineCount: Int
        get() = scrollback.size

    var totalEvictedLines: Long = 0L
        private set

    var resetGeneration: Long = 0L
        private set

    private val activeGrid: Array<Array<TerminalCell>>
        get() = if (isAlternateScreen) alternateGrid else primaryGrid

    fun cellAt(row: Int, col: Int): TerminalCell {
        if (row !in 0 until rows || col !in 0 until cols) return TerminalCell.BLANK
        return activeGrid[row][col]
    }

    fun scrollbackLine(index: Int): List<TerminalCell> = scrollback[index]

    fun lineText(row: Int, trimTrailingSpaces: Boolean): String {
        if (row !in 0 until rows) return ""
        val line = activeGrid[row]
        val sb = StringBuilder(cols)
        for (cell in line) {
            if (!cell.isWideContinuation) sb.append(cell.text)
        }
        return if (trimTrailingSpaces) sb.toString().trimEnd(' ') else sb.toString()
    }

    fun reset() {
        isAlternateScreen = false
        primaryGrid = allocateGrid(rows, cols)
        alternateGrid = allocateGrid(rows, cols)
        scrollback.clear()
        totalEvictedLines = 0L
        resetGeneration += 1L
        cursorRow = 0
        cursorCol = 0
        autoWrapMode = true
        currentStyle = TerminalCellStyle()
        scrollTop = 0
        scrollBottom = rows - 1
        wrapPending = false
        primarySavedCursor = SavedCursor()
        alternateSavedCursor = SavedCursor()
        preAltCursor = SavedCursor()
    }

    fun resize(newCols: Int, newRows: Int) {
        val targetCols = newCols.coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        val targetRows = newRows.coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        if (targetCols == cols && targetRows == rows) return

        val oldRows = rows
        val primaryOverflow = if (!isAlternateScreen && oldRows > targetRows) {
            (cursorRow - (targetRows - 1)).coerceAtLeast(0).coerceAtMost(oldRows - targetRows)
        } else {
            0
        }
        primaryGrid = resizeOneGrid(primaryGrid, targetRows, targetCols, primaryOverflow, pushToScrollback = true)
        alternateGrid = resizeOneGrid(alternateGrid, targetRows, targetCols, 0, pushToScrollback = false)
        cols = targetCols
        rows = targetRows
        scrollTop = 0
        scrollBottom = rows - 1
        cursorRow = (cursorRow - primaryOverflow).coerceIn(0, rows - 1)
        cursorCol = cursorCol.coerceIn(0, cols - 1)
        wrapPending = false
    }

    fun setScrollRegion(topZeroBased: Int, bottomZeroBased: Int) {
        val top = topZeroBased.coerceIn(0, rows - 1)
        val bottom = bottomZeroBased.coerceIn(0, rows - 1)
        if (top < bottom) {
            scrollTop = top
            scrollBottom = bottom
            cursorRow = 0
            cursorCol = 0
            wrapPending = false
        }
    }

    fun switchAlternateScreen(mode: Int, enable: Boolean) {
        if (enable && !isAlternateScreen) {
            if (mode == 1049) preAltCursor = SavedCursor(cursorRow, cursorCol, currentStyle)
            isAlternateScreen = true
            alternateGrid = allocateGrid(rows, cols)
            cursorRow = 0
            cursorCol = 0
            scrollTop = 0
            scrollBottom = rows - 1
            wrapPending = false
        } else if (!enable && isAlternateScreen) {
            isAlternateScreen = false
            scrollTop = 0
            scrollBottom = rows - 1
            wrapPending = false
            if (mode == 1049) {
                cursorRow = preAltCursor.row.coerceIn(0, rows - 1)
                cursorCol = preAltCursor.col.coerceIn(0, cols - 1)
                currentStyle = preAltCursor.style
            }
        }
    }

    fun appendCombiningCodePoint(cp: Int) {
        var targetCol = if (wrapPending) cursorCol else cursorCol - 1
        if (targetCol < 0 || targetCol >= cols) return
        if (activeGrid[cursorRow][targetCol].isWideContinuation) {
            targetCol -= 1
            if (targetCol < 0) return
        }
        val prev = activeGrid[cursorRow][targetCol]
        if (prev.isWideContinuation || prev.combiningMarks.length >= MAX_COMBINING_MARKS_CHARS) return
        activeGrid[cursorRow][targetCol] = prev.copy(
            combiningMarks = prev.combiningMarks + String(Character.toChars(cp)),
        )
    }

    fun putGraphicCodePoint(cp: Int) {
        val width = AnsiVtSgrParser.displayWidth(cp).coerceAtMost(cols)
        if (wrapPending || (width == 2 && cursorCol == cols - 1)) {
            if (autoWrapMode) {
                if (width == 2 && cursorCol == cols - 1 && !wrapPending) {
                    activeGrid[cursorRow][cursorCol] = blankWithCurrentBg()
                }
                cursorCol = 0
                lineFeed()
            } else {
                cursorCol = (cols - width).coerceAtLeast(0)
            }
            wrapPending = false
        }

        clearBrokenWideNeighbor(cursorRow, cursorCol)
        if (width == 2 && cursorCol + 1 < cols) {
            clearBrokenWideNeighbor(cursorRow, cursorCol + 1)
        }

        activeGrid[cursorRow][cursorCol] = TerminalCell(codePoint = cp, width = width, style = currentStyle)
        if (width == 2 && cursorCol + 1 < cols) {
            activeGrid[cursorRow][cursorCol + 1] = TerminalCell(
                codePoint = TerminalCell.SPACE_CODE_POINT,
                width = 0,
                isWideContinuation = true,
                style = currentStyle,
            )
        }

        val nextCol = cursorCol + width
        if (nextCol >= cols) {
            cursorCol = cols - 1
            wrapPending = autoWrapMode
        } else {
            cursorCol = nextCol
        }
    }

    fun lineFeed() {
        wrapPending = false
        if (cursorRow == scrollBottom) scrollRegionUp()
        else if (cursorRow < rows - 1) cursorRow++
    }

    fun reverseIndex() {
        wrapPending = false
        if (cursorRow == scrollTop) scrollRegionDown()
        else if (cursorRow > 0) cursorRow--
    }

    fun scrollRegionUp() {
        val grid = activeGrid
        if (!isAlternateScreen && scrollTop == 0) pushScrollback(grid[0].toList())
        for (r in scrollTop until scrollBottom) grid[r] = grid[r + 1]
        grid[scrollBottom] = Array(cols) { blankWithCurrentBg() }
    }

    fun scrollRegionDown() {
        val grid = activeGrid
        for (r in scrollBottom downTo scrollTop + 1) grid[r] = grid[r - 1]
        grid[scrollTop] = Array(cols) { blankWithCurrentBg() }
    }

    fun insertLines(count: Int) {
        if (cursorRow !in scrollTop..scrollBottom) return
        repeat(count.coerceAtMost(scrollBottom - cursorRow + 1)) {
            for (r in scrollBottom downTo cursorRow + 1) activeGrid[r] = activeGrid[r - 1]
            activeGrid[cursorRow] = Array(cols) { blankWithCurrentBg() }
        }
    }

    fun deleteLines(count: Int) {
        if (cursorRow !in scrollTop..scrollBottom) return
        repeat(count.coerceAtMost(scrollBottom - cursorRow + 1)) {
            for (r in cursorRow until scrollBottom) activeGrid[r] = activeGrid[r + 1]
            activeGrid[scrollBottom] = Array(cols) { blankWithCurrentBg() }
        }
    }

    fun eraseInDisplay(mode: Int) {
        val fill = blankWithCurrentBg()
        when (mode) {
            0 -> {
                eraseInLine(0)
                for (r in (cursorRow + 1) until rows) activeGrid[r] = Array(cols) { fill }
            }
            1 -> {
                for (r in 0 until cursorRow) activeGrid[r] = Array(cols) { fill }
                eraseInLine(1)
            }
            2 -> for (r in 0 until rows) activeGrid[r] = Array(cols) { fill }
            3 -> {
                for (r in 0 until rows) activeGrid[r] = Array(cols) { fill }
                if (!isAlternateScreen) {
                    totalEvictedLines += scrollback.size.toLong()
                    scrollback.clear()
                }
            }
        }
    }

    fun eraseInLine(mode: Int) {
        val fill = blankWithCurrentBg()
        val range = when (mode) {
            0 -> cursorCol until cols
            1 -> 0..cursorCol
            2 -> 0 until cols
            else -> return
        }
        for (c in range) {
            clearBrokenWideNeighbor(cursorRow, c)
            activeGrid[cursorRow][c] = fill
        }
    }

    fun eraseCharacters(count: Int) {
        val fill = blankWithCurrentBg()
        val end = (cursorCol + count).coerceAtMost(cols)
        for (c in cursorCol until end) {
            clearBrokenWideNeighbor(cursorRow, c)
            activeGrid[cursorRow][c] = fill
        }
    }

    fun saveCursor() {
        val snap = SavedCursor(cursorRow, cursorCol, currentStyle)
        if (isAlternateScreen) alternateSavedCursor = snap else primarySavedCursor = snap
    }

    fun restoreCursor() {
        val snap = if (isAlternateScreen) alternateSavedCursor else primarySavedCursor
        cursorRow = snap.row.coerceIn(0, rows - 1)
        cursorCol = snap.col.coerceIn(0, cols - 1)
        currentStyle = snap.style
    }

    private fun clearBrokenWideNeighbor(row: Int, col: Int) {
        val existing = activeGrid[row][col]
        if (existing.isWideContinuation && col > 0) {
            activeGrid[row][col - 1] = TerminalCell.BLANK
        } else if (existing.width == 2 && col + 1 < cols) {
            activeGrid[row][col + 1] = TerminalCell.BLANK
        }
    }

    private fun blankWithCurrentBg(): TerminalCell =
        if (currentStyle.background == TerminalColor.Default) {
            TerminalCell.BLANK
        } else {
            TerminalCell(style = TerminalCellStyle(background = currentStyle.background))
        }

    private fun pushScrollback(line: List<TerminalCell>) {
        if (maxScrollbackLines <= 0) return
        if (scrollback.size >= maxScrollbackLines) {
            scrollback.removeFirst()
            totalEvictedLines += 1L
        }
        scrollback.addLast(line)
    }

    private fun resizeOneGrid(
        oldGrid: Array<Array<TerminalCell>>,
        newRows: Int,
        newCols: Int,
        topDropCount: Int,
        pushToScrollback: Boolean,
    ): Array<Array<TerminalCell>> {
        if (pushToScrollback && topDropCount > 0) {
            for (r in 0 until topDropCount) pushScrollback(oldGrid[r].toList())
        }
        return Array(newRows) { r ->
            val srcRow = oldGrid.getOrNull(r + topDropCount)
            Array(newCols) { c ->
                val cell = srcRow?.getOrNull(c) ?: TerminalCell.BLANK
                if (cell.width == 2 && c == newCols - 1) TerminalCell.BLANK else cell
            }
        }
    }

    private fun allocateGrid(rCount: Int, cCount: Int): Array<Array<TerminalCell>> =
        Array(rCount) { Array(cCount) { TerminalCell.BLANK } }

    private companion object {
        const val MAX_COMBINING_MARKS_CHARS: Int = 32
    }
}
