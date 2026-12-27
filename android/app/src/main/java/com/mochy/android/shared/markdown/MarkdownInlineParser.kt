package com.mochy.android.shared.markdown

/**
 * Pure Kotlin inline Markdown parser handling escaped punctuation, code spans, links,
 * bold/italic emphasis (with word-boundary guards for underscores), and strikethrough.
 */
internal object MarkdownInlineParser {
    fun parse(text: String): List<MarkdownInline> {
        if (text.isEmpty()) return emptyList()
        val out = mutableListOf<MarkdownInline>()
        val plain = StringBuilder()
        var i = 0

        fun flushPlain() {
            if (plain.isNotEmpty()) {
                appendInline(out, MarkdownInline.Text(plain.toString()))
                plain.setLength(0)
            }
        }

        while (i < text.length) {
            val ch = text[i]

            if (ch == '\\' && i + 1 < text.length && isEscapablePunctuation(text[i + 1])) {
                plain.append(text[i + 1])
                i += 2
                continue
            }

            if (ch == '`') {
                val parsed = parseCodeSpan(text, i)
                if (parsed != null) {
                    flushPlain()
                    appendInline(out, parsed.first)
                    i = parsed.second
                    continue
                }
            }

            if (ch == '[') {
                val parsed = parseLink(text, i)
                if (parsed != null) {
                    flushPlain()
                    appendInline(out, parsed.first)
                    i = parsed.second
                    continue
                }
            }

            if (text.startsWith("***", i) || text.startsWith("___", i)) {
                val marker = text.substring(i, i + 3)
                val wordGuard = marker[0] == '_'
                if (!wordGuard || isValidOpenBoundary(text, i)) {
                    val close = findClosingDelimiter(text, i + 3, marker, requireWordBoundary = wordGuard)
                    if (close > i + 3) {
                        flushPlain()
                        val inner = parse(text.substring(i + 3, close))
                        appendInline(out, MarkdownInline.Bold(listOf(MarkdownInline.Italic(inner))))
                        i = close + 3
                        continue
                    }
                }
            }

            if (text.startsWith("**", i) || text.startsWith("__", i)) {
                val marker = text.substring(i, i + 2)
                val wordGuard = marker[0] == '_'
                if (!wordGuard || isValidOpenBoundary(text, i)) {
                    val close = findClosingDelimiter(text, i + 2, marker, requireWordBoundary = wordGuard)
                    if (close > i + 2) {
                        flushPlain()
                        appendInline(out, MarkdownInline.Bold(parse(text.substring(i + 2, close))))
                        i = close + 2
                        continue
                    }
                }
            }

            if (text.startsWith("~~", i)) {
                val close = findClosingDelimiter(text, i + 2, "~~", requireWordBoundary = false)
                if (close > i + 2) {
                    flushPlain()
                    appendInline(out, MarkdownInline.Strikethrough(parse(text.substring(i + 2, close))))
                    i = close + 2
                    continue
                }
            }

            if (ch == '*' || ch == '_') {
                val marker = ch.toString()
                val wordGuard = ch == '_'
                if (!wordGuard || isValidOpenBoundary(text, i)) {
                    val close = findClosingDelimiter(text, i + 1, marker, requireWordBoundary = wordGuard)
                    if (close > i + 1) {
                        flushPlain()
                        appendInline(out, MarkdownInline.Italic(parse(text.substring(i + 1, close))))
                        i = close + 1
                        continue
                    }
                }
            }

            plain.append(ch)
            i++
        }

        flushPlain()
        return out
    }

    private fun parseCodeSpan(text: String, start: Int): Pair<MarkdownInline.Code, Int>? {
        var ticks = 0
        while (start + ticks < text.length && text[start + ticks] == '`') ticks++
        val contentStart = start + ticks
        var pos = contentStart
        while (pos < text.length) {
            if (text[pos] == '`') {
                var run = 0
                while (pos + run < text.length && text[pos + run] == '`') run++
                if (run == ticks) {
                    var raw = text.substring(contentStart, pos)
                    if (raw.length >= 2 && raw.startsWith(' ') && raw.endsWith(' ') && raw.any { it != ' ' }) {
                        raw = raw.substring(1, raw.length - 1)
                    }
                    return MarkdownInline.Code(raw) to (pos + ticks)
                }
                pos += run
            } else {
                pos++
            }
        }
        return null
    }

    private fun parseLink(text: String, start: Int): Pair<MarkdownInline.Link, Int>? {
        var depth = 0
        var closeBracket = -1
        var i = start
        while (i < text.length) {
            when (text[i]) {
                '\\' -> i += 2
                '[' -> {
                    depth++
                    i++
                }
                ']' -> {
                    depth--
                    if (depth == 0) {
                        closeBracket = i
                        break
                    }
                    i++
                }
                else -> i++
            }
        }
        if (closeBracket < 0 || closeBracket + 1 >= text.length || text[closeBracket + 1] != '(') {
            return null
        }
        var parenDepth = 0
        var closeParen = -1
        var j = closeBracket + 1
        while (j < text.length) {
            when (text[j]) {
                '\\' -> j += 2
                '(' -> {
                    parenDepth++
                    j++
                }
                ')' -> {
                    parenDepth--
                    if (parenDepth == 0) {
                        closeParen = j
                        break
                    }
                    j++
                }
                else -> j++
            }
        }
        if (closeParen < 0) return null
        val labelText = text.substring(start + 1, closeBracket)
        val urlText = text.substring(closeBracket + 2, closeParen).trim()
        if (urlText.isEmpty()) return null
        return MarkdownInline.Link(label = parse(labelText), url = urlText) to (closeParen + 1)
    }

    private fun findClosingDelimiter(
        text: String,
        fromIndex: Int,
        marker: String,
        requireWordBoundary: Boolean,
    ): Int {
        var pos = fromIndex
        while (pos <= text.length - marker.length) {
            if (text[pos] == '\\') {
                pos += 2
                continue
            }
            if (text.startsWith(marker, pos)) {
                val afterIdx = pos + marker.length
                val prevChar = text.getOrNull(pos - 1)
                val nextChar = text.getOrNull(afterIdx)
                val boundaryOk = !requireWordBoundary || (nextChar == null || !nextChar.isLetterOrDigit())
                if (prevChar != null && !prevChar.isWhitespace() && boundaryOk) {
                    return pos
                }
            }
            pos++
        }
        return -1
    }

    private fun isValidOpenBoundary(text: String, index: Int): Boolean {
        val prev = text.getOrNull(index - 1)
        return prev == null || !prev.isLetterOrDigit()
    }

    private fun isEscapablePunctuation(ch: Char): Boolean =
        ch in "\\`*_{}[]()#+-.!~|"

    private fun appendInline(out: MutableList<MarkdownInline>, node: MarkdownInline) {
        if (node is MarkdownInline.Text && out.lastOrNull() is MarkdownInline.Text) {
            val prev = out.removeAt(out.lastIndex) as MarkdownInline.Text
            out += MarkdownInline.Text(prev.text + node.text)
        } else {
            out += node
        }
    }
}
