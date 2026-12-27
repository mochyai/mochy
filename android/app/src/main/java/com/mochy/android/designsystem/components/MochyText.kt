package com.mochy.android.designsystem.components

import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import com.mochy.android.designsystem.tokens.LocalMochyContentColor
import com.mochy.android.designsystem.tokens.MochyFontFeatureSettings
import com.mochy.android.designsystem.tokens.MochyTheme

/**
 * Pure Compose Foundation `BasicText` wrapper defaulting to `MochyTheme.typography.body` and
 * `MochyTheme.tokens.ink`, enforcing `NO_LIGATURES` (`liga 0, clig 0, calt 0`) on every node.
 */
@Composable
fun MochyText(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = MochyTheme.typography.body,
    color: Color = Color.Unspecified,
    fontWeight: FontWeight? = null,
    textAlign: TextAlign? = null,
    overflow: TextOverflow = TextOverflow.Clip,
    softWrap: Boolean = true,
    maxLines: Int = Int.MAX_VALUE,
    minLines: Int = 1,
    tabularNums: Boolean = false,
    onTextLayout: ((TextLayoutResult) -> Unit)? = null,
) {
    val resolvedStyle = resolveMochyTextStyle(
        base = style,
        color = color,
        fontWeight = fontWeight,
        textAlign = textAlign,
        tabularNums = tabularNums,
    )
    BasicText(
        text = text,
        modifier = modifier,
        style = resolvedStyle,
        onTextLayout = onTextLayout,
        overflow = overflow,
        softWrap = softWrap,
        maxLines = maxLines,
        minLines = minLines,
    )
}

/**
 * `AnnotatedString` overload of [MochyText] for Markdown spans, inline code, and syntax highlighting.
 */
@Composable
fun MochyText(
    text: AnnotatedString,
    modifier: Modifier = Modifier,
    style: TextStyle = MochyTheme.typography.body,
    color: Color = Color.Unspecified,
    fontWeight: FontWeight? = null,
    textAlign: TextAlign? = null,
    overflow: TextOverflow = TextOverflow.Clip,
    softWrap: Boolean = true,
    maxLines: Int = Int.MAX_VALUE,
    minLines: Int = 1,
    tabularNums: Boolean = false,
    onTextLayout: ((TextLayoutResult) -> Unit)? = null,
) {
    val resolvedStyle = resolveMochyTextStyle(
        base = style,
        color = color,
        fontWeight = fontWeight,
        textAlign = textAlign,
        tabularNums = tabularNums,
    )
    BasicText(
        text = text,
        modifier = modifier,
        style = resolvedStyle,
        onTextLayout = onTextLayout,
        overflow = overflow,
        softWrap = softWrap,
        maxLines = maxLines,
        minLines = minLines,
    )
}

@Composable
private fun resolveMochyTextStyle(
    base: TextStyle,
    color: Color,
    fontWeight: FontWeight?,
    textAlign: TextAlign?,
    tabularNums: Boolean,
): TextStyle {
    val inheritedColor = LocalMochyContentColor.current
    val resolvedColor = when {
        color != Color.Unspecified -> color
        base.color != Color.Unspecified -> base.color
        inheritedColor != Color.Unspecified -> inheritedColor
        else -> MochyTheme.tokens.ink
    }
    val merged = base.copy(
        color = resolvedColor,
        fontWeight = fontWeight ?: base.fontWeight,
        textAlign = textAlign ?: base.textAlign,
    )
    return MochyFontFeatureSettings.enforce(merged, tabularNums = tabularNums)
}
