package com.mochy.android.shared.markdown

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class MochyMarkdownParserTest {

    @Test
    fun parsesHeadingsH1ThroughH4AndThematicBreak() {
        val md = """
            # Heading One
            ## Heading Two ##
            ### Heading Three
            #### Heading Four

            ---
        """.trimIndent()

        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(5, blocks.size)
        assertEquals(MarkdownBlock.Heading(1, listOf(MarkdownInline.Text("Heading One"))), blocks[0])
        assertEquals(MarkdownBlock.Heading(2, listOf(MarkdownInline.Text("Heading Two"))), blocks[1])
        assertEquals(MarkdownBlock.Heading(3, listOf(MarkdownInline.Text("Heading Three"))), blocks[2])
        assertEquals(MarkdownBlock.Heading(4, listOf(MarkdownInline.Text("Heading Four"))), blocks[3])
        assertEquals(MarkdownBlock.ThematicBreak, blocks[4])
    }

    @Test
    fun parsesInlineBoldItalicStrikethroughCodeAndLinks() {
        val md = "Read **bold**, *italic*, ~~old~~, `val x = 1`, snake_case_id, and [Mochy](https://mochy.example/docs)."
        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(1, blocks.size)
        val para = blocks[0] as MarkdownBlock.Paragraph

        assertEquals(
            listOf(
                MarkdownInline.Text("Read "),
                MarkdownInline.Bold(listOf(MarkdownInline.Text("bold"))),
                MarkdownInline.Text(", "),
                MarkdownInline.Italic(listOf(MarkdownInline.Text("italic"))),
                MarkdownInline.Text(", "),
                MarkdownInline.Strikethrough(listOf(MarkdownInline.Text("old"))),
                MarkdownInline.Text(", "),
                MarkdownInline.Code("val x = 1"),
                MarkdownInline.Text(", snake_case_id, and "),
                MarkdownInline.Link(
                    label = listOf(MarkdownInline.Text("Mochy")),
                    url = "https://mochy.example/docs",
                ),
                MarkdownInline.Text("."),
            ),
            para.inlines,
        )
    }

    @Test
    fun parsesFencedCodeBlocksWithAndWithoutLanguage() {
        val md = """
            ```kotlin
            fun greet(name: String) = "Hi, ${'$'}name"
            ```

            ```
            plain block
            ```
        """.trimIndent()

        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(2, blocks.size)

        val kotlinBlock = blocks[0] as MarkdownBlock.CodeBlock
        assertEquals("kotlin", kotlinBlock.language)
        assertEquals("fun greet(name: String) = \"Hi, \$name\"", kotlinBlock.code)

        val plainBlock = blocks[1] as MarkdownBlock.CodeBlock
        assertNull(plainBlock.language)
        assertEquals("plain block", plainBlock.code)
    }

    @Test
    fun parsesBlockQuotesAndNestedBlocks() {
        val md = """
            > First quoted line
            >
            > > Nested quote
        """.trimIndent()

        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(1, blocks.size)
        val quote = blocks[0] as MarkdownBlock.BlockQuote
        assertEquals(2, quote.blocks.size)
        assertEquals(MarkdownBlock.Paragraph(listOf(MarkdownInline.Text("First quoted line"))), quote.blocks[0])
        val nested = quote.blocks[1] as MarkdownBlock.BlockQuote
        assertEquals(listOf(MarkdownBlock.Paragraph(listOf(MarkdownInline.Text("Nested quote")))), nested.blocks)
    }

    @Test
    fun parsesNestedBulletOrderedAndTaskLists() {
        val md = """
            - Parent item
              - Child alpha
              - Child beta
            - Second item

            3. Third step
            4. Fourth step

            - [x] Completed task
            - [ ] Pending task
        """.trimIndent()

        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(3, blocks.size)

        val bulletList = blocks[0] as MarkdownBlock.BulletList
        assertEquals(2, bulletList.items.size)
        assertEquals(listOf(MarkdownInline.Text("Parent item")), bulletList.items[0].inlines)
        val nestedBullet = bulletList.items[0].children.single() as MarkdownBlock.BulletList
        assertEquals(2, nestedBullet.items.size)
        assertEquals(listOf(MarkdownInline.Text("Child alpha")), nestedBullet.items[0].inlines)

        val orderedList = blocks[1] as MarkdownBlock.OrderedList
        assertEquals(3, orderedList.start)
        assertEquals(2, orderedList.items.size)

        val taskList = blocks[2] as MarkdownBlock.TaskList
        assertEquals(2, taskList.items.size)
        assertTrue(taskList.items[0].checked)
        assertFalse(taskList.items[1].checked)
        assertEquals(listOf(MarkdownInline.Text("Pending task")), taskList.items[1].inlines)
    }

    @Test
    fun parsesGfmTablesWithAlignmentsAndEscapedPipes() {
        val md = """
            | Column | Align | Value |
            | :--- | :---: | ---: |
            | **Name** | center | `42` |
            | A \| B | mid | 100 |
        """.trimIndent()

        val blocks = MochyMarkdownParser.parse(md)
        assertEquals(1, blocks.size)
        val table = blocks[0] as MarkdownBlock.Table

        assertEquals(3, table.headers.size)
        assertEquals(
            listOf(TableAlignment.LEFT, TableAlignment.CENTER, TableAlignment.RIGHT),
            table.alignments,
        )
        assertEquals(2, table.rows.size)
        assertEquals(listOf(MarkdownInline.Bold(listOf(MarkdownInline.Text("Name")))), table.rows[0][0])
        assertEquals(listOf(MarkdownInline.Code("42")), table.rows[0][2])
        assertEquals(listOf(MarkdownInline.Text("A | B")), table.rows[1][0])
    }
}
