package com.mochy.android.stores.state

import com.mochy.android.domain.chat.AGUIStreamState
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.GateApproval
import com.mochy.android.domain.chat.GateApprovalStatus
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.PendingQuestion
import com.mochy.android.domain.chat.QuestionLifecycleStatus
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.TodoChapterState
import com.mochy.android.domain.chat.TodoChapterVisualStatus
import com.mochy.android.domain.chat.TodoItem
import com.mochy.android.domain.chat.TodoStatus
import com.mochy.android.domain.session.BranchAgentSelection
import java.util.UUID

/**
 * Immutable UI state exposed by `ChatSessionStore` covering branch history, live AG-UI folding,
 * queued inbox turns, pending interactive questions/gates, and plan chapters.
 */
data class ChatSessionUiState(
    val treeId: String? = null,
    val branchId: String? = null,
    val branchTitle: String = "",
    val messages: List<ChatMessage> = emptyList(),
    val aguiState: AGUIStreamState = AGUIStreamState(),
    val runPhase: RunPhase = RunPhase.IDLE,
    val isStreaming: Boolean = false,
    val isLoadingHistory: Boolean = false,
    val hasMoreHistory: Boolean = false,
    val queuedTurns: List<QueuedTurn> = emptyList(),
    val pendingQuestions: List<PendingQuestion> = emptyList(),
    val pendingGates: List<GateApproval> = emptyList(),
    val todoChapter: TodoChapterState? = null,
    val activeSelection: BranchAgentSelection? = null,
    val noticeBanner: String? = null,
    val errorMessage: String? = null,
)

/**
 * Pure state-transition helpers shared by `ChatSessionStore` so stream projection, history
 * pagination, interaction resolution, and share selection stay side-effect free.
 */
internal object ChatSessionReducers {

    fun appendOptimisticUserMessage(
        current: ChatSessionUiState,
        branchId: String,
        content: String,
        parts: List<MessagePart>,
        nowMs: Long,
        messageId: String = "local-${UUID.randomUUID()}",
    ): ChatSessionUiState {
        val messageParts = parts.ifEmpty {
            if (content.isNotEmpty()) listOf(MessagePart.Text(text = content)) else emptyList()
        }
        if (messageParts.isEmpty()) return current
        val optimistic = ChatMessage(
            id = messageId,
            branchId = branchId,
            role = MessageRole.USER,
            parts = messageParts,
            createdAtMs = nowMs,
        )
        val updatedMessages = current.messages + optimistic
        return current.copy(messages = updatedMessages, aguiState = current.aguiState.copy(messages = updatedMessages))
    }

    fun removeMessageById(current: ChatSessionUiState, messageId: String): ChatSessionUiState {
        val filtered = current.messages.filterNot { it.id == messageId }
        val filteredAgui = current.aguiState.messages.filterNot { it.id == messageId }
        return current.copy(
            messages = filtered,
            aguiState = current.aguiState.copy(messages = filteredAgui),
        )
    }

    fun prependOlderMessages(
        current: ChatSessionUiState,
        older: List<ChatMessage>,
        hasMore: Boolean,
    ): ChatSessionUiState {
        val existingIds = current.messages.mapTo(HashSet()) { it.id }
        val merged = older.filter { it.id !in existingIds } + current.messages
        return current.copy(
            messages = merged,
            aguiState = current.aguiState.copy(messages = merged),
            hasMoreHistory = hasMore,
            isLoadingHistory = false,
            errorMessage = null,
        )
    }

    fun applyFoldedAguiState(
        previous: ChatSessionUiState,
        nextAgui: AGUIStreamState,
        nowMs: Long,
        reconcileInbox: (List<QueuedTurn>) -> List<QueuedTurn> = { it },
    ): ChatSessionUiState {
        val reconciledInbox = reconcileInbox(nextAgui.inbox)
        val adjustedAgui = if (reconciledInbox === nextAgui.inbox) nextAgui else nextAgui.copy(inbox = reconciledInbox)
        val chapter = projectTodoChapter(
            todos = adjustedAgui.todos,
            phase = adjustedAgui.phase,
            pendingQuestions = adjustedAgui.pendingQuestions,
            pendingGates = adjustedAgui.pendingGates,
            previous = previous.todoChapter,
            nowMs = nowMs,
        )
        return previous.copy(
            messages = adjustedAgui.messages,
            aguiState = adjustedAgui,
            runPhase = adjustedAgui.phase,
            isStreaming = adjustedAgui.phase.isActive,
            queuedTurns = reconciledInbox,
            pendingQuestions = adjustedAgui.pendingQuestions,
            pendingGates = adjustedAgui.pendingGates,
            todoChapter = chapter,
            errorMessage = adjustedAgui.errorMessage,
        )
    }

    fun markQuestionAnswered(current: ChatSessionUiState, questionId: String): ChatSessionUiState {
        val updated = current.pendingQuestions.map {
            if (it.questionId == questionId) it.copy(status = QuestionLifecycleStatus.ANSWERED) else it
        }
        return current.copy(pendingQuestions = updated, aguiState = current.aguiState.copy(pendingQuestions = updated))
    }

    fun markGateResponded(current: ChatSessionUiState, gateId: String, approve: Boolean): ChatSessionUiState {
        val status = if (approve) GateApprovalStatus.APPROVED else GateApprovalStatus.REJECTED
        val updated = current.pendingGates.map { if (it.gateId == gateId) it.copy(status = status) else it }
        return current.copy(pendingGates = updated, aguiState = current.aguiState.copy(pendingGates = updated))
    }

    fun projectTodoChapter(
        todos: List<TodoItem>,
        phase: RunPhase,
        pendingQuestions: List<PendingQuestion>,
        pendingGates: List<GateApproval>,
        previous: TodoChapterState?,
        nowMs: Long,
    ): TodoChapterState? {
        if (todos.isEmpty()) return null
        val hasBlockedPrompt = pendingQuestions.any { it.isPending } || pendingGates.any { it.isPending }
        val activeItem = todos.firstOrNull { it.status == TodoStatus.IN_PROGRESS }
            ?: todos.firstOrNull { it.status == TodoStatus.PENDING }
            ?: todos.last()
        val visualStatus = when {
            hasBlockedPrompt -> TodoChapterVisualStatus.BLOCKED
            phase == RunPhase.FAILED -> TodoChapterVisualStatus.FAILED
            phase == RunPhase.CANCELLED || phase == RunPhase.INTERRUPTED -> TodoChapterVisualStatus.ABORTED
            todos.all { it.status == TodoStatus.CANCELLED } -> TodoChapterVisualStatus.CANCELLED
            todos.all { it.status == TodoStatus.COMPLETED } -> TodoChapterVisualStatus.COMPLETED
            else -> TodoChapterVisualStatus.IN_PROGRESS
        }
        val startedAt = previous?.startedAtMs ?: nowMs
        val endedAt = if (visualStatus == TodoChapterVisualStatus.IN_PROGRESS ||
            visualStatus == TodoChapterVisualStatus.BLOCKED
        ) {
            null
        } else {
            previous?.endedAtMs ?: nowMs
        }
        return TodoChapterState(
            id = activeItem.id,
            title = activeItem.content,
            status = visualStatus,
            items = todos,
            startedAtMs = startedAt,
            endedAtMs = endedAt,
            stepCount = todos.size,
        )
    }
}

/**
 * Serializes per-branch `PUT /api/branches/{id}/agent-selection` writes so rapid capability toggles
 * coalesce onto the latest server version and uncommitted local overrides survive refreshes.
 */
internal class BranchSelectionSyncCoordinator {
    private data class BranchSlot(
        var dirtySelection: BranchAgentSelection? = null,
        var lastConfirmedSelection: BranchAgentSelection? = null,
        var localRevision: Long = 0L,
        var serverVersion: Long = 0L,
        var workerRunning: Boolean = false,
        var activeWorkerId: Long = 0L,
    )

    data class EnqueueResult(val optimistic: BranchAgentSelection, val workerId: Long?)
    data class PendingPut(val selection: BranchAgentSelection, val revision: Long, val expectedVersion: Long)

    private val lock = Any()
    private val slots = HashMap<String, BranchSlot>()
    private var nextWorkerId = 0L

    fun enqueueLocalUpdate(branchId: String, selection: BranchAgentSelection, fallbackVersion: Long): EnqueueResult =
        synchronized(lock) {
            val slot = slots.getOrPut(branchId) { BranchSlot(serverVersion = fallbackVersion) }
            slot.serverVersion = maxOf(slot.serverVersion, fallbackVersion, selection.version)
            val next = selection.copy(version = slot.serverVersion, hasUnsavedOverrides = true)
            slot.dirtySelection = next
            slot.localRevision++
            val spawnedWorkerId = if (!slot.workerRunning) {
                slot.workerRunning = true
                (++nextWorkerId).also { slot.activeWorkerId = it }
            } else {
                null
            }
            EnqueueResult(optimistic = next, workerId = spawnedWorkerId)
        }

    fun nextPendingPut(branchId: String, workerId: Long): PendingPut? = synchronized(lock) {
        val slot = slots[branchId] ?: return@synchronized null
        if (!slot.workerRunning || slot.activeWorkerId != workerId) return@synchronized null
        val dirty = slot.dirtySelection ?: return@synchronized null
        PendingPut(selection = dirty, revision = slot.localRevision, expectedVersion = slot.serverVersion)
    }

    fun onPutSucceeded(branchId: String, workerId: Long, sentRevision: Long, saved: BranchAgentSelection): Boolean =
        synchronized(lock) {
            val slot = slots[branchId] ?: return@synchronized false
            if (saved.version >= slot.serverVersion) {
                slot.serverVersion = saved.version
                slot.lastConfirmedSelection = saved.copy(hasUnsavedOverrides = false)
            }
            if (slot.localRevision == sentRevision) {
                slot.dirtySelection = null
                false
            } else {
                slot.dirtySelection = (slot.dirtySelection ?: saved).copy(version = slot.serverVersion, hasUnsavedOverrides = true)
                slot.workerRunning && slot.activeWorkerId == workerId
            }
        }

    fun onPutFailed(branchId: String, workerId: Long, sentRevision: Long): Boolean = synchronized(lock) {
        val slot = slots[branchId] ?: return@synchronized false
        slot.workerRunning && slot.activeWorkerId == workerId &&
            slot.localRevision > sentRevision && slot.dirtySelection != null
    }

    fun onWorkerExited(branchId: String, workerId: Long): Boolean = synchronized(lock) {
        val slot = slots[branchId] ?: return@synchronized false
        if (slot.activeWorkerId != workerId) return@synchronized false
        slot.workerRunning = false
        slot.activeWorkerId = 0L
        true
    }

    fun claimWorkerIfNewerDirty(branchId: String, handledRevision: Long): Long? = synchronized(lock) {
        val slot = slots[branchId] ?: return@synchronized null
        if (slot.workerRunning || slot.dirtySelection == null || slot.localRevision <= handledRevision) {
            return@synchronized null
        }
        slot.workerRunning = true
        (++nextWorkerId).also { slot.activeWorkerId = it }
    }

    fun reconcileServerSelection(branchId: String, serverSelection: BranchAgentSelection?, current: BranchAgentSelection?): BranchAgentSelection? =
        synchronized(lock) {
            val slot = slots[branchId]
            val serverVer = serverSelection?.version ?: 0L
            if (slot != null) {
                if (serverSelection != null && serverVer >= slot.serverVersion) {
                    slot.serverVersion = serverVer
                    slot.lastConfirmedSelection = serverSelection.copy(hasUnsavedOverrides = false)
                }
                slot.dirtySelection?.let { dirty ->
                    val merged = dirty.copy(version = slot.serverVersion, hasUnsavedOverrides = true)
                    slot.dirtySelection = merged
                    return@synchronized merged
                }
                if (serverSelection != null && serverVer < slot.serverVersion) {
                    return@synchronized slot.lastConfirmedSelection ?: current
                }
                return@synchronized serverSelection?.copy(hasUnsavedOverrides = false)
                    ?: slot.lastConfirmedSelection
                    ?: current
            }
            if (serverSelection != null) {
                val confirmed = serverSelection.copy(hasUnsavedOverrides = false)
                slots[branchId] = BranchSlot(lastConfirmedSelection = confirmed, serverVersion = serverSelection.version)
                return@synchronized confirmed
            }
            current
        }

    fun currentDirtyOrFallback(branchId: String, fallback: BranchAgentSelection): BranchAgentSelection =
        synchronized(lock) { slots[branchId]?.dirtySelection ?: fallback }

    fun clearBranch(branchId: String) { synchronized(lock) { slots.remove(branchId) } }
    fun clearAll() { synchronized(lock) { slots.clear() } }
}
