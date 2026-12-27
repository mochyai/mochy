package com.mochy.android.features.chat.panel

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPressFeedback
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.mochyClickable
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.UsageSnapshot
import java.util.Locale
import kotlin.math.roundToInt

private const val CONTEXT_WARN_THRESHOLD = 0.80f

/**
 * Aggregated branch-path token consumption and latest-round context window fill (`PNL-10`).
 */
@Immutable
data class BranchPathUsage(
    val inputTokens: Long = 0L,
    val cachedInputTokens: Long = 0L,
    val outputTokens: Long = 0L,
    val totalTokens: Long = 0L,
    val rounds: Int = 0,
    val contextTokens: Long = 0L,
    val contextLimit: Long? = null,
) {
    val hasData: Boolean
        get() = totalTokens > 0L || contextTokens > 0L || rounds > 0

    val contextShare: Float?
        get() {
            val limit = contextLimit ?: return null
            if (limit <= 0L) return null
            return (contextTokens.toFloat() / limit.toFloat()).coerceIn(0f, 1f)
        }

    val isNearLimit: Boolean
        get() = (contextShare ?: 0f) >= CONTEXT_WARN_THRESHOLD
}

/**
 * Aggregates cumulative branch path token totals from visible non-superseded messages plus any
 * live streaming [liveUsage], while deriving context window progress from the latest model call.
 */
internal fun aggregateBranchPathUsage(
    messages: List<ChatMessage>,
    liveUsage: UsageSnapshot?,
    isStreaming: Boolean,
    contextWindowOverride: Int?,
): BranchPathUsage {
    val messageUsages = messages.filter { !it.hidden && !it.superseded }.mapNotNull { it.usage }
    var input = 0L
    var cached = 0L
    var output = 0L
    var total = 0L
    var rounds = 0

    for (u in messageUsages) {
        input += u.inputTokens
        cached += u.cachedInputTokens
        output += u.outputTokens
        total += u.contextUsedTokens
        rounds += u.rounds.coerceAtLeast(1)
    }

    if (liveUsage != null && (isStreaming || messageUsages.isEmpty())) {
        input += liveUsage.inputTokens
        cached += liveUsage.cachedInputTokens
        output += liveUsage.outputTokens
        total += liveUsage.contextUsedTokens
        rounds += liveUsage.rounds.coerceAtLeast(1)
    }

    val latest = if (isStreaming && liveUsage != null) {
        liveUsage
    } else {
        messageUsages.lastOrNull() ?: liveUsage
    }
    val contextTokens = latest?.contextUsedTokens ?: 0L
    val contextLimit = latest?.contextWindow?.takeIf { it > 0L }
        ?: contextWindowOverride?.toLong()?.takeIf { it > 0L }

    return BranchPathUsage(
        inputTokens = input,
        cachedInputTokens = cached,
        outputTokens = output,
        totalTokens = total,
        rounds = rounds,
        contextTokens = contextTokens,
        contextLimit = contextLimit,
    )
}

/**
 * Branch path token breakdown (input / cached / output / total + rounds), context window fill bar,
 * and manual context compaction trigger (`PNL-10`).
 */
@Composable
internal fun UsageDetailsSection(
    usage: BranchPathUsage,
    hasRealBranch: Boolean,
    hasAssistantReply: Boolean,
    isStreaming: Boolean,
    isCompacting: Boolean,
    isImageOnlyModel: Boolean,
    onCompactBranch: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(10.dp)) {
        if (!usage.hasData) {
            EmptySectionPlaceholder("还没有用量数据。")
        } else {
            ContextProgressCard(usage = usage)
            TokenBreakdownGrid(usage = usage)
        }

        if (hasRealBranch) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .height(1.dp)
                    .background(tokens.edge),
            )
            val canCompact = !isStreaming && !isCompacting && hasAssistantReply && !isImageOnlyModel
            val buttonShape = RoundedCornerShape(MochyRadius.Md)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .defaultMinSize(minHeight = 36.dp)
                    .clip(buttonShape)
                    .background(tokens.fill1, buttonShape)
                    .border(width = 1.dp, color = tokens.line, shape = buttonShape)
                    .mochyClickable(
                        enabled = canCompact,
                        role = Role.Button,
                        feedback = MochyPressFeedback.RaisedNeutralFill,
                        shape = buttonShape,
                        onClick = onCompactBranch,
                    )
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyHugeicon(
                    name = if (isCompacting) MochyIconName.Loader2 else MochyIconName.Layers,
                    tint = tokens.ink2,
                    size = 14.dp,
                    modifier = Modifier.graphicsLayer { alpha = if (canCompact) 1f else 0.45f },
                )
                MochyText(
                    text = if (isCompacting) "正在压缩上下文…" else "压缩上下文",
                    style = typography.captionMedium,
                    color = tokens.ink,
                    modifier = Modifier.graphicsLayer { alpha = if (canCompact) 1f else 0.45f },
                )
            }
        }
    }
}

@Composable
private fun ContextProgressCard(usage: BranchPathUsage) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val share = usage.contextShare
    val summaryText = if (usage.contextLimit != null && share != null) {
        "${formatUsageTokens(usage.contextTokens)} / ${formatUsageTokens(usage.contextLimit)} · ${formatUsagePercent(share)}"
    } else {
        formatUsageTokens(usage.contextTokens)
    }

    Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = "上下文", style = typography.captionMedium, color = tokens.ink)
            MochyText(
                text = summaryText,
                style = typography.metaMono,
                color = if (usage.isNearLimit) tokens.warnInk else tokens.ink2,
                tabularNums = true,
            )
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(4.dp)
                .clip(CircleShape)
                .background(tokens.fill2, CircleShape),
        ) {
            val fillFraction = (share ?: 0f).coerceIn(0f, 1f)
            if (fillFraction > 0f) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth(fillFraction)
                        .fillMaxHeight()
                        .clip(CircleShape)
                        .background(if (usage.isNearLimit) tokens.warn else tokens.ink3, CircleShape),
                )
            }
        }

        if (usage.isNearLimit) {
            MochyText(
                text = "接近上限，超出时会压缩较早的对话。",
                style = typography.meta,
                color = tokens.warnInk,
            )
        }
    }
}

@Composable
private fun TokenBreakdownGrid(usage: BranchPathUsage) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val cardShape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(cardShape)
            .background(tokens.fill1, cardShape)
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            UsageMetricCell(
                label = "缓存命中",
                value = formatUsageTokens(usage.cachedInputTokens),
                modifier = Modifier.weight(1f),
            )
            UsageMetricCell(
                label = "输入",
                value = formatUsageTokens(usage.inputTokens),
                modifier = Modifier.weight(1f),
            )
            UsageMetricCell(
                label = "输出",
                value = formatUsageTokens(usage.outputTokens),
                modifier = Modifier.weight(1f),
            )
            UsageMetricCell(
                label = "模型调用",
                value = "${usage.rounds} 次",
                modifier = Modifier.weight(1f),
            )
        }

        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(1.dp)
                .background(tokens.edge),
        )

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = "累计总计", style = typography.meta, color = tokens.ink2)
            MochyText(
                text = "${formatUsageTokens(usage.totalTokens)} tokens",
                style = typography.metaMono,
                color = tokens.ink,
                tabularNums = true,
            )
        }
    }
}

@Composable
private fun UsageMetricCell(
    label: String,
    value: String,
    modifier: Modifier = Modifier,
) {
    Column(modifier = modifier, verticalArrangement = Arrangement.spacedBy(2.dp)) {
        MochyText(
            text = label,
            style = MochyTheme.typography.meta,
            color = MochyTheme.tokens.ink2,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
        MochyText(
            text = value,
            style = MochyTheme.typography.metaMono,
            color = MochyTheme.tokens.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            tabularNums = true,
        )
    }
}

internal fun formatUsageTileValue(usage: BranchPathUsage): String {
    if (!usage.hasData) return "—"
    val share = usage.contextShare
    return if (share != null) {
        "${formatUsageTokens(usage.contextTokens)} · ${formatUsagePercent(share)}"
    } else {
        formatUsageTokens(usage.contextTokens)
    }
}

internal fun formatUsageTokens(tokens: Long): String = when {
    tokens <= 0L -> "0"
    tokens >= 1_000_000L -> String.format(Locale.US, "%.2fM", tokens / 1_000_000.0)
    tokens >= 10_000L -> String.format(Locale.US, "%.1fK", tokens / 1_000.0)
    tokens >= 1_000L -> String.format(Locale.US, "%.1fK", tokens / 1_000.0)
    else -> tokens.toString()
}

internal fun formatUsagePercent(share: Float): String =
    "${(share * 100f).roundToInt().coerceIn(0, 100)}%"
