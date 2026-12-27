package com.mochy.android.app

import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.MochyToolNameCatalog
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.TodoStatus
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.workspace.LiveRunNotificationPhase
import com.mochy.android.domain.workspace.LiveRunNotificationState
import com.mochy.android.domain.workspace.PushDeepLinkPayload
import com.mochy.android.stores.state.ChatSessionUiState
import java.util.Locale

/**
 * Colored segment descriptor fed into Android 16 `Notification.ProgressStyle.Segment`.
 */
data class LiveProgressSegmentSpec(
    val length: Int,
    val colorArgb: Int,
)

/**
 * Pure progress geometry computed from [LiveRunNotificationState] for API 36 `ProgressStyle`
 * and API 35 ongoing progress fallback.
 */
data class LiveProgressSpec(
    val progressPercent: Int,
    val indeterminate: Boolean,
    val segments: List<LiveProgressSegmentSpec>,
)

/**
 * Pure JVM policy for Android 16 Live Updates and background push alerts (`LU-02`, `LU-04`):
 * - Maps all 9 [RunPhase] values to the 7 notification phases (`INTERRUPTED` folds into `CANCELLED`)
 * - Guarantees `CANCELLED`, `INTERRUPTED`, and subagent runs never trigger alerts
 * - Enforces 100% active-branch foreground suppression when the user is viewing the same branch
 */
object LiveRunNotificationPolicy {
    const val CHANNEL_LIVE_RUNS: String = "mochy_live_runs"
    const val CHANNEL_RUN_ALERTS: String = "mochy_run_alerts"

    private const val COLOR_THINKING_ARGB: Int = 0xFF3B82F6.toInt()
    private const val COLOR_RUNNING_TOOL_ARGB: Int = 0xFF2563EB.toInt()
    private const val COLOR_RESPONDING_ARGB: Int = 0xFF6E56CF.toInt()
    private const val COLOR_WAITING_ARGB: Int = 0xFFD97706.toInt()
    private const val COLOR_SUCCEEDED_ARGB: Int = 0xFF16A34A.toInt()
    private const val COLOR_FAILED_ARGB: Int = 0xFFDC2626.toInt()
    private const val COLOR_MUTED_SEGMENT_ARGB: Int = 0xFF94A3B8.toInt()

    private const val SEGMENT_THINKING_LEN: Int = 25
    private const val SEGMENT_TOOL_LEN: Int = 45
    private const val SEGMENT_RESPONDING_LEN: Int = 30

    fun mapRunPhase(phase: RunPhase): LiveRunNotificationPhase? = when (phase) {
        RunPhase.IDLE -> null
        RunPhase.THINKING -> LiveRunNotificationPhase.THINKING
        RunPhase.RUNNING_TOOL -> LiveRunNotificationPhase.RUNNING_TOOL
        RunPhase.STREAMING -> LiveRunNotificationPhase.RESPONDING
        RunPhase.WAITING_QUESTION -> LiveRunNotificationPhase.WAITING_QUESTION
        RunPhase.SUCCEEDED -> LiveRunNotificationPhase.SUCCEEDED
        RunPhase.FAILED -> LiveRunNotificationPhase.FAILED
        RunPhase.CANCELLED, RunPhase.INTERRUPTED -> LiveRunNotificationPhase.CANCELLED
    }

    fun shouldCancelNotification(
        phase: LiveRunNotificationPhase,
        isSubagentBranch: Boolean = false,
    ): Boolean = isSubagentBranch || phase == LiveRunNotificationPhase.CANCELLED

    fun shouldPostOngoingLiveUpdate(state: LiveRunNotificationState): Boolean =
        !state.isSubagentBranch && state.isOngoing

    /**
     * Returns `true` only when a heads-up alert notification (`mochy_run_alerts`) should be posted.
     * Strictly suppresses `CANCELLED`, subagent branches, non-alertable phases, and any notification
     * targeting the branch the user is currently watching in the foreground.
     */
    fun shouldPostAlert(
        state: LiveRunNotificationState,
        isAppInForeground: Boolean,
        activeForegroundBranchId: String?,
        isOverlayBlockingChat: Boolean = false,
    ): Boolean {
        if (state.isSubagentBranch || state.phase == LiveRunNotificationPhase.CANCELLED) {
            return false
        }
        val alertablePhase = state.phase == LiveRunNotificationPhase.WAITING_QUESTION ||
            state.phase == LiveRunNotificationPhase.SUCCEEDED ||
            state.phase == LiveRunNotificationPhase.FAILED
        if (!alertablePhase) return false

        val effectivelyWatching = isAppInForeground && !isOverlayBlockingChat
        return !state.shouldSuppressHeadsUpAlert(
            isAppResumedInForeground = effectivelyWatching,
            foregroundActiveBranchId = activeForegroundBranchId,
        )
    }

    fun shouldPostPushAlert(
        payload: PushDeepLinkPayload,
        isAppInForeground: Boolean,
        activeForegroundBranchId: String?,
        isOverlayBlockingChat: Boolean = false,
    ): Boolean {
        val normalizedKind = payload.kind.trim().lowercase(Locale.ROOT)
        if (normalizedKind == "cancelled" || normalizedKind == "interrupted" || normalizedKind == "subagent") {
            return false
        }
        val effectivelyWatching = isAppInForeground && !isOverlayBlockingChat
        if (effectivelyWatching && activeForegroundBranchId == payload.branchId) {
            return false
        }
        return payload.branchId.isNotBlank()
    }

    fun computeProgressSpec(
        state: LiveRunNotificationState,
        accentColorArgb: Int = COLOR_RESPONDING_ARGB,
    ): LiveProgressSpec {
        val hasPlanProgress = state.totalPlanSteps > 0
        val planPercent = if (hasPlanProgress) {
            ((state.completedPlanSteps.coerceIn(0, state.totalPlanSteps) * 100) / state.totalPlanSteps)
                .coerceIn(5, 95)
        } else {
            null
        }

        return when (state.phase) {
            LiveRunNotificationPhase.THINKING -> LiveProgressSpec(
                progressPercent = planPercent ?: 20,
                indeterminate = !hasPlanProgress,
                segments = listOf(
                    LiveProgressSegmentSpec(SEGMENT_THINKING_LEN, COLOR_THINKING_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_TOOL_LEN, COLOR_MUTED_SEGMENT_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_RESPONDING_LEN, COLOR_MUTED_SEGMENT_ARGB),
                ),
            )
            LiveRunNotificationPhase.RUNNING_TOOL -> LiveProgressSpec(
                progressPercent = planPercent ?: 55,
                indeterminate = !hasPlanProgress,
                segments = listOf(
                    LiveProgressSegmentSpec(SEGMENT_THINKING_LEN, COLOR_THINKING_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_TOOL_LEN, COLOR_RUNNING_TOOL_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_RESPONDING_LEN, COLOR_MUTED_SEGMENT_ARGB),
                ),
            )
            LiveRunNotificationPhase.RESPONDING -> LiveProgressSpec(
                progressPercent = planPercent ?: 85,
                indeterminate = !hasPlanProgress,
                segments = listOf(
                    LiveProgressSegmentSpec(SEGMENT_THINKING_LEN, COLOR_THINKING_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_TOOL_LEN, COLOR_RUNNING_TOOL_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_RESPONDING_LEN, accentColorArgb),
                ),
            )
            LiveRunNotificationPhase.WAITING_QUESTION -> LiveProgressSpec(
                progressPercent = planPercent ?: 65,
                indeterminate = false,
                segments = listOf(
                    LiveProgressSegmentSpec(SEGMENT_THINKING_LEN, COLOR_THINKING_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_TOOL_LEN, COLOR_WAITING_ARGB),
                    LiveProgressSegmentSpec(SEGMENT_RESPONDING_LEN, COLOR_MUTED_SEGMENT_ARGB),
                ),
            )
            LiveRunNotificationPhase.SUCCEEDED -> LiveProgressSpec(
                progressPercent = 100,
                indeterminate = false,
                segments = listOf(
                    LiveProgressSegmentSpec(100, COLOR_SUCCEEDED_ARGB),
                ),
            )
            LiveRunNotificationPhase.FAILED -> LiveProgressSpec(
                progressPercent = planPercent ?: 100,
                indeterminate = false,
                segments = listOf(
                    LiveProgressSegmentSpec(100, COLOR_FAILED_ARGB),
                ),
            )
            LiveRunNotificationPhase.CANCELLED -> LiveProgressSpec(
                progressPercent = 0,
                indeterminate = false,
                segments = emptyList(),
            )
        }
    }

    fun formatElapsedDuration(elapsedMs: Long): String {
        val totalSeconds = (elapsedMs / 1000L).coerceAtLeast(0L)
        val minutes = totalSeconds / 60L
        val seconds = totalSeconds % 60L
        return String.format(Locale.ROOT, "%d:%02d", minutes, seconds)
    }

    fun buildNotificationState(
        chatState: ChatSessionUiState,
        mappedPhase: LiveRunNotificationPhase,
        startedAtEpochMs: Long,
        summary: BranchSummary?,
    ): LiveRunNotificationState {
        val branchId = chatState.branchId.orEmpty()
        val activeTool = chatState.messages.lastOrNull()?.toolCalls?.lastOrNull { it.status == ToolCallStatus.RUNNING }
        val toolDescriptor = activeTool?.let { MochyToolNameCatalog.describe(it.toolName, it.argumentsJson) }
        val pendingQuestionPrompt = chatState.pendingQuestions.firstOrNull { it.isPending }?.prompt
            ?: chatState.pendingGates.firstOrNull { it.isPending }?.reason
        val todos = chatState.todoChapter?.items.orEmpty()
        return LiveRunNotificationState(
            branchId = branchId,
            conversationTitle = chatState.branchTitle.ifBlank { summary?.title.orEmpty() },
            phase = mappedPhase,
            startedAtEpochMs = startedAtEpochMs,
            activeFriendlyToolVerb = toolDescriptor?.verbLabel,
            activeToolTargetSummary = toolDescriptor?.targetLabel,
            questionPrompt = pendingQuestionPrompt,
            resultSummary = if (mappedPhase == LiveRunNotificationPhase.SUCCEEDED) {
                chatState.messages.lastOrNull()?.plainText?.trim()?.take(80)
            } else {
                null
            },
            errorSummary = chatState.errorMessage,
            completedPlanSteps = todos.count { it.status == TodoStatus.COMPLETED },
            totalPlanSteps = todos.size,
            isSubagentBranch = summary?.isSubagent == true,
        )
    }

    fun notificationIdForBranch(branchId: String): Int =
        (branchId.hashCode() and 0x7FFFFFFF).coerceAtLeast(1)

    fun alertNotificationIdForBranch(branchId: String): Int =
        ((branchId.hashCode() xor ALERT_ID_SALT) and 0x7FFFFFFF).coerceAtLeast(1)

    private const val ALERT_ID_SALT: Int = 0x5A3C19
}
