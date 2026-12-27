package com.mochy.android.features.settings

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.brands.ModelAvatar
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyTheme
import com.mochy.android.designsystem.tokens.ProvidePromotedQuietInk
import com.mochy.android.domain.session.UsageAggregationDimension
import com.mochy.android.domain.session.UsageRow
import com.mochy.android.domain.session.UsageSummaryReport
import java.util.Locale

private val COL_NAME_W: Dp = 188.dp
private val COL_NUM_W: Dp = 68.dp
private val COL_COST_W: Dp = 74.dp
private val COL_FAIL_W: Dp = 52.dp
private val TABLE_TOTAL_W: Dp = COL_NAME_W + COL_NUM_W * 4 + COL_COST_W + COL_FAIL_W + 16.dp

/**
 * 7-column dense tabular breakdown table (`用户/模型`, `调用`, `输入`, `输出`, `总 token`, `约成本`, `失败`)
 * with `0.5.dp tokens.edge` hairlines and `ProvidePromotedQuietInk` on subtotal/total rows.
 */
@Composable
internal fun UsageBreakdownTable(
    report: UsageSummaryReport,
    dimension: UsageAggregationDimension,
    isLoading: Boolean,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val scrollState = rememberScrollState()

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .horizontalScroll(scrollState),
    ) {
        UsageTableHeaderRow()

        if (report.rows.isEmpty()) {
            MochyText(
                text = if (isLoading) "正在加载用量数据…" else "当前时间范围内暂无用量记录。",
                style = typography.caption,
                color = tokens.ink3,
                modifier = Modifier.padding(vertical = 16.dp, horizontal = 8.dp),
            )
            return
        }

        when (dimension) {
            UsageAggregationDimension.USER -> {
                val groups = remember(report) { report.aggregateByUser() }
                groups.forEach { group ->
                    ProvidePromotedQuietInk {
                        UsageTableDataRow(
                            label = group.userName.ifBlank { group.userSub },
                            modelIdForAvatar = null,
                            row = group.subtotal,
                            highlighted = true,
                            indented = false,
                        )
                    }
                    group.modelRows.forEach { modelRow ->
                        UsageTableDataRow(
                            label = modelRow.modelId,
                            modelIdForAvatar = modelRow.modelId,
                            row = modelRow,
                            highlighted = false,
                            indented = true,
                        )
                    }
                }
            }
            UsageAggregationDimension.MODEL -> {
                val byModel = remember(report) { report.aggregateByModel() }
                byModel.forEach { row ->
                    UsageTableDataRow(
                        label = row.modelId,
                        modelIdForAvatar = row.modelId,
                        row = row,
                        highlighted = false,
                        indented = false,
                    )
                }
            }
        }

        ProvidePromotedQuietInk {
            UsageTableDataRow(
                label = "合计",
                modelIdForAvatar = null,
                row = UsageRow(
                    callCount = report.totals.callCount,
                    inputTokens = report.totals.inputTokens,
                    cachedInputTokens = report.totals.cachedInputTokens,
                    outputTokens = report.totals.outputTokens,
                    totalTokens = report.totals.totalTokens,
                    estimatedCostUsd = report.totals.estimatedCostUsd,
                    failedCount = report.totals.failedCount,
                ),
                highlighted = true,
                indented = false,
            )
        }
    }
}

@Composable
private fun UsageTableHeaderRow() {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    Column {
        Row(
            modifier = Modifier.padding(horizontal = 8.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            TableCell("用户 / 模型", COL_NAME_W, TextAlign.Start, typography.meta, tokens.ink3)
            TableCell("调用", COL_NUM_W, TextAlign.End, typography.meta, tokens.ink3)
            TableCell("输入", COL_NUM_W, TextAlign.End, typography.meta, tokens.ink3)
            TableCell("输出", COL_NUM_W, TextAlign.End, typography.meta, tokens.ink3)
            TableCell("总 token", COL_NUM_W, TextAlign.End, typography.meta, tokens.ink3)
            TableCell("约成本", COL_COST_W, TextAlign.End, typography.meta, tokens.ink3)
            TableCell("失败", COL_FAIL_W, TextAlign.End, typography.meta, tokens.ink3)
        }
        Box(modifier = Modifier.width(TABLE_TOTAL_W).height(0.5.dp).background(tokens.edge))
    }
}

@Composable
private fun UsageTableDataRow(
    label: String,
    modelIdForAvatar: String?,
    row: UsageRow,
    highlighted: Boolean,
    indented: Boolean,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography

    Column {
        Row(
            modifier = Modifier
                .width(TABLE_TOTAL_W)
                .background(if (highlighted) tokens.fill1 else Color.Transparent)
                .padding(horizontal = 8.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Row(
                modifier = Modifier
                    .width(COL_NAME_W)
                    .padding(start = if (indented) 20.dp else 0.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (!modelIdForAvatar.isNullOrBlank()) {
                    ModelAvatar(
                        modelId = modelIdForAvatar,
                        isDark = tokens.isDark,
                        size = 20.dp,
                        reducedMotion = MochyTheme.reducedMotion,
                        accentColor = tokens.accent,
                        accentFillColor = tokens.accentFill1,
                        plateColor = tokens.plateSolid,
                        lampRunColor = tokens.lampRun,
                    )
                }
                MochyText(
                    text = label.ifBlank { "未知" },
                    style = if (highlighted) typography.captionMedium else typography.metaMono,
                    color = tokens.ink,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            TableCell(formatUsageInteger(row.callCount), COL_NUM_W, TextAlign.End, typography.metaMono, tokens.ink2)
            TableCell(formatUsageCompact(row.inputTokens), COL_NUM_W, TextAlign.End, typography.metaMono, tokens.ink2)
            TableCell(formatUsageCompact(row.outputTokens), COL_NUM_W, TextAlign.End, typography.metaMono, tokens.ink2)
            TableCell(
                formatUsageCompact(row.effectiveTotalTokens),
                COL_NUM_W,
                TextAlign.End,
                typography.metaMono,
                tokens.ink,
            )
            TableCell(formatUsageUsd(row.estimatedCostUsd), COL_COST_W, TextAlign.End, typography.metaMono, tokens.ink2)
            TableCell(
                formatUsageInteger(row.failedCount),
                COL_FAIL_W,
                TextAlign.End,
                typography.metaMono,
                if (row.failedCount > 0L) tokens.dangerInk else tokens.ink3,
            )
        }
        Box(modifier = Modifier.width(TABLE_TOTAL_W).height(0.5.dp).background(tokens.edge))
    }
}

@Composable
private fun TableCell(
    text: String,
    width: Dp,
    align: TextAlign,
    style: TextStyle,
    color: Color,
) {
    MochyText(
        text = text,
        style = style,
        color = color,
        textAlign = align,
        maxLines = 1,
        overflow = TextOverflow.Ellipsis,
        tabularNums = true,
        modifier = Modifier.width(width),
    )
}

internal fun formatUsageCompact(value: Long): String = when {
    value >= 1_000_000L -> String.format(Locale.US, "%.2fM", value / 1_000_000.0)
    value >= 10_000L -> String.format(Locale.US, "%.1fK", value / 1_000.0)
    else -> formatUsageInteger(value)
}

internal fun formatUsageInteger(value: Long): String = String.format(Locale.US, "%,d", value)

internal fun formatUsageUsd(usd: Double): String = String.format(Locale.US, "$%.3f", usd.coerceAtLeast(0.0))
