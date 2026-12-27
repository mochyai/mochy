package com.mochy.android.transport.api

import com.mochy.android.domain.session.BackgroundTaskRecord
import com.mochy.android.domain.session.MonitorRecord
import com.mochy.android.domain.session.MonitorTerminalReason
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

/**
 * Foreground subagent branch spawned under a parent conversation tree.
 */
data class SessionSubagentRecord(
    val parentBranchId: String,
    val parentRunId: String,
    val branchId: String,
    val toolCallId: String,
    val startedAtMs: Long,
    val activeExecId: String? = null,
)

/**
 * Combined background tasks and foreground subagents snapshot (`GET /api/trees/{tree}/tasks?agents=1`).
 */
data class SessionTasksSnapshot(
    val tasks: List<BackgroundTaskRecord> = emptyList(),
    val subagents: List<SessionSubagentRecord> = emptyList(),
)

/**
 * Uploaded, delivered, or space-referenced file visible on a branch (`GET /api/branches/{id}/files`).
 */
data class BranchWorkspaceFile(
    val id: String,
    val fileId: String? = null,
    val ref: String? = null,
    val name: String,
    val path: String = "",
    val mimeType: String = "application/octet-stream",
    val sizeBytes: Long = 0L,
    val source: String = "",
    val nodeId: String? = null,
    val deleted: Boolean = false,
    val createdAtMs: Long = 0L,
)

/**
 * Payload for creating a new recurring or one-shot monitor on a conversation tree.
 */
@Serializable
data class CreateMonitorRequest(
    val description: String,
    val prompt: String,
    @SerialName("interval_ms")
    val intervalMs: Long? = null,
    val cron: String? = null,
    val at: String? = null,
    @SerialName("time_zone")
    val timeZone: String? = null,
    val command: String? = null,
    val stream: Boolean = false,
)

/**
 * Session resources client covering branch subagents, background tasks, workspace files,
 * and root-tree Monitors (`/api/trees/{tree}/tasks`, `/api/branches/{id}/files`, `/api/trees/{tree}/monitors`).
 */
class SessionResourcesClient(
    private val httpClient: HTTPClient,
) {
    suspend fun fetchTasksAndSubagents(
        treeId: String,
        includeAgents: Boolean = true,
    ): SessionTasksSnapshot {
        val raw = httpClient.getText(
            path = "/api/trees/${encodePathSegment(treeId)}/tasks",
            query = mapOf("agents" to if (includeAgents) "1" else null),
        )
        val wire = httpClient.decodeJson<TaskPanelWire>(raw, "session tasks")
        return SessionTasksSnapshot(
            tasks = wire.tasks.map { task ->
                BackgroundTaskRecord(
                    id = task.id,
                    branchId = task.sessionId,
                    toolCallId = task.callId,
                    runId = task.runId,
                    toolName = task.tool,
                    status = task.status,
                    failureReason = task.failureReason,
                    startedAtMs = parseIso8601ToEpochMs(task.startedAt) ?: 0L,
                    finishedAtMs = parseIso8601ToEpochMs(task.finishedAt),
                    cancelRequested = !task.cancelRequestedAt.isNullOrBlank(),
                    rounds = task.rounds,
                )
            },
            subagents = wire.agents.map { agent ->
                SessionSubagentRecord(
                    parentBranchId = agent.parentSessionId,
                    parentRunId = agent.parentRunId,
                    branchId = agent.sessionId,
                    toolCallId = agent.callId,
                    startedAtMs = parseIso8601ToEpochMs(agent.startedAt) ?: 0L,
                    activeExecId = agent.activeId?.takeIf { it.isNotBlank() },
                )
            },
        )
    }

    suspend fun cancelBackgroundTask(treeId: String, taskId: String) {
        httpClient.postJsonText(
            path = "/api/trees/${encodePathSegment(treeId)}/tasks/${encodePathSegment(taskId)}/cancel",
            jsonBody = "{}",
        )
    }

    suspend fun fetchWorkspaceFiles(branchId: String): List<BranchWorkspaceFile> {
        val raw = httpClient.getText(
            path = "/api/branches/${encodePathSegment(branchId)}/files",
        )
        val wire = httpClient.decodeJson<BranchFilesEnvelopeWire>(raw, "branch workspace files")
        return wire.files.map { f ->
            BranchWorkspaceFile(
                id = f.id,
                fileId = f.fileId?.takeIf { it.isNotBlank() },
                ref = f.ref?.takeIf { it.isNotBlank() },
                name = f.name,
                path = f.path,
                mimeType = f.contentType.ifBlank { f.mime.ifBlank { "application/octet-stream" } },
                sizeBytes = f.size,
                source = f.source,
                nodeId = f.nodeId?.takeIf { it.isNotBlank() },
                deleted = f.deleted,
                createdAtMs = parseIso8601ToEpochMs(f.createdAt) ?: 0L,
            )
        }
    }

    suspend fun fetchMonitors(treeId: String): List<MonitorRecord> {
        val raw = httpClient.getText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors",
        )
        val wire = httpClient.decodeJson<MonitorListWire>(raw, "tree monitors")
        return wire.monitors.map { it.toDomain(treeId) }
    }

    suspend fun createMonitor(treeId: String, request: CreateMonitorRequest): MonitorRecord {
        val body = httpClient.json.encodeToString(request)
        val raw = httpClient.postJsonText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors",
            jsonBody = body,
        )
        return httpClient.decodeJson<MonitorViewWire>(raw, "created monitor").toDomain(treeId)
    }

    suspend fun pauseMonitor(treeId: String, monitorId: String): MonitorRecord {
        val raw = httpClient.postJsonText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors/${encodePathSegment(monitorId)}/pause",
            jsonBody = "{}",
        )
        return httpClient.decodeJson<MonitorViewWire>(raw, "paused monitor").toDomain(treeId)
    }

    suspend fun resumeMonitor(treeId: String, monitorId: String): MonitorRecord {
        val raw = httpClient.postJsonText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors/${encodePathSegment(monitorId)}/resume",
            jsonBody = "{}",
        )
        return httpClient.decodeJson<MonitorViewWire>(raw, "resumed monitor").toDomain(treeId)
    }

    suspend fun cancelMonitor(treeId: String, monitorId: String): MonitorRecord {
        val raw = httpClient.postJsonText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors/${encodePathSegment(monitorId)}/cancel",
            jsonBody = "{}",
        )
        return httpClient.decodeJson<MonitorViewWire>(raw, "cancelled monitor").toDomain(treeId)
    }

    suspend fun deleteMonitor(treeId: String, monitorId: String) {
        httpClient.deleteText(
            path = "/api/trees/${encodePathSegment(treeId)}/monitors/${encodePathSegment(monitorId)}",
        )
    }
}

@Serializable
private data class TaskViewWire(
    val id: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("call_id") val callId: String = "",
    @SerialName("run_id") val runId: String = "",
    val tool: String = "",
    val status: String = "running",
    @SerialName("failure_reason") val failureReason: String? = null,
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("finished_at") val finishedAt: String? = null,
    @SerialName("cancel_requested_at") val cancelRequestedAt: String? = null,
    val rounds: Int = 0,
)

@Serializable
private data class TaskAgentWire(
    @SerialName("parent_session_id") val parentSessionId: String = "",
    @SerialName("parent_run_id") val parentRunId: String = "",
    @SerialName("session_id") val sessionId: String = "",
    @SerialName("call_id") val callId: String = "",
    @SerialName("started_at") val startedAt: String? = null,
    @SerialName("active_id") val activeId: String? = null,
)

@Serializable
private data class TaskPanelWire(
    val tasks: List<TaskViewWire> = emptyList(),
    val agents: List<TaskAgentWire> = emptyList(),
)

@Serializable
private data class BranchFileWire(
    val id: String = "",
    @SerialName("file_id") val fileId: String? = null,
    val ref: String? = null,
    val name: String = "",
    val path: String = "",
    val mime: String = "",
    @SerialName("content_type") val contentType: String = "",
    val size: Long = 0L,
    val source: String = "",
    @SerialName("node_id") val nodeId: String? = null,
    val deleted: Boolean = false,
    @SerialName("created_at") val createdAt: String? = null,
)

@Serializable
private data class BranchFilesEnvelopeWire(val files: List<BranchFileWire> = emptyList())

@Serializable
private data class MonitorListWire(val monitors: List<MonitorViewWire> = emptyList())

@Serializable
private data class MonitorViewWire(
    val id: String = "",
    val branch: String = "",
    val description: String = "",
    @SerialName("interval_ms") val intervalMs: Long? = null,
    val cron: String? = null,
    val at: String? = null,
    @SerialName("time_zone") val timeZone: String = "",
    val stream: Boolean = false,
    @SerialName("has_command") val hasCommand: Boolean = false,
    val status: String = "active",
    val fires: Int = 0,
    @SerialName("next_at") val nextAt: String = "",
    @SerialName("expires_at") val expiresAt: String = "",
    @SerialName("last_error") val lastError: String? = null,
) {
    fun toDomain(treeId: String): MonitorRecord {
        val normalized = status.lowercase()
        val endReason = when (normalized) {
            "done" -> MonitorTerminalReason.DONE
            "expired" -> MonitorTerminalReason.EXPIRED
            "cancelled", "canceled" -> MonitorTerminalReason.CANCELLED
            "check_failing" -> MonitorTerminalReason.CHECK_FAILING
            "environment_gone" -> MonitorTerminalReason.ENVIRONMENT_GONE
            "exited" -> MonitorTerminalReason.EXITED
            "branch_deleted" -> MonitorTerminalReason.BRANCH_DELETED
            "failed" -> MonitorTerminalReason.FAILED
            else -> null
        }
        return MonitorRecord(
            id = id,
            treeId = treeId,
            branchId = branch,
            description = description,
            active = endReason == null && normalized != "paused",
            intervalMs = intervalMs?.takeIf { it > 0L },
            cron = cron?.takeIf { it.isNotBlank() },
            at = at?.takeIf { it.isNotBlank() },
            timeZone = timeZone,
            stream = stream,
            hasCheckCommand = hasCommand,
            triggerCount = fires,
            nextAt = nextAt,
            expiresAt = expiresAt,
            lastError = lastError,
            endReason = endReason,
        )
    }
}
