package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * All 8 terminal reasons for a stopped Monitor (`PNL-09`), mapped 1:1 to Web Chinese labels.
 */
@Serializable
enum class MonitorTerminalReason(val chineseLabel: String) {
    @SerialName("done")
    DONE("已完成"),

    @SerialName("expired")
    EXPIRED("已过期"),

    @SerialName("cancelled")
    CANCELLED("已取消"),

    @SerialName("check_failing")
    CHECK_FAILING("检查连续失败"),

    @SerialName("environment_gone")
    ENVIRONMENT_GONE("环境已不可用"),

    @SerialName("exited")
    EXITED("命令已退出"),

    @SerialName("branch_deleted")
    BRANCH_DELETED("对话已删除"),

    @SerialName("failed")
    FAILED("失败"),
}

/**
 * Root-tree Monitor record returned by `GET /api/trees/{treeId}/monitors`.
 */
@Serializable
data class MonitorRecord(
    val id: String,
    @SerialName("tree_id")
    val treeId: String = "",
    @SerialName("branch_id")
    val branchId: String = "",
    val description: String = "",
    val active: Boolean = true,
    @SerialName("interval_ms")
    val intervalMs: Long? = null,
    val cron: String? = null,
    val at: String? = null,
    @SerialName("time_zone")
    val timeZone: String = "",
    val stream: Boolean = false,
    @SerialName("has_check_command")
    val hasCheckCommand: Boolean = false,
    @SerialName("trigger_count")
    val triggerCount: Int = 0,
    @SerialName("next_at")
    val nextAt: String = "",
    @SerialName("expires_at")
    val expiresAt: String = "",
    @SerialName("last_error")
    val lastError: String? = null,
    @SerialName("end_reason")
    val endReason: MonitorTerminalReason? = null,
) {
    val effectiveTitle: String
        get() = description.ifBlank { id }

    val checkModeSubtitle: String
        get() {
            val prefix = if (hasCheckCommand) "带检查命令" else "无检查命令"
            return "$prefix · 已触发 $triggerCount 次"
        }
}
