package com.mochy.android.features.chat.tools

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.TrimmedEditHunk
import com.mochy.android.shared.markdown.MochyCodeBlockWell

private const val WRITE_FOLD_LINE_THRESHOLD: Int = 4
private const val WRITE_FOLD_TAIL_LINES: Int = 4

/**
 * Bottom-pinned collapsible code well for `Write` operations so streaming file writes continuously
 * reveal the newest lines growing at the bottom while folding earlier lines under a top fade mask.
 */
@Composable
internal fun WriteBottomPinnedCodeWell(
    code: String,
    language: String?,
    onCopy: ((String) -> Unit)? = null,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val allLines = remember(code) { code.trimEnd('\n').split('\n') }
    val needsFold = allLines.size > WRITE_FOLD_LINE_THRESHOLD
    var expanded by remember(code.isNotEmpty()) { mutableStateOf(false) }

    val displayedCode = remember(allLines, expanded, needsFold) {
        if (!needsFold || expanded) code else allLines.takeLast(WRITE_FOLD_TAIL_LINES).joinToString("\n")
    }

    Box(modifier = modifier.fillMaxWidth()) {
        MochyCodeBlockWell(
            code = displayedCode,
            language = language,
            showHeader = expanded || !needsFold,
            showLineNumbers = true,
            onCopy = onCopy,
            modifier = if (needsFold && !expanded) Modifier.heightIn(max = 104.dp) else Modifier,
        )

        if (needsFold && !expanded) {
            Box(
                modifier = Modifier
                    .align(Alignment.TopCenter)
                    .fillMaxWidth()
                    .height(28.dp)
                    .clip(RoundedCornerShape(topStart = MochyRadius.Md, topEnd = MochyRadius.Md))
                    .background(
                        Brush.verticalGradient(
                            0f to tokens.surfaceCode,
                            1f to tokens.surfaceCode.copy(alpha = 0f),
                        ),
                    ),
            )
        }

        if (needsFold) {
            MochyTextLink(
                text = if (expanded) "收起" else "展开全部 ${allLines.size} 行",
                onClick = { expanded = !expanded },
                modifier = Modifier
                    .align(Alignment.TopEnd)
                    .padding(top = 2.dp, end = 6.dp),
            )
        }
    }
}

internal fun buildUnifiedDiffFromHunks(filePath: String, hunks: List<TrimmedEditHunk>): String {
    if (hunks.isEmpty()) return ""
    return buildString {
        if (filePath.isNotBlank()) {
            append("--- a/").append(filePath).append('\n')
            append("+++ b/").append(filePath).append('\n')
        }
        hunks.forEach { hunk ->
            val oldStart = hunk.beforeContext.firstOrNull()?.lineNumber?.toIntOrNull()
                ?: hunk.removed.firstOrNull()?.lineNumber?.toIntOrNull()
                ?: 1
            val oldCount = hunk.beforeContext.size + hunk.removed.size + hunk.afterContext.size
            val newCount = hunk.beforeContext.size + hunk.added.size + hunk.afterContext.size
            append("@@ -").append(oldStart).append(',').append(oldCount)
                .append(" +").append(oldStart).append(',').append(newCount).append(" @@\n")
            hunk.beforeContext.forEach { append(' ').append(it.text).append('\n') }
            hunk.removed.forEach { append('-').append(it.text).append('\n') }
            hunk.added.forEach { append('+').append(it.text).append('\n') }
            hunk.afterContext.forEach { append(' ').append(it.text).append('\n') }
        }
    }
}

internal fun inferCodeLanguageFromPath(path: String): String? {
    val ext = path.substringAfterLast('.', missingDelimiterValue = "").lowercase()
    return ext.takeIf { it.isNotEmpty() && it.length <= 12 }
}
