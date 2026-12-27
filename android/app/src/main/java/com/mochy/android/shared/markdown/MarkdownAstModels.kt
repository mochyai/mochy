package com.mochy.android.shared.markdown

enum class TableAlignment {
    LEFT,
    CENTER,
    RIGHT,
    NONE,
}

data class MarkdownListItem(
    val inlines: List<MarkdownInline>,
    val children: List<MarkdownBlock> = emptyList(),
)

data class MarkdownTaskItem(
    val checked: Boolean,
    val inlines: List<MarkdownInline>,
    val children: List<MarkdownBlock> = emptyList(),
)

sealed interface MarkdownBlock {
    data class Heading(val level: Int, val inlines: List<MarkdownInline>) : MarkdownBlock
    data class Paragraph(val inlines: List<MarkdownInline>) : MarkdownBlock
    data class CodeBlock(val language: String?, val code: String) : MarkdownBlock
    data class BlockQuote(val blocks: List<MarkdownBlock>) : MarkdownBlock
    data class BulletList(val items: List<MarkdownListItem>) : MarkdownBlock
    data class OrderedList(val start: Int, val items: List<MarkdownListItem>) : MarkdownBlock
    data class TaskList(val items: List<MarkdownTaskItem>) : MarkdownBlock
    data class Table(
        val headers: List<List<MarkdownInline>>,
        val alignments: List<TableAlignment>,
        val rows: List<List<List<MarkdownInline>>>,
    ) : MarkdownBlock

    data object ThematicBreak : MarkdownBlock
}

sealed interface MarkdownInline {
    data class Text(val text: String) : MarkdownInline
    data class Bold(val children: List<MarkdownInline>) : MarkdownInline
    data class Italic(val children: List<MarkdownInline>) : MarkdownInline
    data class Strikethrough(val children: List<MarkdownInline>) : MarkdownInline
    data class Code(val code: String) : MarkdownInline
    data class Link(val label: List<MarkdownInline>, val url: String) : MarkdownInline
}
