package com.mochy.android.shared.markdown

import kotlin.math.min

enum class DiffLineKind {
    FILE_HEADER,
    HUNK_HEADER,
    CONTEXT,
    ADDED,
    REMOVED,
}

data class IntralineSpan(
    val start: Int,
    val endExclusive: Int,
)

data class DiffLine(
    val kind: DiffLineKind,
    val content: String,
    val oldLineNumber: Int? = null,
    val newLineNumber: Int? = null,
    val highlights: List<IntralineSpan> = emptyList(),
)

data class DiffHunk(
    val header: String,
    val oldStart: Int,
    val oldCount: Int,
    val newStart: Int,
    val newCount: Int,
    val lines: List<DiffLine>,
)

data class ParsedUnifiedDiff(
    val oldFile: String?,
    val newFile: String?,
    val hunks: List<DiffHunk>,
    val addedCount: Int,
    val removedCount: Int,
)

/**
 * Pure Kotlin unified-diff parser and intraline highlight span calculator (`---`/`+++`/`@@` hunks,
 * paired `-`/`+` token & character change ranges).
 */
object UnifiedDiffHighlighter {
    private val hunkHeaderRegex = Regex("""^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$""")
    private val tokenSplitRegex = Regex("""[A-Za-z0-9_]+|\s+|[^\sA-Za-z0-9_]""")
    private const val MAX_LCS_TOKENS: Int = 96

    fun parse(diffText: String): ParsedUnifiedDiff {
        if (diffText.isBlank()) {
            return ParsedUnifiedDiff(
                oldFile = null,
                newFile = null,
                hunks = emptyList(),
                addedCount = 0,
                removedCount = 0,
            )
        }

        val lines = diffText.replace("\r\n", "\n").replace('\r', '\n').split('\n')
        var oldFile: String? = null
        var newFile: String? = null
        val hunks = mutableListOf<DiffHunk>()
        var addedTotal = 0
        var removedTotal = 0

        var activeHeader: String? = null
        var activeOldStart = 0
        var activeOldCount = 0
        var activeNewStart = 0
        var activeNewCount = 0
        var oldLine = 0
        var newLine = 0
        var activeLines = mutableListOf<DiffLine>()

        fun flushHunk() {
            val header = activeHeader ?: return
            hunks += DiffHunk(
                header = header,
                oldStart = activeOldStart,
                oldCount = activeOldCount,
                newStart = activeNewStart,
                newCount = activeNewCount,
                lines = enrichIntralineHighlights(activeLines),
            )
            activeHeader = null
            activeLines = mutableListOf()
        }

        for (raw in lines) {
            when {
                raw.startsWith("--- ") && activeHeader == null -> {
                    oldFile = raw.removePrefix("--- ").trim()
                }
                raw.startsWith("+++ ") && activeHeader == null -> {
                    newFile = raw.removePrefix("+++ ").trim()
                }
                raw.startsWith("@@ ") -> {
                    val match = hunkHeaderRegex.matchEntire(raw)
                    if (match != null) {
                        flushHunk()
                        activeHeader = raw
                        activeOldStart = match.groupValues[1].toInt()
                        activeOldCount = match.groupValues[2].toIntOrNull() ?: 1
                        activeNewStart = match.groupValues[3].toInt()
                        activeNewCount = match.groupValues[4].toIntOrNull() ?: 1
                        oldLine = activeOldStart
                        newLine = activeNewStart
                    }
                }
                raw.startsWith("\\ No newline at end of file") -> Unit
                activeHeader != null -> {
                    when {
                        raw.startsWith("+") -> {
                            activeLines += DiffLine(
                                kind = DiffLineKind.ADDED,
                                content = raw.substring(1),
                                oldLineNumber = null,
                                newLineNumber = newLine++,
                            )
                            addedTotal++
                        }
                        raw.startsWith("-") -> {
                            activeLines += DiffLine(
                                kind = DiffLineKind.REMOVED,
                                content = raw.substring(1),
                                oldLineNumber = oldLine++,
                                newLineNumber = null,
                            )
                            removedTotal++
                        }
                        raw.startsWith(" ") -> {
                            activeLines += DiffLine(
                                kind = DiffLineKind.CONTEXT,
                                content = raw.substring(1),
                                oldLineNumber = oldLine++,
                                newLineNumber = newLine++,
                            )
                        }
                        raw.isNotEmpty() -> {
                            activeLines += DiffLine(
                                kind = DiffLineKind.CONTEXT,
                                content = raw,
                                oldLineNumber = oldLine++,
                                newLineNumber = newLine++,
                            )
                        }
                    }
                }
            }
        }
        flushHunk()

        return ParsedUnifiedDiff(
            oldFile = oldFile,
            newFile = newFile,
            hunks = hunks,
            addedCount = addedTotal,
            removedCount = removedTotal,
        )
    }

    /**
     * Computes changed intraline ranges `(removedSpans, addedSpans)` between a paired old and new
     * line using prefix/suffix trimming plus bounded token-level LCS.
     */
    fun computeIntralineSpans(
        oldText: String,
        newText: String,
    ): Pair<List<IntralineSpan>, List<IntralineSpan>> {
        if (oldText == newText) return emptyList<IntralineSpan>() to emptyList()
        if (oldText.isEmpty()) {
            return emptyList<IntralineSpan>() to listOf(IntralineSpan(0, newText.length))
        }
        if (newText.isEmpty()) {
            return listOf(IntralineSpan(0, oldText.length)) to emptyList()
        }

        val minLen = min(oldText.length, newText.length)
        var prefix = 0
        while (prefix < minLen && oldText[prefix] == newText[prefix]) {
            prefix++
        }

        var suffix = 0
        val maxSuffix = minLen - prefix
        while (suffix < maxSuffix &&
            oldText[oldText.length - 1 - suffix] == newText[newText.length - 1 - suffix]
        ) {
            suffix++
        }

        val oldMidEnd = oldText.length - suffix
        val newMidEnd = newText.length - suffix
        val oldMid = oldText.substring(prefix, oldMidEnd)
        val newMid = newText.substring(prefix, newMidEnd)

        val oldTokens = tokenize(oldMid, prefix)
        val newTokens = tokenize(newMid, prefix)

        if (oldTokens.size > 1 &&
            newTokens.size > 1 &&
            oldTokens.size <= MAX_LCS_TOKENS &&
            newTokens.size <= MAX_LCS_TOKENS
        ) {
            return diffTokensWithLcs(oldTokens, newTokens)
        }

        val oldSpans = if (prefix < oldMidEnd) listOf(IntralineSpan(prefix, oldMidEnd)) else emptyList()
        val newSpans = if (prefix < newMidEnd) listOf(IntralineSpan(prefix, newMidEnd)) else emptyList()
        return oldSpans to newSpans
    }

    private fun enrichIntralineHighlights(rawLines: List<DiffLine>): List<DiffLine> {
        val result = rawLines.toMutableList()
        var i = 0
        while (i < result.size) {
            if (result[i].kind != DiffLineKind.REMOVED) {
                i++
                continue
            }
            val remStart = i
            while (i < result.size && result[i].kind == DiffLineKind.REMOVED) i++
            val remEnd = i

            val addStart = i
            while (i < result.size && result[i].kind == DiffLineKind.ADDED) i++
            val addEnd = i

            val pairCount = min(remEnd - remStart, addEnd - addStart)
            for (k in 0 until pairCount) {
                val remLine = result[remStart + k]
                val addLine = result[addStart + k]
                val (remSpans, addSpans) = computeIntralineSpans(remLine.content, addLine.content)
                result[remStart + k] = remLine.copy(highlights = remSpans)
                result[addStart + k] = addLine.copy(highlights = addSpans)
            }
        }
        return result
    }

    private data class IndexedToken(val text: String, val start: Int, val end: Int)

    private fun tokenize(text: String, baseOffset: Int): List<IndexedToken> =
        tokenSplitRegex.findAll(text).map { match ->
            IndexedToken(
                text = match.value,
                start = baseOffset + match.range.first,
                end = baseOffset + match.range.last + 1,
            )
        }.toList()

    private fun diffTokensWithLcs(
        oldTokens: List<IndexedToken>,
        newTokens: List<IndexedToken>,
    ): Pair<List<IntralineSpan>, List<IntralineSpan>> {
        val m = oldTokens.size
        val n = newTokens.size
        val dp = Array(m + 1) { IntArray(n + 1) }
        for (i in m - 1 downTo 0) {
            for (j in n - 1 downTo 0) {
                dp[i][j] = if (oldTokens[i].text == newTokens[j].text) {
                    dp[i + 1][j + 1] + 1
                } else {
                    maxOf(dp[i + 1][j], dp[i][j + 1])
                }
            }
        }

        val oldChanged = mutableListOf<IntralineSpan>()
        val newChanged = mutableListOf<IntralineSpan>()
        var i = 0
        var j = 0
        while (i < m && j < n) {
            when {
                oldTokens[i].text == newTokens[j].text -> {
                    i++
                    j++
                }
                dp[i + 1][j] >= dp[i][j + 1] -> {
                    appendMergedSpan(oldChanged, oldTokens[i].start, oldTokens[i].end)
                    i++
                }
                else -> {
                    appendMergedSpan(newChanged, newTokens[j].start, newTokens[j].end)
                    j++
                }
            }
        }
        while (i < m) {
            appendMergedSpan(oldChanged, oldTokens[i].start, oldTokens[i].end)
            i++
        }
        while (j < n) {
            appendMergedSpan(newChanged, newTokens[j].start, newTokens[j].end)
            j++
        }
        return oldChanged to newChanged
    }

    private fun appendMergedSpan(
        spans: MutableList<IntralineSpan>,
        start: Int,
        endExclusive: Int,
    ) {
        if (start >= endExclusive) return
        val last = spans.lastOrNull()
        if (last != null && last.endExclusive == start) {
            spans[spans.lastIndex] = IntralineSpan(last.start, endExclusive)
        } else {
            spans += IntralineSpan(start, endExclusive)
        }
    }
}
