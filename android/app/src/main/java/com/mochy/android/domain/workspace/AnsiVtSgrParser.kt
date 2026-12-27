package com.mochy.android.domain.workspace

/**
 * Pure SGR (`CSI ... m`) attribute parser and East Asian display width classifier for [AnsiVtBuffer].
 */
internal object AnsiVtSgrParser {

    fun applySgr(current: TerminalCellStyle, rawParams: String): TerminalCellStyle {
        if (rawParams.isEmpty()) return TerminalCellStyle()
        val tokens = rawParams.replace(':', ';').split(';')
        val codes = IntArray(tokens.size) { idx -> tokens[idx].toIntOrNull() ?: 0 }

        var style = current
        var i = 0
        while (i < codes.size) {
            when (val code = codes[i]) {
                0 -> style = TerminalCellStyle()
                1 -> style = style.copy(bold = true)
                2 -> style = style.copy(dim = true)
                3 -> style = style.copy(italic = true)
                4 -> style = style.copy(underline = true)
                7 -> style = style.copy(inverse = true)
                22 -> style = style.copy(bold = false, dim = false)
                23 -> style = style.copy(italic = false)
                24 -> style = style.copy(underline = false)
                27 -> style = style.copy(inverse = false)
                in 30..37 -> style = style.copy(foreground = TerminalColor.Ansi16(code - 30))
                39 -> style = style.copy(foreground = TerminalColor.Default)
                in 40..47 -> style = style.copy(background = TerminalColor.Ansi16(code - 40))
                49 -> style = style.copy(background = TerminalColor.Default)
                in 90..97 -> style = style.copy(foreground = TerminalColor.Ansi16(code - 90 + 8))
                in 100..107 -> style = style.copy(background = TerminalColor.Ansi16(code - 100 + 8))
                38, 48 -> {
                    val isForeground = code == 38
                    val mode = codes.getOrNull(i + 1)
                    if (mode == 5 && i + 2 < codes.size) {
                        val idx = codes[i + 2].coerceIn(0, 255)
                        val color = TerminalColor.Indexed256(idx)
                        style = if (isForeground) style.copy(foreground = color) else style.copy(background = color)
                        i += 2
                    } else if (mode == 2 && i + 4 < codes.size) {
                        val r = codes[i + 2].coerceIn(0, 255)
                        val g = codes[i + 3].coerceIn(0, 255)
                        val b = codes[i + 4].coerceIn(0, 255)
                        val color = TerminalColor.TrueColor(r, g, b)
                        style = if (isForeground) style.copy(foreground = color) else style.copy(background = color)
                        i += 4
                    }
                }
            }
            i++
        }
        return style
    }

    /**
     * Returns terminal column width (`1` or `2`) for a Unicode scalar value.
     */
    fun displayWidth(codePoint: Int): Int {
        if (codePoint < 0x1100) return 1
        return if (
            codePoint in 0x1100..0x115F ||
            codePoint in 0x2E80..0x303E ||
            codePoint in 0x3041..0x33BF ||
            codePoint in 0x3400..0x4DBF ||
            codePoint in 0x4E00..0xA4CF ||
            codePoint in 0xAC00..0xD7A3 ||
            codePoint in 0xF900..0xFAFF ||
            codePoint in 0xFE10..0xFE19 ||
            codePoint in 0xFE30..0xFE6B ||
            codePoint in 0xFF01..0xFF60 ||
            codePoint in 0xFFE0..0xFFE6 ||
            codePoint in 0x1F300..0x1FAFF ||
            codePoint in 0x20000..0x3FFFD
        ) {
            2
        } else {
            1
        }
    }
}
