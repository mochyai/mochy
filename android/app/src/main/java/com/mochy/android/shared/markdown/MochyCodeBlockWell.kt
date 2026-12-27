package com.mochy.android.shared.markdown

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.withStyle
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochySemanticColors
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import kotlinx.coroutines.delay

private const val COPY_FEEDBACK_DURATION_MS: Long = 1500L

private val CODE_KEYWORDS: Set<String> = setOf(
    "as", "async", "await", "break", "case", "catch", "class", "const", "continue",
    "data", "def", "default", "defer", "do", "elif", "else", "enum", "export",
    "extends", "false", "final", "finally", "fn", "for", "from", "fun", "func",
    "function", "go", "if", "implements", "import", "in", "interface", "internal",
    "is", "let", "match", "mut", "new", "nil", "null", "object", "override",
    "package", "private", "protected", "pub", "public", "return", "sealed",
    "select", "self", "static", "struct", "super", "suspend", "switch", "this",
    "throw", "true", "try", "type", "val", "var", "void", "when", "while", "yield",
)

/**
 * Pure Compose `.tool-code-well` container matching `web/docs/design-system.md`:
 * sunken `MochyTheme.tokens.surfaceCode` well, `MochyRadius.Md` (`8.dp`), zero outer border,
 * header bar with language badge and optional copy action, horizontal scrolling monospace body,
 * and optional non-selectable tabular line numbers.
 */
@Composable
fun MochyCodeBlockWell(
    code: String,
    modifier: Modifier = Modifier,
    language: String? = null,
    showHeader: Boolean = true,
    showLineNumbers: Boolean = false,
    onCopy: ((String) -> Unit)? = null,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val tactile = LocalTactileEngine.current
    val shape = RoundedCornerShape(MochyRadius.Md)
    var copied by remember(code) { mutableStateOf(false) }

    LaunchedEffect(copied) {
        if (copied) {
            delay(COPY_FEEDBACK_DURATION_MS)
            copied = false
        }
    }

    val normalizedCode = remember(code) { code.trimEnd('\n') }
    val lines = remember(normalizedCode) {
        if (normalizedCode.isEmpty()) listOf("") else normalizedCode.split('\n')
    }
    val highlighted = remember(normalizedCode, tokens.semantic) {
        highlightCodeSnippet(normalizedCode, tokens.semantic)
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.surfaceCode, shape),
    ) {
        if (showHeader) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyText(
                    text = language?.trim()?.takeIf { it.isNotEmpty() } ?: "代码",
                    style = typography.metaMono,
                    color = tokens.ink3,
                    maxLines = 1,
                )
                if (onCopy != null) {
                    MochyText(
                        text = if (copied) "已复制" else "复制",
                        style = typography.captionMedium,
                        color = if (copied) tokens.okInk else tokens.ink2,
                        modifier = Modifier
                            .mochyClickable(
                                feedback = MochyPressFeedback.NeutralFill,
                                shape = RoundedCornerShape(MochyRadius.Sm),
                                onClick = {
                                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                    onCopy(code)
                                    copied = true
                                },
                            )
                            .padding(horizontal = 6.dp, vertical = 2.dp),
                    )
                }
            }
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(0.5.dp)
                    .background(tokens.line),
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 10.dp),
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            if (showLineNumbers) {
                val numberColumn = remember(lines.size) {
                    (1..lines.size).joinToString("\n")
                }
                MochyText(
                    text = numberColumn,
                    style = typography.codeSmall,
                    color = tokens.ink3,
                    textAlign = TextAlign.End,
                    tabularNums = true,
                    softWrap = false,
                )
            }

            SelectionContainer(
                modifier = Modifier
                    .weight(1f)
                    .horizontalScroll(rememberScrollState()),
            ) {
                MochyText(
                    text = highlighted,
                    style = typography.codeSmall,
                    color = tokens.ink,
                    softWrap = false,
                )
            }
        }
    }
}

private fun highlightCodeSnippet(
    source: String,
    semantic: MochySemanticColors,
): AnnotatedString = buildAnnotatedString {
    var i = 0
    while (i < source.length) {
        val ch = source[i]

        if (ch == '/' && i + 1 < source.length && source[i + 1] == '/') {
            val end = source.indexOf('\n', startIndex = i).let { if (it < 0) source.length else it }
            withStyle(SpanStyle(color = semantic.codeComment)) {
                append(source.substring(i, end))
            }
            i = end
            continue
        }

        if (ch == '/' && i + 1 < source.length && source[i + 1] == '*') {
            val close = source.indexOf("*/", startIndex = i + 2)
            val end = if (close < 0) source.length else close + 2
            withStyle(SpanStyle(color = semantic.codeComment)) {
                append(source.substring(i, end))
            }
            i = end
            continue
        }

        if (ch == '#' && (i == 0 || source[i - 1] == '\n' || source[i - 1].isWhitespace())) {
            val end = source.indexOf('\n', startIndex = i).let { if (it < 0) source.length else it }
            withStyle(SpanStyle(color = semantic.codeComment)) {
                append(source.substring(i, end))
            }
            i = end
            continue
        }

        if (ch == '"' || ch == '\'' || ch == '`') {
            var end = i + 1
            while (end < source.length) {
                if (source[end] == '\\' && end + 1 < source.length) {
                    end += 2
                    continue
                }
                if (source[end] == ch || source[end] == '\n') {
                    if (source[end] == ch) end++
                    break
                }
                end++
            }
            withStyle(SpanStyle(color = semantic.codeString)) {
                append(source.substring(i, end))
            }
            i = end
            continue
        }

        if (ch.isDigit() && (i == 0 || !source[i - 1].isJavaIdentifierPart())) {
            var end = i + 1
            while (end < source.length && (source[end].isLetterOrDigit() || source[end] == '.' || source[end] == '_')) {
                end++
            }
            withStyle(SpanStyle(color = semantic.codeConstant)) {
                append(source.substring(i, end))
            }
            i = end
            continue
        }

        if (ch.isLetter() || ch == '_') {
            var end = i + 1
            while (end < source.length && (source[end].isLetterOrDigit() || source[end] == '_')) {
                end++
            }
            val token = source.substring(i, end)
            if (token in CODE_KEYWORDS) {
                withStyle(SpanStyle(color = semantic.codeKeyword)) {
                    append(token)
                }
            } else {
                append(token)
            }
            i = end
            continue
        }

        append(ch)
        i++
    }
}
