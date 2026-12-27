package com.mochy.android.app

import com.mochy.android.domain.workspace.PushDeepLinkPayload

/**
 * Parsed remote push notification payload ready for foreground suppression and alert dispatch.
 */
data class ParsedPushAlert(
    val deepLink: PushDeepLinkPayload,
    val title: String,
    val body: String,
)

/**
 * FOSS / zero-GMS remote push payload parser and foreground-aware dispatcher (`LU-01`, `LU-04`).
 *
 * Accepts key-value push payloads from any transport adapter (UnifiedPush, custom OEM bridge, or
 * test harness), parses `mochy.branch_id` / `branch_id`, `run_id`, and `kind` into
 * [PushDeepLinkPayload], enforces active-branch foreground suppression via
 * [LiveRunNotificationPolicy], and posts alerts through [LiveRunNotificationCoordinator].
 */
class MochyPushMessagingService(
    private val coordinator: LiveRunNotificationCoordinator,
    private val isAppInForegroundProvider: () -> Boolean,
    private val activeForegroundBranchProvider: () -> String?,
    private val isOverlayBlockingProvider: () -> Boolean = { false },
) {
    fun onPushPayloadReceived(payloadMap: Map<String, String>): Boolean {
        val parsed = parsePushPayload(payloadMap) ?: return false
        return coordinator.postPushAlert(
            payload = parsed.deepLink,
            title = parsed.title,
            body = parsed.body,
            isAppInForeground = isAppInForegroundProvider(),
            activeForegroundBranchId = activeForegroundBranchProvider(),
            isOverlayBlockingChat = isOverlayBlockingProvider(),
        )
    }

    companion object {
        val KNOWN_PAYLOAD_KEYS: Set<String> = setOf(
            "mochy.branch_id",
            "branch_id",
            "branchId",
            "mochy.run_id",
            "run_id",
            "runId",
            "mochy.kind",
            "kind",
            "mochy.server_id",
            "server_id",
            "serverId",
            "mochy.title",
            "title",
            "mochy.body",
            "body",
            "message",
        )

        fun parsePushPayload(payloadMap: Map<String, String>): ParsedPushAlert? {
            val branchId = firstNonBlank(
                payloadMap["mochy.branch_id"],
                payloadMap["branch_id"],
                payloadMap["branchId"],
            ) ?: return null

            val runId = firstNonBlank(
                payloadMap["mochy.run_id"],
                payloadMap["run_id"],
                payloadMap["runId"],
            )
            val kind = firstNonBlank(
                payloadMap["mochy.kind"],
                payloadMap["kind"],
            ) ?: "run_ended"
            val serverId = firstNonBlank(
                payloadMap["mochy.server_id"],
                payloadMap["server_id"],
                payloadMap["serverId"],
            )
            val title = firstNonBlank(
                payloadMap["mochy.title"],
                payloadMap["title"],
            ) ?: when (kind.lowercase()) {
                "waiting_question", "question" -> "Agent 等待你的确认"
                "run_failed", "failed" -> "运行失败"
                else -> "Mochy 对话更新"
            }
            val body = firstNonBlank(
                payloadMap["mochy.body"],
                payloadMap["body"],
                payloadMap["message"],
            ) ?: "轻点打开查看详情"

            return ParsedPushAlert(
                deepLink = PushDeepLinkPayload(
                    branchId = branchId,
                    runId = runId,
                    kind = kind,
                    serverId = serverId,
                ),
                title = title,
                body = body,
            )
        }

        private fun firstNonBlank(vararg candidates: String?): String? =
            candidates.firstOrNull { !it.isNullOrBlank() }?.trim()
    }
}
