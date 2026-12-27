package com.mochy.android.features.chat

import com.mochy.android.designsystem.tokens.EscapePriority
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.OutboundImageSource
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.isPlainStorageKey
import com.mochy.android.domain.chat.isValidServerNodeId
import com.mochy.android.domain.chat.resolveOutboundImageSource
import com.mochy.android.features.chat.composer.resolveComposerAuxMaxHeightDp
import com.mochy.android.features.chat.composer.shouldUseBoundedComposerAuxScroll
import com.mochy.android.features.chat.panel.buildSessionPanelConfig
import com.mochy.android.features.chat.share.buildShareExportRenderKey
import com.mochy.android.features.chat.transcript.resolveTranscriptHorizontalClearance
import com.mochy.android.stores.state.EnvironmentsUiState
import com.mochy.android.domain.layout.AdaptiveFoldFeature
import com.mochy.android.domain.layout.AdaptiveLayoutCalculator
import com.mochy.android.domain.layout.AdaptiveLayoutInput
import com.mochy.android.domain.layout.AdaptiveRect
import com.mochy.android.domain.layout.HingeOrientation
import com.mochy.android.domain.layout.HingeState
import com.mochy.android.domain.layout.HorizontalClearInsetDp
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.state.ChatSessionUiState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ChatForkHelpersTest {

    @Test
    fun chatOverlayEscapePrioritiesFollowVisualZOrder() {
        assertTrue(EscapePriority.MESSAGE_MENU > EscapePriority.MODAL_DIALOG)
        assertTrue(EscapePriority.MODAL_DIALOG > EscapePriority.SHEET)
        assertTrue(EscapePriority.SHEET > EscapePriority.MAP_DETAIL)
        assertTrue(EscapePriority.MAP_DETAIL > EscapePriority.MAP_OVERVIEW)
        assertTrue(EscapePriority.MAP_OVERVIEW > EscapePriority.DOCKED_INSPECTOR)
        assertTrue(EscapePriority.DOCKED_INSPECTOR > EscapePriority.SEARCH_OR_SELECTION)
    }

    @Test
    fun isValidServerNodeIdAcceptsAllKernelNodeIdsAndRejectsClientOptimisticIds() {
        assertTrue(isValidServerNodeId("550e8400-e29b-41d4-a716-446655440000"))
        assertTrue(isValidServerNodeId("n0123456789abcdef0123456789ABCDEF"))
        assertTrue(isValidServerNodeId("0123456789abcdef0123456789abcdef"))
        assertTrue(isValidServerNodeId("in-msg_12345"))
        assertTrue(isValidServerNodeId("v0r42"))

        val rejected = listOf(
            "",
            "   ",
            "local-123",
            "local_abc",
            "optimistic-1",
            "optimistic_2",
            "pending-3",
            "pending_4",
            "temp-5",
            "temp_6",
            "client-7",
            "android-8",
            "ios-9",
            "bad/slash",
            "bad:colon",
            "a".repeat(129),
        )
        for (id in rejected) {
            assertFalse("Expected invalid server node id: $id", isValidServerNodeId(id))
        }
    }

    @Test
    fun buildEditAndForkDraftPreservesNonDeletedMessageAttachments() {
        val messageWithAttachments = ChatMessage(
            id = "n0123456789abcdef0123456789abcdef",
            seqNo = 5L,
            parentNo = 4L,
            branchId = "br_1",
            role = MessageRole.USER,
            parts = listOf(
                MessagePart.Text("check these"),
                MessagePart.ImageAttachment(id = "img1", ref = "u/o1/images/a.png", mimeType = "image/png", sizeBytes = 123L),
                MessagePart.ImageAttachment(id = "imgDel", ref = "u/o1/images/del.png", deleted = true),
                MessagePart.FileReference(id = "f1", name = "spec.md", path = "u/o1/files/spec.md", mimeType = "text/markdown", sizeBytes = 456L),
            ),
        )
        val draft = buildEditAndForkDraft(messageWithAttachments, activeBranchId = "br_1")
        assertEquals(2, draft.attachments.size)
        assertEquals("img1", draft.attachments[0].id)
        assertEquals("u/o1/images/a.png", draft.attachments[0].remoteRef)
        assertEquals("f1", draft.attachments[1].id)
        assertEquals("spec.md", draft.attachments[1].name)
        assertTrue(draft.hasSendableContent)
        assertTrue(draft.copy(text = "").hasSendableContent)
        assertFalse(draft.copy(text = "   ", attachments = emptyList()).hasSendableContent)
    }

    @Test
    fun buildEditAndForkDraftResolvesTrueParentOrPrecedingAncestorWithoutWrongRootFallback() {
        val gappedMessage = ChatMessage(
            id = "msg_7",
            seqNo = 7L,
            parentNo = 3L,
            branchId = "br_1",
            role = MessageRole.USER,
            parts = listOf(MessagePart.Text("edited prompt")),
        )
        val gappedDraft = buildEditAndForkDraft(gappedMessage, activeBranchId = "br_1")
        assertEquals(3L, gappedDraft.parentNo)
        assertNull(gappedDraft.parentNodeId)
        assertFalse(gappedDraft.fromRoot)
        assertEquals("edited prompt", gappedDraft.text)

        val rootChildZeroParent = gappedMessage.copy(seqNo = 1L, parentNo = 0L)
        val zeroDraft = buildEditAndForkDraft(rootChildZeroParent, activeBranchId = "br_1")
        assertTrue(zeroDraft.fromRoot)
        assertNull(zeroDraft.parentNo)

        // Null parentNo at index 0 is the root user turn.
        val firstTurn = ChatMessage(
            id = "opt_first",
            seqNo = 0L,
            parentNo = null,
            branchId = "br_1",
            role = MessageRole.USER,
            parts = listOf(MessagePart.Text("first turn")),
        )
        val firstTurnDraft = buildEditAndForkDraft(
            message = firstTurn,
            activeBranchId = "br_1",
            branchMessages = listOf(firstTurn),
        )
        assertTrue(firstTurnDraft.fromRoot)
        assertNull(firstTurnDraft.parentNo)
        assertNull(firstTurnDraft.parentNodeId)

        // Optimistic follow-up at index > 0 resolves preceding message's positive seqNo.
        val priorWithSeq = ChatMessage(
            id = "msg_prev",
            seqNo = 4L,
            parentNo = 3L,
            branchId = "br_1",
            role = MessageRole.ASSISTANT,
            parts = listOf(MessagePart.Text("answer")),
        )
        val optimisticFollowUp = ChatMessage(
            id = "opt_2",
            seqNo = 0L,
            parentNo = null,
            branchId = "br_1",
            role = MessageRole.USER,
            parts = listOf(MessagePart.Text("follow up")),
        )
        val followUpSeqDraft = buildEditAndForkDraft(
            message = optimisticFollowUp,
            activeBranchId = "br_1",
            branchMessages = listOf(priorWithSeq, optimisticFollowUp),
        )
        assertFalse(followUpSeqDraft.fromRoot)
        assertEquals(4L, followUpSeqDraft.parentNo)
        assertNull(followUpSeqDraft.parentNodeId)

        // When preceding message has seqNo == 0 but a valid backend node ID, uses parentNodeId.
        val validHexNodeId = "n0123456789abcdef0123456789abcdef"
        val priorWithServerId = ChatMessage(
            id = validHexNodeId,
            seqNo = 0L,
            parentNo = null,
            branchId = "br_1",
            role = MessageRole.ASSISTANT,
            parts = listOf(MessagePart.Text("streamed answer")),
        )
        val followUpNodeDraft = buildEditAndForkDraft(
            message = optimisticFollowUp,
            activeBranchId = "br_1",
            branchMessages = listOf(priorWithServerId, optimisticFollowUp),
        )
        assertFalse(followUpNodeDraft.fromRoot)
        assertNull(followUpNodeDraft.parentNo)
        assertEquals(validHexNodeId, followUpNodeDraft.parentNodeId)

        // Unknown message with null parentNo not found in branchMessages never falls back to root.
        val orphanNullParent = gappedMessage.copy(id = "missing_msg", seqNo = 5L, parentNo = null)
        val orphanDraft = buildEditAndForkDraft(
            message = orphanNullParent,
            activeBranchId = "br_1",
            branchMessages = listOf(priorWithSeq),
        )
        assertFalse(orphanDraft.fromRoot)
        assertNull(orphanDraft.parentNo)
        assertNull(orphanDraft.parentNodeId)
    }

    @Test
    fun buildBranchForkDraftPrefersSummaryHeadOverStaleSeqNoAndHandlesStreamedTail() {
        val headId = "11111111-1111-4111-8111-111111111111"
        val historicalMessage = ChatMessage(
            id = "msg_old",
            seqNo = 10L,
            branchId = "br_active",
            role = MessageRole.ASSISTANT,
            parts = listOf(MessagePart.Text("older")),
        )
        val activeSummaryWithNewHead = BranchSummary(
            id = "br_active",
            treeId = "tree_1",
            headNodeId = headId,
            hasMessages = true,
        )
        val activeHeadDraft = buildBranchForkDraft(
            branchId = "br_active",
            activeBranchId = "br_active",
            activeMessages = listOf(historicalMessage),
            mapNodes = emptyList(),
            branchSummary = activeSummaryWithNewHead,
        )
        assertEquals(headId, activeHeadDraft.parentNodeId)
        assertNull(activeHeadDraft.parentNo)
        assertFalse(activeHeadDraft.fromRoot)

        // When summary head is absent, a newly streamed tail node (seqNo == 0) with valid server ID
        // takes precedence over older historical seqNo messages.
        val streamedTailId = "n0123456789abcdef0123456789abcdef"
        val streamedTail = ChatMessage(
            id = streamedTailId,
            seqNo = 0L,
            branchId = "br_active",
            role = MessageRole.ASSISTANT,
            parts = listOf(MessagePart.Text("fresh stream")),
        )
        val streamedTailDraft = buildBranchForkDraft(
            branchId = "br_active",
            activeBranchId = "br_active",
            activeMessages = listOf(historicalMessage, streamedTail),
            mapNodes = emptyList(),
            branchSummary = null,
        )
        assertEquals(streamedTailId, streamedTailDraft.parentNodeId)
        assertNull(streamedTailDraft.parentNo)

        val imageOnlyWithHead = BranchSummary(
            id = "br_img",
            treeId = "tree_1",
            lastMessage = "",
            headNodeId = headId,
            hasMessages = true,
        )
        val headDraft = buildBranchForkDraft(
            branchId = "br_img",
            activeBranchId = "br_active",
            activeMessages = emptyList(),
            mapNodes = emptyList(),
            branchSummary = imageOnlyWithHead,
        )
        assertEquals(headId, headDraft.parentNodeId)
        assertFalse(headDraft.fromRoot)

        val unknownWithoutHead = BranchSummary(
            id = "br_unknown",
            treeId = "tree_1",
            lastMessage = "",
            headNodeId = null,
            hasMessages = null,
        )
        val unknownDraft = buildBranchForkDraft(
            branchId = "br_unknown",
            activeBranchId = "br_active",
            activeMessages = emptyList(),
            mapNodes = emptyList(),
            branchSummary = unknownWithoutHead,
        )
        assertFalse(unknownDraft.fromRoot)
        assertNull(unknownDraft.parentNodeId)

        val confirmedEmpty = BranchSummary(
            id = "br_empty",
            treeId = "tree_1",
            lastMessage = "",
            headNodeId = null,
            hasMessages = false,
        )
        val emptyDraft = buildBranchForkDraft(
            branchId = "br_empty",
            activeBranchId = "br_active",
            activeMessages = emptyList(),
            mapNodes = emptyList(),
            branchSummary = confirmedEmpty,
        )
        assertTrue(emptyDraft.fromRoot)
    }

    @Test
    fun canRecallQueuedTurnRejectsEmptyTurnAndAcceptsTextOrAttachments() {
        val emptyTurn = QueuedTurn(id = "q1", branchId = "b1", text = "   ", attachments = emptyList())
        assertFalse(canRecallQueuedTurn(emptyTurn))

        val textTurn = emptyTurn.copy(text = "follow up")
        assertTrue(canRecallQueuedTurn(textTurn))

        val attachmentTurn = emptyTurn.copy(
            attachments = listOf(DraftAttachment(id = "att1", name = "photo.png", mimeType = "image/png")),
        )
        assertTrue(canRecallQueuedTurn(attachmentTurn))

        val unrestorableTurn = textTurn.copy(hasUnrestorableAttachments = true)
        assertFalse(canRecallQueuedTurn(unrestorableTurn))
    }

    @Test
    fun saveAgentPreservesExplicitEmptyToolsAndSkillsWithoutPresetFallback() {
        val existingPreset = AgentPreset(
            id = "agent_1",
            version = 3L,
            spec = AgentSpec(
                name = "Coder",
                modelId = "m1",
                thinkingTier = "medium",
                tools = listOf("bash", "read_file"),
                skills = listOf("code_review"),
            ),
        )
        val chatState = ChatSessionUiState(
            treeId = "t1",
            branchId = "b1",
            activeSelection = BranchAgentSelection(
                agentId = "agent_1",
                modelId = "m1",
                thinkingTier = "medium",
                tools = emptyList(),
                skills = emptyList(),
            ),
        )
        val initial = buildInitialSaveAgentDraft(
            chatState = chatState,
            draftState = DraftUiState(selectedAgentId = "agent_1"),
            catalogState = AgentCatalogUiState(agentPresets = listOf(existingPreset)),
            workMode = WorkMode.AGENT,
            lockEnv = false,
        )
        assertTrue(initial.tools.isEmpty())
        assertTrue(initial.skills.isEmpty())

        val spec = buildEffectiveSaveAgentSpec(
            draft = initial,
            existingPreset = existingPreset,
            fallbackTitle = "Chat",
            resolvedModelId = "m1",
            sessionThinkingLevel = "medium",
            sessionTools = emptyList(),
            sessionSkills = emptyList(),
            lockEnv = false,
        )
        assertTrue("Explicitly empty tools must not fall back to preset", spec.tools.isEmpty())
        assertTrue("Explicitly empty skills must not fall back to preset", spec.skills.isEmpty())
    }

    @Test
    fun saveAgentInheritsPresetWhenSessionToolsAndSkillsAreNullButRespectsExplicitEmpty() {
        val existingPreset = AgentPreset(
            id = "agent_1",
            version = 4L,
            spec = AgentSpec(
                name = "Coder",
                modelId = "m1",
                thinkingTier = "medium",
                tools = listOf("bash", "web"),
                skills = listOf("review"),
            ),
        )
        // tools=null & skills=null on activeSelection means "inherit from preset".
        val inheritedChat = ChatSessionUiState(
            treeId = "t1",
            branchId = "b1",
            activeSelection = BranchAgentSelection(
                agentId = "agent_1",
                modelId = "m1",
                thinkingTier = "medium",
                tools = null,
                skills = null,
            ),
        )
        val inheritedDraft = buildInitialSaveAgentDraft(
            chatState = inheritedChat,
            draftState = DraftUiState(selectedAgentId = "agent_1"),
            catalogState = AgentCatalogUiState(agentPresets = listOf(existingPreset)),
            workMode = WorkMode.AGENT,
            lockEnv = false,
        )
        assertEquals(setOf("bash", "web"), inheritedDraft.tools)
        assertEquals(listOf("review"), inheritedDraft.skills)

        val inheritedSpec = buildEffectiveSaveAgentSpec(
            draft = null,
            existingPreset = existingPreset,
            fallbackTitle = "Chat",
            resolvedModelId = "m1",
            sessionThinkingLevel = "medium",
            sessionTools = null,
            sessionSkills = null,
            lockEnv = false,
        )
        assertEquals(listOf("bash", "web"), inheritedSpec.tools)
        assertEquals(listOf("review"), inheritedSpec.skills)

        // Explicit emptyList() overrides preset without draft.
        val clearedSpec = buildEffectiveSaveAgentSpec(
            draft = null,
            existingPreset = existingPreset,
            fallbackTitle = "Chat",
            resolvedModelId = "m1",
            sessionThinkingLevel = "medium",
            sessionTools = emptyList(),
            sessionSkills = emptyList(),
            lockEnv = false,
        )
        assertTrue(clearedSpec.tools.isEmpty())
        assertTrue(clearedSpec.skills.isEmpty())
    }

    @Test
    fun editForkSeparatesDisplayRefFromStorageKeyAndKeepsUniqueInlinePngIds() {
        val pngData = "data:image/png;base64,iVBORw0KGgo="
        val msg = ChatMessage(
            id = "n0123456789abcdef0123456789abcdef",
            seqNo = 3L,
            parentNo = 2L,
            branchId = "br_1",
            role = MessageRole.USER,
            parts = listOf(
                MessagePart.Text("compare"),
                MessagePart.ImageAttachment(
                    id = "n0123456789abcdef0123456789abcdef-att-1",
                    ref = "attachment:/n0123456789abcdef0123456789abcdef/0",
                    storageKey = "u/o1/stored.png",
                    mimeType = "image/png",
                ),
                MessagePart.ImageAttachment(
                    id = "n0123456789abcdef0123456789abcdef-att-2",
                    ref = "attachment:/n0123456789abcdef0123456789abcdef/1",
                    inlineDataUri = pngData,
                    mimeType = "image/png",
                ),
                MessagePart.ImageAttachment(
                    id = "n0123456789abcdef0123456789abcdef-att-3",
                    ref = "attachment:/n0123456789abcdef0123456789abcdef/2",
                    inlineDataUri = pngData,
                    mimeType = "image/png",
                ),
                // Bare display ref with no storageKey / inline / quoted must not be carried as a key.
                MessagePart.ImageAttachment(
                    id = "n0123456789abcdef0123456789abcdef-att-4",
                    ref = "attachment:/n0123456789abcdef0123456789abcdef/3",
                    storageKey = null,
                    mimeType = "image/png",
                ),
            ),
        )
        val draft = buildEditAndForkDraft(msg, activeBranchId = "br_1")
        assertEquals(3, draft.attachments.size)
        assertEquals("u/o1/stored.png", draft.attachments[0].storageKey)
        assertEquals("n0123456789abcdef0123456789abcdef-att-2", draft.attachments[1].id)
        assertEquals("n0123456789abcdef0123456789abcdef-att-3", draft.attachments[2].id)
        assertEquals(pngData, draft.attachments[1].inlineDataUri)
        assertEquals(pngData, draft.attachments[2].inlineDataUri)
        // Removing one identical inline PNG leaves the other intact.
        val afterRemoveOne = draft.attachments.filterNot { it.id == draft.attachments[1].id }
        assertEquals(2, afterRemoveOne.size)
        assertEquals("n0123456789abcdef0123456789abcdef-att-3", afterRemoveOne[1].id)
    }

    @Test
    fun composerAuxScrollActivatesOnConstrainedShortViewportsNotOnlyTabletop() {
        assertTrue(
            shouldUseBoundedComposerAuxScroll(
                maxHeightDp = Float.POSITIVE_INFINITY,
                imeBottomDp = 0f,
                windowHeightDp = 420f,
                isBoundedTabletopLower = false,
            ),
        )
        assertTrue(
            shouldUseBoundedComposerAuxScroll(
                maxHeightDp = Float.POSITIVE_INFINITY,
                imeBottomDp = 280f,
                windowHeightDp = 800f,
                isBoundedTabletopLower = false,
            ),
        )
        val shortMax = resolveComposerAuxMaxHeightDp(
            maxHeightDp = Float.POSITIVE_INFINITY,
            imeBottomDp = 0f,
            windowHeightDp = 380f,
            isBoundedTabletopLower = false,
        )
        assertTrue(shortMax in 56f..160f)
    }

    @Test
    fun saveAgentDraftPreservesSessionOverridesAndModeAcrossTransitions() {
        val existingPreset = AgentPreset(
            id = "agent_1",
            version = 7L,
            spec = AgentSpec(
                name = "Researcher",
                description = "Old description",
                modelId = "model_old",
                thinkingTier = "low",
                systemPrompt = "Be thorough",
                tools = listOf("web"),
                skills = listOf("summary"),
                envPolicy = AgentEnvironmentPolicy.DEFAULT,
            ),
        )
        val chatState = ChatSessionUiState(
            treeId = "tree_1",
            branchId = "br_1",
            branchTitle = "Deep Dive",
            activeSelection = BranchAgentSelection(
                agentId = "agent_1",
                modelId = "model_new",
                thinkingTier = "high",
                tools = listOf("web", "code"),
                skills = listOf("summary", "review"),
            ),
        )
        val draftState = DraftUiState(
            selectedAgentId = "agent_1",
            selectedModelId = "model_new",
            thinkingLevel = "xhigh",
            lockEnv = true,
        )
        val catalogState = AgentCatalogUiState(
            models = listOf(ModelCatalogEntry(id = "model_new", name = "Model New")),
            agentPresets = listOf(existingPreset),
        )

        val initial = buildInitialSaveAgentDraft(
            chatState = chatState,
            draftState = draftState,
            catalogState = catalogState,
            workMode = WorkMode.AGENT,
            lockEnv = true,
        )
        assertFalse(initial.saveAsNew)
        assertEquals("agent_1", initial.targetPresetId)
        assertEquals(7L, initial.targetPresetVersion)
        assertEquals("model_new", initial.modelId)
        assertEquals("xhigh", initial.thinkingLevel)
        assertEquals(setOf("web", "code"), initial.tools)
        assertEquals(listOf("summary", "review"), initial.skills)
        assertTrue(initial.lockEnv)

        // User switches mode to SaveAsNew and edits name; effective spec keeps session overrides.
        val editedDraft = initial.copy(saveAsNew = true, name = "Researcher Pro")
        val spec = buildEffectiveSaveAgentSpec(
            draft = editedDraft,
            existingPreset = existingPreset,
            fallbackTitle = chatState.branchTitle,
            resolvedModelId = "model_new",
            sessionThinkingLevel = "xhigh",
            sessionTools = listOf("web", "code"),
            sessionSkills = listOf("summary", "review"),
            lockEnv = true,
        )
        assertTrue(editedDraft.saveAsNew)
        assertEquals("Researcher Pro", spec.name)
        assertEquals("model_new", spec.modelId)
        assertEquals("xhigh", spec.thinkingTier)
        assertEquals(AgentEnvironmentPolicy.ISOLATED, spec.envPolicy)
        assertEquals(listOf("web", "code"), spec.tools)
    }

    @Test
    fun resolveChatTabletopSplitLayoutEnforcesAlignedUpper140AndLower148Thresholds() {
        val metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 840f,
                heightDp = 640f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(0f, 320f, 840f, 320f),
                        orientation = HingeOrientation.HORIZONTAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
            ),
        )
        val active = resolveChatTabletopSplitLayout(
            metrics = metrics,
            paneHeightDp = 640f,
            paneOriginWindowYDp = 0f,
            imeBottomDp = 0f,
            navBarBottomDp = 24f,
        )
        assertTrue(active.isActive)
        assertEquals(314f, active.upperTranscriptHeightDp, 0.01f)
        assertEquals(12f, active.creaseClearanceDp, 0.01f)
        assertEquals(290f, active.lowerAvailableAfterImeDp, 0.01f)

        // Lower available = 314 - 166 = 148dp -> still active at exact 148dp boundary.
        val exactLowerBoundary = resolveChatTabletopSplitLayout(
            metrics = metrics,
            paneHeightDp = 640f,
            paneOriginWindowYDp = 0f,
            imeBottomDp = 166f,
            navBarBottomDp = 24f,
        )
        assertTrue(exactLowerBoundary.isActive)
        assertEquals(148f, exactLowerBoundary.lowerAvailableAfterImeDp, 0.01f)

        // Lower available = 314 - 167 = 147dp -> collapses below 148dp minimum.
        val belowLowerBoundary = resolveChatTabletopSplitLayout(
            metrics = metrics,
            paneHeightDp = 640f,
            paneOriginWindowYDp = 0f,
            imeBottomDp = 167f,
            navBarBottomDp = 24f,
        )
        assertFalse(belowLowerBoundary.isActive)

        // Upper total=140dp yields net=82dp after 58dp header chrome -> collapses below 140dp net minimum.
        fun horizMetrics(foldY: Float, totalH: Float = 500f) = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(840f, totalH, listOf(AdaptiveFoldFeature(AdaptiveRect(0f, foldY, 840f, foldY), HingeOrientation.HORIZONTAL, HingeState.HALF_OPENED, true, false))),
        )
        assertFalse(resolveChatTabletopSplitLayout(horizMetrics(146f, 400f), 400f, 0f, 0f, 24f).isActive)
        // With statusBarTop=0dp: foldY=204dp -> upper=198dp, net=140dp (active); foldY=203dp -> net=139dp (inactive).
        val exactNoStatus = resolveChatTabletopSplitLayout(horizMetrics(204f), 500f, 0f, 0f, 24f, statusBarTopDp = 0f)
        assertTrue(exactNoStatus.isActive)
        assertEquals(198f, exactNoStatus.upperTranscriptHeightDp, 0.01f)
        assertFalse(resolveChatTabletopSplitLayout(horizMetrics(203f), 500f, 0f, 0f, 24f, statusBarTopDp = 0f).isActive)
        // With statusBarTop=24dp (+ 58dp header = 82dp chrome): foldY=227dp -> net=139dp (inactive); 228dp -> net=140dp (active).
        assertFalse(resolveChatTabletopSplitLayout(horizMetrics(227f), 500f, 0f, 0f, 24f, statusBarTopDp = 24f).isActive)
        val exactWithStatus = resolveChatTabletopSplitLayout(horizMetrics(228f), 500f, 0f, 0f, 24f, statusBarTopDp = 24f)
        assertTrue(exactWithStatus.isActive)
        assertEquals(222f, exactWithStatus.upperTranscriptHeightDp, 0.01f)
    }

    @Test
    fun resolveReadingColumnHorizontalInsetsCapsUsableContentInsideOuterGutters() {
        val wideTranscript = resolveReadingColumnHorizontalInsets(
            paneWidthDp = 900f,
            hingeClearance = HorizontalClearInsetDp(),
            outerGutterDp = 16f,
            maxReadingWidthDp = 784f,
        )
        assertEquals(784f, wideTranscript.contentWidthDp, 0.01f)
        assertEquals(58f, wideTranscript.startDp, 0.01f)
        assertEquals(58f, wideTranscript.endDp, 0.01f)

        val tightComposer = resolveReadingColumnHorizontalInsets(
            paneWidthDp = 800f,
            hingeClearance = HorizontalClearInsetDp(),
            outerGutterDp = 12f,
            maxReadingWidthDp = 784f,
        )
        assertEquals(776f, tightComposer.contentWidthDp, 0.01f)
        assertEquals(12f, tightComposer.startDp, 0.01f)
        assertEquals(12f, tightComposer.endDp, 0.01f)
    }

    @Test
    fun separatingPositiveWidthVerticalFoldIsAvoidedByTranscriptClearance() {
        val metrics = AdaptiveLayoutCalculator.resolve(
            AdaptiveLayoutInput(
                widthDp = 840f,
                heightDp = 760f,
                folds = listOf(
                    AdaptiveFoldFeature(
                        bounds = AdaptiveRect(390f, 0f, 414f, 760f),
                        orientation = HingeOrientation.VERTICAL,
                        state = HingeState.HALF_OPENED,
                        isSeparating = true,
                        isOccluding = false,
                    ),
                ),
            ),
        )
        assertFalse(metrics.hasVerticalOcclusion)
        val clearance = resolveTranscriptHorizontalClearance(metrics, paneOriginWindowXDp = 0f, paneWidthDp = 840f)
        assertEquals(414f, clearance.startDp, 0.01f)
        assertEquals(0f, clearance.endDp, 0.01f)
    }

    @Test
    fun outboundImageSourcePriorityAndHasSendableReferenceMatchWireContract() {
        val pngData = "data:image/png;base64,iVBORw0KGgo="
        val validQuoted = "attachment:/n0123456789abcdef0123456789abcdef/0"
        assertTrue(isPlainStorageKey("u/o1/img.png"))
        assertFalse(isPlainStorageKey("https://cdn.example/a.png"))
        assertFalse(isPlainStorageKey("/api/blobs/1"))
        assertFalse(isPlainStorageKey(validQuoted))
        assertFalse(isPlainStorageKey(pngData))

        // Priority: quoted -> key -> data (never selects preview data when storageKey exists).
        val quotedWins = resolveOutboundImageSource(quotedRef = validQuoted, storageKey = "u/o1/a.png", inlineDataUri = pngData)
        assertTrue(quotedWins is OutboundImageSource.Quoted)
        val keyWinsOverPreview = resolveOutboundImageSource(quotedRef = "attachment:/bad", storageKey = "u/o1/a.png", inlineDataUri = pngData)
        assertEquals(OutboundImageSource.StorageKey("u/o1/a.png"), keyWinsOverPreview)
        val inlineFallback = resolveOutboundImageSource(quotedRef = null, storageKey = null, inlineDataUri = pngData)
        assertTrue(inlineFallback is OutboundImageSource.InlineData)

        // DraftAttachment.hasSendableReference rejects malformed quoted_ref or bare HTTP/path URLs.
        assertFalse(DraftAttachment("i1", "a.png", "image/png", remoteRef = "https://cdn.example/a.png").hasSendableReference)
        assertFalse(DraftAttachment("i2", "a.png", "image/png", remoteRef = "/api/blobs/1").hasSendableReference)
        assertFalse(DraftAttachment("i3", "a.png", "image/png", quotedRef = "attachment:/bad").hasSendableReference)
        assertTrue(DraftAttachment("i4", "a.png", "image/png", quotedRef = validQuoted).hasSendableReference)
        assertTrue(DraftAttachment("i5", "a.png", "image/png", storageKey = "u/o1/a.png", inlineDataUri = pngData).hasSendableReference)
    }

    @Test
    fun switchingAgentPresetDoesNotLeakPreviousActiveSelectionOverrides() {
        val agentA = AgentPreset("ag-a", 1L, AgentSpec("Agent A", modelId = "m-a", thinkingTier = "low", tools = listOf("bash"), skills = listOf("sk-a")))
        val agentB = AgentPreset("ag-b", 1L, AgentSpec("Agent B", modelId = "m-b", thinkingTier = "medium", tools = listOf("web"), skills = listOf("sk-b")))
        val catalog = AgentCatalogUiState(
            models = listOf(ModelCatalogEntry(id = "m-a", name = "Model A"), ModelCatalogEntry(id = "m-b", name = "Model B")),
            agentPresets = listOf(agentA, agentB),
        )
        val chatState = ChatSessionUiState(
            treeId = "t1", branchId = "b1",
            activeSelection = BranchAgentSelection(agentId = "ag-a", modelId = "m-a", thinkingTier = "xhigh", tools = listOf("bash", "image"), skills = listOf("sk-a")),
        )
        val draftSwitchedToB = DraftUiState(selectedAgentId = "ag-b")
        val panelForB = buildSessionPanelConfig(chatState, draftSwitchedToB, catalog, EnvironmentsUiState(), WorkMode.AGENT, false, null)
        assertEquals("ag-b", panelForB.resolvedAgentId)
        assertNull("Agent A activeSelection must not leak onto Agent B", panelForB.activeSelection)
        assertEquals("medium", panelForB.resolvedThinkingTier)
        assertEquals(setOf("web"), panelForB.fallbackToolIds)

        val saveDraftForB = buildInitialSaveAgentDraft(chatState, draftSwitchedToB, catalog, WorkMode.AGENT, false)
        assertEquals("ag-b", saveDraftForB.targetPresetId)
        assertEquals("medium", saveDraftForB.thinkingLevel)
        assertEquals(setOf("web"), saveDraftForB.tools)
        assertEquals(listOf("sk-b"), saveDraftForB.skills)

        // Switching to a bare model without preset clears resolvedAgentId and activeSelection.
        val bareModelPanel = buildSessionPanelConfig(chatState, DraftUiState(selectedModelId = "m-b", selectedAgentId = null), catalog, EnvironmentsUiState(), WorkMode.AGENT, false, null)
        assertNull(bareModelPanel.resolvedAgentId)
        assertNull(bareModelPanel.activeSelection)
    }

    @Test
    fun updatingLockedEnvAgentPreservesEnvPolicyAndShareKeyTracksToolsAndAttachments() {
        val lockedPreset = AgentPreset("ag-lock", 2L, AgentSpec("Locked", modelId = "m1", envPolicy = AgentEnvironmentPolicy.ISOLATED))
        val catalog = AgentCatalogUiState(models = listOf(ModelCatalogEntry(id = "m1", name = "M1")), agentPresets = listOf(lockedPreset))
        val chatState = ChatSessionUiState(treeId = "t1", branchId = "b1", activeSelection = BranchAgentSelection(agentId = "ag-lock", modelId = "m1"))
        val initial = buildInitialSaveAgentDraft(chatState, DraftUiState(selectedAgentId = "ag-lock"), catalog, WorkMode.AGENT, lockEnv = false)
        assertTrue("Existing ISOLATED preset must initialize lockEnv=true", initial.lockEnv)
        val updatedSpec = buildEffectiveSaveAgentSpec(initial.copy(name = "Locked Renamed"), lockedPreset, "Chat", "m1", null, null, null, lockEnv = false)
        assertEquals(AgentEnvironmentPolicy.ISOLATED, updatedSpec.envPolicy)
        val noPresetSpec = buildEffectiveSaveAgentSpec(null, null, "Chat", "m1", null, null, null, lockEnv = false)
        assertEquals(AgentEnvironmentPolicy.DEFAULT, noPresetSpec.envPolicy)
        val explicitOffSpec = buildEffectiveSaveAgentSpec(initial.copy(lockEnv = false), lockedPreset, "Chat", "m1", null, null, null, lockEnv = false)
        assertEquals(AgentEnvironmentPolicy.DEFAULT, explicitOffSpec.envPolicy)

        // Share export cache key invalidates when tool calls or attachments change on same message text.
        val baseMsg = ChatMessage(id = "m1", branchId = "b1", role = MessageRole.ASSISTANT, parts = listOf(MessagePart.Text("done")))
        val withTool = baseMsg.copy(parts = baseMsg.parts + MessagePart.ToolUse(toolCallId = "tc1", toolName = "read_file"))
        val withImg = baseMsg.copy(parts = baseMsg.parts + MessagePart.ImageAttachment(id = "img1", ref = "u/o/a.png"))
        val k0 = buildShareExportRenderKey("T", listOf(baseMsg), false, "a", "CLEAR", true, 2f)
        val k1 = buildShareExportRenderKey("T", listOf(withTool), false, "a", "CLEAR", true, 2f)
        val k2 = buildShareExportRenderKey("T", listOf(withImg), false, "a", "CLEAR", true, 2f)
        assertFalse(k0 == k1)
        assertFalse(k0 == k2)
        assertFalse(k1 == k2)
    }
}
