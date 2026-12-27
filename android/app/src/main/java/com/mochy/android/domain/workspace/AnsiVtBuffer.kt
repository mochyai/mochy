package com.mochy.android.domain.workspace

import java.nio.ByteBuffer
import java.nio.CharBuffer
import java.nio.charset.CodingErrorAction
import java.nio.charset.StandardCharsets

/**
 * Pure Kotlin VT100 / xterm terminal screen buffer and incremental ANSI escape sequence parser:
 * - Primary + alternate screen buffer (`?1049h/l`, `?1047h/l`, `?47h/l`) with cursor save/restore
 * - 5000-line scrollback history on the primary screen
 * - Streaming UTF-8 decoder safe across arbitrary WebSocket binary frame boundaries
 * - Cursor movement (`CUP`, `CUU`, `CUD`, `CUF`, `CUB`, `CNL`, `CPL`, `CHA`, `VPA`, `IND`, `RI`, `NEL`)
 * - Erase (`ED`, `EL`, `ECH`), line insert/delete (`IL`, `DL`), scroll region (`DECSTBM`, `SU`, `SD`)
 * - SGR bold/dim/italic/underline/inverse + 16 ANSI + 256-color + 24-bit TrueColor
 * - Security discard of OSC sequences (`0`, `2`, `8`, `52`) and resize clamping/reflow
 */
class AnsiVtBuffer(
    initialCols: Int = 80,
    initialRows: Int = 24,
    val maxScrollbackLines: Int = 5_000,
) {
    private enum class ParseState { GROUND, ESC, CSI, OSC, OSC_ESC, CHARSET }

    private val screen = AnsiVtGridScreen(
        initialCols = initialCols,
        initialRows = initialRows,
        maxScrollbackLines = maxScrollbackLines,
    )

    var cursorVisible: Boolean = true
        private set

    var applicationCursorKeys: Boolean = false
        private set

    var bracketedPasteMode: Boolean = false
        private set

    private var parseState: ParseState = ParseState.GROUND
    private val csiBuilder = StringBuilder(32)
    private var pendingHighSurrogate: Char? = null

    private val utf8Decoder = StandardCharsets.UTF_8.newDecoder()
        .onMalformedInput(CodingErrorAction.REPLACE)
        .onUnmappableCharacter(CodingErrorAction.REPLACE)
    private var leftoverUtf8 = ByteArray(0)

    val cols: Int
        get() = screen.cols

    val rows: Int
        get() = screen.rows

    val cursorRow: Int
        get() = screen.cursorRow

    val cursorCol: Int
        get() = screen.cursorCol

    val isAlternateScreen: Boolean
        get() = screen.isAlternateScreen

    val autoWrapMode: Boolean
        get() = screen.autoWrapMode

    val currentStyle: TerminalCellStyle
        get() = screen.currentStyle

    val scrollbackLineCount: Int
        get() = screen.scrollbackLineCount

    val totalEvictedLines: Long
        get() = screen.totalEvictedLines

    val resetGeneration: Long
        get() = screen.resetGeneration

    fun feedBytes(bytes: ByteArray, offset: Int = 0, length: Int = bytes.size) {
        if (length <= 0) return
        val combined = if (leftoverUtf8.isEmpty()) {
            ByteBuffer.wrap(bytes, offset, length)
        } else {
            val merged = ByteArray(leftoverUtf8.size + length)
            leftoverUtf8.copyInto(merged, 0)
            bytes.copyInto(merged, leftoverUtf8.size, offset, offset + length)
            leftoverUtf8 = ByteArray(0)
            ByteBuffer.wrap(merged)
        }
        val charBuf = CharBuffer.allocate(combined.remaining() + 2)
        utf8Decoder.decode(combined, charBuf, false)
        if (combined.hasRemaining()) {
            leftoverUtf8 = ByteArray(combined.remaining())
            combined.get(leftoverUtf8)
        }
        charBuf.flip()
        feedCharSequence(charBuf)
    }

    fun feedText(text: String) {
        feedCharSequence(text)
    }

    fun cellAt(row: Int, col: Int): TerminalCell = screen.cellAt(row, col)

    fun scrollbackLine(index: Int): List<TerminalCell> = screen.scrollbackLine(index)

    fun lineText(row: Int, trimTrailingSpaces: Boolean = true): String =
        screen.lineText(row, trimTrailingSpaces)

    fun dumpScreenText(trimTrailingSpaces: Boolean = true): String =
        (0 until rows).joinToString("\n") { r -> lineText(r, trimTrailingSpaces) }

    fun resize(newCols: Int, newRows: Int) {
        screen.resize(newCols, newRows)
    }

    fun reset() {
        screen.reset()
        cursorVisible = true
        applicationCursorKeys = false
        bracketedPasteMode = false
        parseState = ParseState.GROUND
        csiBuilder.setLength(0)
        pendingHighSurrogate = null
        leftoverUtf8 = ByteArray(0)
        utf8Decoder.reset()
    }

    private fun feedCharSequence(seq: CharSequence) {
        for (i in 0 until seq.length) {
            val ch = seq[i]
            val prevHigh = pendingHighSurrogate
            if (prevHigh != null) {
                pendingHighSurrogate = null
                if (ch.isLowSurrogate()) {
                    processCodePoint(Character.toCodePoint(prevHigh, ch))
                    continue
                } else {
                    processCodePoint(prevHigh.code)
                }
            }
            if (ch.isHighSurrogate()) {
                pendingHighSurrogate = ch
                continue
            }
            processCodePoint(ch.code)
        }
    }

    private fun processCodePoint(cp: Int) {
        when (parseState) {
            ParseState.GROUND -> handleGround(cp)
            ParseState.ESC -> handleEscape(cp)
            ParseState.CHARSET -> parseState = ParseState.GROUND
            ParseState.CSI -> handleCsi(cp)
            ParseState.OSC -> {
                if (cp == 0x07 || cp == 0x9C) parseState = ParseState.GROUND
                else if (cp == 0x1B) parseState = ParseState.OSC_ESC
            }
            ParseState.OSC_ESC -> {
                parseState = if (cp == '\\'.code) ParseState.GROUND else ParseState.OSC
            }
        }
    }

    private fun handleGround(cp: Int) {
        when (cp) {
            0x1B -> parseState = ParseState.ESC
            0x9B -> {
                csiBuilder.setLength(0)
                parseState = ParseState.CSI
            }
            0x0D -> {
                screen.cursorCol = 0
                screen.wrapPending = false
            }
            0x0A, 0x0B, 0x0C -> screen.lineFeed()
            0x08 -> {
                screen.wrapPending = false
                if (screen.cursorCol > 0) screen.cursorCol--
            }
            0x09 -> {
                screen.wrapPending = false
                screen.cursorCol = (((screen.cursorCol / 8) + 1) * 8).coerceAtMost(screen.cols - 1)
            }
            in 0x00..0x1F, 0x7F -> Unit
            else -> if (isCombiningMark(cp)) {
                screen.appendCombiningCodePoint(cp)
            } else {
                screen.putGraphicCodePoint(cp)
            }
        }
    }

    private fun isCombiningMark(cp: Int): Boolean {
        if (cp in 0xFE00..0xFE0F || cp in 0xE0100..0xE01EF) return true
        val type = Character.getType(cp)
        return type == Character.NON_SPACING_MARK.toInt() ||
            type == Character.ENCLOSING_MARK.toInt()
    }

    private fun handleEscape(cp: Int) {
        when (cp.toChar()) {
            '[' -> {
                csiBuilder.setLength(0)
                parseState = ParseState.CSI
            }
            ']' -> parseState = ParseState.OSC
            '(', ')', '*', '+' -> parseState = ParseState.CHARSET
            '7' -> {
                screen.saveCursor()
                parseState = ParseState.GROUND
            }
            '8' -> {
                screen.restoreCursor()
                parseState = ParseState.GROUND
            }
            'D' -> {
                screen.lineFeed()
                parseState = ParseState.GROUND
            }
            'E' -> {
                screen.cursorCol = 0
                screen.lineFeed()
                parseState = ParseState.GROUND
            }
            'M' -> {
                screen.reverseIndex()
                parseState = ParseState.GROUND
            }
            'c' -> reset()
            else -> parseState = ParseState.GROUND
        }
    }

    private fun handleCsi(cp: Int) {
        when {
            cp == 0x1B -> parseState = ParseState.ESC
            cp in 0x20..0x3F -> {
                if (csiBuilder.length < 128) csiBuilder.append(cp.toChar())
            }
            cp in 0x40..0x7E -> {
                val raw = csiBuilder.toString()
                csiBuilder.setLength(0)
                parseState = ParseState.GROUND
                dispatchCsi(raw, cp.toChar())
            }
            else -> handleGround(cp)
        }
    }

    private fun dispatchCsi(raw: String, finalChar: Char) {
        val isPrivate = raw.startsWith("?")
        val body = if (isPrivate) raw.drop(1) else raw
        if (isPrivate && (finalChar == 'h' || finalChar == 'l')) {
            val enable = finalChar == 'h'
            for (token in body.split(';')) {
                applyDecPrivateMode(token.toIntOrNull() ?: continue, enable)
            }
            return
        }
        if (finalChar == 'm') {
            screen.currentStyle = AnsiVtSgrParser.applySgr(screen.currentStyle, body)
            return
        }

        val params = if (body.isEmpty()) emptyList() else body.split(';').map { it.toIntOrNull() ?: 0 }
        fun p(idx: Int, defaultVal: Int = 1): Int = params.getOrNull(idx)?.takeIf { it > 0 } ?: defaultVal

        screen.wrapPending = false
        when (finalChar) {
            'A' -> screen.cursorRow = (screen.cursorRow - p(0)).coerceAtLeast(0)
            'B' -> screen.cursorRow = (screen.cursorRow + p(0)).coerceAtMost(screen.rows - 1)
            'C' -> screen.cursorCol = (screen.cursorCol + p(0)).coerceAtMost(screen.cols - 1)
            'D' -> screen.cursorCol = (screen.cursorCol - p(0)).coerceAtLeast(0)
            'E' -> {
                screen.cursorRow = (screen.cursorRow + p(0)).coerceAtMost(screen.rows - 1)
                screen.cursorCol = 0
            }
            'F' -> {
                screen.cursorRow = (screen.cursorRow - p(0)).coerceAtLeast(0)
                screen.cursorCol = 0
            }
            'G', '`' -> screen.cursorCol = (p(0) - 1).coerceIn(0, screen.cols - 1)
            'd' -> screen.cursorRow = (p(0) - 1).coerceIn(0, screen.rows - 1)
            'H', 'f' -> {
                screen.cursorRow = (p(0) - 1).coerceIn(0, screen.rows - 1)
                screen.cursorCol = (p(1) - 1).coerceIn(0, screen.cols - 1)
            }
            'J' -> screen.eraseInDisplay(params.firstOrNull() ?: 0)
            'K' -> screen.eraseInLine(params.firstOrNull() ?: 0)
            'X' -> screen.eraseCharacters(p(0))
            'L' -> screen.insertLines(p(0))
            'M' -> screen.deleteLines(p(0))
            'S' -> repeat(p(0)) { screen.scrollRegionUp() }
            'T' -> repeat(p(0)) { screen.scrollRegionDown() }
            'r' -> screen.setScrollRegion(p(0, 1) - 1, p(1, screen.rows) - 1)
            's' -> screen.saveCursor()
            'u' -> screen.restoreCursor()
        }
    }

    private fun applyDecPrivateMode(mode: Int, enable: Boolean) {
        when (mode) {
            1 -> applicationCursorKeys = enable
            7 -> screen.autoWrapMode = enable
            25 -> cursorVisible = enable
            2004 -> bracketedPasteMode = enable
            47, 1047, 1049 -> screen.switchAlternateScreen(mode, enable)
        }
    }
}
