package com.mochy.android.shared.markdown

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Pure Compose unified diff surface rendering tabular old/new line numbers (`metaMono`) and
 * semantic `okSoft`/`okInk` & `dangerSoft`/`dangerInk` line and intraline highlights.
 */
@Composable
fun UnifiedDiffView(
    diffText: String,
    modifier: Modifier = Modifier,
    showFileHeader: Boolean = false,
) {
    val parsed = remember(diffText) { UnifiedDiffHighlighter.parse(diffText) }
    UnifiedDiffView(
        parsed = parsed,
        modifier = modifier,
        showFileHeader = showFileHeader,
    )
}

@Composable
fun UnifiedDiffView(
    parsed: ParsedUnifiedDiff,
    modifier: Modifier = Modifier,
    showFileHeader: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.surfaceCode, shape)
            .horizontalScroll(rememberScrollState()),
    ) {
        if (showFileHeader && (parsed.oldFile != null || parsed.newFile != null)) {
            val label = parsed.newFile ?: parsed.oldFile.orEmpty()
            MochyText(
                text = label,
                style = typography.metaMono,
                color = tokens.ink2,
                modifier = Modifier
                    .fillMaxWidth()
                    .background(tokens.fill1)
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                softWrap = false,
            )
        }

        parsed.hunks.forEach { hunk ->
            MochyText(
                text = hunk.header,
                style = typography.metaMono,
                color = tokens.ink3,
                modifier = Modifier
                    .fillMaxWidth()
                    .background(tokens.fill1)
                    .padding(horizontal = 10.dp, vertical = 4.dp),
                softWrap = false,
            )

            hunk.lines.forEach { line ->
                val rowBg = when (line.kind) {
                    DiffLineKind.ADDED -> tokens.okSoft
                    DiffLineKind.REMOVED -> tokens.dangerSoft
                    else -> Color.Transparent
                }
                val textColor = when (line.kind) {
                    DiffLineKind.ADDED -> tokens.okInk
                    DiffLineKind.REMOVED -> tokens.dangerInk
                    else -> tokens.ink2
                }
                val highlightBg = when (line.kind) {
                    DiffLineKind.ADDED -> tokens.ok.copy(alpha = 0.24f)
                    DiffLineKind.REMOVED -> tokens.danger.copy(alpha = 0.24f)
                    else -> Color.Transparent
                }
                val sign = when (line.kind) {
                    DiffLineKind.ADDED -> "+"
                    DiffLineKind.REMOVED -> "-"
                    else -> " "
                }

                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(rowBg)
                        .padding(horizontal = 8.dp, vertical = 1.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    MochyText(
                        text = line.oldLineNumber?.toString().orEmpty(),
                        style = typography.metaMono,
                        color = tokens.ink3,
                        textAlign = TextAlign.End,
                        tabularNums = true,
                        softWrap = false,
                        modifier = Modifier
                            .widthIn(min = 28.dp)
                            .padding(end = 6.dp),
                    )
                    MochyText(
                        text = line.newLineNumber?.toString().orEmpty(),
                        style = typography.metaMono,
                        color = tokens.ink3,
                        textAlign = TextAlign.End,
                        tabularNums = true,
                        softWrap = false,
                        modifier = Modifier
                            .widthIn(min = 28.dp)
                            .padding(end = 8.dp),
                    )
                    MochyText(
                        text = sign,
                        style = typography.codeSmall,
                        color = textColor,
                        softWrap = false,
                        modifier = Modifier.padding(end = 4.dp),
                    )
                    SelectionContainer {
                        MochyText(
                            text = buildHighlightedDiffLine(
                                content = line.content,
                                spans = line.highlights,
                                highlightBg = highlightBg,
                            ),
                            style = typography.codeSmall,
                            color = textColor,
                            softWrap = false,
                        )
                    }
                }
            }
        }
    }
}

private fun buildHighlightedDiffLine(
    content: String,
    spans: List<IntralineSpan>,
    highlightBg: Color,
): AnnotatedString {
    if (spans.isEmpty() || highlightBg == Color.Transparent) {
        return AnnotatedString(content)
    }
    return buildAnnotatedString {
        var cursor = 0
        for (span in spans) {
            val start = span.start.coerceIn(cursor, content.length)
            val end = span.endExclusive.coerceIn(start, content.length)
            if (start > cursor) {
                append(content.substring(cursor, start))
            }
            if (end > start) {
                withStyle(SpanStyle(background = highlightBg, fontWeight = FontWeight.SemiBold)) {
                    append(content.substring(start, end))
                }
            }
            cursor = end
        }
        if (cursor < content.length) {
            append(content.substring(cursor))
        }
    }
}
