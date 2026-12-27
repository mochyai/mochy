package com.mochy.android.shared.markdown

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.MochyTypography

/**
 * Pure Compose Markdown renderer consuming [MochyMarkdownParser.parse] with Mochy typography,
 * semantic ink tokens, clickable links, `.tool-code-well` fenced blocks, and single-owner
 * `0.5.dp` bordered GFM tables.
 */
@Composable
fun MochyMarkdownText(
    markdown: String,
    modifier: Modifier = Modifier,
    textColor: Color = Color.Unspecified,
    showCodeLineNumbers: Boolean = false,
    compactDocumentStyle: Boolean = false,
    onLinkClick: (String) -> Unit = {},
    onCopyCode: ((String) -> Unit)? = null,
) {
    val blocks = remember(markdown) { MochyMarkdownParser.parse(markdown) }
    val tokens = MochyTheme.tokens
    val resolvedColor = if (textColor == Color.Unspecified) tokens.ink else textColor

    MarkdownBlockColumn(
        blocks = blocks,
        textColor = resolvedColor,
        showCodeLineNumbers = showCodeLineNumbers,
        compactDocumentStyle = compactDocumentStyle,
        onLinkClick = onLinkClick,
        onCopyCode = onCopyCode,
        modifier = modifier,
    )
}

@Composable
private fun MarkdownBlockColumn(
    blocks: List<MarkdownBlock>,
    textColor: Color,
    showCodeLineNumbers: Boolean,
    compactDocumentStyle: Boolean,
    onLinkClick: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Column(
        modifier = modifier,
        verticalArrangement = Arrangement.spacedBy(if (compactDocumentStyle) 6.dp else 8.dp),
    ) {
        blocks.forEach { block ->
            val clickableLinks = !compactDocumentStyle
            when (block) {
                is MarkdownBlock.Heading -> {
                    MochyText(
                        text = buildMarkdownInlineAnnotatedString(block.inlines, tokens, typography, onLinkClick, clickableLinks),
                        style = resolveMarkdownHeadingStyle(block.level, typography, compactDocumentStyle),
                        color = textColor,
                    )
                }

                is MarkdownBlock.Paragraph -> {
                    MochyText(
                        text = buildMarkdownInlineAnnotatedString(block.inlines, tokens, typography, onLinkClick, clickableLinks),
                        style = typography.body,
                        color = textColor,
                    )
                }

                is MarkdownBlock.CodeBlock -> {
                    MochyCodeBlockWell(
                        code = block.code,
                        language = block.language,
                        showHeader = !compactDocumentStyle,
                        showLineNumbers = showCodeLineNumbers && !compactDocumentStyle,
                        onCopy = if (compactDocumentStyle) null else onCopyCode,
                    )
                }

                is MarkdownBlock.BlockQuote -> {
                    BlockQuoteSurface(
                        blocks = block.blocks,
                        showCodeLineNumbers = showCodeLineNumbers,
                        compactDocumentStyle = compactDocumentStyle,
                        onLinkClick = onLinkClick,
                        onCopyCode = onCopyCode,
                    )
                }

                is MarkdownBlock.BulletList -> {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        block.items.forEach { item ->
                            ListItemRow(
                                marker = {
                                    MochyText(
                                        text = "\u2022",
                                        style = typography.body,
                                        color = tokens.ink2,
                                    )
                                },
                                inlines = item.inlines,
                                children = item.children,
                                textColor = textColor,
                                showCodeLineNumbers = showCodeLineNumbers,
                                compactDocumentStyle = compactDocumentStyle,
                                onLinkClick = onLinkClick,
                                onCopyCode = onCopyCode,
                            )
                        }
                    }
                }

                is MarkdownBlock.OrderedList -> {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        block.items.forEachIndexed { index, item ->
                            ListItemRow(
                                marker = {
                                    MochyText(
                                        text = "${block.start + index}.",
                                        style = typography.body,
                                        color = tokens.ink2,
                                        tabularNums = true,
                                    )
                                },
                                inlines = item.inlines,
                                children = item.children,
                                textColor = textColor,
                                showCodeLineNumbers = showCodeLineNumbers,
                                compactDocumentStyle = compactDocumentStyle,
                                onLinkClick = onLinkClick,
                                onCopyCode = onCopyCode,
                            )
                        }
                    }
                }

                is MarkdownBlock.TaskList -> {
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        block.items.forEach { item ->
                            ListItemRow(
                                marker = {
                                    TaskCheckboxGlyph(
                                        checked = item.checked,
                                        modifier = Modifier.padding(top = 4.dp),
                                    )
                                },
                                inlines = item.inlines,
                                children = item.children,
                                textColor = if (item.checked) tokens.ink2 else textColor,
                                showCodeLineNumbers = showCodeLineNumbers,
                                compactDocumentStyle = compactDocumentStyle,
                                onLinkClick = onLinkClick,
                                onCopyCode = onCopyCode,
                            )
                        }
                    }
                }

                is MarkdownBlock.Table -> {
                    MarkdownTableBlock(
                        table = block,
                        textColor = textColor,
                        onLinkClick = onLinkClick,
                        clickableLinks = clickableLinks,
                    )
                }

                MarkdownBlock.ThematicBreak -> {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(vertical = 4.dp)
                            .height(1.dp)
                            .background(tokens.line),
                    )
                }
            }
        }
    }
}

private val BLOCK_QUOTE_SHAPE = RoundedCornerShape(MochyRadius.Sm)

@Composable
private fun BlockQuoteSurface(
    blocks: List<MarkdownBlock>,
    showCodeLineNumbers: Boolean,
    compactDocumentStyle: Boolean,
    onLinkClick: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val barColor = tokens.lineStrong
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(BLOCK_QUOTE_SHAPE)
            .background(tokens.fill1)
            .drawBehind {
                drawRect(
                    color = barColor,
                    topLeft = Offset.Zero,
                    size = Size(5.dp.toPx(), size.height),
                )
            }
            .padding(start = 17.dp, end = 12.dp, top = 6.dp, bottom = 6.dp),
    ) {
        MarkdownBlockColumn(
            blocks = blocks,
            textColor = tokens.ink2,
            showCodeLineNumbers = showCodeLineNumbers,
            compactDocumentStyle = compactDocumentStyle,
            onLinkClick = onLinkClick,
            onCopyCode = onCopyCode,
        )
    }
}

@Composable
private fun ListItemRow(
    marker: @Composable () -> Unit,
    inlines: List<MarkdownInline>,
    children: List<MarkdownBlock>,
    textColor: Color,
    showCodeLineNumbers: Boolean,
    compactDocumentStyle: Boolean,
    onLinkClick: (String) -> Unit,
    onCopyCode: ((String) -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Row(
        modifier = Modifier.fillMaxWidth(),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalAlignment = Alignment.Top,
    ) {
        marker()
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            MochyText(
                text = buildMarkdownInlineAnnotatedString(inlines, tokens, typography, onLinkClick, clickableLinks = !compactDocumentStyle),
                style = typography.body,
                color = textColor,
            )
            if (children.isNotEmpty()) {
                MarkdownBlockColumn(
                    blocks = children,
                    textColor = textColor,
                    showCodeLineNumbers = showCodeLineNumbers,
                    compactDocumentStyle = compactDocumentStyle,
                    onLinkClick = onLinkClick,
                    onCopyCode = onCopyCode,
                )
            }
        }
    }
}

@Composable
private fun TaskCheckboxGlyph(
    checked: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    Canvas(modifier = modifier.size(14.dp)) {
        val radius = 3.dp.toPx()
        if (checked) {
            drawRoundRect(
                color = tokens.accent,
                cornerRadius = CornerRadius(radius, radius),
            )
            val check = Path().apply {
                moveTo(size.width * 0.24f, size.height * 0.52f)
                lineTo(size.width * 0.43f, size.height * 0.72f)
                lineTo(size.width * 0.76f, size.height * 0.30f)
            }
            drawPath(
                path = check,
                color = tokens.onAccent,
                style = Stroke(
                    width = 1.6.dp.toPx(),
                    cap = StrokeCap.Round,
                    join = StrokeJoin.Round,
                ),
            )
        } else {
            val stroke = 1.25.dp.toPx()
            drawRoundRect(
                color = tokens.lineStrong,
                topLeft = Offset(stroke / 2f, stroke / 2f),
                size = Size(size.width - stroke, size.height - stroke),
                cornerRadius = CornerRadius(radius, radius),
                style = Stroke(width = stroke),
            )
        }
    }
}

internal fun resolveMarkdownHeadingStyle(
    level: Int,
    typography: MochyTypography,
    compactDocumentStyle: Boolean = false,
): TextStyle = if (compactDocumentStyle) {
    when (level) {
        1 -> typography.pageTitle.copy(fontWeight = FontWeight.SemiBold)
        2 -> typography.headingSemiBold
        3 -> typography.body.copy(fontWeight = FontWeight.SemiBold)
        else -> typography.body.copy(
            fontSize = typography.code.fontSize,
            lineHeight = typography.code.lineHeight,
            fontWeight = FontWeight.SemiBold,
        )
    }
} else {
    when (level) {
        1 -> typography.display2XL
        2 -> typography.displayXL
        3 -> typography.headingSemiBold
        else -> typography.body.copy(fontWeight = FontWeight.SemiBold)
    }
}
