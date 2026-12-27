package com.mochy.android.features.chat.composer

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.ModelImageCapabilities
import com.mochy.android.features.chat.share.buildShareExportRenderKey
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.io.File
import java.nio.file.Files
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ComposerHelpersTest {

    @Test
    fun `ComposerDraftSyncTracker ignores stale intermediate FIFO echoes`() {
        val tracker = ComposerDraftSyncTracker()
        tracker.onLocalTextChanged("n")
        tracker.onLocalTextChanged("ni")
        tracker.onLocalTextChanged("nihao")

        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            tracker.onExternalDraftObserved(draftText = "ni", editorText = "nihao", hasActiveComposition = true),
        )
        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            tracker.onExternalDraftObserved(draftText = "nihao", editorText = "nihao", hasActiveComposition = false),
        )
    }

    @Test
    fun `ComposerDraftSyncTracker defers non-append external mutation during CJK composition without overwriting committed text`() {
        val tracker = ComposerDraftSyncTracker()
        tracker.onLocalTextChanged("ni")

        val decision = tracker.onExternalDraftObserved(
            draftText = "restored draft",
            editorText = "ni",
            hasActiveComposition = true,
        )
        assertEquals(ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION, decision)
        assertNull(tracker.consumeDeferredIfReady(editorText = "ni", hasActiveComposition = true))
        // Committed CJK text must not be overwritten by the deferred non-append update.
        assertNull(tracker.consumeDeferredIfReady(editorText = "你好", hasActiveComposition = false))
        assertNull(tracker.consumeDeferredIfReady(editorText = "你好", hasActiveComposition = false))

        // If composition cancels with unchanged text, the deferred update still applies.
        val cancelTracker = ComposerDraftSyncTracker()
        cancelTracker.onLocalTextChanged("ni")
        assertEquals(
            ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION,
            cancelTracker.onExternalDraftObserved(
                draftText = "restored draft",
                editorText = "ni",
                hasActiveComposition = true,
            ),
        )
        assertEquals("restored draft", cancelTracker.consumeDeferredIfReady(editorText = "ni", hasActiveComposition = false))
    }

    @Test
    fun `ComposerDraftSyncTracker tracks pending submission clear independently of send guard lock`() {
        val tracker = ComposerDraftSyncTracker()
        tracker.onLocalTextChanged("a")
        tracker.onLocalTextChanged("")
        tracker.onLocalTextChanged("hello")
        tracker.onSubmissionStarted(submittedText = "hello", submittedVersion = 5L)

        // Older empty echo must not consume the pending submission clear.
        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello",
                hasActiveComposition = true,
                isExplicitClear = false,
                draftVersion = 4L,
            ),
        )
        // Actual post-submit empty draft clears immediately when text is unchanged and not composing.
        assertEquals(
            ExternalDraftSyncDecision.APPLY_NOW,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello",
                hasActiveComposition = false,
                isExplicitClear = false,
                draftVersion = 6L,
            ),
        )
        // Pending submission is now cleared, so a later unrelated empty update defers during composition.
        assertEquals(
            ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "ni",
                hasActiveComposition = true,
                isExplicitClear = false,
                draftVersion = 7L,
            ),
        )
        assertNull(tracker.consumeDeferredIfReady(editorText = "你好", hasActiveComposition = false))

        // If user starts composing CJK before the delayed empty echo arrives, ignore the stale clear.
        tracker.onSubmissionStarted(submittedText = "hello", submittedVersion = 8L)
        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello",
                hasActiveComposition = true,
                isExplicitClear = false,
                draftVersion = 9L,
            ),
        )

        // If user already typed follow-up text before the delayed empty echo arrives, ignore the stale clear.
        tracker.onSubmissionStarted(submittedText = "hello", submittedVersion = 10L)
        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello next",
                hasActiveComposition = false,
                isExplicitClear = false,
                draftVersion = 11L,
            ),
        )

        // Non-empty draft advancing past submittedVersion clears pending submission (e.g. failed send edited).
        tracker.onSubmissionStarted(submittedText = "retry", submittedVersion = 12L)
        assertEquals(
            ExternalDraftSyncDecision.APPLY_NOW,
            tracker.onExternalDraftObserved(
                draftText = "retry edited",
                editorText = "retry",
                hasActiveComposition = false,
                draftVersion = 13L,
            ),
        )
        assertEquals(
            ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "ni",
                hasActiveComposition = true,
                draftVersion = 14L,
            ),
        )
    }

    @Test
    fun `ComposerDraftSyncTracker defers empty external update during CJK composition unless explicit clear`() {
        val tracker = ComposerDraftSyncTracker()
        tracker.onLocalTextChanged("hello")

        assertEquals(
            ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello",
                hasActiveComposition = true,
                isExplicitClear = false,
            ),
        )
        assertEquals(
            ExternalDraftSyncDecision.APPLY_NOW,
            tracker.onExternalDraftObserved(
                draftText = "",
                editorText = "hello",
                hasActiveComposition = true,
                isExplicitClear = true,
            ),
        )

        val deleteTracker = ComposerDraftSyncTracker()
        deleteTracker.onLocalTextChanged("a")
        deleteTracker.onLocalTextChanged("")
        deleteTracker.onLocalTextChanged("b")

        assertEquals(
            ExternalDraftSyncDecision.IGNORE_STALE_ECHO,
            deleteTracker.onExternalDraftObserved(draftText = "", editorText = "b", hasActiveComposition = false),
        )
    }

    @Test
    fun `ComposerDraftSyncTracker merges external append delta onto committed CJK text`() {
        val tracker = ComposerDraftSyncTracker()
        tracker.onLocalTextChanged("hello ")
        tracker.onExternalDraftObserved("hello ", "hello ", hasActiveComposition = false)
        tracker.onLocalTextChanged("hello ni")

        val decision = tracker.onExternalDraftObserved(
            draftText = "hello  [quoted]",
            editorText = "hello ni",
            hasActiveComposition = true,
        )
        assertEquals(ExternalDraftSyncDecision.DEFER_FOR_COMPOSITION, decision)
        assertNull(tracker.consumeDeferredIfReady(editorText = "hello ni", hasActiveComposition = true))
        assertEquals(
            "hello 你好 [quoted]",
            tracker.consumeDeferredIfReady(editorText = "hello 你好", hasActiveComposition = false),
        )
    }

    @Test
    fun `ComposerSendGuard releases on completion tokens and in-flight transitions without error string equality`() {
        val base = SendGuardSnapshot(
            branchKey = "b1",
            draftVersion = 1L,
            text = "hi",
            attachmentIds = listOf("a1"),
            quotedSpaceRefs = emptyList(),
            quotedMessagePreview = null,
            queuedCount = 0,
            isStreaming = false,
            sendResultSeq = 10L,
            sendInFlight = false,
        )
        val guard = ComposerSendGuard()
        assertTrue(guard.tryAcquire(base))
        assertFalse(guard.tryAcquire(base))
        assertFalse(guard.shouldRelease(base, hasSendableContent = true))

        assertTrue(guard.shouldRelease(base, hasSendableContent = false))
        assertTrue(guard.shouldRelease(base.copy(branchKey = "b2"), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(draftVersion = 2L), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(queuedCount = 1), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(isStreaming = true), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(sendResultSeq = 11L), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(text = "hi!"), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(attachmentIds = listOf("a2")), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(quotedSpaceRefs = listOf("/doc.md")), hasSendableContent = true))

        // Transition false -> true -> false releases even if draft content never changed.
        assertFalse(guard.shouldRelease(base.copy(sendInFlight = true), hasSendableContent = true))
        assertTrue(guard.shouldRelease(base.copy(sendInFlight = false), hasSendableContent = true))

        guard.release()
        assertFalse(guard.isLocked)
        assertTrue(guard.tryAcquire(base.copy(sendResultSeq = 11L)))
        assertTrue(guard.shouldRelease(base.copy(sendResultSeq = 12L), hasSendableContent = true))
    }

    @Test
    fun `PasteImageSlotTracker atomically reserves slots and reconciles committed ids`() {
        val tracker = PasteImageSlotTracker()
        assertTrue(tracker.tryReserve(remainingInDraft = 1))
        assertFalse(tracker.tryReserve(remainingInDraft = 1))

        tracker.release()
        assertTrue(tracker.tryReserve(remainingInDraft = 1))
        tracker.markCommitted("att-1")
        // Still blocked in the gap before DraftStore state reflects att-1.
        assertFalse(tracker.tryReserve(remainingInDraft = 1))
        tracker.reconcile(setOf("att-1"))
        assertFalse(tracker.tryReserve(remainingInDraft = 0))
        assertTrue(tracker.tryReserve(remainingInDraft = 1))
    }

    @Test
    fun `isAllowedPastedImageUri enforces content scheme and rejects own package and private paths`() {
        assertTrue(isAllowedPastedImageUri("content", "media", "/external/images/1", "com.mochy.android"))
        assertFalse(isAllowedPastedImageUri("file", "", "/tmp/a.png", "com.mochy.android"))
        assertFalse(isAllowedPastedImageUri("content", "com.mochy.android.fileprovider", "/cache/a.png", "com.mochy.android"))
        assertFalse(isAllowedPastedImageUri("content", "com.other.provider", "/data/data/com.other/a.png", "com.mochy.android"))
        assertFalse(isAllowedPastedImageUri("content", "com.other.provider", "/data/user/0/com.other/a.png", "com.mochy.android"))
        assertFalse(isAllowedPastedImageUri("content", "com.other.provider", "/Android/data/com.other/files/a.png", "com.mochy.android"))
    }

    @Test
    fun `PasteBranchToken invalidates tickets across branch switch and round-trip`() {
        val token = PasteBranchToken("branch-a")
        val ticketA = token.capture()
        assertTrue(token.isCurrent(ticketA))

        token.onBranchChanged("branch-b")
        assertFalse(token.isCurrent(ticketA))
        val ticketB = token.capture()
        assertTrue(token.isCurrent(ticketB))

        // Switching back to A must not resurrect the earlier ticket from before leaving A.
        token.onBranchChanged("branch-a")
        assertFalse(token.isCurrent(ticketA))
        assertFalse(token.isCurrent(ticketB))
        assertTrue(token.isCurrent(token.capture()))
    }

    @Test
    fun `pruneStalePastedImages protects active, cross-draft, and recent files and skips when refs unavailable`() {
        val tempRoot = Files.createTempDirectory("paste-prune-test").toFile()
        try {
            val pasteDir = File(tempRoot, "pasted_images").apply { mkdirs() }
            val now = 1_000_000_000L
            val activeOld = File(pasteDir, "active.png").apply {
                writeBytes(byteArrayOf(1))
                setLastModified(now - STALE_PASTE_MAX_AGE_MS - 1_000L)
            }
            val otherBranchOld = File(pasteDir, "other-branch.png").apply {
                writeBytes(byteArrayOf(4))
                setLastModified(now - STALE_PASTE_MAX_AGE_MS - 1_000L)
            }
            val recentOrphan = File(pasteDir, "recent.png").apply {
                writeBytes(byteArrayOf(2))
                setLastModified(now - 60_000L)
            }
            val expiredOrphan = File(pasteDir, "expired.png").apply {
                writeBytes(byteArrayOf(3))
                setLastModified(now - STALE_PASTE_MAX_AGE_MS - 1_000L)
            }

            // Without cross-draft referenced URIs, pruning conservatively deletes nothing.
            assertEquals(
                0,
                pruneStalePastedImages(
                    cacheDir = tempRoot,
                    activeFileNames = setOf("active.png"),
                    allDraftReferencedUris = null,
                    maxAgeMs = STALE_PASTE_MAX_AGE_MS,
                    nowMs = now,
                ),
            )
            assertTrue(otherBranchOld.exists())
            assertTrue(expiredOrphan.exists())

            val removed = pruneStalePastedImages(
                cacheDir = tempRoot,
                activeFileNames = setOf("active.png"),
                allDraftReferencedUris = setOf("file:///cache/pasted_images/other-branch.png"),
                maxAgeMs = STALE_PASTE_MAX_AGE_MS,
                nowMs = now,
            )
            assertEquals(1, removed)
            assertTrue(activeOld.exists())
            assertTrue(otherBranchOld.exists())
            assertTrue(recentOrphan.exists())
            assertFalse(expiredOrphan.exists())
            assertEquals("active.png", extractPastedCacheFileName("file:///cache/pasted_images/active.png"))
            assertNull(extractPastedCacheFileName("file:///cache/pasted_images/../secret.png"))
        } finally {
            tempRoot.deleteRecursively()
        }
    }

    @Test
    fun `copyStreamWithLimit copies exact limit and rejects oversized payload`() {
        val exact = ByteArray(16) { it.toByte() }
        val out = ByteArrayOutputStream()
        assertEquals(16L, copyStreamWithLimit(ByteArrayInputStream(exact), out, maxBytes = 16L))
        assertArrayEquals(exact, out.toByteArray())

        val oversized = ByteArray(17) { it.toByte() }
        var threw = false
        try {
            copyStreamWithLimit(ByteArrayInputStream(oversized), ByteArrayOutputStream(), maxBytes = 16L)
        } catch (e: PasteSizeLimitExceededException) {
            threw = true
            assertEquals(16L, e.maxBytes)
        }
        assertTrue(threw)
    }

    @Test
    fun `isComposerTightHeight strictly covers heights up to 240dp and bounded tabletop lower activates aux scroll`() {
        assertTrue(isComposerTightHeight(maxHeightDp = 200f, imeBottomDp = 0f, windowHeightDp = 412f))
        assertTrue(isComposerTightHeight(maxHeightDp = 240f, imeBottomDp = 0f, windowHeightDp = 412f))
        assertFalse(isComposerTightHeight(maxHeightDp = 241f, imeBottomDp = 0f, windowHeightDp = 412f))
        assertTrue(isComposerTightHeight(maxHeightDp = Float.POSITIVE_INFINITY, imeBottomDp = 200f, windowHeightDp = 412f))
        assertFalse(isComposerTightHeight(maxHeightDp = 320f, imeBottomDp = 200f, windowHeightDp = 600f))

        // Constrained composer heights (tabletop lower pane, tight height, short landscape, or open IME)
        // activate the height-bounded scrollable aux strip, while unconstrained tall viewports stay unbounded.
        assertTrue(
            shouldUseBoundedComposerAuxScroll(
                maxHeightDp = 300f,
                imeBottomDp = 0f,
                windowHeightDp = 640f,
                isBoundedTabletopLower = true,
            ),
        )
        assertTrue(
            shouldUseBoundedComposerAuxScroll(
                maxHeightDp = 300f,
                imeBottomDp = 0f,
                windowHeightDp = 640f,
                isBoundedTabletopLower = false,
            ),
        )
        assertFalse(
            shouldUseBoundedComposerAuxScroll(
                maxHeightDp = Float.POSITIVE_INFINITY,
                imeBottomDp = 0f,
                windowHeightDp = 800f,
                isBoundedTabletopLower = false,
            ),
        )
    }

    @Test
    fun `resolveComposerModelLimits delegates to activeSelection for reopened model and agent limits`() {
        val modelA = ModelCatalogEntry(id = "model-a", name = "Model A", enabled = true, maxImages = 4)
        val modelB = ModelCatalogEntry(
            id = "model-b",
            name = "Model B",
            enabled = true,
            maxImages = 2,
            outputsImage = true,
            imageCapabilities = ModelImageCapabilities(aspectRatios = listOf("1:1", "16:9")),
        )
        val agentB = AgentPreset(id = "agent-b", version = 1L, spec = AgentSpec(name = "Painter", modelId = "model-b", thinkingTier = "medium"))
        val models = listOf(modelA, modelB)
        val presets = listOf(agentB)
        val oneImage = DraftAttachment(id = "img-1", name = "a.png", mimeType = "image/png", sizeBytes = 10L)

        // Reopened conversation with bare model B shows model B, its maxImages=2, and imageCapabilities.
        val reopenedModel = resolveComposerModelLimits(
            draft = DraftUiState(attachments = listOf(oneImage)),
            models = models,
            agentPresets = presets,
            activeSelection = BranchAgentSelection(modelId = "model-b", thinkingTier = "high"),
        )
        assertNull(reopenedModel.activeAgent)
        assertEquals(modelB, reopenedModel.activeModel)
        assertEquals("model-b", reopenedModel.effectiveModelId)
        assertEquals(2, reopenedModel.maxImages)
        assertEquals(1, reopenedModel.remainingImages)
        assertEquals("high", reopenedModel.effectiveThinkingTier)

        // Reopened conversation with agent B resolves preset & its model B.
        val reopenedAgent = resolveComposerModelLimits(
            draft = DraftUiState(),
            models = models,
            agentPresets = presets,
            activeSelection = BranchAgentSelection(agentId = "agent-b", thinkingTier = ""),
        )
        assertEquals(agentB, reopenedAgent.activeAgent)
        assertEquals(modelB, reopenedAgent.activeModel)
        assertEquals("model-b", reopenedAgent.effectiveModelId)
        assertEquals("medium", reopenedAgent.effectiveThinkingTier)

        // Explicit draft model override supersedes activeSelection cleanly.
        val overridden = resolveComposerModelLimits(
            draft = DraftUiState(selectedModelId = "model-a"),
            models = models,
            agentPresets = presets,
            activeSelection = BranchAgentSelection(agentId = "agent-b", modelId = "model-b"),
        )
        assertNull(overridden.activeAgent)
        assertEquals(modelA, overridden.activeModel)
        assertEquals("model-a", overridden.effectiveModelId)
        assertEquals(4, overridden.maxImages)
    }

    @Test
    fun `buildShareExportRenderKey tracks message role and sender attribution and DraftStore persists export feedback`() {
        val assistantA = ChatMessage(
            id = "m1",
            branchId = "b1",
            role = MessageRole.ASSISTANT,
            agentName = "Coder",
            modelName = "Model A",
            modelId = "m-a",
            parts = listOf(MessagePart.Text("hello")),
        )
        val assistantB = assistantA.copy(agentName = "Reviewer")
        val assistantModelFallback = assistantA.copy(agentName = null, modelName = "Model B")
        val userSameText = assistantA.copy(role = MessageRole.USER, agentName = null, modelName = null, modelId = null)

        val kAgentA = buildShareExportRenderKey("T", listOf(assistantA), false, "v", "CLEAR", true, 2f)
        val kAgentB = buildShareExportRenderKey("T", listOf(assistantB), false, "v", "CLEAR", true, 2f)
        val kModelB = buildShareExportRenderKey("T", listOf(assistantModelFallback), false, "v", "CLEAR", true, 2f)
        val kUser = buildShareExportRenderKey("T", listOf(userSameText), false, "v", "CLEAR", true, 2f)
        assertFalse(kAgentA == kAgentB)
        assertFalse(kAgentA == kModelB)
        assertFalse(kAgentA == kUser)
        assertFalse(kModelB == kUser)

        val scope = ServerIdentityScope("srv-1", "u-1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()))
        draftStore.loadDraft(scope, "b1")
        draftStore.updateShareExportState(scope, "b1") { it.copy(saveResultMessage = "JPG 已复制到剪贴板", errorMessage = null) }
        assertEquals("JPG 已复制到剪贴板", draftStore.state.value.shareExportState.saveResultMessage)
        assertNull(draftStore.state.value.shareExportState.errorMessage)
        draftStore.updateShareExportState(scope, "b1") { it.copy(saveResultMessage = null, errorMessage = "复制图片失败，请重试") }
        assertNull(draftStore.state.value.shareExportState.saveResultMessage)
        assertEquals("复制图片失败，请重试", draftStore.state.value.shareExportState.errorMessage)
        draftStore.close()
    }
}
