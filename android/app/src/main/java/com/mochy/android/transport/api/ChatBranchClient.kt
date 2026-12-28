package com.mochy.android.transport.api

import com.mochy.android.domain.chat.AGUIEventCodec
import com.mochy.android.domain.chat.AdmittedRunResult
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.HttpRequestSpec
import com.mochy.android.transport.http.SSEClient
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.mapNotNull
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.serialization.encodeToString
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject

/**
 * Branch transcript, turn admission, AG-UI 1.0 SSE streaming, inbox queue management,
 * interactive questions with 10s presence heartbeats, and gate approvals client.
 */
class ChatBranchClient(
    private val httpClient: HTTPClient,
    private val sseClient: SSEClient,
) {
    suspend fun loadMessages(branchId: String, before: Long? = null, limit: Int? = null): BranchMessagesWindow {
        val raw = httpClient.getText(
            path = "/api/branches/${encodePathSegment(branchId)}/messages",
            query = mapOf("before" to before?.toString(), "limit" to limit?.toString()),
        )
        val root = httpClient.parseJsonElementOrThrow(raw, "branch messages") as? JsonObject
            ?: throw ApiError.Serialization("Expected JSON object for branch messages")
        return parseBranchMessagesWindow(root, defaultBranchId = branchId)
    }

    suspend fun createTreeAndSend(
        request: SendTurnRequest,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val envWire = request.environment?.let { env ->
            InitialBranchEnvironmentWire(
                machineIds = env.machineIds.takeIf { it.isNotEmpty() },
                worldIds = env.worldIds.takeIf { it.isNotEmpty() },
                unmountedMachineIds = env.unmountedMachineIds.takeIf { it.isNotEmpty() },
                focus = env.focus?.let { f -> InitialBranchFocusWire(f.kind, f.machineId, f.worldId) },
            )
        }
        val body = httpClient.json.encodeToString(
            NewTreeBodyWire(
                key = request.idempotencyKey,
                message = buildOutboundMessageWire(request.content, request.parts),
                clientId = request.clientId,
                agent = request.agent?.toWire(),
                mount = if (envWire != null) null else request.mount,
                environment = envWire,
                envPolicy = request.envPolicy,
                lockEnv = request.lockEnv,
            ),
        )
        return decodeAdmitted(postJson(path = "/api/trees", jsonBody = body, authSnapshot = authSnapshot))
    }

    suspend fun sendMessage(
        branchId: String,
        request: SendTurnRequest,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val body = httpClient.json.encodeToString(
            SendBranchBodyWire(
                key = request.idempotencyKey,
                message = buildOutboundMessageWire(request.content, request.parts),
                clientId = request.clientId,
                agent = request.agent?.toWire(),
                mount = request.mount,
                queue = if (request.queue) true else null,
                deliver = request.deliver?.let(::mapDeliveryModeToWire),
                rejectBusy = if (request.rejectBusy) true else null,
            ),
        )
        return decodeAdmitted(postJson("/api/branches/${encodePathSegment(branchId)}/messages", body, authSnapshot))
    }

    suspend fun sendNow(
        branchId: String,
        request: SendTurnRequest,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val body = httpClient.json.encodeToString(
            SendBranchBodyWire(
                key = request.idempotencyKey,
                message = buildOutboundMessageWire(request.content, request.parts),
                clientId = request.clientId,
                agent = request.agent?.toWire(),
                mount = request.mount,
            ),
        )
        return decodeAdmitted(postJson("/api/branches/${encodePathSegment(branchId)}/send-now", body, authSnapshot))
    }

    suspend fun forkAndSend(
        treeId: String,
        request: SendTurnRequest,
        fromNodeId: String? = null,
        fromNo: Long? = null,
        fromRoot: Boolean = false,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val cleanFrom = fromNodeId?.trim()?.takeIf { it.isNotEmpty() }
        val cleanFromNo = fromNo?.takeIf { it != 0L }
        require(cleanFromNo == null || cleanFromNo > 0L) {
            "Fork target fromNo must be positive (got $cleanFromNo)"
        }
        val targetCount = listOf(cleanFrom != null, cleanFromNo != null, fromRoot).count { it }
        require(targetCount == 1) {
            "Fork target must specify exactly one of from, from_no (> 0), or from_root"
        }
        val body = httpClient.json.encodeToString(
            ForkBranchBodyWire(
                key = request.idempotencyKey,
                message = buildOutboundMessageWire(request.content, request.parts),
                clientId = request.clientId,
                agent = request.agent?.toWire(),
                mount = request.mount,
                from = cleanFrom,
                fromNo = cleanFromNo,
                fromRoot = if (fromRoot) true else null,
            ),
        )
        return decodeAdmitted(postJson("/api/trees/${encodePathSegment(treeId)}/fork", body, authSnapshot))
    }

    suspend fun regenerate(
        branchId: String,
        idempotencyKey: String,
        treeId: String? = null,
        atNo: Long? = null,
        agent: AgentSelectionPayload? = null,
        mount: String? = null,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val body = httpClient.json.encodeToString(
            RegenerateBodyWire(idempotencyKey, treeId, atNo, agent?.toWire(), mount),
        )
        return decodeAdmitted(postJson("/api/branches/${encodePathSegment(branchId)}/regenerate", body, authSnapshot))
    }

    suspend fun continueRun(
        branchId: String,
        idempotencyKey: String,
        agent: AgentSelectionPayload? = null,
        mount: String? = null,
        switchChannel: Boolean = false,
        channel: String? = null,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val body = httpClient.json.encodeToString(
            ContinueBodyWire(
                key = idempotencyKey,
                agent = agent?.toWire(),
                mount = mount,
                switchChannel = if (switchChannel) true else null,
                channel = channel,
            ),
        )
        return decodeAdmitted(postJson("/api/branches/${encodePathSegment(branchId)}/continue", body, authSnapshot))
    }

    suspend fun compactBranch(
        branchId: String,
        idempotencyKey: String,
        agent: AgentSelectionPayload? = null,
        authSnapshot: AuthSnapshot? = null,
    ): AdmittedRunResult {
        val body = httpClient.json.encodeToString(CompactBodyWire(idempotencyKey, agent?.toWire()))
        return decodeAdmitted(postJson("/api/branches/${encodePathSegment(branchId)}/compact", body, authSnapshot))
    }

    suspend fun stopBranchRun(branchId: String, activeExecId: String? = null) {
        httpClient.postJsonText(
            path = "/api/branches/${encodePathSegment(branchId)}/cancel",
            query = mapOf("active_id" to activeExecId),
            jsonBody = "{}",
        )
    }

    suspend fun stopRunByKey(idempotencyKey: String) {
        httpClient.postJsonText("/api/runs/stop", httpClient.json.encodeToString(StopKeyWire(idempotencyKey)))
    }

    suspend fun switchChannel(branchId: String, toChannel: String, fromChannel: String? = null) {
        httpClient.postJsonText(
            "/api/branches/${encodePathSegment(branchId)}/switch-channel",
            httpClient.json.encodeToString(SwitchChannelWire(to = toChannel, from = fromChannel)),
        )
    }

    /**
     * Streams AG-UI 1.0 protocol events from `GET /api/branches/{branchId}/events?profile=3&remnant=1`
     * and decodes each SSE frame via [AGUIEventCodec.decodeJson].
     */
    fun streamBranchEvents(
        branchId: String,
        runId: String? = null,
        cursor: String? = null,
        fromRound: Boolean = false,
        lastEventId: String? = null,
    ): Flow<StreamedAguiFrame> = sseClient.stream(
        path = "/api/branches/${encodePathSegment(branchId)}/events",
        query = mapOf(
            "profile" to "3",
            "remnant" to "1",
            "run" to runId,
            "cursor" to cursor,
            "from" to if (fromRound) "round" else null,
        ),
        lastEventId = lastEventId,
    ).mapNotNull { frame ->
        val decoded = AGUIEventCodec.decodeJson(frame.data) ?: return@mapNotNull null
        StreamedAguiFrame(eventId = frame.id, event = decoded)
    }

    suspend fun listQueuedTurns(branchId: String, key: String? = null): List<QueuedTurn> {
        val raw = try {
            httpClient.getText(
                path = "/api/branches/${encodePathSegment(branchId)}/inbox",
                query = mapOf("key" to key),
            )
        } catch (e: ApiError.Http) {
            if (e.isNotFound) return emptyList()
            throw e
        }
        return httpClient.decodeJson<InboxListWire>(raw, "branch inbox")
            .items
            .map { it.toDomain(defaultBranchId = branchId) }
    }

    suspend fun updateQueuedTurnDelivery(itemId: String, mode: QueuedDeliveryMode): QueuedTurn {
        val body = httpClient.json.encodeToString(DeliveryPatchWire(deliver = mapDeliveryModeToWire(mode)))
        val raw = httpClient.patchJsonText("/api/inbox/${encodePathSegment(itemId)}/delivery", body)
        return httpClient.decodeJson<InboxTurnWire>(raw, "queued turn delivery update").toDomain()
    }

    suspend fun withdrawQueuedTurn(itemId: String) {
        httpClient.deleteText(path = "/api/inbox/${encodePathSegment(itemId)}")
    }

    suspend fun listPendingInteractions(branchId: String): PendingInteractionBundle {
        val raw = try {
            httpClient.getText(path = "/api/branches/${encodePathSegment(branchId)}/questions")
        } catch (e: ApiError.Http) {
            if (e.isNotFound) return PendingInteractionBundle()
            throw e
        }
        val root = httpClient.parseJsonElementOrThrow(raw, "branch pending questions") as? JsonObject
            ?: throw ApiError.Serialization("Expected JSON object for pending questions")
        return parsePendingInteractions(root, defaultBranchId = branchId)
    }

    suspend fun answerQuestion(
        questionId: String,
        selectedLabels: List<String> = emptyList(),
        customAnswer: String? = null,
    ): String {
        val body = httpClient.json.encodeToString(
            QuestionAnswerBodyWire(
                selections = listOf(
                    QuestionSelectionWire(
                        labels = selectedLabels.takeIf { it.isNotEmpty() },
                        other = customAnswer?.trim()?.takeIf { it.isNotEmpty() },
                    ),
                ),
            ),
        )
        val raw = httpClient.postJsonText("/api/questions/${encodePathSegment(questionId)}/answer", body)
        return httpClient.decodeJson<QuestionOutcomeWire>(raw, "question answer").outcome
    }

    suspend fun respondToGateApproval(gateId: String, approve: Boolean, scope: String? = null): String {
        val body = httpClient.json.encodeToString(
            QuestionAnswerBodyWire(verdict = GateVerdictWire(approve, if (approve) scope else null)),
        )
        val raw = httpClient.postJsonText("/api/questions/${encodePathSegment(gateId)}/answer", body)
        return httpClient.decodeJson<QuestionOutcomeWire>(raw, "gate approval").outcome
    }

    suspend fun reportQuestionPresence(
        questionId: String,
        clientId: String,
        watching: Boolean,
        engaged: Boolean = false,
        seq: Long = 0L,
    ) {
        val body = httpClient.json.encodeToString(QuestionPresenceWire(clientId, watching, engaged, seq))
        httpClient.postJsonText("/api/questions/${encodePathSegment(questionId)}/presence", body)
    }

    /**
     * Maintains a periodic presence lease heartbeat (`10s` default) while viewing or answering
     * a pending question or approval gate, rethrowing cancellation immediately when stopped.
     */
    fun startPresenceHeartbeat(
        questionId: String,
        clientId: String,
        engagedProvider: () -> Boolean,
        scope: CoroutineScope,
        intervalMs: Long = PRESENCE_HEARTBEAT_INTERVAL_MS,
        onError: ((Throwable) -> Unit)? = null,
    ): Job = scope.launch {
        var seq = 1L
        while (isActive) {
            try {
                reportQuestionPresence(questionId, clientId, watching = true, engaged = engagedProvider(), seq = seq++)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                onError?.invoke(e)
            }
            delay(intervalMs)
        }
    }

    suspend fun findActiveRunId(branchId: String): String? {
        val raw = httpClient.getText(path = "/api/runs/active")
        val elem = httpClient.parseJsonElementOrThrow(raw, "active runs")
        val items = when (elem) {
            is JsonArray -> elem
            is JsonObject -> elem.arr("runs") ?: elem.arr("items") ?: JsonArray(emptyList())
            else -> JsonArray(emptyList())
        }
        for (entry in items) {
            val obj = entry as? JsonObject ?: continue
            val itemBranch = obj.str("branch") ?: obj.str("branch_id")
            if (itemBranch == branchId) {
                return obj.str("run") ?: obj.str("run_id") ?: obj.str("id") ?: ""
            }
        }
        return null
    }

    suspend fun getBranchAgentSelection(branchId: String): BranchAgentSelection {
        val raw = httpClient.getText(path = "/api/branches/${encodePathSegment(branchId)}/agent-selection")
        val wire = httpClient.decodeJson<BranchSelectionEnvelopeWire>(raw, "branch agent selection")
        return wire.toDomain()
    }

    suspend fun putBranchAgentSelection(
        branchId: String,
        selection: AgentSelectionPayload,
        expectedVersion: Long,
    ): BranchAgentSelection {
        val body = httpClient.json.encodeToString(PutBranchSelectionWire(selection.toWire(), expectedVersion))
        val raw = httpClient.putJsonText("/api/branches/${encodePathSegment(branchId)}/agent-selection", body)
        val wire = httpClient.decodeJson<BranchSelectionEnvelopeWire>(raw, "updated branch agent selection")
        return wire.toDomain()
    }

    private fun BranchSelectionEnvelopeWire.toDomain(): BranchAgentSelection {
        val sel = selection
        return BranchAgentSelection(
            mode = if (sel?.chat == true) WorkMode.CHAT else WorkMode.AGENT,
            agentId = sel?.presetId,
            inactiveAgentId = inactiveAgent?.presetId,
            modelId = sel?.model.orEmpty(),
            thinkingTier = sel?.thinking ?: "auto",
            tools = sel?.tools,
            skills = sel?.skills,
            version = version,
        )
    }

    private suspend fun postJson(path: String, jsonBody: String, authSnapshot: AuthSnapshot?): String =
        if (authSnapshot != null) {
            httpClient.executeRawWithSnapshot(
                snapshot = authSnapshot,
                spec = HttpRequestSpec(method = "POST", path = path, jsonBody = jsonBody, requiresAuth = true),
            ).bodyText
        } else {
            httpClient.postJsonText(path, jsonBody)
        }

    private fun decodeAdmitted(raw: String): AdmittedRunResult {
        val w = httpClient.decodeJson<AdmittedRunWire>(raw, "admitted run")
        return AdmittedRunResult(w.run, w.exec, w.tree, w.branch, w.item, w.queued, w.replayed, w.seq)
    }

    companion object {
        const val PRESENCE_HEARTBEAT_INTERVAL_MS: Long = 10_000L
    }
}
