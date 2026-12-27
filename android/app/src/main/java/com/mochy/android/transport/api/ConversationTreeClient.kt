package com.mochy.android.transport.api

import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Full conversation DAG tree snapshot returned by `ConversationTreeClient`.
 */
data class ConversationTreeSnapshot(
    val treeId: String,
    val rootBranchId: String,
    val activeBranchId: String,
    val nodes: List<ConversationTreeNode>,
    val branches: List<BranchSummary>,
    val leafBranchIds: List<String>,
)

/**
 * Fetches full conversation DAG topology (`GET /api/trees/{id}/map`, `GET /api/trees/{id}/messages`)
 * and resolves active descendant leaves (`GET /api/branches/{id}/leaf`) for branch switching.
 */
class ConversationTreeClient(
    private val httpClient: HTTPClient,
) {
    /**
     * Loads the conversation tree DAG topology together with all visible message nodes across
     * live branches so `ConversationMapLayoutEngine` can lay out both overview and detail views.
     */
    suspend fun fetchConversationTree(
        treeOrBranchId: String,
        preferredActiveBranchId: String? = null,
    ): ConversationTreeSnapshot {
        val encoded = encodePathSegment(treeOrBranchId)
        val rawMessages = httpClient.getText(path = "/api/trees/$encoded/messages")
        val messagesWire = httpClient.decodeJson<TreeMessagesEnvelopeWire>(rawMessages, "tree messages")
        val resolvedTreeId = messagesWire.treeId.ifBlank { treeOrBranchId }

        val rawMap = httpClient.getText(path = "/api/trees/${encodePathSegment(resolvedTreeId)}/map")
        val mapWire = httpClient.decodeJson<TreeMapEnvelopeWire>(rawMap, "tree map")

        val messagesByBranchId = messagesWire.branches.associateBy({ it.branchId }, { it.messages })
        val branchSummaries = mapWire.branches
            .filter { !it.deleted }
            .map { branch ->
                val branchMessages = messagesByBranchId[branch.id].orEmpty()
                val resolvedHeadNodeId = branch.leaf?.trim()?.takeIf { it.isNotEmpty() }
                    ?: branchMessages.maxByOrNull { it.no }?.node?.id?.trim()?.takeIf { it.isNotEmpty() }
                val hasMessages = branch.head > 0L || branchMessages.isNotEmpty() || !resolvedHeadNodeId.isNullOrBlank()
                BranchSummary(
                    id = branch.id,
                    treeId = mapWire.tree.ifBlank { resolvedTreeId },
                    isPrimary = branch.id == mapWire.root,
                    updatedAtMs = parseIso8601ToEpochMs(branch.createdAt) ?: 0L,
                    headNodeId = resolvedHeadNodeId,
                    hasMessages = hasMessages,
                )
            }

        val nodes = buildTreeNodes(messagesWire)
        val activeBranch = preferredActiveBranchId?.takeIf { it.isNotBlank() }
            ?: mapWire.leaves.firstOrNull()
            ?: mapWire.root
            ?: branchSummaries.firstOrNull()?.id.orEmpty()

        return ConversationTreeSnapshot(
            treeId = mapWire.tree.ifBlank { resolvedTreeId },
            rootBranchId = mapWire.root,
            activeBranchId = activeBranch,
            nodes = nodes,
            branches = branchSummaries,
            leafBranchIds = mapWire.leaves,
        )
    }

    /**
     * Resolves the best descendant leaf branch to switch to from [branchId], preferring
     * actively running descendants over the newest completed leaf (`GET /api/branches/{id}/leaf`).
     */
    suspend fun resolveTargetBranch(branchId: String): String {
        val raw = httpClient.getText(
            path = "/api/branches/${encodePathSegment(branchId)}/leaf",
        )
        val wire = httpClient.decodeJson<BranchLeafWire>(raw, "branch leaf")
        return wire.branchId.ifBlank { branchId }
    }

    private fun buildTreeNodes(envelope: TreeMessagesEnvelopeWire): List<ConversationTreeNode> {
        val seenIds = LinkedHashSet<String>()
        val nodes = mutableListOf<ConversationTreeNode>()
        for (branch in envelope.branches) {
            val noToNodeId = mutableMapOf<Long, String>()
            for (row in branch.messages) {
                val nodeId = row.node.id.ifBlank { "${branch.branchId}:${row.no}" }
                noToNodeId[row.no] = nodeId
            }
            for (row in branch.messages) {
                val nodeId = row.node.id.ifBlank { "${branch.branchId}:${row.no}" }
                if (!seenIds.add(nodeId)) continue
                val parentId = if (row.parentNo > 0L) noToNodeId[row.parentNo] else null
                val parts = row.node.parts
                val summary = extractSummaryText(parts)
                val hasToolCalls = parts.any { it.type == "tool_call" || it.type == "tool_use" }
                val hasText = summary.isNotBlank()
                val hasImages = parts.any { it.type == "image" || it.type == "image_attachment" }
                val hasToolFailure = parts.any { it.type == "tool_result" && it.isError }
                nodes += ConversationTreeNode(
                    id = nodeId,
                    parentId = parentId,
                    role = parseWireRole(row.node.role),
                    summary = summary,
                    timestampMs = parseIso8601ToEpochMs(row.createdAt) ?: 0L,
                    branchId = row.branchId.ifBlank { branch.branchId },
                    isPureToolCall = hasToolCalls && !hasText,
                    hasToolFailure = hasToolFailure,
                    hasImages = hasImages,
                )
            }
        }
        return nodes
    }

    private fun extractSummaryText(parts: List<TreePartWire>): String =
        parts.firstOrNull { it.type == "text" && !it.text.isNullOrBlank() }
            ?.text
            ?.trim()
            ?.take(200)
            .orEmpty()

    private fun parseWireRole(raw: String): MessageRole = when (raw.lowercase()) {
        "user" -> MessageRole.USER
        "system", "developer" -> MessageRole.SYSTEM
        "tool" -> MessageRole.TOOL
        else -> MessageRole.ASSISTANT
    }
}

@Serializable
private data class TreeMapEnvelopeWire(
    val tree: String = "",
    val root: String = "",
    val branches: List<TreeBranchWire> = emptyList(),
    val leaves: List<String> = emptyList(),
)

@Serializable
private data class TreeBranchWire(
    val id: String = "",
    val parent: String? = null,
    val head: Long = 0L,
    val leaf: String? = null,
    val deleted: Boolean = false,
    @SerialName("created_at")
    val createdAt: String? = null,
)

@Serializable
private data class TreeMessagesEnvelopeWire(
    @SerialName("tree_id")
    val treeId: String = "",
    val branches: List<TreeBranchMessagesWire> = emptyList(),
)

@Serializable
private data class TreeBranchMessagesWire(
    @SerialName("branch_id")
    val branchId: String = "",
    val messages: List<TreeRowWire> = emptyList(),
)

@Serializable
private data class TreeRowWire(
    val no: Long = 0L,
    @SerialName("parent_no")
    val parentNo: Long = 0L,
    @SerialName("branch_id")
    val branchId: String = "",
    @SerialName("created_at")
    val createdAt: String? = null,
    val node: TreeNodeWire = TreeNodeWire(),
)

@Serializable
private data class TreeNodeWire(
    val id: String = "",
    val role: String = "assistant",
    val parts: List<TreePartWire> = emptyList(),
)

@Serializable
private data class TreePartWire(
    val type: String = "",
    val text: String? = null,
    @SerialName("is_error")
    val isError: Boolean = false,
)

@Serializable
private data class BranchLeafWire(
    @SerialName("branch_id")
    val branchId: String = "",
)
