package com.mochy.android.shared.workspace

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyBadge
import com.mochy.android.designsystem.components.MochyBadgeVariant
import com.mochy.android.designsystem.components.MochyIconButton
import com.mochy.android.designsystem.components.MochyIconButtonSize
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.shared.feedback.LocalTactileEngine
import com.mochy.android.shared.feedback.TactileBoundary
import com.mochy.android.shared.markdown.MochyCodeBlockWell
import com.mochy.android.shared.media.MediaShareSaver
import com.mochy.android.shared.navigation.MochyPageHeader
import com.mochy.android.shared.navigation.MochyPredictiveBackHandler
import com.mochy.android.shared.navigation.PredictiveBackVisualState
import com.mochy.android.shared.navigation.mochyPredictiveBackTransform
import java.util.Locale
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.distinctUntilChanged

private const val COPY_FEEDBACK_MS = 1500L

/**
 * Layer-3 100% opaque (`tokens.plateSolid`) raw tool-call source inspector displaying the tool
 * name, semantic status badge, elapsed duration, formatted JSON arguments, and raw result output.
 */
@Composable
fun ToolSourcePane(
    toolName: String,
    status: ToolCallStatus,
    argumentsJson: String,
    outputText: String,
    onClose: () -> Unit,
    modifier: Modifier = Modifier,
    toolCallId: String? = null,
    elapsedMs: Long? = null,
    isError: Boolean = false,
    initialScrollOffsetPx: Int = 0,
    onScrollOffsetChange: ((Int) -> Unit)? = null,
    onCopyAll: ((String) -> Unit)? = null,
    isDocked: Boolean = false,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val context = LocalContext.current
    val tactile = LocalTactileEngine.current
    val scrollState = rememberScrollState(initial = initialScrollOffsetPx.coerceAtLeast(0))
    val currentOnScrollChange by rememberUpdatedState(onScrollOffsetChange)

    LaunchedEffect(scrollState) {
        snapshotFlow { scrollState.value }
            .distinctUntilChanged()
            .collect { offsetPx -> currentOnScrollChange?.invoke(offsetPx) }
    }

    val formattedArgs = remember(argumentsJson) { formatPrettyJson(argumentsJson) }
    var copiedAll by remember(toolCallId, argumentsJson, outputText) { mutableStateOf(false) }
    var backVisual by remember { mutableStateOf(PredictiveBackVisualState()) }

    LaunchedEffect(copiedAll) {
        if (copiedAll) {
            delay(COPY_FEEDBACK_MS)
            copiedAll = false
        }
    }

    MochyPredictiveBackHandler(
        enabled = !isDocked,
        onBackCompleted = onClose,
        onProgressChanged = { backVisual = it },
    )

    val (statusLabel, badgeVariant) = remember(status) {
        when (status) {
            ToolCallStatus.RUNNING -> "运行中" to MochyBadgeVariant.Run
            ToolCallStatus.SUCCEEDED -> "已完成" to MochyBadgeVariant.Ok
            ToolCallStatus.FAILED -> "执行失败" to MochyBadgeVariant.Danger
            ToolCallStatus.INTERRUPTED -> "已中断" to MochyBadgeVariant.Warn
            ToolCallStatus.WAITING_APPROVAL -> "等待确认" to MochyBadgeVariant.Brand
        }
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .let { mod -> if (isDocked) mod else mod.mochyPredictiveBackTransform(backVisual, MochyTheme.reducedMotion) }
            .background(if (isDocked) Color.Transparent else tokens.plateSolid),
    ) {
        MochyPageHeader(
            title = toolName.ifBlank { "工具源码" },
            subtitle = toolCallId?.takeIf { it.isNotBlank() },
            onBack = if (isDocked) null else onClose,
            backContentDescription = "关闭工具详情",
            applyStatusBarPadding = !isDocked,
            actions = {
                MochyIconButton(
                    onClick = {
                        val combined = buildCombinedToolTranscript(
                            toolName = toolName,
                            formattedArgs = formattedArgs,
                            outputText = outputText,
                        )
                        if (onCopyAll != null) {
                            onCopyAll(combined)
                            copiedAll = true
                            tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                        } else {
                            MediaShareSaver.copyTextToClipboard(context, toolName, combined)
                                .onSuccess {
                                    copiedAll = true
                                    tactile?.trigger(TactileBoundary.BRANCH_SWITCH_TICK)
                                }
                        }
                    },
                    contentDescription = "复制完整工具输入输出",
                    size = MochyIconButtonSize.Sm,
                ) {
                    MochyHugeicon(
                        name = if (copiedAll) MochyIconName.Check else MochyIconName.Copy,
                        tint = if (copiedAll) tokens.okInk else tokens.ink2,
                        size = 17.dp,
                    )
                }
                if (isDocked) {
                    MochyIconButton(
                        onClick = onClose,
                        contentDescription = "关闭工具详情",
                        size = MochyIconButtonSize.Sm,
                    ) {
                        MochyHugeicon(name = MochyIconName.X, tint = tokens.ink2, size = 17.dp)
                    }
                }
            },
        )

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(0.5.dp)
                .background(tokens.line),
        )

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(scrollState)
                .let { mod -> if (isDocked) mod else mod.windowInsetsPadding(WindowInsets.navigationBars) }
                .padding(16.dp),
            verticalArrangement = Arrangement.spacedBy(16.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyBadge(text = statusLabel, variant = badgeVariant)
                if (elapsedMs != null && elapsedMs >= 0L) {
                    MochyText(
                        text = formatElapsedDuration(elapsedMs),
                        style = typography.metaMono,
                        color = tokens.ink3,
                        tabularNums = true,
                    )
                }
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                MochyText(
                    text = "输入参数",
                    style = typography.captionMedium,
                    color = tokens.ink2,
                )
                MochyCodeBlockWell(
                    code = formattedArgs.ifBlank { "{}" },
                    language = "json",
                    showLineNumbers = true,
                    onCopy = { snippet ->
                        MediaShareSaver.copyTextToClipboard(context, "$toolName args", snippet)
                    },
                )
            }

            Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                MochyText(
                    text = if (isError) "错误输出" else "执行结果",
                    style = typography.captionMedium,
                    color = if (isError) tokens.dangerInk else tokens.ink2,
                )
                MochyCodeBlockWell(
                    code = outputText.ifBlank { "(无输出)" },
                    language = if (isError) "error" else "output",
                    showLineNumbers = true,
                    onCopy = { snippet ->
                        MediaShareSaver.copyTextToClipboard(context, "$toolName output", snippet)
                    },
                )
            }
        }
    }
}

private fun buildCombinedToolTranscript(
    toolName: String,
    formattedArgs: String,
    outputText: String,
): String = buildString {
    append("Tool: ").append(toolName).append("\n\n")
    append("--- Arguments ---\n")
    append(formattedArgs.ifBlank { "{}" }).append("\n\n")
    append("--- Output ---\n")
    append(outputText.ifBlank { "(empty)" })
}

private fun formatElapsedDuration(elapsedMs: Long): String = when {
    elapsedMs < 1000L -> "${elapsedMs}ms"
    elapsedMs < 60_000L -> String.format(Locale.ROOT, "%.1fs", elapsedMs / 1000.0)
    else -> {
        val totalSec = elapsedMs / 1000L
        "${totalSec / 60L}m ${totalSec % 60L}s"
    }
}
