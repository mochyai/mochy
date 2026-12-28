package com.mochy.android.transport.api

import com.mochy.android.domain.chat.AGUIEvent
import com.mochy.android.domain.chat.AdmittedRunResult
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.GateApproval
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.PendingQuestion
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.workspace.InitialBranchEnvironment
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

data class BranchMessagesWindow(
    val branchId: String,
    val treeId: String,
    val messages: List<ChatMessage>,
    val hasMore: Boolean = false,
    val contextStartNo: Long? = null,
    val contextSummary: String? = null,
    val instructionsHash: String? = null,
    val epochHasMemory: Boolean = false,
)

data class SendTurnRequest(
    val idempotencyKey: String,
    val content: String = "",
    val parts: List<MessagePart> = emptyList(),
    val clientId: String? = null,
    val agent: AgentSelectionPayload? = null,
    val mount: String? = null,
    val environment: InitialBranchEnvironment? = null,
    val queue: Boolean = false,
    val deliver: QueuedDeliveryMode? = null,
    val rejectBusy: Boolean = false,
    val envPolicy: String? = null,
    val lockEnv: Boolean? = null,
)

data class StreamedAguiFrame(
    val eventId: String?,
    val event: AGUIEvent,
)

data class PendingInteractionBundle(
    val questions: List<PendingQuestion> = emptyList(),
    val gateApprovals: List<GateApproval> = emptyList(),
)

@Serializable
internal data class AgentSelectionWire(
    @SerialName("preset_id") val presetId: String? = null,
    val model: String? = null,
    @SerialName("image_model") val imageModel: String? = null,
    @SerialName("image_params") val imageParams: ImageGenParams? = null,
    val thinking: String? = null,
    val tools: List<String>? = null,
    val skills: List<String>? = null,
    @SerialName("system_prompt") val systemPrompt: String? = null,
    val chat: Boolean? = null,
)

@Serializable
internal data class OutboundMessageWire(
    val content: String? = null,
    val parts: List<JsonObject>? = null,
)

@Serializable
internal data class SendBranchBodyWire(
    val key: String,
    val message: OutboundMessageWire,
    @SerialName("client_id") val clientId: String? = null,
    val agent: AgentSelectionWire? = null,
    val mount: String? = null,
    val queue: Boolean? = null,
    val deliver: String? = null,
    @SerialName("reject_busy") val rejectBusy: Boolean? = null,
)

@Serializable
internal data class InitialBranchFocusWire(
    val kind: String,
    @SerialName("machine_id") val machineId: String? = null,
    @SerialName("world_id") val worldId: String? = null,
)

@Serializable
internal data class InitialBranchEnvironmentWire(
    @SerialName("machine_ids") val machineIds: List<String>? = null,
    @SerialName("world_ids") val worldIds: List<String>? = null,
    @SerialName("unmounted_machine_ids") val unmountedMachineIds: List<String>? = null,
    val focus: InitialBranchFocusWire? = null,
)

@Serializable
internal data class NewTreeBodyWire(
    val key: String,
    val message: OutboundMessageWire,
    @SerialName("client_id") val clientId: String? = null,
    val agent: AgentSelectionWire? = null,
    val mount: String? = null,
    val environment: InitialBranchEnvironmentWire? = null,
    @SerialName("env_policy") val envPolicy: String? = null,
    @SerialName("lock_env") val lockEnv: Boolean? = null,
)

@Serializable
internal data class ForkBranchBodyWire(
    val key: String,
    val message: OutboundMessageWire,
    @SerialName("client_id") val clientId: String? = null,
    val agent: AgentSelectionWire? = null,
    val mount: String? = null,
    val from: String? = null,
    @SerialName("from_no") val fromNo: Long? = null,
    @SerialName("from_root") val fromRoot: Boolean? = null,
)

@Serializable
internal data class RegenerateBodyWire(
    val key: String,
    val tree: String? = null,
    @SerialName("at_no") val atNo: Long? = null,
    val agent: AgentSelectionWire? = null,
    val mount: String? = null,
)

@Serializable
internal data class ContinueBodyWire(
    val key: String,
    val agent: AgentSelectionWire? = null,
    val mount: String? = null,
    @SerialName("switch_channel") val switchChannel: Boolean? = null,
    val channel: String? = null,
)

@Serializable
internal data class CompactBodyWire(val key: String, val agent: AgentSelectionWire? = null)

@Serializable
internal data class AdmittedRunWire(
    val run: String? = null,
    val exec: String? = null,
    val tree: String = "",
    val branch: String = "",
    val item: String? = null,
    val queued: Boolean = false,
    val replayed: Boolean = false,
    val seq: Long? = null,
)

@Serializable
internal data class InboxListWire(val items: List<InboxTurnWire> = emptyList())

@Serializable
internal data class InboxTurnWire(
    val item: String = "",
    val id: String = "",
    val branch: String = "",
    @SerialName("branch_id") val branchId: String = "",
    val seq: Long = 0L,
    val deliver: String = "run_end",
    val status: String = "queued",
    val key: String = "",
    val model: String? = null,
    @SerialName("agent_id") val agentId: String? = null,
    @SerialName("queued_at") val queuedAt: String? = null,
    val message: JsonObject? = null,
)

@Serializable
internal data class StopKeyWire(val key: String)

@Serializable
internal data class SwitchChannelWire(val to: String, val from: String? = null)

@Serializable
internal data class DeliveryPatchWire(val deliver: String)

@Serializable
internal data class QuestionSelectionWire(val labels: List<String>? = null, val other: String? = null)

@Serializable
internal data class GateVerdictWire(val approve: Boolean, val scope: String? = null)

@Serializable
internal data class QuestionAnswerBodyWire(
    val selections: List<QuestionSelectionWire>? = null,
    val verdict: GateVerdictWire? = null,
)

@Serializable
internal data class QuestionOutcomeWire(val outcome: String = "")

@Serializable
internal data class QuestionPresenceWire(
    val client: String,
    val watching: Boolean,
    val engaged: Boolean = false,
    val seq: Long = 0L,
)

@Serializable
internal data class BranchSelectionEnvelopeWire(
    val selection: AgentSelectionWire? = null,
    @SerialName("inactive_agent") val inactiveAgent: AgentSelectionWire? = null,
    val version: Long = 0L,
)

@Serializable
internal data class PutBranchSelectionWire(
    val selection: AgentSelectionWire,
    @SerialName("expected_version") val expectedVersion: Long,
)
