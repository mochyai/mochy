package com.mochy.android.app

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.QueuedTurnSyncState
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.INFLIGHT_NEW_DRAFT_KEY_PREFIX
import com.mochy.android.stores.QueuedFileCachePersistence
import com.mochy.android.stores.RunAdmissionOutcome
import com.mochy.android.stores.chat.ChatSendAttemptTracker
import com.mochy.android.stores.formatDraftOutboundText
import com.mochy.android.stores.inflightNewDraftKey
import com.mochy.android.stores.isDefinitiveClientRejection
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.InboxTurnWire
import com.mochy.android.transport.api.toDomain
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import java.io.IOException
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class QueuedRecallAndNewDraftIsolationTest {
    private lateinit var server: MockWebServer
    private lateinit var httpClient: HTTPClient

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        val baseUrl = server.url("").toString().trimEnd('/')
        httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "test-tok" },
        )
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun ambiguousTransportErrorsRetainQueuedFileCacheWhileDefinitive4xxDeletesIt() = runBlocking {
        // Error classification: 4xx (except 408/429) is definitive; 408/429/5xx/Network/Serialization are ambiguous.
        for (code in listOf(400, 401, 403, 404, 409, 422)) {
            assertTrue("HTTP $code must be definitive rejection", isDefinitiveClientRejection(ApiError.Http(code, "{}")))
        }
        for (code in listOf(408, 429, 500, 502, 503, 504)) {
            assertFalse("HTTP $code must be ambiguous", isDefinitiveClientRejection(ApiError.Http(code, "{}")))
        }
        assertFalse(isDefinitiveClientRejection(ApiError.Network("timeout", IOException("reset"))))
        assertFalse(isDefinitiveClientRejection(ApiError.Serialization("truncated")))

        // SubmitIdempotencyTracker retains key on ambiguous Failed, drops key on definitive 4xx Failed.
        val scope = ServerIdentityScope("srv", "u1")
        val tracker = SubmitIdempotencyTracker()
        val fp = LogicalSubmitFingerprint(
            scope, 1L, "b1", WorkMode.AGENT, "hi", emptyList(),
            AgentSelectionPayload(model = "m1"), null, enqueue = true, deliver = QueuedDeliveryMode.RUN_END, lockEnv = false,
        )
        val a1 = tracker.acquire(fp)
        tracker.release(fp, a1.idemKey, RunAdmissionOutcome.Failed(definitiveRejection = false), a1.isIdenticalRetry)
        val a2 = tracker.acquire(fp)
        assertEquals("Ambiguous failure must preserve idempotency key for retry", a1.idemKey, a2.idemKey)
        tracker.release(fp, a2.idemKey, RunAdmissionOutcome.Failed(definitiveRejection = true), a2.isIdenticalRetry)
        val a3 = tracker.acquire(fp)
        assertNotEquals("Definitive 4xx rejection must mint fresh idempotency key", a2.idemKey, a3.idemKey)

        // End-to-end store + QueuedFileCachePersistence retention on 503 vs deletion on 400 and reconciliation pruning.
        val postAttempt = AtomicInteger(0)
        var inboxBody = """{"items":[{"item":"it-ambig","branch":"b1","key":"idem-ambig","deliver":"run_end","status":"queued","message":{"text":"ambig"}}]}"""
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") && request.method == "GET" ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse(inboxBody)
                request.method == "POST" && request.path == "/api/branches/b1/messages" -> when (postAttempt.incrementAndGet()) {
                    1 -> MockResponse().setResponseCode(503).setBody("""{"error":"gateway_timeout"}""")
                    else -> MockResponse().setResponseCode(400).setBody("""{"error":"invalid_payload"}""")
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val persistence = QueuedFileCachePersistence(DraftPersistence(FakeSharedPreferences()))
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store.resetForScope(scope)
        assertTrue(store.openBranch("b1", treeId = "t1"))

        val pdfAmbig = DraftAttachment("doc-ambig", "ambig.pdf", "application/pdf", 128L, remoteRef = "u/ambig.pdf", storageKey = "u/ambig.pdf")
        store.cacheQueuedFileAttachments("idem-ambig", null, listOf(pdfAmbig), branchId = "b1")
        val ambigOutcome = store.sendMessageWithOutcome("ambig", queue = true, idempotencyKey = "idem-ambig")
        assertTrue(ambigOutcome is RunAdmissionOutcome.Failed && !ambigOutcome.definitiveRejection)
        store.markQueuedFileAttachmentsUncertain("idem-ambig")
        assertEquals(listOf("doc-ambig"), store.cachedQueuedFileAttachments(null, "idem-ambig").map { it.id })

        // Cold-start store retains uncertain mapping and attaches it when authoritative inbox confirms item is queued.
        val coldStore = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        coldStore.resetForScope(scope)
        assertTrue(coldStore.openBranch("b1", treeId = "t1"))
        assertEquals(listOf("doc-ambig"), coldStore.state.value.queuedTurns.single().attachments.map { it.id })

        // Authoritative empty inbox prunes the settled/missing file mapping from memory and persistence.
        inboxBody = """{"items":[]}"""
        assertTrue(coldStore.refreshQueuedTurns())
        assertTrue(coldStore.cachedQueuedFileAttachments("it-ambig", "idem-ambig").isEmpty())
        assertTrue(persistence.loadScope(scope).isEmpty())

        // Definitive 400 rejection classifies definitiveRejection = true and clears persisted file immediately.
        val pdfReject = DraftAttachment("doc-reject", "bad.pdf", "application/pdf", 64L, remoteRef = "u/bad.pdf", storageKey = "u/bad.pdf")
        coldStore.cacheQueuedFileAttachments("idem-400", null, listOf(pdfReject), branchId = "b1")
        val rejectOutcome = coldStore.sendMessageWithOutcome("bad", queue = true, idempotencyKey = "idem-400")
        assertTrue(rejectOutcome is RunAdmissionOutcome.Failed && rejectOutcome.definitiveRejection)
        coldStore.clearQueuedFileAttachments("idem-400")
        assertTrue(persistence.loadScope(scope).isEmpty())
        store.close()
        coldStore.close()
    }

    @Test
    fun settledInboxStatusesMapDistinctlyPruneFileCacheAndFilterOutOfQueuedTurns() = runBlocking {
        val msg = Json.parseToJsonElement("""{"text":"hello"}""").jsonObject
        assertEquals(QueuedTurnSyncState.QUEUED, InboxTurnWire(item = "i1", status = "queued", message = msg).toDomain().syncState)
        assertEquals(QueuedTurnSyncState.DELIVERED, InboxTurnWire(item = "i2", status = "delivered", message = msg).toDomain().syncState)
        assertEquals(QueuedTurnSyncState.WITHDRAWING, InboxTurnWire(item = "i3", status = "withdrawn", message = msg).toDomain().syncState)
        assertEquals(QueuedTurnSyncState.SENDING_NOW, InboxTurnWire(item = "i4", status = "sending_now", message = msg).toDomain().syncState)
        assertEquals(QueuedTurnSyncState.UNCERTAIN, InboxTurnWire(item = "i5", status = "uncertain", message = msg).toDomain().syncState)
        assertNotEquals(QueuedTurnSyncState.QUEUED, InboxTurnWire(item = "i6", status = "expired", message = msg).toDomain().syncState)
        assertNotEquals(QueuedTurnSyncState.QUEUED, InboxTurnWire(item = "i7", status = "", message = msg).toDomain().syncState)

        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse(
                    """
                    {"items":[
                      {"item":"it-q","branch":"b1","key":"k-q","deliver":"run_end","status":"queued","message":{"text":"active"}},
                      {"item":"it-w","branch":"b1","key":"k-w","deliver":"run_end","status":"withdrawn","message":{"text":"gone-w"}},
                      {"item":"it-d","branch":"b1","key":"k-d","deliver":"run_end","status":"delivered","message":{"text":"gone-d"}},
                      {"item":"it-x","branch":"b1","key":"k-x","deliver":"run_end","status":"cancelled","message":{"text":"gone-x"}}
                    ]}
                    """.trimIndent(),
                )
                else -> MockResponse().setResponseCode(404)
            }
        }
        val scope = ServerIdentityScope("srv", "u1")
        val persistence = QueuedFileCachePersistence(DraftPersistence(FakeSharedPreferences()))
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store.resetForScope(scope)
        val docQ = DraftAttachment("doc-q", "q.pdf", "application/pdf", 10L, remoteRef = "u/q.pdf", storageKey = "u/q.pdf")
        val docW = DraftAttachment("doc-w", "w.pdf", "application/pdf", 10L, remoteRef = "u/w.pdf", storageKey = "u/w.pdf")
        val docD = DraftAttachment("doc-d", "d.pdf", "application/pdf", 10L, remoteRef = "u/d.pdf", storageKey = "u/d.pdf")
        store.cacheQueuedFileAttachments("k-q", "it-q", listOf(docQ), branchId = "b1")
        store.cacheQueuedFileAttachments("k-w", "it-w", listOf(docW), branchId = "b1")
        store.cacheQueuedFileAttachments("k-d", "it-d", listOf(docD), branchId = "b1")

        assertTrue(store.openBranch("b1", treeId = "t1"))
        assertEquals(listOf("it-q"), store.state.value.queuedTurns.map { it.id })
        assertEquals(listOf("doc-q"), store.state.value.queuedTurns.single().attachments.map { it.id })
        assertTrue("Withdrawn turn file cache must be pruned", store.cachedQueuedFileAttachments("it-w", "k-w").isEmpty())
        assertTrue("Delivered turn file cache must be pruned", store.cachedQueuedFileAttachments("it-d", "k-d").isEmpty())
        assertEquals(listOf("k-q"), persistence.loadScope(scope).map { it.idemKey })
        store.close()
    }

    @Test
    fun outOfOrderInboxRefreshNeverOverwritesNewerQueuedTurnsOrPrunesNewFileCache() = runBlocking {
        val slowRefreshStarted = CompletableDeferred<Unit>()
        val releaseSlowRefresh = CompletableDeferred<Unit>()
        val inboxCall = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> when (inboxCall.incrementAndGet()) {
                    1 -> jsonResponse("""{"items":[{"item":"it-1","branch":"b1","key":"k-1","deliver":"run_end","status":"queued","message":{"text":"one"}}]}""")
                    2 -> {
                        slowRefreshStarted.complete(Unit)
                        runBlocking { releaseSlowRefresh.await() }
                        jsonResponse("""{"items":[{"item":"it-1","branch":"b1","key":"k-1","deliver":"run_end","status":"queued","message":{"text":"one"}}]}""")
                    }
                    else -> jsonResponse(
                        """{"items":[{"item":"it-1","branch":"b1","key":"k-1","deliver":"run_end","status":"queued","message":{"text":"one"}},{"item":"it-2","branch":"b1","key":"k-2","deliver":"run_end","status":"queued","message":{"text":"two"}}]}""",
                    )
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val scope = ServerIdentityScope("srv", "u1")
        val persistence = QueuedFileCachePersistence(DraftPersistence(FakeSharedPreferences()))
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store.resetForScope(scope)
        assertTrue(store.openBranch("b1", treeId = "t1"))

        val staleRefresh = async(Dispatchers.Default) { store.refreshQueuedTurns() }
        withTimeout(5_000L) { slowRefreshStarted.await() }

        // Newer queued turn arrives and a newer inbox refresh finishes first.
        val doc2 = DraftAttachment("doc-2", "two.pdf", "application/pdf", 99L, remoteRef = "u/two.pdf", storageKey = "u/two.pdf")
        store.cacheQueuedFileAttachments("k-2", "it-2", listOf(doc2), branchId = "b1")
        assertTrue(store.refreshQueuedTurns())
        assertEquals(listOf("it-1", "it-2"), store.state.value.queuedTurns.map { it.id })
        assertEquals(listOf("doc-2"), store.state.value.queuedTurns.last().attachments.map { it.id })

        // Releasing the older out-of-order refresh must NOT drop it-2 or prune doc-2!
        releaseSlowRefresh.complete(Unit)
        assertTrue(staleRefresh.await())
        assertEquals(listOf("it-1", "it-2"), store.state.value.queuedTurns.map { it.id })
        assertEquals(listOf("doc-2"), store.cachedQueuedFileAttachments("it-2", "k-2").map { it.id })
        assertEquals(listOf("k-2"), persistence.loadScope(scope).map { it.idemKey })
        store.close()
    }

    @Test
    fun detachedFirstTurnNewDraftUnblocksSecondSendRecoversOnFailureAndPreventsStaleBranchCommit() = runBlocking {
        // 1. ChatSendAttemptTracker new-draft epoch advancement unblocks second NEW send without Duplicate.
        val tracker = ChatSendAttemptTracker()
        val idA = tracker.acquire(NEW_CONVERSATION_DRAFT_KEY, queue = false, idempotencyKey = "k-a", isFork = false)
        assertNotNull(idA)
        assertNull(tracker.acquire(NEW_CONVERSATION_DRAFT_KEY, queue = false, idempotencyKey = "k-dup", isFork = false))
        assertEquals(0L, tracker.advanceNewDraftEpochIfInFlight())
        assertFalse(tracker.snapshotForBranch(NEW_CONVERSATION_DRAFT_KEY).first)
        val idB = tracker.acquire(NEW_CONVERSATION_DRAFT_KEY, queue = false, idempotencyKey = "k-b", isFork = false)
        assertNotNull("Second first-turn NEW send must succeed on new epoch", idB)
        tracker.release(idA!!)
        tracker.release(idB!!)

        // 2. DraftStore detachment under "__inflight_new__:<epoch>" + failure recovery preserving B's edits.
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.updateText("Prompt A")
        val attA = DraftAttachment("att-a", "a.png", "image/png", 10L, remoteRef = "u/a.png", storageKey = "u/a.png")
        val handleA = draftStore.addAttachmentToActiveSlot(scope, attA)
        val snapA = draftStore.captureSubmissionSnapshot(scope)

        val detachedKey = inflightNewDraftKey(0L)
        assertTrue(detachedKey.startsWith(INFLIGHT_NEW_DRAFT_KEY_PREFIX))
        draftStore.detachNewDraftSlot(scope, detachedKey)
        assertEquals(detachedKey, handleA.branchKey)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, draftStore.state.value.activeBranchKey)
        assertEquals("", draftStore.state.value.text)
        assertTrue(draftStore.state.value.attachments.isEmpty())

        // User types B into fresh NEW slot; when detached A fails, A's text/attachments recover while preserving B.
        draftStore.updateText("Prompt B")
        val attB = DraftAttachment("att-b", "b.png", "image/png", 20L, remoteRef = "u/b.png", storageKey = "u/b.png")
        draftStore.addAttachmentToActiveSlot(scope, attB)
        draftStore.recoverDetachedNewDraft(scope, detachedKey)
        assertEquals("Prompt A\nPrompt B", draftStore.state.value.text)
        assertEquals(listOf("att-a", "att-b"), draftStore.state.value.attachments.map { it.id })

        // When a detached A succeeds (Stale admitted), clearing detached slot deletes ONLY detached slot, leaving B intact.
        draftStore.clearActiveDraft(scope)
        draftStore.updateText("Second A")
        val snapA2 = draftStore.captureSubmissionSnapshot(scope)
        val detachedKey2 = inflightNewDraftKey(1L)
        draftStore.detachNewDraftSlot(scope, detachedKey2)
        draftStore.updateText("Keep B")
        draftStore.clearSubmittedDraftIfUnchanged(snapA2.copy(branchKey = detachedKey2), adoptedBranchId = null, adoptIfChanged = false)
        assertEquals("Keep B", draftStore.state.value.text)
        draftStore.recoverDetachedNewDraft(scope, detachedKey2)
        assertEquals("Keep B", draftStore.state.value.text)
        draftStore.close()

        // 3. End-to-end ChatSessionStore: send A paused -> openNewDraftDetachingInFlight -> send B accepted ->
        //    stale send A completes late as Stale without ever overwriting br_B in ChatSessionUiState!
        val sendAStarted = CompletableDeferred<Unit>()
        val releaseSendA = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/trees" -> {
                    val body = request.body.readUtf8()
                    if (body.contains("Prompt A")) {
                        sendAStarted.complete(Unit)
                        runBlocking { releaseSendA.await() }
                        jsonResponse("""{"tree":"t-a","branch":"br-a","run":"run-a","queued":false}""")
                    } else {
                        jsonResponse("""{"tree":"t-b","branch":"br-b","run":"run-b","queued":false}""")
                    }
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val sessionStore = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        val sendADef = async(Dispatchers.Default) {
            sessionStore.sendMessageWithOutcome("Prompt A", idempotencyKey = "idem-a")
        }
        withTimeout(5_000L) { sendAStarted.await() }
        assertEquals(0L, sessionStore.openNewDraftDetachingInFlight())
        assertFalse(sessionStore.sendInFlight.value)

        val outcomeB = sessionStore.sendMessageWithOutcome("Prompt B", idempotencyKey = "idem-b")
        assertTrue(outcomeB is RunAdmissionOutcome.Accepted)
        assertEquals("br-b", sessionStore.state.value.branchId)

        releaseSendA.complete(Unit)
        val outcomeA = sendADef.await()
        assertTrue(outcomeA is RunAdmissionOutcome.Stale)
        assertEquals("Stale first-turn admission must never overwrite active branchId", "br-b", sessionStore.state.value.branchId)
        sessionStore.close()
    }

    @Test
    fun detachedNewDraftMigratesPostSubmitEditsAndUnchangedNeverLeaksIntoInflightSlot() {
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)

        // 1. Unchanged detached __inflight_new__:0 -> deletes slot, writes metadata.withoutQuotes() ONLY to br-a, leaves B untouched.
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.setResponder(modelId = "m-custom", agentId = null)
        draftStore.setImageGenParams(ImageGenParams(aspectRatio = "16:9"))
        draftStore.setQuote("quoted header")
        draftStore.appendSpaceReference("@/docs/spec.md")
        draftStore.updateText("Prompt A")
        val snapA = draftStore.captureSubmissionSnapshot(scope)
        val detached0 = inflightNewDraftKey(0L)
        draftStore.detachNewDraftSlot(scope, detached0)
        draftStore.updateText("Prompt B")

        draftStore.clearSubmittedDraftIfUnchanged(snapA.copy(branchKey = detached0), adoptedBranchId = "br-a", adoptIfChanged = true)
        assertEquals("Prompt B", draftStore.state.value.text)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, draftStore.state.value.activeBranchKey)

        draftStore.loadDraft(scope, "br-a")
        assertEquals("", draftStore.state.value.text)
        assertEquals("m-custom", draftStore.state.value.selectedModelId)
        assertEquals("16:9", draftStore.state.value.imageGenParams.aspectRatio)
        assertNull("Submitted quotes must be cleared on adopted branch", draftStore.state.value.quotedMessagePreview)
        assertTrue(draftStore.state.value.quotedSpaceRefs.isEmpty())

        draftStore.loadDraft(scope, detached0)
        assertEquals("", draftStore.state.value.text)
        assertNull("Metadata must never leak back into detached slot", draftStore.state.value.selectedModelId)

        // 2. Post-submit edits before detachment migrate text + attachments to br-a2 and delete __inflight_new__:1 without touching B.
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.clearActiveDraft(scope)
        draftStore.setResponder(modelId = "m-edit", agentId = null)
        draftStore.updateText("Prompt A2")
        val snapA2 = draftStore.captureSubmissionSnapshot(scope)
        draftStore.updateText("Follow-up after submit")
        val attPost = DraftAttachment("att-post", "post.pdf", "application/pdf", 32L, remoteRef = "u/post.pdf", storageKey = "u/post.pdf")
        draftStore.addAttachmentToActiveSlot(scope, attPost)
        val detached1 = inflightNewDraftKey(1L)
        draftStore.detachNewDraftSlot(scope, detached1)
        draftStore.updateText("Active Chat B2")

        draftStore.clearSubmittedDraftIfUnchanged(snapA2.copy(branchKey = detached1), adoptedBranchId = "br-a2", adoptIfChanged = true)
        assertEquals("Active Chat B2", draftStore.state.value.text)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, draftStore.state.value.activeBranchKey)

        draftStore.loadDraft(scope, "br-a2")
        assertEquals("Follow-up after submit", draftStore.state.value.text)
        assertEquals(listOf("att-post"), draftStore.state.value.attachments.map { it.id })
        assertEquals("m-edit", draftStore.state.value.selectedModelId)

        draftStore.loadDraft(scope, detached1)
        assertEquals("", draftStore.state.value.text)
        assertTrue(draftStore.state.value.attachments.isEmpty())
        assertNull(draftStore.state.value.selectedModelId)

        // 3. Even when adoptedBranchId is null on a detached slot, metadata never leaks back into __inflight_new__:<epoch>.
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.clearActiveDraft(scope)
        draftStore.setResponder(modelId = "m-noleak", agentId = null)
        draftStore.updateText("No branch id")
        val snapNoBranch = draftStore.captureSubmissionSnapshot(scope)
        val detached2 = inflightNewDraftKey(2L)
        draftStore.detachNewDraftSlot(scope, detached2)
        draftStore.clearSubmittedDraftIfUnchanged(snapNoBranch.copy(branchKey = detached2), adoptedBranchId = null, adoptIfChanged = false)
        draftStore.loadDraft(scope, detached2)
        assertNull(draftStore.state.value.selectedModelId)
        draftStore.close()
    }

    @Test
    fun openNewDraftPreservesEpochHandoffFenceAndNewDraftFingerprintIsolation() = runBlocking {
        // 1. openNewDraft() does NOT bump newDraftEpoch; handoff window keeps epoch detachable until endNewDraftHandoff().
        val sendStarted = CompletableDeferred<Unit>()
        val releaseSend = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/trees" -> {
                    sendStarted.complete(Unit)
                    runBlocking { releaseSend.await() }
                    jsonResponse("""{"tree":"t-1","branch":"br-1","run":"r-1","queued":false}""")
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val sessionStore = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        val handoffId = sessionStore.beginNewDraftHandoff()
        val sendDef = async(Dispatchers.Default) { sessionStore.sendMessageWithOutcome("hello", idempotencyKey = "k-1") }
        withTimeout(5_000L) { sendStarted.await() }

        // Calling openNewDraft() alone must NOT bump newDraftEpoch -> second send on NEW is still rejected as Duplicate.
        sessionStore.openNewDraft()
        assertEquals(0L, sessionStore.captureBranchTarget().newDraftEpoch)
        assertEquals(RunAdmissionOutcome.Duplicate, sessionStore.sendMessageWithOutcome("dup", idempotencyKey = "k-2"))

        // Release HTTP send -> attempt is released, but handoffId is still open so openNewDraftDetachingInFlight() STILL detaches!
        releaseSend.complete(Unit)
        assertTrue(sendDef.await() is RunAdmissionOutcome.Stale)
        assertEquals(0L, sessionStore.openNewDraftDetachingInFlight())
        assertEquals(1L, sessionStore.captureBranchTarget().newDraftEpoch)
        sessionStore.endNewDraftHandoff(handoffId)
        assertNull("No active send or handoff on epoch 1", sessionStore.openNewDraftDetachingInFlight())
        sessionStore.close()

        // 2. SubmitIdempotencyTracker isolates distinct NEW draft instances while reusing key on same instance retry.
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.updateText("same prompt")
        val snap1 = draftStore.captureSubmissionSnapshot(scope)
        val snap1Retry = draftStore.captureSubmissionSnapshot(scope)
        assertEquals(snap1.slotInstanceId, snap1Retry.slotInstanceId)

        val tracker = SubmitIdempotencyTracker()
        val fp1 = LogicalSubmitFingerprint(
            scope, 1L, NEW_CONVERSATION_DRAFT_KEY, WorkMode.AGENT, "same prompt", emptyList(),
            AgentSelectionPayload(model = "m1"), null, enqueue = false, deliver = null, lockEnv = false,
            newDraftSlotIdentity = "0:${snap1.slotInstanceId}",
        )
        val a1 = tracker.acquire(fp1)
        tracker.release(fp1, a1.idemKey, RunAdmissionOutcome.Failed(), a1.isIdenticalRetry)
        val a1Retry = tracker.acquire(fp1.copy(newDraftSlotIdentity = "0:${snap1Retry.slotInstanceId}"))
        assertEquals("Same NEW draft instance must reuse idemKey on retry", a1.idemKey, a1Retry.idemKey)
        tracker.release(fp1, a1Retry.idemKey, RunAdmissionOutcome.Failed(), a1Retry.isIdenticalRetry)

        draftStore.detachNewDraftSlot(scope, inflightNewDraftKey(0L))
        draftStore.updateText("same prompt")
        val snap2 = draftStore.captureSubmissionSnapshot(scope)
        assertNotEquals(snap1.slotInstanceId, snap2.slotInstanceId)
        val a2 = tracker.acquire(fp1.copy(newDraftSlotIdentity = "1:${snap2.slotInstanceId}"))
        assertNotEquals("Distinct NEW draft chat must mint fresh idemKey", a1.idemKey, a2.idemKey)
        draftStore.close()
    }

    @Test
    fun cacheMutationSeqFenceProtectsNewCachedFilesAndDeliveryPatchAdvancesRefreshSeq() = runBlocking {
        val slowGetStarted = CompletableDeferred<Unit>()
        val releaseSlowGet = CompletableDeferred<Unit>()
        val patchSlowGetStarted = CompletableDeferred<Unit>()
        val releasePatchSlowGet = CompletableDeferred<Unit>()
        val inboxCall = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> when (inboxCall.incrementAndGet()) {
                    1 -> jsonResponse("""{"items":[{"item":"it-settled","branch":"b1","key":"k-settled","deliver":"run_end","status":"queued","message":{"text":"old"}}]}""")
                    2 -> {
                        slowGetStarted.complete(Unit)
                        runBlocking { releaseSlowGet.await() }
                        jsonResponse("""{"items":[{"item":"it-settled","branch":"b1","key":"k-settled","deliver":"run_end","status":"delivered","message":{"text":"old"}}]}""")
                    }
                    3 -> jsonResponse("""{"items":[{"item":"it-patch","branch":"b1","key":"k-patch","deliver":"run_end","status":"queued","message":{"text":"patch me"}}]}""")
                    else -> {
                        patchSlowGetStarted.complete(Unit)
                        runBlocking { releasePatchSlowGet.await() }
                        jsonResponse("""{"items":[{"item":"it-patch","branch":"b1","key":"k-patch","deliver":"run_end","status":"queued","message":{"text":"patch me"}}]}""")
                    }
                }
                request.method == "PATCH" && request.path == "/api/inbox/it-patch/delivery" ->
                    jsonResponse("""{"item":"it-patch","branch":"b1","key":"k-patch","deliver":"next_call","status":"queued","message":{"text":"patch me"}}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val scope = ServerIdentityScope("srv", "u1")
        val persistence = QueuedFileCachePersistence(DraftPersistence(FakeSharedPreferences()))
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store.resetForScope(scope)
        val docSettled = DraftAttachment("doc-s", "s.pdf", "application/pdf", 10L, remoteRef = "u/s.pdf", storageKey = "u/s.pdf")
        store.cacheQueuedFileAttachments("k-settled", "it-settled", listOf(docSettled), branchId = "b1")
        assertTrue(store.openBranch("b1", treeId = "t1"))

        // Start slow inbox GET (#2), then cache & mark uncertain a brand-new file AFTER GET started.
        val slowGet = async(Dispatchers.Default) { store.refreshQueuedTurns() }
        withTimeout(5_000L) { slowGetStarted.await() }
        val docNew = DraftAttachment("doc-new", "new.pdf", "application/pdf", 42L, remoteRef = "u/new.pdf", storageKey = "u/new.pdf")
        store.cacheQueuedFileAttachments("k-new", null, listOf(docNew), branchId = "b1")
        store.markQueuedFileAttachmentsUncertain("k-new")

        releaseSlowGet.complete(Unit)
        assertTrue(slowGet.await())
        // Settled item MUST prune unconditionally, while k-new (mutationSeq > fetchStartCacheSeq) MUST survive!
        assertTrue(store.cachedQueuedFileAttachments("it-settled", "k-settled").isEmpty())
        assertEquals(listOf("doc-new"), store.cachedQueuedFileAttachments(null, "k-new").map { it.id })

        // Subsequent GET (#3) starts AFTER k-new was cached -> missing k-new now prunes cleanly.
        assertTrue(store.refreshQueuedTurns())
        assertTrue(store.cachedQueuedFileAttachments(null, "k-new").isEmpty())
        assertEquals(QueuedDeliveryMode.RUN_END, store.state.value.queuedTurns.single().mode)

        // Start slow GET (#4) returning RUN_END; PATCH succeeds with NEXT_CALL while GET #4 is in flight.
        val stalePatchGet = async(Dispatchers.Default) { store.refreshQueuedTurns() }
        withTimeout(5_000L) { patchSlowGetStarted.await() }
        assertTrue(store.updateQueuedTurnDelivery("it-patch", QueuedDeliveryMode.NEXT_CALL))
        assertEquals(QueuedDeliveryMode.NEXT_CALL, store.state.value.queuedTurns.single().mode)
        releasePatchSlowGet.complete(Unit)
        assertTrue(stalePatchGet.await())
        assertEquals("Stale GET must not revert delivery mode after PATCH", QueuedDeliveryMode.NEXT_CALL, store.state.value.queuedTurns.single().mode)
        store.close()
    }

    @Test
    fun recallEvaluatesTextAndAttachmentsIndependentlyAndDedupesByStorageKeyQuotedRefAndId() {
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)
        draftStore.loadDraft(scope, "b1")

        // 1. Ambiguous-timeout un-cleared draft: identical text + same storageKey/quotedRef (different local IDs) skip dupes, while missing doc restores.
        draftStore.updateText("  please review  ")
        val localImg = DraftAttachment("local-1", "a.png", "image/png", 10L, remoteRef = "u/a.png", storageKey = "u/a.png")
        val localQuoted = DraftAttachment("local-q", "q.png", "image/png", 10L, remoteRef = "attachment:/n1/0", quotedRef = "attachment:/n1/0")
        draftStore.addAttachment(localImg)
        draftStore.addAttachment(localQuoted)
        val recalledImgDup = DraftAttachment("it-1-img-0", "a.png", "image/png", 10L, remoteRef = "u/a.png", storageKey = "u/a.png")
        val recalledQuotedDup = DraftAttachment("it-1-img-1", "q.png", "image/png", 10L, remoteRef = "attachment:/n1/0", quotedRef = "attachment:/n1/0")
        val recalledMissingDoc = DraftAttachment("doc-miss", "spec.pdf", "application/pdf", 50L, remoteRef = "u/spec.pdf", storageKey = "u/spec.pdf")
        draftStore.restoreQueuedInputForBranch(scope, "b1", "please review", listOf(recalledImgDup, recalledQuotedDup, recalledMissingDoc))
        assertEquals("  please review  ", draftStore.state.value.text)
        assertEquals(listOf("doc-miss", "local-1", "local-q"), draftStore.state.value.attachments.map { it.id })

        // 2. Quoted un-cleared draft matches rendered outbound text -> skips text prepend while restoring missing attachment.
        draftStore.clearActiveDraft(scope)
        draftStore.setQuote("orig quote")
        draftStore.updateText("follow up")
        draftStore.restoreQueuedInputForBranch(scope, "b1", "> orig quote\n\nfollow up", listOf(recalledMissingDoc))
        assertEquals("follow up", draftStore.state.value.text)
        assertEquals(listOf("doc-miss"), draftStore.state.value.attachments.map { it.id })

        // 3. Edited text + intact attachment: prepends recalled text while still deduplicating attachment by storageKey.
        draftStore.updateText("extra note")
        draftStore.restoreQueuedInputForBranch(scope, "b1", "please review", listOf(recalledMissingDoc.copy(id = "other-id")))
        assertEquals("please review\nextra note", draftStore.state.value.text)
        assertEquals(listOf("doc-miss"), draftStore.state.value.attachments.map { it.id })

        // 4. File-only @/doc draft (empty text) dedupes recalled "@/doc" without creating "@/doc\n@/doc" on resend.
        draftStore.clearActiveDraft(scope)
        draftStore.appendSpaceReference("@/docs/spec.md")
        draftStore.restoreQueuedInputForBranch(scope, "b1", "@/docs/spec.md", emptyList())
        assertEquals("", draftStore.state.value.text)
        assertEquals(
            "@/docs/spec.md",
            formatDraftOutboundText(draftStore.state.value.text, draftStore.state.value.quotedMessagePreview, draftStore.state.value.quotedSpaceRefs),
        )
        draftStore.close()
    }

    @Test
    fun serverAutoQueuedRemovesOptimisticBubbleAndRegenerateReturnsNewBranchId() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") && request.method == "GET" ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse(
                    """{"items":[{"item":"it-auto","branch":"b1","key":"idem-auto","deliver":"run_end","status":"queued","message":{"text":"auto queued"}}]}""",
                )
                request.method == "POST" && request.path == "/api/branches/b1/messages" ->
                    jsonResponse("""{"tree":"t1","branch":"b1","run":"","item":"it-auto","queued":true}""")
                request.method == "POST" && request.path == "/api/branches/b1/regenerate" ->
                    jsonResponse("""{"tree":"t1","branch":"b2-regen","run":"run-2","queued":false}""")
                request.path.orEmpty().startsWith("/api/branches/b2-regen/events") ->
                    MockResponse().setResponseCode(200).setHeader("Content-Type", "text/event-stream")
                        .setBody("id: e1\ndata: {\"type\":\"RUN_FINISHED\",\"runId\":\"run-2\"}\n\n")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        assertTrue(store.openBranch("b1", treeId = "t1"))

        // Normal send (queue=false) auto-queued by server must immediately remove its optimistic user bubble.
        val outcome = store.sendMessageWithOutcome("auto queued", queue = false, idempotencyKey = "idem-auto")
        assertTrue(outcome is RunAdmissionOutcome.Accepted && outcome.result.queued)
        assertTrue("Optimistic bubble must be removed on server auto-queue", store.state.value.messages.isEmpty())
        assertEquals(listOf("it-auto"), store.state.value.queuedTurns.map { it.id })

        // Regenerate creating a sibling branch returns the new branchId and switches ChatSessionStore atomically.
        val pinBefore = store.captureBranchTarget()
        val newBranchId = store.regenerate(atNo = 1L, expectedBranch = pinBefore)
        assertEquals("b2-regen", newBranchId)
        assertEquals("b2-regen", store.state.value.branchId)
        assertNotEquals(pinBefore.generation, store.captureBranchTarget().generation)
        store.close()
    }

    @Test
    fun atomicNewDraftSettlementStripsSubmittedAttachmentsPreservesUploadHandlesAndHandlesBranchSwitch() {
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)

        // 1. Atomic slotHandle resolution under draftLock: Ctrl+N detaches A before settleSubmittedDraft runs;
        //    B stays untouched in NEW, A migrates only post-submit edits to br-a with submitted att-sub stripped!
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.updateText("Prompt A")
        val attSub = DraftAttachment("att-sub", "sub.pdf", "application/pdf", 10L, remoteRef = "u/sub.pdf", storageKey = "u/sub.pdf")
        val handleA = draftStore.addAttachmentToActiveSlot(scope, attSub)
        val snapA = draftStore.captureSubmissionSnapshot(scope)
        draftStore.updateText("Follow-up A")
        val attPost = DraftAttachment("att-post", "post.pdf", "application/pdf", 20L, remoteRef = "u/post.pdf", storageKey = "u/post.pdf")
        draftStore.addAttachmentToActiveSlot(scope, attPost)
        draftStore.detachNewDraftSlot(scope, inflightNewDraftKey(0L))
        draftStore.updateText("Active Chat B")

        val settlement = draftStore.settleSubmittedDraft(snapA, slotHandle = handleA, adoptedBranchId = "br-a", adoptIfChanged = true)
        assertTrue(settlement.wasDetached)
        assertFalse(settlement.adoptedActiveSlot)
        assertEquals("Active Chat B", draftStore.state.value.text)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, draftStore.state.value.activeBranchKey)
        draftStore.loadDraft(scope, "br-a")
        assertEquals("Follow-up A", draftStore.state.value.text)
        assertEquals(listOf("att-post"), draftStore.state.value.attachments.map { it.id })

        // 2. Ordinary branch switch NEW -> br-other during first-turn send still adopts post-submit edits to br-c!
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        draftStore.clearActiveDraft(scope)
        draftStore.updateText("First")
        val handleSwitch = draftStore.addAttachmentToActiveSlot(scope, attSub)
        val snapSwitch = draftStore.captureSubmissionSnapshot(scope)
        draftStore.updateText("Edited before switch")
        draftStore.addAttachmentToActiveSlot(scope, attPost)
        draftStore.loadDraft(scope, "br-other")
        draftStore.updateText("Other branch draft")
        val switchSettlement = draftStore.settleSubmittedDraft(snapSwitch, slotHandle = handleSwitch, adoptedBranchId = "br-c", adoptIfChanged = true)
        assertFalse(switchSettlement.wasDetached)
        assertFalse(switchSettlement.adoptedActiveSlot)
        assertEquals("Other branch draft", draftStore.state.value.text)
        draftStore.loadDraft(scope, "br-c")
        assertEquals("Edited before switch", draftStore.state.value.text)
        assertEquals(listOf("att-post"), draftStore.state.value.attachments.map { it.id })
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY)
        assertEquals("", draftStore.state.value.text)

        // 3. Failed detached recovery migrates live upload slotHandles back to NEW so in-flight uploads finish cleanly.
        draftStore.clearActiveDraft(scope)
        draftStore.updateText("Prompt Fail")
        val uploadingA = DraftAttachment("att-up-a", "up.png", "image/png", 10L, localUri = "file:///up.png", uploadProgress = 0.2f)
        val uploadHandleA = draftStore.addAttachmentToActiveSlot(scope, uploadingA)
        draftStore.detachNewDraftSlot(scope, inflightNewDraftKey(1L))
        val attB = DraftAttachment("att-b", "b.png", "image/png", 10L, remoteRef = "u/b.png", storageKey = "u/b.png")
        val handleB = draftStore.addAttachmentToActiveSlot(scope, attB)
        draftStore.recoverDetachedNewDraftIfNeeded(uploadHandleA)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, uploadHandleA.branchKey)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, handleB.branchKey)
        assertTrue(draftStore.updateAttachment(uploadHandleA, "att-up-a") { it.copy(uploadProgress = 1f, remoteRef = "u/up.png", storageKey = "u/up.png") })
        val recoveredA = draftStore.state.value.attachments.first { it.id == "att-up-a" }
        assertEquals("u/up.png", recoveredA.remoteRef)
        assertFalse(recoveredA.isUploading)
        assertEquals(setOf("att-up-a", "att-b"), draftStore.state.value.attachments.map { it.id }.toSet())
        draftStore.close()
    }

    @Test
    fun recallCapacityRetirementAndDeliveryPatchMergePreserveConcurrentGetItems() = runBlocking {
        // 1. Recall 4-image pre-DELETE capacity check & deduplication.
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()), persistDebounceMs = 0L)
        draftStore.loadDraft(scope, "b1")
        for (i in 1..4) {
            draftStore.addAttachment(DraftAttachment("img-$i", "$i.png", "image/png", 10L, remoteRef = "u/$i.png", storageKey = "u/$i.png"))
        }
        val catalog = AgentCatalogUiState(models = listOf(ModelCatalogEntry(id = "m1", name = "M1", maxImages = 4)))
        assertEquals(4, resolveRecallMaxImages(DraftUiState(selectedModelId = "m1"), catalog, null))
        val img5 = DraftAttachment("img-5", "5.png", "image/png", 10L, remoteRef = "u/5.png", storageKey = "u/5.png")
        val img4Dup = DraftAttachment("it-dup", "4.png", "image/png", 10L, remoteRef = "u/4.png", storageKey = "u/4.png")
        assertEquals(5, draftStore.mergedRecalledImageCount(scope, "b1", listOf(img5)))
        assertEquals(4, draftStore.mergedRecalledImageCount(scope, "b1", listOf(img4Dup)))
        draftStore.close()

        // 2. SubmitIdempotencyTracker retires recalled key so identical resend mints a fresh key.
        val tracker = SubmitIdempotencyTracker()
        val fp = LogicalSubmitFingerprint(
            scope, 1L, "b1", WorkMode.AGENT, "same", emptyList(),
            AgentSelectionPayload(model = "m1"), null, enqueue = true, deliver = QueuedDeliveryMode.RUN_END, lockEnv = false,
        )
        val first = tracker.acquire(fp)
        tracker.release(fp, first.idemKey, RunAdmissionOutcome.Failed(definitiveRejection = false), first.isIdenticalRetry)
        tracker.retireKey(scope, 1L, first.idemKey)
        val afterRecall = tracker.acquire(fp)
        assertNotEquals("Recalled key must be retired so resend mints fresh key", first.idemKey, afterRecall.idemKey)

        // 3. Delivery PATCH merges per-item mode override instead of discarding concurrent GET [A, B]!
        val getStarted = CompletableDeferred<Unit>()
        val releaseGet = CompletableDeferred<Unit>()
        val inboxCalls = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> when (inboxCalls.incrementAndGet()) {
                    1 -> jsonResponse("""{"items":[{"item":"it-a","branch":"b1","key":"k-a","deliver":"run_end","status":"queued","message":{"text":"A"}}]}""")
                    else -> {
                        getStarted.complete(Unit)
                        runBlocking { releaseGet.await() }
                        jsonResponse("""{"items":[{"item":"it-a","branch":"b1","key":"k-a","deliver":"run_end","status":"queued","message":{"text":"A"}},{"item":"it-b","branch":"b1","key":"k-b","deliver":"run_end","status":"queued","message":{"text":"B"}}]}""")
                    }
                }
                request.method == "PATCH" && request.path == "/api/inbox/it-a/delivery" ->
                    jsonResponse("""{"item":"it-a","branch":"b1","key":"k-a","deliver":"next_call","status":"queued","message":{"text":"A"}}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val sessionStore = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        assertTrue(sessionStore.openBranch("b1", treeId = "t1"))
        val concurrentGet = async(Dispatchers.Default) { sessionStore.refreshQueuedTurns() }
        withTimeout(5_000L) { getStarted.await() }
        assertTrue(sessionStore.updateQueuedTurnDelivery("it-a", QueuedDeliveryMode.NEXT_CALL))
        releaseGet.complete(Unit)
        assertTrue(concurrentGet.await())
        assertEquals(listOf("it-a", "it-b"), sessionStore.state.value.queuedTurns.map { it.id })
        assertEquals(QueuedDeliveryMode.NEXT_CALL, sessionStore.state.value.queuedTurns.first { it.id == "it-a" }.mode)
        assertEquals(QueuedDeliveryMode.RUN_END, sessionStore.state.value.queuedTurns.first { it.id == "it-b" }.mode)
        sessionStore.close()
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse().setResponseCode(code).setHeader("Content-Type", "application/json").setBody(body)
}
