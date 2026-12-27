package com.mochy.android.features.settings

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyPillOption
import com.mochy.android.designsystem.components.MochyPillToggle
import com.mochy.android.designsystem.components.MochyPillToggleStyle
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.domain.session.DailyUsagePoint
import com.mochy.android.domain.session.UsageAggregationDimension
import com.mochy.android.domain.session.UsageSummaryReport
import com.mochy.android.domain.session.UsageTotals
import com.mochy.android.stores.SettingsStore
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZonedDateTime
import java.time.format.DateTimeFormatter

private enum class UsageDatePreset(val labelZh: String) {
    DAYS_7("7天"),
    DAYS_30("30天"),
    THIS_MONTH("本月"),
}

/**
 * Section 9 — Admin usage accounting with date range presets (`7天` / `30天` / `本月`),
 * `metaMono` tabular summary cards, pure Compose `Canvas` daily token stacked bar chart,
 * and 7-column per-model/user breakdown table (`UsageBreakdownTable`).
 */
@Composable
internal fun UsageStatsPage(
    settingsStore: SettingsStore,
    modifier: Modifier = Modifier,
) {
    val state by settingsStore.state.collectAsStateWithLifecycle()
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    var rangePreset by remember { mutableStateOf(UsageDatePreset.DAYS_7) }
    var dimension by remember { mutableStateOf(UsageAggregationDimension.USER) }

    LaunchedEffect(rangePreset) {
        val (fromIso, toIso) = computeRangeBounds(rangePreset)
        settingsStore.loadUsage(fromIso = fromIso, toIso = toIso)
    }

    val report = state.usageReport ?: UsageSummaryReport()

    LazyColumn(
        modifier = modifier.fillMaxSize(),
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(20.dp),
    ) {
        if (!state.errorMessage.isNullOrBlank()) {
            item(key = "err") {
                SettingsStatusBanner(
                    message = state.errorMessage.orEmpty(),
                    isError = true,
                    onDismiss = settingsStore::clearMessages,
                )
            }
        }

        item(key = "filters") {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                MochyPillToggle(
                    options = UsageDatePreset.entries.map { MochyPillOption(it, it.labelZh) },
                    selectedValue = rangePreset,
                    onSelect = { rangePreset = it },
                    style = MochyPillToggleStyle.Standard,
                )
                MochyPillToggle(
                    options = listOf(
                        MochyPillOption(UsageAggregationDimension.USER, "用户"),
                        MochyPillOption(UsageAggregationDimension.MODEL, "模型"),
                    ),
                    selectedValue = dimension,
                    onSelect = { dimension = it },
                    style = MochyPillToggleStyle.Standard,
                )
            }
        }

        item(key = "summary_cards") { UsageSummaryMetricRow(totals = report.totals) }

        if (report.dailySeries.isNotEmpty()) {
            item(key = "daily_chart") { DailyTokenBarChartCard(series = report.dailySeries) }
        }

        item(key = "breakdown_table") {
            UsageBreakdownTable(report = report, dimension = dimension, isLoading = state.isLoading)
        }

        item(key = "footnote") {
            MochyText(
                text = "成本由后端按 token 粗略估算（固定单价表，仅供量级参考，非账单）。",
                style = typography.caption,
                color = tokens.ink3,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
    }
}

@Composable
private fun UsageSummaryMetricRow(totals: UsageTotals) {
    Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        UsageMetricCard(
            title = "输入 / 缓存",
            primary = formatUsageCompact(totals.inputTokens),
            secondary = "缓存 ${formatUsageCompact(totals.cachedInputTokens)}",
            modifier = Modifier.weight(1f),
        )
        UsageMetricCard(
            title = "输出 Token",
            primary = formatUsageCompact(totals.outputTokens),
            secondary = "总计 ${formatUsageCompact(totals.totalTokens)}",
            modifier = Modifier.weight(1f),
        )
        UsageMetricCard(
            title = "调用 / 约成本",
            primary = formatUsageUsd(totals.estimatedCostUsd),
            secondary = "${formatUsageInteger(totals.callCount)} 次",
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun UsageMetricCard(
    title: String,
    primary: String,
    secondary: String,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)

    Column(
        modifier = modifier
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(horizontal = 10.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        MochyText(text = title, style = typography.meta, color = tokens.ink3, maxLines = 1)
        MochyText(text = primary, style = typography.bodyMedium, color = tokens.ink, tabularNums = true, maxLines = 1)
        MochyText(text = secondary, style = typography.metaMono, color = tokens.ink2, maxLines = 1)
    }
}

@Composable
private fun DailyTokenBarChartCard(series: List<DailyUsagePoint>) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val shape = RoundedCornerShape(MochyRadius.Lg)
    var selectedIdx by remember(series) { mutableStateOf(series.lastIndex.coerceAtLeast(0)) }
    val selected = series.getOrNull(selectedIdx)
    val maxTokens = remember(series) { series.maxOfOrNull { it.totalTokens }?.coerceAtLeast(1L) ?: 1L }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.fill1, shape)
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            MochyText(text = "每日 Token 趋势", style = typography.captionMedium, color = tokens.ink)
            if (selected != null) {
                MochyText(
                    text = "${selected.date} · 入 ${formatUsageCompact(selected.inputTokens)} / 出 ${formatUsageCompact(selected.outputTokens)}",
                    style = typography.metaMono,
                    color = tokens.accentInk,
                )
            }
        }

        Canvas(
            modifier = Modifier
                .fillMaxWidth()
                .height(124.dp)
                .pointerInput(series) {
                    detectTapGestures { offset ->
                        if (series.isEmpty() || size.width <= 0) return@detectTapGestures
                        selectedIdx = ((offset.x / size.width.toFloat()) * series.size)
                            .toInt()
                            .coerceIn(0, series.lastIndex)
                    }
                },
        ) {
            val count = series.size
            if (count <= 0 || size.width <= 0f || size.height <= 0f) return@Canvas
            val gapPx = 4.dp.toPx()
            val slotW = size.width / count.toFloat()
            val barW = (slotW - gapPx).coerceAtLeast(4.dp.toPx())
            val radius = CornerRadius(3.dp.toPx(), 3.dp.toPx())
            val baselineY = size.height

            drawLine(
                color = tokens.edge,
                start = Offset(0f, baselineY - 0.5.dp.toPx()),
                end = Offset(size.width, baselineY - 0.5.dp.toPx()),
                strokeWidth = 0.5.dp.toPx(),
            )

            series.forEachIndexed { idx, point ->
                val x = idx * slotW + (slotW - barW) * 0.5f
                val totalH = ((point.totalTokens.toFloat() / maxTokens.toFloat()) * (size.height - 6.dp.toPx()))
                    .coerceAtLeast(if (point.totalTokens > 0L) 3.dp.toPx() else 0f)
                val outShare = if (point.totalTokens > 0L) point.outputTokens.toFloat() / point.totalTokens.toFloat() else 0f
                val outH = totalH * outShare
                val inH = (totalH - outH).coerceAtLeast(0f)

                if (inH > 0f) {
                    drawRoundRect(
                        color = tokens.accentFill2,
                        topLeft = Offset(x, baselineY - totalH),
                        size = Size(barW, inH),
                        cornerRadius = radius,
                    )
                }
                if (outH > 0f) {
                    drawRoundRect(
                        color = if (idx == selectedIdx) tokens.accent else tokens.accent.copy(alpha = 0.78f),
                        topLeft = Offset(x, baselineY - outH),
                        size = Size(barW, outH),
                        cornerRadius = radius,
                    )
                }
            }
        }
    }
}

private fun computeRangeBounds(preset: UsageDatePreset): Pair<String, String> {
    val zone = ZoneId.systemDefault()
    val now = ZonedDateTime.now(zone)
    val start = when (preset) {
        UsageDatePreset.DAYS_7 -> now.minusDays(7)
        UsageDatePreset.DAYS_30 -> now.minusDays(30)
        UsageDatePreset.THIS_MONTH -> LocalDate.now(zone).withDayOfMonth(1).atStartOfDay(zone)
    }
    return DateTimeFormatter.ISO_OFFSET_DATE_TIME.format(start) to
        DateTimeFormatter.ISO_OFFSET_DATE_TIME.format(now)
}
