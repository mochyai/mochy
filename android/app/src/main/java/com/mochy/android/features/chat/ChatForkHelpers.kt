package com.mochy.android.features.chat

import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.ConversationTreeNode
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.OutboundImageSource
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.isAttachmentRefUri
import com.mochy.android.domain.chat.isPlainStorageKey
import com.mochy.android.domain.chat.isValidServerNodeId
import com.mochy.android.domain.chat.parseInlineImageDataUri
import com.mochy.android.domain.chat.resolveOutboundImageSource
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.domain.session.resolveEffectiveAgentSelection
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.PendingForkDraft
import com.mochy.android.stores.PendingSaveAgentDraft
import com.mochy.android.stores.state.ChatSessionUiState

/**
 * Guards destructive queued-turn recall DELETE so an empty/undecoded inbox entry or one containing
 * unrestorable attachments is never silently wiped when recalling to the draft composer.
 */
internal fun canRecallQueuedTurn(turn: QueuedTurn): Boolean =
    !turn.hasUnrestorableAttachments && (turn.text.isNotBlank() || turn.attachments.isNotEmpty())

internal fun extractEditableMessageAttachments(message: ChatMessage): List<DraftAttachment> = buildList {
    message.parts.forEachIndexed { idx, part ->
        when (part) {
            is MessagePart.ImageAttachment -> {
                if (part.deleted) return@forEachIndexed
                val source = resolveOutboundImageSource(
                    quotedRef = part.quotedRef,
                    storageKey = part.storageKey,
                    inlineDataUri = part.inlineDataUri,
                    fallbackRef = part.ref,
                ) ?: return@forEachIndexed
                val ref = part.ref.trim()
                val storageKey = part.storageKey?.trim()?.takeIf(::isPlainStorageKey)
                    ?: (source as? OutboundImageSource.StorageKey)?.key
                val inlineDataUri = (source as? OutboundImageSource.InlineData)?.dataUri
                    ?: part.inlineDataUri?.trim()?.takeIf { parseInlineImageDataUri(it) != null }
                val quotedRef = (source as? OutboundImageSource.Quoted)?.ref
                val labelSource = storageKey ?: ref
                val displayName = labelSource.substringBefore('?').substringAfterLast('/')
                    .takeIf { it.isNotBlank() && !labelSource.startsWith("data:", ignoreCase = true) && !isAttachmentRefUri(labelSource) }
                    ?: "image-${idx + 1}"
                val remoteRef = when (source) {
                    is OutboundImageSource.Quoted -> storageKey ?: source.ref
                    is OutboundImageSource.StorageKey -> source.key
                    is OutboundImageSource.InlineData -> source.dataUri
                }
                add(
                    DraftAttachment(
                        id = part.id.ifBlank { "${message.id}-att-$idx" },
                        name = displayName,
                        mimeType = part.mimeType,
                        sizeBytes = part.sizeBytes ?: 0L,
                        remoteRef = remoteRef,
                        storageKey = storageKey,
                        inlineDataUri = inlineDataUri,
                        quotedRef = quotedRef,
                        sourceRef = part.sourceRef ?: part.id.takeIf { it.isNotBlank() },
                        width = part.width,
                        height = part.height,
                    ),
                )
            }
            is MessagePart.FileReference -> {
                val path = part.path.trim()
                if (!part.deleted && path.isNotEmpty()) {
                    add(
                        DraftAttachment(
                            id = part.id.ifBlank { "${message.id}-att-$idx" },
                            name = part.name.ifBlank { path.substringAfterLast('/').ifBlank { "file-${idx + 1}" } },
                            mimeType = part.mimeType,
                            sizeBytes = part.sizeBytes ?: 0L,
                            remoteRef = path,
                            storageKey = path,
                            sourceRef = part.id.takeIf { it.isNotBlank() },
                        ),
                    )
                }
            }
            else -> Unit
        }
    }
}

/**
 * Builds an edit-and-fork draft from the message's true server [ChatMessage.parentNo] coordinate
 * (never synthesizing `seqNo - 1`, which breaks on compacted or gapped message sequences).
 *
 * Sets `fromRoot = true` strictly when `message.parentNo == 0L` or [message] is at index `0` in
 * [branchMessages]. For optimistic follow-up messages whose `parentNo` is null at index `> 0`,
 * resolves the preceding ancestor's positive `seqNo` or valid server node ID instead of forking
 * from root.
 */
internal fun buildEditAndForkDraft(
    message: ChatMessage,
    activeBranchId: String?,
    branchMessages: List<ChatMessage> = emptyList(),
): PendingForkDraft {
    val targetBranchId = activeBranchId?.takeIf { it.isNotBlank() } ?: message.branchId
    val attachments = extractEditableMessageAttachments(message)
    val rawParentNo = message.parentNo
    if (rawParentNo != null) {
        return if (rawParentNo > 0L) {
            PendingForkDraft(
                targetBranchId = targetBranchId,
                parentNodeId = null,
                parentNo = rawParentNo,
                fromRoot = false,
                text = message.plainText,
                attachments = attachments,
                titleOverride = "编辑并分叉",
            )
        } else {
            PendingForkDraft(
                targetBranchId = targetBranchId,
                parentNodeId = null,
                parentNo = null,
                fromRoot = true,
                text = message.plainText,
                attachments = attachments,
                titleOverride = "编辑并分叉",
            )
        }
    }

    val messageIndex = branchMessages.indexOfFirst { it.id == message.id }
    if (messageIndex == 0) {
        return PendingForkDraft(
            targetBranchId = targetBranchId,
            parentNodeId = null,
            parentNo = null,
            fromRoot = true,
            text = message.plainText,
            attachments = attachments,
            titleOverride = "编辑并分叉",
        )
    }

    var resolvedParentNo: Long? = null
    var resolvedParentNodeId: String? = null
    if (messageIndex > 0) {
        for (idx in (messageIndex - 1) downTo 0) {
            val prev = branchMessages[idx]
            if (prev.seqNo > 0L) {
                resolvedParentNo = prev.seqNo
                break
            }
            val candidateId = prev.id.trim()
            if (isValidServerNodeId(candidateId)) {
                resolvedParentNodeId = candidateId
                break
            }
        }
    }
    return PendingForkDraft(
        targetBranchId = targetBranchId,
        parentNodeId = resolvedParentNodeId,
        parentNo = resolvedParentNo,
        fromRoot = false,
        text = message.plainText,
        attachments = attachments,
        titleOverride = "编辑并分叉",
    )
}

/**
 * Resolves panel branch-fork coordinates into strictly one mutually exclusive target
 * (`parentNo`, `parentNodeId`, or `fromRoot = true`). Prefers [BranchSummary.headNodeId] whenever
 * non-blank so newly streamed tail messages (`seqNo == 0`) are never skipped in favor of stale
 * historical `seqNo` values.
 */
internal fun buildBranchForkDraft(
    branchId: String,
    activeBranchId: String?,
    activeMessages: List<ChatMessage>,
    mapNodes: List<ConversationTreeNode>,
    branchSummary: BranchSummary?,
): PendingForkDraft {
    val summaryHead = branchSummary?.headNodeId?.trim()?.takeIf { it.isNotEmpty() }
    if (summaryHead != null) {
        return PendingForkDraft(targetBranchId = branchId, parentNodeId = summaryHead, titleOverride = "从分支分叉")
    }
    if (branchId == activeBranchId) {
        for (idx in activeMessages.lastIndex downTo 0) {
            val msg = activeMessages[idx]
            if (msg.seqNo > 0L) {
                return PendingForkDraft(targetBranchId = branchId, parentNo = msg.seqNo, titleOverride = "从分支分叉")
            }
            val candidateId = msg.id.trim()
            if (isValidServerNodeId(candidateId)) {
                return PendingForkDraft(targetBranchId = branchId, parentNodeId = candidateId, titleOverride = "从分支分叉")
            }
        }
        val lastNodeId = activeMessages.lastOrNull { it.id.isNotBlank() }?.id
        if (lastNodeId != null) {
            return PendingForkDraft(targetBranchId = branchId, parentNodeId = lastNodeId, titleOverride = "从分支分叉")
        }
        val knownEmpty = branchSummary?.hasMessages != true
        return PendingForkDraft(targetBranchId = branchId, fromRoot = knownEmpty, titleOverride = "从分支分叉")
    }
    val mapTailNode = mapNodes.lastOrNull { it.branchId == branchId && it.id.isNotBlank() }
    if (mapTailNode != null) {
        return PendingForkDraft(targetBranchId = branchId, parentNodeId = mapTailNode.id, titleOverride = "从分支分叉")
    }
    val confirmedEmpty = branchSummary?.hasMessages == false
    return PendingForkDraft(targetBranchId = branchId, fromRoot = confirmedEmpty, titleOverride = "从分支分叉")
}

/**
 * Captures the active session's live model, thinking level, tool/skill selection, environment lock,
 * and existing preset identity into a [PendingSaveAgentDraft] so layout transitions across `600dp`
 * shells never reset `saveAsNew` or overwrite modified session parameters with old preset defaults.
 */
internal fun buildInitialSaveAgentDraft(
    chatState: ChatSessionUiState,
    draftState: DraftUiState,
    catalogState: AgentCatalogUiState,
    workMode: WorkMode,
    lockEnv: Boolean,
): PendingSaveAgentDraft {
    val resolved = resolveEffectiveAgentSelection(
        selectedAgentId = draftState.selectedAgentId,
        selectedModelId = draftState.selectedModelId,
        selectedThinkingTier = draftState.thinkingLevel,
        activeSelection = chatState.activeSelection,
        agentPresets = catalogState.agentPresets,
        models = catalogState.models,
        fallbackToFirstEnabledModel = true,
        fallbackThinkingTier = "auto",
    )
    val existingPreset = resolved.preset
    val initialName = (existingPreset?.spec?.name ?: chatState.branchTitle.ifBlank { "自定义 Agent" }).take(40)
    val presetLocksEnv = existingPreset != null && existingPreset.spec.envPolicy != AgentEnvironmentPolicy.DEFAULT
    return PendingSaveAgentDraft(
        sessionId = chatState.treeId ?: chatState.branchId,
        originBranchId = chatState.branchId,
        saveAsNew = existingPreset == null,
        targetPresetId = existingPreset?.id,
        targetPresetVersion = existingPreset?.version,
        name = initialName,
        description = existingPreset?.spec?.description.orEmpty(),
        systemPrompt = existingPreset?.spec?.systemPrompt.orEmpty(),
        workMode = workMode,
        modelId = resolved.resolvedModelId,
        thinkingLevel = resolved.resolvedThinkingTier ?: "auto",
        tools = resolved.effectiveTools.toSet(),
        skills = resolved.effectiveSkills,
        lockEnv = lockEnv || presetLocksEnv,
        isSubmitting = false,
        errorMessage = null,
    )
}

/**
 * Resolves the effective [AgentSpec] displayed and submitted by `SaveAgentDialog`, preserving
 * session-level overrides (model, thinking tier, tools, skills, environment lock) even when an
 * existing preset is bound to the conversation.
 */
internal fun buildEffectiveSaveAgentSpec(
    draft: PendingSaveAgentDraft?,
    existingPreset: AgentPreset?,
    fallbackTitle: String,
    resolvedModelId: String,
    sessionThinkingLevel: String?,
    sessionTools: List<String>?,
    sessionSkills: List<String>?,
    lockEnv: Boolean,
): AgentSpec {
    val presetSpec = existingPreset?.spec
    val effectiveName = draft?.name?.takeIf { it.isNotBlank() }
        ?: presetSpec?.name
        ?: fallbackTitle.ifBlank { "自定义 Agent" }.take(40)
    val effectiveModelId = draft?.modelId?.takeIf { it.isNotBlank() } ?: resolvedModelId
    val effectiveThinking = draft?.thinkingLevel?.takeIf { it.isNotBlank() }
        ?: sessionThinkingLevel?.takeIf { it.isNotBlank() }
        ?: presetSpec?.thinkingTier
        ?: "auto"
    val effectiveTools = when {
        draft != null -> draft.tools.toList()
        sessionTools != null -> sessionTools
        else -> presetSpec?.tools.orEmpty()
    }
    val effectiveSkills = when {
        draft != null -> draft.skills
        sessionSkills != null -> sessionSkills
        else -> presetSpec?.skills.orEmpty()
    }
    val presetLocksEnv = presetSpec != null && presetSpec.envPolicy != AgentEnvironmentPolicy.DEFAULT
    val effectiveLockEnv = draft?.lockEnv ?: (lockEnv || presetLocksEnv)
    val effectiveEnvPolicy = if (effectiveLockEnv) {
        presetSpec?.envPolicy?.takeIf { it != AgentEnvironmentPolicy.DEFAULT }
            ?: AgentEnvironmentPolicy.ISOLATED
    } else {
        AgentEnvironmentPolicy.DEFAULT
    }
    return AgentSpec(
        name = effectiveName,
        description = draft?.description?.ifBlank { presetSpec?.description.orEmpty() }
            ?: presetSpec?.description.orEmpty(),
        modelId = effectiveModelId,
        thinkingTier = effectiveThinking,
        systemPrompt = draft?.systemPrompt ?: presetSpec?.systemPrompt.orEmpty(),
        tools = effectiveTools,
        skills = effectiveSkills,
        memorySections = presetSpec?.memorySections.orEmpty(),
        envPolicy = effectiveEnvPolicy,
    )
}
