package com.mochy.android.shared.markdown

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class UnifiedDiffHighlighterTest {

    @Test
    fun parsesFileHeadersHunksLineNumbersAndCounts() {
        val diff = """
            --- a/src/Sample.kt
            +++ b/src/Sample.kt
            @@ -10,4 +10,5 @@ fun render() {
             val a = 1
            -val timeout = 30
            +val timeout = 60
            +val retries = 3
             return a
        """.trimIndent()

        val parsed = UnifiedDiffHighlighter.parse(diff)
        assertEquals("a/src/Sample.kt", parsed.oldFile)
        assertEquals("b/src/Sample.kt", parsed.newFile)
        assertEquals(2, parsed.addedCount)
        assertEquals(1, parsed.removedCount)
        assertEquals(1, parsed.hunks.size)

        val hunk = parsed.hunks.single()
        assertEquals(10, hunk.oldStart)
        assertEquals(4, hunk.oldCount)
        assertEquals(10, hunk.newStart)
        assertEquals(5, hunk.newCount)
        assertEquals(5, hunk.lines.size)

        assertEquals(DiffLineKind.CONTEXT, hunk.lines[0].kind)
        assertEquals(10, hunk.lines[0].oldLineNumber)
        assertEquals(10, hunk.lines[0].newLineNumber)

        val removed = hunk.lines[1]
        assertEquals(DiffLineKind.REMOVED, removed.kind)
        assertEquals(11, removed.oldLineNumber)
        assertNull(removed.newLineNumber)
        assertTrue("Paired removed line must carry intraline highlight", removed.highlights.isNotEmpty())
        assertEquals("3", removed.content.substring(removed.highlights[0].start, removed.highlights[0].endExclusive))

        val addedFirst = hunk.lines[2]
        assertEquals(DiffLineKind.ADDED, addedFirst.kind)
        assertNull(addedFirst.oldLineNumber)
        assertEquals(11, addedFirst.newLineNumber)
        assertTrue("Paired added line must carry intraline highlight", addedFirst.highlights.isNotEmpty())
        assertEquals("6", addedFirst.content.substring(addedFirst.highlights[0].start, addedFirst.highlights[0].endExclusive))

        val addedSecond = hunk.lines[3]
        assertEquals(DiffLineKind.ADDED, addedSecond.kind)
        assertEquals(12, addedSecond.newLineNumber)
        assertTrue("Unpaired added line should not fabricate intraline spans", addedSecond.highlights.isEmpty())

        assertEquals(DiffLineKind.CONTEXT, hunk.lines[4].kind)
        assertEquals(12, hunk.lines[4].oldLineNumber)
        assertEquals(13, hunk.lines[4].newLineNumber)
    }

    @Test
    fun parsesSingleLineHunkHeaderWithoutExplicitCount() {
        val diff = """
            @@ -1 +1 @@
            -old
            +new
        """.trimIndent()

        val parsed = UnifiedDiffHighlighter.parse(diff)
        val hunk = parsed.hunks.single()
        assertEquals(1, hunk.oldStart)
        assertEquals(1, hunk.oldCount)
        assertEquals(1, hunk.newStart)
        assertEquals(1, hunk.newCount)
        assertEquals(1, parsed.addedCount)
        assertEquals(1, parsed.removedCount)
    }

    @Test
    fun computesExactIntralineDiffSpansForModifiedAndIdenticalLines() {
        val (eqOld, eqNew) = UnifiedDiffHighlighter.computeIntralineSpans("unchanged", "unchanged")
        assertTrue(eqOld.isEmpty())
        assertTrue(eqNew.isEmpty())

        val oldLine = "val color = tokens.ink3"
        val newLine = "val color = tokens.ink2"
        val (oldSpans, newSpans) = UnifiedDiffHighlighter.computeIntralineSpans(oldLine, newLine)
        assertEquals(1, oldSpans.size)
        assertEquals(1, newSpans.size)
        assertEquals("3", oldLine.substring(oldSpans[0].start, oldSpans[0].endExclusive))
        assertEquals("2", newLine.substring(newSpans[0].start, newSpans[0].endExclusive))

        val multiOld = "fun load(url: String, retry: Boolean)"
        val multiNew = "fun fetch(url: String, retries: Int)"
        val (mOld, mNew) = UnifiedDiffHighlighter.computeIntralineSpans(multiOld, multiNew)
        assertEquals(listOf("load", "retry", "Boolean"), mOld.map { multiOld.substring(it.start, it.endExclusive) })
        assertEquals(listOf("fetch", "retries", "Int"), mNew.map { multiNew.substring(it.start, it.endExclusive) })
    }
}
