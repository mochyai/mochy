package com.mochy.android.features.chat.tools

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.SizeTransform
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.ToolTickState
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.ToolCallStatus
import java.util.Locale
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull

internal const val TOOL_FLIP_DURATION_MS: Int = 300

internal fun toToolTickState(status: ToolCallStatus): ToolTickState = when (status) {
    ToolCallStatus.RUNNING -> ToolTickState.Running
    ToolCallStatus.SUCCEEDED -> ToolTickState.Done
    ToolCallStatus.FAILED -> ToolTickState.Error
    ToolCallStatus.INTERRUPTED -> ToolTickState.Aborted
    ToolCallStatus.WAITING_APPROVAL -> ToolTickState.Waiting
}

internal fun resolveToolIconName(iconKey: String): MochyIconName = when (iconKey) {
    "ListChecks" -> MochyIconName.ListChecks
    "Terminal" -> MochyIconName.Terminal
    "Keyboard" -> MochyIconName.Keyboard
    "Square" -> MochyIconName.Square
    "FileText" -> MochyIconName.FileText
    "FilePlus2" -> MochyIconName.FilePlus2
    "PencilLine" -> MochyIconName.PencilLine
    "Search" -> MochyIconName.Search
    "FolderSearch" -> MochyIconName.FolderSearch
    "FolderTree" -> MochyIconName.FolderTree
    "Globe" -> MochyIconName.Globe
    "CloudDownload" -> MochyIconName.CloudDownload
    "CloudUpload" -> MochyIconName.CloudUpload
    "Copy" -> MochyIconName.Copy
    "ArrowRight" -> MochyIconName.ArrowRight
    "Trash2" -> MochyIconName.Trash2
    "Link" -> MochyIconName.Link
    "Cloud" -> MochyIconName.Cloud
    "Laptop" -> MochyIconName.Laptop
    "Server" -> MochyIconName.Server
    "Layers" -> MochyIconName.Layers
    "Zap" -> MochyIconName.Zap
    "MessageQuestion" -> MochyIconName.MessageQuestion
    "LayoutList" -> MochyIconName.LayoutList
    "BookOpenText" -> MochyIconName.BookOpenText
    "MessageSquare" -> MochyIconName.MessageSquare
    "Eye" -> MochyIconName.Eye
    "Image" -> MochyIconName.Image
    else -> MochyIconName.Code2
}

@Composable
internal fun ToolCategoryIcon(
    iconKey: String,
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 12.dp,
    isRunning: Boolean = false,
) {
    if (iconKey == "AgentSymbol") {
        AgentSymbol(
            tint = tint,
            modifier = modifier,
            size = size,
            state = if (isRunning) AgentSymbolState.WORKING else AgentSymbolState.REST,
            reducedMotion = MochyTheme.reducedMotion,
        )
    } else {
        MochyHugeicon(
            name = resolveToolIconName(iconKey),
            tint = tint,
            modifier = modifier,
            size = size,
        )
    }
}

/**
 * Discrete `300ms` mechanical flip counter for `±N` file diff line counts and badge tallies.
 */
@Composable
fun ToolCallFlipCount(
    count: Int,
    prefix: String,
    color: Color,
    modifier: Modifier = Modifier,
) {
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val display = "$prefix$count"

    if (reducedMotion) {
        MochyText(
            text = display,
            style = typography.metaMono,
            color = color,
            tabularNums = true,
            maxLines = 1,
            modifier = modifier,
        )
        return
    }

    AnimatedContent(
        targetState = count,
        modifier = modifier,
        transitionSpec = {
            val increasing = targetState >= initialState
            val enter = slideInVertically(
                animationSpec = tween(durationMillis = TOOL_FLIP_DURATION_MS),
                initialOffsetY = { h -> if (increasing) h else -h },
            ) + fadeIn(animationSpec = tween(durationMillis = TOOL_FLIP_DURATION_MS))
            val exit = slideOutVertically(
                animationSpec = tween(durationMillis = TOOL_FLIP_DURATION_MS),
                targetOffsetY = { h -> if (increasing) -h else h },
            ) + fadeOut(animationSpec = tween(durationMillis = TOOL_FLIP_DURATION_MS))
            (enter togetherWith exit).using(SizeTransform(clip = true))
        },
        label = "tool_call_flip_count",
    ) { animatedCount ->
        MochyText(
            text = "$prefix$animatedCount",
            style = typography.metaMono,
            color = color,
            tabularNums = true,
            maxLines = 1,
        )
    }
}

/**
 * Unified single-instance in-place error bar mounted directly below tool headers so collapsed
 * and expanded views never duplicate error banners.
 */
@Composable
fun ToolCallFailureBar(
    errorMessage: String,
    expanded: Boolean,
    modifier: Modifier = Modifier,
) {
    val trimmed = errorMessage.trim()
    if (trimmed.isEmpty()) return
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Md)

    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(top = if (expanded) 8.dp else 6.dp)
            .clip(shape)
            .background(tokens.dangerSoft, shape)
            .padding(horizontal = 10.dp, vertical = if (expanded) 6.dp else 4.dp),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalAlignment = if (expanded) Alignment.Top else Alignment.CenterVertically,
    ) {
        MochyHugeicon(
            name = MochyIconName.AlertCircle,
            tint = tokens.dangerInk,
            size = if (expanded) 14.dp else 12.dp,
            modifier = if (expanded) Modifier.padding(top = 2.dp) else Modifier,
        )
        if (expanded) {
            SelectionContainer(modifier = Modifier.weight(1f)) {
                MochyText(
                    text = trimmed,
                    style = typography.codeSmall,
                    color = tokens.dangerInk,
                )
            }
        } else {
            MochyText(
                text = trimmed.replace('\n', ' '),
                style = typography.metaMono,
                color = tokens.dangerInk,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
    }
}

internal fun formatToolElapsedMs(elapsedMs: Long): String = when {
    elapsedMs < 1000L -> "${elapsedMs}ms"
    elapsedMs < 60_000L -> String.format(Locale.ROOT, "%.1fs", elapsedMs / 1000.0)
    else -> {
        val totalSec = elapsedMs / 1000L
        "${totalSec / 60L}m ${totalSec % 60L}s"
    }
}

internal fun extractToolArg(argumentsJson: String, vararg keys: String): String {
    val obj = MochyToolNameCatalog.parseLooseJsonObject(argumentsJson) ?: return ""
    for (key in keys) {
        val prim = obj[key] as? JsonPrimitive ?: continue
        val content = prim.contentOrNull?.trim()
        if (!content.isNullOrEmpty()) return content
    }
    return ""
}

internal fun extractToolOutputError(
    errorMessage: String?,
    outputContent: String?,
    isOutputError: Boolean,
): String? {
    val direct = errorMessage?.trim()
    if (!direct.isNullOrEmpty()) return direct
    val raw = outputContent?.trim().orEmpty()
    if (raw.isEmpty()) return null
    val parsed = MochyToolNameCatalog.parseLooseJsonObject(raw)
    val jsonErr = (parsed?.get("error") as? JsonPrimitive)?.contentOrNull?.trim()
    if (!jsonErr.isNullOrEmpty()) return jsonErr
    return if (isOutputError) raw else null
}
