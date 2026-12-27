package com.mochy.android.shared.markdown

/**
 * Pure Kotlin Markdown AST parser supporting CommonMark headings, paragraphs, fenced code blocks,
 * blockquotes, nested bullet/ordered/task lists, thematic breaks, GFM tables, and inline spans.
 */
object MochyMarkdownParser {
    private val headingRegex = Regex("""^ {0,3}(#{1,6})(?:[ \t]+(.*?))?(?:[ \t]+#+)?[ \t]*$""")
    private val fenceOpenRegex = Regex("""^ {0,3}(`{3,}|~{3,})[ \t]*(.*)$""")
    private val thematicBreakRegex = Regex("""^ {0,3}(?:(\*[ \t]*){3,}|(-[ \t]*){3,}|(_[ \t]*){3,})$""")
    private val taskItemRegex = Regex("""^([ \t]*)[-*+][ \t]+\[([ xX])\][ \t]+(.*)$""")
    private val bulletItemRegex = Regex("""^([ \t]*)[-*+][ \t]+(.*)$""")
    private val orderedItemRegex = Regex("""^([ \t]*)(\d{1,9})[.)][ \t]+(.*)$""")
    private val tableSepCellRegex = Regex("""^:?-{3,}:?$""")

    fun parse(markdown: String): List<MarkdownBlock> {
        if (markdown.isEmpty()) return emptyList()
        val normalized = markdown.replace("\r\n", "\n").replace('\r', '\n')
        return parseLines(normalized.split('\n'))
    }

    fun parseInlines(text: String): List<MarkdownInline> =
        MarkdownInlineParser.parse(text)

    private fun parseLines(lines: List<String>): List<MarkdownBlock> {
        val blocks = mutableListOf<MarkdownBlock>()
        var i = 0
        while (i < lines.size) {
            val line = lines[i]
            if (line.isBlank()) {
                i++
                continue
            }

            val fence = fenceOpenRegex.matchEntire(line)
            if (fence != null) {
                val parsed = parseCodeBlock(lines, i, fence)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            val heading = headingRegex.matchEntire(line)
            if (heading != null) {
                val level = heading.groupValues[1].length.coerceIn(1, 6)
                val text = heading.groupValues[2].trim()
                blocks += MarkdownBlock.Heading(level = level, inlines = parseInlines(text))
                i++
                continue
            }

            if (isTableStart(lines, i)) {
                val parsed = parseTable(lines, i)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            if (thematicBreakRegex.matches(line)) {
                blocks += MarkdownBlock.ThematicBreak
                i++
                continue
            }

            if (isBlockQuoteLine(line)) {
                val parsed = parseBlockQuote(lines, i)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            if (taskItemRegex.matches(line)) {
                val parsed = parseTaskList(lines, i)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            if (bulletItemRegex.matches(line)) {
                val parsed = parseBulletList(lines, i)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            if (orderedItemRegex.matches(line)) {
                val parsed = parseOrderedList(lines, i)
                blocks += parsed.first
                i = parsed.second
                continue
            }

            val paraLines = mutableListOf(line.trim())
            i++
            while (i < lines.size && lines[i].isNotBlank() && !isBlockStarter(lines, i)) {
                paraLines += lines[i].trim()
                i++
            }
            blocks += MarkdownBlock.Paragraph(parseInlines(paraLines.joinToString("\n")))
        }
        return blocks
    }

    private fun isBlockStarter(lines: List<String>, index: Int): Boolean {
        val line = lines[index]
        return fenceOpenRegex.matches(line) ||
            headingRegex.matches(line) ||
            isTableStart(lines, index) ||
            thematicBreakRegex.matches(line) ||
            isBlockQuoteLine(line) ||
            taskItemRegex.matches(line) ||
            bulletItemRegex.matches(line) ||
            orderedItemRegex.matches(line)
    }

    private fun parseCodeBlock(
        lines: List<String>,
        startIndex: Int,
        fenceMatch: MatchResult,
    ): Pair<MarkdownBlock.CodeBlock, Int> {
        val fenceSeq = fenceMatch.groupValues[1]
        val fenceChar = fenceSeq[0]
        val fenceLen = fenceSeq.length
        val rawInfo = fenceMatch.groupValues[2].trim()
        val language = rawInfo.substringBefore(' ').ifBlank { null }
        val closeRegex = Regex("""^ {0,3}$fenceChar{$fenceLen,}[ \t]*$""")

        val codeLines = mutableListOf<String>()
        var i = startIndex + 1
        while (i < lines.size) {
            if (closeRegex.matches(lines[i])) {
                i++
                break
            }
            codeLines += lines[i]
            i++
        }
        return MarkdownBlock.CodeBlock(language = language, code = codeLines.joinToString("\n")) to i
    }

    private fun isBlockQuoteLine(line: String): Boolean =
        line.trimStart(' ').let { trimmed ->
            (line.length - trimmed.length) <= 3 && trimmed.startsWith('>')
        }

    private fun parseBlockQuote(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.BlockQuote, Int> {
        val innerLines = mutableListOf<String>()
        var i = startIndex
        while (i < lines.size && isBlockQuoteLine(lines[i])) {
            val afterMarker = lines[i].trimStart(' ').removePrefix(">")
            innerLines += if (afterMarker.startsWith(' ')) afterMarker.substring(1) else afterMarker
            i++
        }
        return MarkdownBlock.BlockQuote(blocks = parseLines(innerLines)) to i
    }

    private fun parseTaskList(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.TaskList, Int> {
        val baseIndent = leadingIndent(lines[startIndex])
        val items = mutableListOf<MarkdownTaskItem>()
        var i = startIndex
        while (i < lines.size) {
            val match = taskItemRegex.matchEntire(lines[i]) ?: break
            if (indentWidth(match.groupValues[1]) != baseIndent) break
            val checked = match.groupValues[2].equals("x", ignoreCase = true)
            val text = match.groupValues[3].trim()
            val (children, nextIndex) = collectIndentedChildren(lines, i + 1, baseIndent)
            items += MarkdownTaskItem(checked = checked, inlines = parseInlines(text), children = children)
            i = nextIndex
        }
        return MarkdownBlock.TaskList(items = items) to i
    }

    private fun parseBulletList(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.BulletList, Int> {
        val baseIndent = leadingIndent(lines[startIndex])
        val items = mutableListOf<MarkdownListItem>()
        var i = startIndex
        while (i < lines.size) {
            if (taskItemRegex.matches(lines[i]) && leadingIndent(lines[i]) == baseIndent) break
            val match = bulletItemRegex.matchEntire(lines[i]) ?: break
            if (indentWidth(match.groupValues[1]) != baseIndent) break
            val text = match.groupValues[2].trim()
            val (children, nextIndex) = collectIndentedChildren(lines, i + 1, baseIndent)
            items += MarkdownListItem(inlines = parseInlines(text), children = children)
            i = nextIndex
        }
        return MarkdownBlock.BulletList(items = items) to i
    }

    private fun parseOrderedList(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.OrderedList, Int> {
        val firstMatch = orderedItemRegex.matchEntire(lines[startIndex])
            ?: return MarkdownBlock.OrderedList(start = 1, items = emptyList()) to (startIndex + 1)
        val baseIndent = indentWidth(firstMatch.groupValues[1])
        val startNum = firstMatch.groupValues[2].toIntOrNull() ?: 1
        val items = mutableListOf<MarkdownListItem>()
        var i = startIndex
        while (i < lines.size) {
            val match = orderedItemRegex.matchEntire(lines[i]) ?: break
            if (indentWidth(match.groupValues[1]) != baseIndent) break
            val text = match.groupValues[3].trim()
            val (children, nextIndex) = collectIndentedChildren(lines, i + 1, baseIndent)
            items += MarkdownListItem(inlines = parseInlines(text), children = children)
            i = nextIndex
        }
        return MarkdownBlock.OrderedList(start = startNum, items = items) to i
    }

    private fun collectIndentedChildren(
        lines: List<String>,
        startIndex: Int,
        parentIndent: Int,
    ): Pair<List<MarkdownBlock>, Int> {
        val nested = mutableListOf<String>()
        var i = startIndex
        while (i < lines.size) {
            val candidate = lines[i]
            if (candidate.isBlank()) {
                val nextNonBlank = ((i + 1) until lines.size).firstOrNull { lines[it].isNotBlank() }
                if (nextNonBlank != null && leadingIndent(lines[nextNonBlank]) >= parentIndent + 2) {
                    nested += ""
                    i++
                    continue
                }
                break
            }
            if (leadingIndent(candidate) >= parentIndent + 2) {
                nested += candidate
                i++
            } else {
                break
            }
        }
        if (nested.isEmpty()) return emptyList<MarkdownBlock>() to i
        val minIndent = nested.filter { it.isNotBlank() }.minOfOrNull { leadingIndent(it) } ?: 0
        val dedented = nested.map { line -> if (line.isBlank()) "" else stripIndent(line, minIndent) }
        return parseLines(dedented) to i
    }

    private fun isTableStart(lines: List<String>, index: Int): Boolean {
        if (index + 1 >= lines.size) return false
        val headerLine = lines[index]
        val sepLine = lines[index + 1]
        if (!headerLine.contains('|') || !sepLine.contains('-')) return false
        val headerCells = splitTableRow(headerLine)
        val sepCells = splitTableRow(sepLine)
        return headerCells.isNotEmpty() &&
            sepCells.size == headerCells.size &&
            sepCells.all { tableSepCellRegex.matches(it) }
    }

    private fun parseTable(lines: List<String>, startIndex: Int): Pair<MarkdownBlock.Table, Int> {
        val headerCells = splitTableRow(lines[startIndex])
        val sepCells = splitTableRow(lines[startIndex + 1])
        val alignments = sepCells.map { cell ->
            val left = cell.startsWith(':')
            val right = cell.endsWith(':')
            when {
                left && right -> TableAlignment.CENTER
                left -> TableAlignment.LEFT
                right -> TableAlignment.RIGHT
                else -> TableAlignment.NONE
            }
        }
        val columnCount = headerCells.size
        val headers = headerCells.map { parseInlines(it) }
        val rows = mutableListOf<List<List<MarkdownInline>>>()
        var i = startIndex + 2
        while (i < lines.size) {
            val rowLine = lines[i]
            if (rowLine.isBlank() || !rowLine.contains('|')) break
            if (fenceOpenRegex.matches(rowLine) || headingRegex.matches(rowLine) || isBlockQuoteLine(rowLine)) break
            val rawCells = splitTableRow(rowLine)
            rows += List(columnCount) { col -> parseInlines(rawCells.getOrNull(col).orEmpty()) }
            i++
        }
        return MarkdownBlock.Table(headers = headers, alignments = alignments, rows = rows) to i
    }

    private fun splitTableRow(line: String): List<String> {
        var trimmed = line.trim()
        if (trimmed.startsWith('|')) trimmed = trimmed.substring(1)
        if (trimmed.endsWith('|') && !trimmed.endsWith("\\|")) {
            trimmed = trimmed.substring(0, trimmed.length - 1)
        }
        val cells = mutableListOf<String>()
        val current = StringBuilder()
        var i = 0
        while (i < trimmed.length) {
            if (trimmed[i] == '\\' && i + 1 < trimmed.length && trimmed[i + 1] == '|') {
                current.append('|')
                i += 2
            } else if (trimmed[i] == '|') {
                cells += current.toString().trim()
                current.setLength(0)
                i++
            } else {
                current.append(trimmed[i])
                i++
            }
        }
        cells += current.toString().trim()
        return cells
    }

    private fun leadingIndent(line: String): Int =
        indentWidth(line.takeWhile { it == ' ' || it == '\t' })

    private fun indentWidth(prefix: String): Int {
        var total = 0
        for (ch in prefix) {
            total += if (ch == '\t') 4 else 1
        }
        return total
    }

    private fun stripIndent(line: String, spacesToStrip: Int): String {
        var remaining = spacesToStrip
        var idx = 0
        while (idx < line.length && remaining > 0) {
            when (line[idx]) {
                ' ' -> {
                    remaining--
                    idx++
                }
                '\t' -> {
                    remaining -= 4
                    idx++
                }
                else -> break
            }
        }
        return line.substring(idx)
    }
}
