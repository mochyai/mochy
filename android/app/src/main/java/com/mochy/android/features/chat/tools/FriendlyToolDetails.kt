package com.mochy.android.features.chat.tools

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.MochyTextLink
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.FileToolKind
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.ToolCategory
import com.mochy.android.domain.chat.ToolDescriptor
import com.mochy.android.domain.chat.ToolFileGroupCoalescer
import com.mochy.android.shared.markdown.MochyCodeBlockWell
import com.mochy.android.shared.markdown.UnifiedDiffView

@Composable
internal fun FriendlyToolDetailsBody(
    part: MessagePart.ToolUse,
    descriptor: ToolDescriptor,
    output: MessagePart.ToolOutput?,
    onOpenFilePreview: (String) -> Unit,
    onOpenToolSource: (MessagePart.ToolUse) -> Unit,
    onCopyCode: ((String) -> Unit)?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rawFilePath = remember(part.argumentsJson) {
        extractToolArg(part.argumentsJson, "file_path", "path", "Path", "source", "target")
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(top = 6.dp, bottom = 4.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        when (descriptor.fileToolKind) {
            FileToolKind.EDIT -> {
                val editSummary = remember(part.argumentsJson) {
                    ToolFileGroupCoalescer.summarizeEditArguments(part.argumentsJson)
                }
                val diffText = remember(part.argumentsJson, editSummary.second) {
                    extractToolArg(part.argumentsJson, "diff", "patch")
                        .ifBlank { buildUnifiedDiffFromHunks(rawFilePath, editSummary.second) }
                }
                if (diffText.isNotBlank()) {
                    UnifiedDiffView(diffText = diffText)
                }
            }
            FileToolKind.WRITE -> {
                val written = remember(part.argumentsJson) {
                    extractToolArg(part.argumentsJson, "content", "Content")
                }
                if (written.isNotBlank()) {
                    WriteBottomPinnedCodeWell(
                        code = written,
                        language = inferCodeLanguageFromPath(rawFilePath),
                        onCopy = onCopyCode,
                    )
                }
            }
            FileToolKind.READ -> {
                val content = output?.content?.trim().orEmpty()
                if (content.isNotBlank()) {
                    MochyCodeBlockWell(
                        code = content,
                        language = inferCodeLanguageFromPath(rawFilePath),
                        showLineNumbers = true,
                        onCopy = onCopyCode,
                    )
                }
            }
            null -> {
                val command = remember(part.argumentsJson, descriptor.category) {
                    when (descriptor.category) {
                        ToolCategory.EXEC_COMMAND -> extractToolArg(part.argumentsJson, "command", "cmd")
                        ToolCategory.WRITE_STDIN -> extractToolArg(part.argumentsJson, "chars", "input")
                        else -> ""
                    }
                }
                if (command.isNotBlank()) {
                    MochyCodeBlockWell(
                        code = command,
                        language = if (descriptor.category == ToolCategory.EXEC_COMMAND) "sh" else "stdin",
                        showHeader = false,
                        onCopy = onCopyCode,
                    )
                }
                val outputText = output?.content?.trim().orEmpty()
                if (outputText.isNotBlank()) {
                    MochyCodeBlockWell(
                        code = outputText,
                        language = descriptor.canonicalName,
                        onCopy = onCopyCode,
                    )
                }
            }
        }

        val offloaded = output?.offloadedPath
        if (!offloaded.isNullOrBlank()) {
            MochyText(
                text = "完整输出已保存至 $offloaded",
                style = typography.metaMono,
                color = tokens.ink3,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(12.dp, Alignment.End),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            if (rawFilePath.isNotBlank() && descriptor.fileToolKind != null) {
                MochyTextLink(
                    text = "在预览中打开",
                    onClick = { onOpenFilePreview(rawFilePath) },
                )
            }
            MochyTextLink(
                text = "工具原文",
                onClick = { onOpenToolSource(part) },
            )
        }
    }
}
