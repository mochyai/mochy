package com.mochy.android.features.chat.composer

import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.components.StatusLamp
import com.mochy.android.designsystem.components.StatusLampSize
import com.mochy.android.designsystem.components.StatusLampState
import com.mochy.android.designsystem.icons.MochyHugeicon
import com.mochy.android.designsystem.icons.MochyIconName
import com.mochy.android.designsystem.symbols.AgentSymbol
import com.mochy.android.designsystem.symbols.AgentSymbolState
import com.mochy.android.designsystem.symbols.CompactSymbol
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.UsageSnapshot
import java.util.Locale
import kotlin.math.roundToInt
import kotlinx.coroutines.delay

private const val HIGH_USAGE_WARN_THRESHOLD = 0.80f
private const val ACTIVITY_BREATHE_HALF_CYCLE_MS = 1700
private const val ELAPSED_TICK_MS = 1000L

/**
 * Frameless status row mounted directly above the `.workspace-raised` [ComposerBar] card,
 * matching `ContextFootnote.vue`:
 * - Left: `ContextFootnoteIndicator` showing neutral usage ring (`12.dp`), compact token count
 *   (`formatCompactTokenCount(usedTokens)`), and cache hit percentage in `typography.meta`.
 * - Right: live `RunActivityIndicator` (`AgentSymbol` / `CompactSymbol` + [StatusLamp] + active
 *   phase or tool verb and elapsed stopwatch), or weighted spacer when idle.
 */
@Composable
fun ComposerDockStatusRow(
    runPhase: RunPhase,
    modifier: Modifier = Modifier,
    branchId: String? = null,
    isCompacting: Boolean = false,
    actorName: String? = null,
    activeToolLabel: String? = null,
    usage: UsageSnapshot? = null,
    fallbackContextWindow: Long? = null,
    compactionThresholdTokens: Long? = null,
    compact: Boolean = false,
) {
    val showActivity = isCompacting || runPhase.isActive ||
        runPhase == RunPhase.FAILED || runPhase == RunPhase.CANCELLED || runPhase == RunPhase.INTERRUPTED
    val hasUsage = usage != null && usage.contextUsedTokens > 0L
    if (!showActivity && !hasUsage) return

    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(if (compact) 24.dp else 28.dp)
            .padding(horizontal = if (compact) 12.dp else 16.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        if (usage != null && usage.contextUsedTokens > 0L) {
            ContextFootnoteIndicator(
                usage = usage,
                fallbackContextWindow = fallbackContextWindow,
                compactionThresholdTokens = compactionThresholdTokens,
            )
        }

        if (showActivity) {
            RunActivityIndicator(
                branchId = branchId,
                runPhase = runPhase,
                isCompacting = isCompacting,
                actorName = actorName,
                activeToolLabel = activeToolLabel,
                modifier = Modifier.weight(1f),
            )
        } else {
            Spacer(modifier = Modifier.weight(1f))
        }
    }
}

@Composable
private fun RunActivityIndicator(
    branchId: String?,
    runPhase: RunPhase,
    isCompacting: Boolean,
    actorName: String?,
    activeToolLabel: String?,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedMotion = MochyTheme.reducedMotion
    val reducedTransparency = MochyTheme.reducedTransparency
    val isLiveWorking = isCompacting || runPhase.isActive

    var elapsedSeconds by remember(branchId, isLiveWorking) { mutableLongStateOf(0L) }
    LaunchedEffect(branchId, isLiveWorking) {
        elapsedSeconds = 0L
        if (!isLiveWorking) return@LaunchedEffect
        val startedAt = System.currentTimeMillis()
        while (true) {
            delay(ELAPSED_TICK_MS)
            elapsedSeconds = ((System.currentTimeMillis() - startedAt) / 1000L).coerceAtLeast(1L)
        }
    }

    val breatheAlpha = if (isLiveWorking && !reducedMotion) {
        rememberInfiniteTransition(label = "run_activity_breathe").animateFloat(
            initialValue = 0.72f,
            targetValue = 1.0f,
            animationSpec = infiniteRepeatable(
                animation = tween(ACTIVITY_BREATHE_HALF_CYCLE_MS, easing = FastOutSlowInEasing),
                repeatMode = RepeatMode.Reverse,
            ),
            label = "run_activity_alpha",
        ).value
    } else 1f

    val lampState = when {
        isCompacting || (runPhase.isActive && runPhase != RunPhase.WAITING_QUESTION) -> StatusLampState.Run
        runPhase == RunPhase.WAITING_QUESTION -> StatusLampState.Waiting
        runPhase == RunPhase.FAILED -> StatusLampState.Danger
        runPhase == RunPhase.INTERRUPTED -> StatusLampState.Warn
        else -> null
    }
    val symbolState = when (runPhase) {
        RunPhase.WAITING_QUESTION -> AgentSymbolState.WAITING
        RunPhase.THINKING, RunPhase.RUNNING_TOOL, RunPhase.STREAMING -> AgentSymbolState.WORKING
        RunPhase.FAILED -> AgentSymbolState.FAILED
        RunPhase.SUCCEEDED -> AgentSymbolState.DONE
        RunPhase.CANCELLED, RunPhase.INTERRUPTED, RunPhase.IDLE -> AgentSymbolState.REST
    }
    val phrase = remember(isCompacting, runPhase, actorName, activeToolLabel) {
        resolveRunActivityPhrase(isCompacting, runPhase, actorName, activeToolLabel)
    }
    val phraseColor = when {
        runPhase == RunPhase.FAILED -> tokens.dangerInk
        runPhase == RunPhase.WAITING_QUESTION -> tokens.accentInk
        runPhase == RunPhase.INTERRUPTED -> tokens.warnInk
        isLiveWorking -> tokens.ink2
        else -> tokens.ink3
    }

    Row(
        modifier = modifier.let { mod ->
            if (reducedTransparency) {
                mod.clip(CircleShape).background(tokens.plateSolid.copy(alpha = 1f), CircleShape).padding(horizontal = 8.dp, vertical = 2.dp)
            } else mod
        },
        horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.End),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Box(modifier = Modifier.size(20.dp), contentAlignment = Alignment.Center) {
            key(branchId ?: "draft") {
                if (isCompacting) {
                    CompactSymbol(tint = tokens.ink2, size = 19.dp, working = true, reducedMotion = reducedMotion)
                } else {
                    AgentSymbol(
                        tint = if (runPhase == RunPhase.FAILED) tokens.dangerInk else tokens.ink2,
                        size = 19.dp, state = symbolState, dangerColor = tokens.dangerInk, reducedMotion = reducedMotion,
                    )
                }
            }
        }
        if (lampState != null) StatusLamp(state = lampState, size = StatusLampSize.Regular)
        MochyText(
            text = phrase, style = typography.caption, color = phraseColor,
            maxLines = 1, overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false).graphicsLayer { alpha = breatheAlpha },
        )
        if (isLiveWorking && elapsedSeconds > 0L) {
            MochyText(text = formatElapsedDuration(elapsedSeconds), style = typography.metaMono, color = tokens.ink3, tabularNums = true, maxLines = 1)
        }
    }
}

internal data class ContextUsageMeterState(
    val effectiveCapTokens: Long?,
    val contextWindowTokens: Long?,
    val share: Float?,
    val isHighUsage: Boolean,
)

/**
 * Computes ContextFootnote ring fill ratio against the effective cap
 * (`min(contextWindow, compactionThresholdTokens)` when `compactionThresholdTokens > 0`),
 * matching `web/src/features/chat/usage.ts`.
 */
internal fun resolveContextUsageMeterState(
    usedTokens: Long,
    contextWindow: Long?,
    compactionThresholdTokens: Long?,
): ContextUsageMeterState {
    val realWindow = contextWindow?.takeIf { it > 0L }
    val effectiveThreshold = compactionThresholdTokens?.takeIf { it > 0L }?.let { threshold ->
        if (realWindow != null) minOf(realWindow, threshold) else threshold
    }
    val effectiveCap = effectiveThreshold ?: realWindow
    val share = effectiveCap?.let { (usedTokens.toFloat() / it.toFloat()).coerceIn(0f, 1f) }
    val reachedCompaction = effectiveThreshold != null && usedTokens >= effectiveThreshold
    val isHighUsage = (share != null && share >= HIGH_USAGE_WARN_THRESHOLD) || reachedCompaction
    return ContextUsageMeterState(
        effectiveCapTokens = effectiveCap,
        contextWindowTokens = realWindow,
        share = share,
        isHighUsage = isHighUsage,
    )
}

@Composable
private fun ContextFootnoteIndicator(
    usage: UsageSnapshot,
    fallbackContextWindow: Long?,
    compactionThresholdTokens: Long?,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val reducedTransparency = MochyTheme.reducedTransparency

    val usedTokens = usage.contextUsedTokens
    val window = usage.contextWindow?.takeIf { it > 0L } ?: fallbackContextWindow?.takeIf { it > 0L }
    val meter = remember(usedTokens, window, compactionThresholdTokens) {
        resolveContextUsageMeterState(usedTokens, window, compactionThresholdTokens)
    }
    val inlineTokenLabel = remember(usedTokens) { formatCompactTokenCount(usedTokens) }
    val accessibilityLabel = remember(usedTokens, window, usage.cacheHitRatio, compactionThresholdTokens) {
        formatContextFootnoteAccessibilityLabel(usedTokens, window, usage.cacheHitRatio, compactionThresholdTokens)
    }

    Row(
        modifier = Modifier
            .semantics(mergeDescendants = true) { contentDescription = accessibilityLabel }
            .let { mod ->
                if (reducedTransparency) {
                    mod.clip(CircleShape)
                        .background(tokens.plateSolid.copy(alpha = 1f), CircleShape)
                        .padding(horizontal = 6.dp, vertical = 2.dp)
                } else {
                    mod
                }
            },
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
            ContextUsageRing(
                share = meter.share,
                trackColor = tokens.lineStrong,
                arcColor = if (meter.isHighUsage) tokens.warn else tokens.ink3,
            )
            MochyText(
                text = inlineTokenLabel, style = typography.meta,
                color = if (meter.isHighUsage) tokens.warnInk else tokens.ink3, tabularNums = true, maxLines = 1,
            )
        }
        usage.cacheHitRatio?.let { ratio ->
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp), verticalAlignment = Alignment.CenterVertically) {
                MochyHugeicon(name = MochyIconName.Database, tint = tokens.ink3, size = 12.dp)
                MochyText(text = "${(ratio * 100f).roundToInt()}%", style = typography.meta, color = tokens.ink3, tabularNums = true, maxLines = 1)
            }
        }
    }
}

@Composable
private fun ContextUsageRing(share: Float?, trackColor: Color, arcColor: Color) {
    Canvas(modifier = Modifier.size(12.dp)) {
        val strokePx = 1.75.dp.toPx()
        val diameter = (size.minDimension - strokePx).coerceAtLeast(1f)
        val topLeft = Offset((size.width - diameter) * 0.5f, (size.height - diameter) * 0.5f)
        val arcSize = Size(diameter, diameter)
        if (share == null) {
            val dash = 2.2.dp.toPx()
            drawArc(
                color = trackColor, startAngle = 0f, sweepAngle = 360f, useCenter = false, topLeft = topLeft, size = arcSize,
                style = Stroke(width = strokePx, pathEffect = PathEffect.dashPathEffect(floatArrayOf(dash, dash), 0f)),
            )
        } else {
            drawArc(color = trackColor, startAngle = 0f, sweepAngle = 360f, useCenter = false, topLeft = topLeft, size = arcSize, style = Stroke(width = strokePx))
            drawArc(
                color = arcColor, startAngle = -90f, sweepAngle = (share.coerceIn(0f, 1f) * 360f).coerceAtLeast(6f),
                useCenter = false, topLeft = topLeft, size = arcSize, style = Stroke(width = strokePx, cap = StrokeCap.Round),
            )
        }
    }
}

internal fun formatContextFootnoteAccessibilityLabel(
    usedTokens: Long,
    contextWindow: Long?,
    cacheHitRatio: Float? = null,
    compactionThresholdTokens: Long? = null,
): String {
    val meter = resolveContextUsageMeterState(usedTokens, contextWindow, compactionThresholdTokens)
    val used = formatCompactTokenCount(usedTokens)
    val parts = ArrayList<String>(3)
    val cap = meter.effectiveCapTokens
    val share = meter.share
    if (cap != null && share != null) {
        val pct = (share * 100f).roundToInt()
        parts.add("上下文已用 $used / ${formatCompactTokenCount(cap)}（$pct%）")
    } else {
        parts.add("上下文已用 $used")
    }
    val realWindow = meter.contextWindowTokens
    if (cap != null && realWindow != null && cap < realWindow) {
        parts.add("模型窗口 ${formatCompactTokenCount(realWindow)}")
    }
    if (cacheHitRatio != null) {
        parts.add("缓存命中 ${(cacheHitRatio.coerceIn(0f, 1f) * 100f).roundToInt()}%")
    }
    return parts.joinToString("，")
}

internal fun resolveRunActivityPhrase(
    isCompacting: Boolean,
    runPhase: RunPhase,
    actorName: String?,
    activeToolLabel: String?,
): String {
    val actor = actorName?.trim()?.takeIf { it.isNotEmpty() } ?: "助手"
    return when {
        isCompacting -> "正在压缩上下文…"
        runPhase == RunPhase.FAILED -> "本轮运行失败"
        runPhase == RunPhase.CANCELLED -> "本轮已停止"
        runPhase == RunPhase.INTERRUPTED -> "本轮运行已中断"
        runPhase == RunPhase.WAITING_QUESTION -> "正在等待你的回复"
        runPhase == RunPhase.RUNNING_TOOL -> {
            val tool = activeToolLabel?.trim()?.takeIf { it.isNotEmpty() }
            if (tool != null) "$actor 正在 $tool…" else "$actor 正在调用工具…"
        }
        runPhase == RunPhase.THINKING -> "$actor 正在思考…"
        runPhase == RunPhase.STREAMING -> "$actor 正在回复…"
        else -> ""
    }
}

internal fun formatCompactTokenCount(tokens: Long): String = when {
    tokens >= 1_000_000L -> {
        val raw = String.format(Locale.US, "%.2f", tokens / 1_000_000.0).trimEnd('0').trimEnd('.')
        "${raw}M"
    }
    tokens >= 100_000L && tokens % 1_000L == 0L -> "${tokens / 1_000L}k"
    tokens >= 1_000L -> {
        val raw = String.format(Locale.US, "%.1f", tokens / 1_000.0)
        if (raw.endsWith(".0") && tokens >= 10_000L) "${raw.dropLast(2)}k" else "${raw}k"
    }
    else -> tokens.toString()
}

private fun formatElapsedDuration(totalSeconds: Long): String {
    val mins = totalSeconds / 60L
    val secs = totalSeconds % 60L
    return if (mins > 0L) "${mins}m ${secs}s" else "${secs}s"
}
