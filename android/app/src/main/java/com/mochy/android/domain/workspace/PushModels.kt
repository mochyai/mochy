package com.mochy.android.domain.workspace

import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Strict 3-field request body for `PUT /api/push/devices/{deviceId}` (`internal/push/httpapi/httpapi.go`).
 * Android device tokens are case-sensitive (`[A-Za-z0-9._:-]`, `32..512` chars) and must never be lowercased.
 */
@Serializable
data class PushDeviceRegistration(
    val platform: String = PLATFORM_ANDROID,
    val environment: String = ENV_PRODUCTION,
    @SerialName("device_token")
    val deviceToken: String,
) {
    companion object {
        const val PLATFORM_ANDROID: String = "android"
        const val ENV_PRODUCTION: String = "production"
        const val ENV_SANDBOX: String = "sandbox"

        private val deviceIdRegex = Regex("""^[A-Za-z0-9._-]{1,128}$""")
        private val androidTokenRegex = Regex("""^[A-Za-z0-9._:-]{32,512}$""")

        fun isValidDeviceId(deviceId: String): Boolean =
            deviceIdRegex.matches(deviceId)

        fun normalizeAndValidateAndroidToken(rawToken: String): String? {
            val trimmed = rawToken.trim()
            return trimmed.takeIf { androidTokenRegex.matches(it) }
        }
    }
}

/**
 * Push notification payload and `mochy://branch/{branchId}` deep-link codec (`LU-03`, `LU-04`).
 */
@Serializable
data class PushDeepLinkPayload(
    @SerialName("branch_id")
    val branchId: String,
    @SerialName("run_id")
    val runId: String? = null,
    val kind: String = "run_ended",
    @SerialName("server_id")
    val serverId: String? = null,
) {
    fun toDeepLinkUri(): String {
        val encoded = URLEncoder.encode(branchId.trim(), StandardCharsets.UTF_8).replace("+", "%20")
        return "$BRANCH_DEEP_LINK_PREFIX$encoded"
    }

    companion object {
        const val BRANCH_DEEP_LINK_PREFIX: String = "mochy://branch/"

        fun parseBranchIdFromUri(uriString: String): String? {
            val trimmed = uriString.trim()
            if (trimmed.isEmpty()) return null
            val uri = try {
                URI(trimmed)
            } catch (e: URISyntaxException) {
                return null
            }
            if (!"mochy".equals(uri.scheme, ignoreCase = true)) return null
            if (!"branch".equals(uri.host, ignoreCase = true)) return null
            val rawSegment = uri.rawPath?.removePrefix("/")?.trimEnd('/') ?: return null
            if (rawSegment.isEmpty() || rawSegment.contains('/')) return null
            return try {
                URLDecoder.decode(rawSegment.replace("+", "%2B"), StandardCharsets.UTF_8)
                    .takeIf { it.isNotBlank() }
            } catch (e: IllegalArgumentException) {
                null
            }
        }
    }
}

@Serializable
enum class LiveRunNotificationPhase {
    THINKING,
    RUNNING_TOOL,
    RESPONDING,
    WAITING_QUESTION,
    SUCCEEDED,
    FAILED,
    CANCELLED,
}

/**
 * Pure presentation model driving Android 16 API 36 `Notification.ProgressStyle` Live Updates
 * and active-branch foreground alert suppression (`LU-02`, `LU-04`).
 */
@Serializable
data class LiveRunNotificationState(
    val branchId: String,
    val conversationTitle: String,
    val phase: LiveRunNotificationPhase,
    val startedAtEpochMs: Long,
    val activeFriendlyToolVerb: String? = null,
    val activeToolTargetSummary: String? = null,
    val questionPrompt: String? = null,
    val resultSummary: String? = null,
    val errorSummary: String? = null,
    val completedPlanSteps: Int = 0,
    val totalPlanSteps: Int = 0,
    val isSubagentBranch: Boolean = false,
) {
    val effectiveConversationTitle: String
        get() = conversationTitle.ifBlank { "对话" }

    val shortCriticalChipText: String
        get() = when (phase) {
            LiveRunNotificationPhase.THINKING -> "思考中"
            LiveRunNotificationPhase.RUNNING_TOOL -> "执行工具"
            LiveRunNotificationPhase.RESPONDING -> "回复中"
            LiveRunNotificationPhase.WAITING_QUESTION -> "待回复"
            LiveRunNotificationPhase.SUCCEEDED -> "已完成"
            LiveRunNotificationPhase.FAILED -> "失败"
            LiveRunNotificationPhase.CANCELLED -> ""
        }

    val isOngoing: Boolean
        get() = phase == LiveRunNotificationPhase.THINKING ||
            phase == LiveRunNotificationPhase.RUNNING_TOOL ||
            phase == LiveRunNotificationPhase.RESPONDING ||
            phase == LiveRunNotificationPhase.WAITING_QUESTION

    val notificationTitle: String
        get() = when (phase) {
            LiveRunNotificationPhase.WAITING_QUESTION -> "$effectiveConversationTitle · 等待确认"
            LiveRunNotificationPhase.SUCCEEDED -> "$effectiveConversationTitle · 已完成"
            LiveRunNotificationPhase.FAILED -> "$effectiveConversationTitle · 运行失败"
            else -> effectiveConversationTitle
        }

    val notificationContentText: String
        get() = when (phase) {
            LiveRunNotificationPhase.THINKING -> "正在思考…"
            LiveRunNotificationPhase.RUNNING_TOOL -> {
                val verb = activeFriendlyToolVerb?.ifBlank { null } ?: "调用工具"
                val tail = activeToolTargetSummary?.takeIf { it.isNotBlank() }?.let { " $it" }.orEmpty()
                "正在执行：$verb$tail"
            }
            LiveRunNotificationPhase.RESPONDING -> "正在生成回复…"
            LiveRunNotificationPhase.WAITING_QUESTION -> questionPrompt?.ifBlank { null } ?: "等待你的确认与回复"
            LiveRunNotificationPhase.SUCCEEDED -> resultSummary?.ifBlank { null } ?: "运行已完成，轻点查看回复"
            LiveRunNotificationPhase.FAILED -> "运行失败：${errorSummary?.ifBlank { null } ?: "请打开查看详情"}"
            LiveRunNotificationPhase.CANCELLED -> ""
        }

    /**
     * Suppresses heads-up alert banners when the user is actively viewing the same branch in foreground,
     * for subagent child runs, or when a run was cancelled manually (`LU-04`).
     */
    fun shouldSuppressHeadsUpAlert(
        isAppResumedInForeground: Boolean,
        foregroundActiveBranchId: String?,
    ): Boolean {
        if (isSubagentBranch || phase == LiveRunNotificationPhase.CANCELLED) return true
        return isAppResumedInForeground && foregroundActiveBranchId == branchId
    }
}
