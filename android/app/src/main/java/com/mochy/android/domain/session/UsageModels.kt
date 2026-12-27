package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class UsageAggregationDimension {
    @SerialName("user")
    USER,

    @SerialName("model")
    MODEL,
}

@Serializable
enum class UsageTimeRangePreset {
    @SerialName("7d")
    LAST_7_DAYS,

    @SerialName("30d")
    LAST_30_DAYS,

    @SerialName("all")
    ALL_TIME,
}

/**
 * Single 7-column admin/user usage accounting row (`用户/模型`, `调用`, `输入`, `输出`, `总 token`, `约成本`, `失败`).
 */
@Serializable
data class UsageRow(
    @SerialName("user_sub")
    val userSub: String = "",
    @SerialName("user_name")
    val userName: String = "",
    @SerialName("model_id")
    val modelId: String = "",
    @SerialName("call_count")
    val callCount: Long = 0L,
    @SerialName("input_tokens")
    val inputTokens: Long = 0L,
    @SerialName("cached_input_tokens")
    val cachedInputTokens: Long = 0L,
    @SerialName("output_tokens")
    val outputTokens: Long = 0L,
    @SerialName("total_tokens")
    val totalTokens: Long = 0L,
    @SerialName("estimated_cost_usd")
    val estimatedCostUsd: Double = 0.0,
    @SerialName("failed_count")
    val failedCount: Long = 0L,
) {
    val effectiveTotalTokens: Long
        get() = if (totalTokens > 0L) totalTokens else inputTokens + outputTokens
}

/**
 * Per-user subtotal group containing child per-model breakdown rows (`SET-09`).
 */
data class UserUsageSubtotalGroup(
    val userSub: String,
    val userName: String,
    val subtotal: UsageRow,
    val modelRows: List<UsageRow>,
)

/**
 * Daily stacked bar chart point for 7-day / 30-day usage trends.
 */
@Serializable
data class DailyUsagePoint(
    val date: String,
    @SerialName("input_tokens")
    val inputTokens: Long = 0L,
    @SerialName("cached_input_tokens")
    val cachedInputTokens: Long = 0L,
    @SerialName("output_tokens")
    val outputTokens: Long = 0L,
    @SerialName("call_count")
    val callCount: Long = 0L,
    @SerialName("estimated_cost_usd")
    val estimatedCostUsd: Double = 0.0,
) {
    val totalTokens: Long
        get() = inputTokens + outputTokens
}

/**
 * Grand totals row across the queried time range.
 */
@Serializable
data class UsageTotals(
    @SerialName("call_count")
    val callCount: Long = 0L,
    @SerialName("input_tokens")
    val inputTokens: Long = 0L,
    @SerialName("cached_input_tokens")
    val cachedInputTokens: Long = 0L,
    @SerialName("output_tokens")
    val outputTokens: Long = 0L,
    @SerialName("total_tokens")
    val totalTokens: Long = 0L,
    @SerialName("estimated_cost_usd")
    val estimatedCostUsd: Double = 0.0,
    @SerialName("failed_count")
    val failedCount: Long = 0L,
)

/**
 * Admin usage summary response from `GET /api/admin/usage/summary`.
 */
@Serializable
data class UsageSummaryReport(
    val rows: List<UsageRow> = emptyList(),
    @SerialName("daily_series")
    val dailySeries: List<DailyUsagePoint> = emptyList(),
    val totals: UsageTotals = UsageTotals(),
) {
    fun aggregateByModel(): List<UsageRow> =
        rows.groupBy { it.modelId }
            .map { (modelId, group) -> sumRows(group, userSub = "", userName = "", modelId = modelId) }
            .sortedByDescending { it.effectiveTotalTokens }

    fun aggregateByUser(): List<UserUsageSubtotalGroup> =
        rows.groupBy { it.userSub }
            .map { (sub, group) ->
                val displayName = group.firstOrNull { it.userName.isNotBlank() }?.userName ?: sub
                val subtotal = sumRows(group, userSub = sub, userName = displayName, modelId = "")
                val models = group.sortedByDescending { it.effectiveTotalTokens }
                UserUsageSubtotalGroup(
                    userSub = sub,
                    userName = displayName,
                    subtotal = subtotal,
                    modelRows = models,
                )
            }
            .sortedByDescending { it.subtotal.effectiveTotalTokens }

    private fun sumRows(group: List<UsageRow>, userSub: String, userName: String, modelId: String): UsageRow =
        UsageRow(
            userSub = userSub,
            userName = userName,
            modelId = modelId,
            callCount = group.sumOf { it.callCount },
            inputTokens = group.sumOf { it.inputTokens },
            cachedInputTokens = group.sumOf { it.cachedInputTokens },
            outputTokens = group.sumOf { it.outputTokens },
            totalTokens = group.sumOf { it.effectiveTotalTokens },
            estimatedCostUsd = group.sumOf { it.estimatedCostUsd },
            failedCount = group.sumOf { it.failedCount },
        )
}
