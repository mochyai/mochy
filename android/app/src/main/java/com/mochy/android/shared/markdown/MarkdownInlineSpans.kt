package com.mochy.android.shared.markdown

import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.withStyle
import com.mochy.android.designsystem.tokens.MochyTokens
import com.mochy.android.designsystem.tokens.MochyTypography

/**
 * Converts parsed [MarkdownInline] nodes into a Compose [AnnotatedString] bound to Mochy
 * semantic tokens, typography, and optional clickable link annotations.
 * When [clickableLinks] is `false` (compact document preview), links render as styled underlined
 * text without interactive `LinkAnnotation` spans, matching Web `prose-sm` + `safeMarkdown.ts`.
 */
internal fun buildMarkdownInlineAnnotatedString(
    inlines: List<MarkdownInline>,
    tokens: MochyTokens,
    typography: MochyTypography,
    onLinkClick: (String) -> Unit,
    clickableLinks: Boolean = true,
): AnnotatedString = buildAnnotatedString {
    appendInlineList(
        inlines = inlines,
        tokens = tokens,
        typography = typography,
        onLinkClick = onLinkClick,
        clickableLinks = clickableLinks,
    )
}

private fun AnnotatedString.Builder.appendInlineList(
    inlines: List<MarkdownInline>,
    tokens: MochyTokens,
    typography: MochyTypography,
    onLinkClick: (String) -> Unit,
    clickableLinks: Boolean,
) {
    inlines.forEach { node ->
        when (node) {
            is MarkdownInline.Text -> append(node.text)
            is MarkdownInline.Bold -> withStyle(SpanStyle(fontWeight = FontWeight.SemiBold)) {
                appendInlineList(node.children, tokens, typography, onLinkClick, clickableLinks)
            }
            is MarkdownInline.Italic -> withStyle(SpanStyle(fontStyle = FontStyle.Italic)) {
                appendInlineList(node.children, tokens, typography, onLinkClick, clickableLinks)
            }
            is MarkdownInline.Strikethrough -> withStyle(
                SpanStyle(textDecoration = TextDecoration.LineThrough),
            ) {
                appendInlineList(node.children, tokens, typography, onLinkClick, clickableLinks)
            }
            is MarkdownInline.Code -> withStyle(
                SpanStyle(
                    fontFamily = typography.code.fontFamily,
                    fontSize = typography.code.fontSize,
                    background = tokens.fill1,
                ),
            ) {
                append(" ")
                append(node.code)
                append(" ")
            }
            is MarkdownInline.Link -> {
                val linkStyle = SpanStyle(
                    color = tokens.accentInk,
                    textDecoration = TextDecoration.Underline,
                )
                if (clickableLinks) {
                    val link = LinkAnnotation.Clickable(
                        tag = node.url,
                        styles = TextLinkStyles(style = linkStyle),
                        linkInteractionListener = { onLinkClick(node.url) },
                    )
                    pushLink(link)
                    appendInlineList(node.label, tokens, typography, onLinkClick, clickableLinks = true)
                    pop()
                } else {
                    withStyle(linkStyle) {
                        appendInlineList(node.label, tokens, typography, onLinkClick, clickableLinks = false)
                    }
                }
            }
        }
    }
}
