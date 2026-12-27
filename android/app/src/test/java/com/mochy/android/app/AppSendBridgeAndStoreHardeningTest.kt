package com.mochy.android.app

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.ImageGenParams
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.isValidServerNodeId
import com.mochy.android.stores.DraftStore
import com.mochy.android.transport.api.buildOutboundMessageWire
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.domain.session.RoutingPolicy
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.CloudSpaceStore
import com.mochy.android.stores.ConversationListStore
import com.mochy.android.stores.ConversationMapStore
import com.mochy.android.stores.EnvironmentsStore
import com.mochy.android.stores.RunAdmissionOutcome
import com.mochy.android.stores.SessionPanelStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.TerminalSessionStore
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.GeneralSettingsDraft
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.WebSearchSettingsDraft
import com.mochy.android.transport.api.ActivityStreamClient
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.CloudSpaceClient
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.EnvironmentsClient
import com.mochy.android.transport.api.InboxTurnWire
import com.mochy.android.transport.api.SendTurnRequest
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.api.TerminalInboundEvent
import com.mochy.android.transport.api.TerminalSessionClient
import com.mochy.android.transport.api.toDomain
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.FakeSharedPreferences
import com.mochy.android.transport.local.LastConversationCache
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okio.ByteString.Companion.encodeUtf8
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class AppSendBridgeAndStoreHardeningTest {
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
    fun resolveForkTargetAlwaysEmitsExactlyOneMutuallyExclusiveCoordinate() {
        val validUuid = "11111111-2222-3333-4444-555555555555"
        val messages = listOf(
            ChatMessage(id = validUuid, branchId = "b1", role = MessageRole.USER, seqNo = 1L),
            ChatMessage(id = "non-uuid-id", branchId = "b1", role = MessageRole.ASSISTANT, seqNo = 2L),
        )

        // Message fork passing both nodeId and positive seqNo selects strictly fromNo.
        val bothPassed = resolveForkTarget(validUuid, 2L, fromRoot = false, branchMessages = messages)!!
        assertNull(bothPassed.fromNodeId)
        assertEquals(2L, bothPassed.fromNo)
        assertFalse(bothPassed.fromRoot)

        // Editing the first user message (parentNo = 0) selects strictly fromRoot.
        val editFirst = resolveForkTarget("synthetic-parent", 0L, fromRoot = false, branchMessages = messages)!!
        assertNull(editFirst.fromNodeId)
        assertNull(editFirst.fromNo)
        assertTrue(editFirst.fromRoot)

        // Map node fork passing only a valid UUID selects strictly fromNodeId.
        val mapNode = resolveForkTarget(validUuid, null, fromRoot = false, branchMessages = messages)!!
        assertEquals(validUuid, mapNode.fromNodeId)
        assertNull(mapNode.fromNo)
        assertFalse(mapNode.fromRoot)

        // Explicit invalid fromNodeId (e.g. optimistic local-* ID or malformed path) MUST NOT fall back to lastSeqNo.
        assertNull(resolveForkTarget("local-optimistic-1", null, fromRoot = false, branchMessages = messages))
        assertNull(resolveForkTarget("bad/node", null, fromRoot = false, branchMessages = messages))

        // Panel branch fork passing null/null falls back to the branch's latest seqNo (2L).
        val panelBranch = resolveForkTarget(null, null, fromRoot = false, branchMessages = messages)!!
        assertNull(panelBranch.fromNodeId)
        assertEquals(2L, panelBranch.fromNo)
        assertFalse(panelBranch.fromRoot)

        // Empty branch panel fork falls back to fromRoot.
        val emptyBranch = resolveForkTarget(null, null, fromRoot = false, branchMessages = emptyList())!!
        assertTrue(emptyBranch.fromRoot)
        assertNull(emptyBranch.fromNodeId)
        assertNull(emptyBranch.fromNo)
    }

    @Test
    fun chatBranchClientForkEnforcesStrictMutualExclusivityInPayload() = runTest {
        val client = ChatBranchClient(httpClient, SSEClient(httpClient))
        val req = SendTurnRequest(idempotencyKey = "k1", content = "forked")

        // Reject 0 coordinates and 2 coordinates before hitting network.
        try {
            client.forkAndSend("t1", req)
            fail("Expected IllegalArgumentException for 0 fork targets")
        } catch (expected: IllegalArgumentException) {
            assertTrue(expected.message.orEmpty().contains("exactly one"))
        }
        try {
            client.forkAndSend("t1", req, fromNodeId = "11111111-2222-3333-4444-555555555555", fromNo = 3L)
            fail("Expected IllegalArgumentException for 2 fork targets")
        } catch (expected: IllegalArgumentException) {
            assertTrue(expected.message.orEmpty().contains("exactly one"))
        }
        assertEquals(0, server.requestCount)

        // Single valid from_no emits ONLY from_no in JSON wire body.
        server.enqueue(jsonResponse("""{"run":"r1","exec":"e1","tree":"t1","branch":"b2"}"""))
        val res = client.forkAndSend("t1", req, fromNo = 4L)
        assertEquals("b2", res.branchId)
        val recorded = server.takeRequest()
        val obj = Json.parseToJsonElement(recorded.body.readUtf8()).jsonObject
        assertEquals("4", obj["from_no"]?.toString())
        assertFalse("from" in obj)
        assertFalse("from_root" in obj)
    }

    @Test
    fun conversationListDeleteSurvivesCallerCancellationAndRemovesFromSearchResults() = runBlocking {
        val deletedDeferred = CompletableDeferred<String>()
        val deleteStarted = CompletableDeferred<Unit>()
        val releaseDelete = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/activity/search") ->
                    jsonResponse("""{"branches":[{"id":"br_del","tree_id":"t1","title":"To Delete"},{"id":"br_keep","tree_id":"t2","title":"Keep"}]}""")
                request.method == "DELETE" && request.path == "/api/branches/br_del" -> {
                    deleteStarted.complete(Unit)
                    runBlocking { releaseDelete.await() }
                    MockResponse().setResponseCode(204)
                }
                else -> MockResponse().setResponseCode(200).setBody("""{"items":[]}""")
            }
        }
        val store = ConversationListStore(
            activityClient = ActivityStreamClient(httpClient, SSEClient(httpClient)),
            lastCache = LastConversationCache(FakeSharedPreferences()),
            dispatcher = Dispatchers.Default,
            onBranchDeleted = { deletedDeferred.complete(it) },
        )

        store.setSearchQuery("Delete")?.join()
        assertEquals(listOf("br_del", "br_keep"), store.state.value.searchResults.map { it.id })

        // Launch delete from a short-lived UI coroutine and cancel the UI caller while HTTP DELETE is in flight.
        val callerJob = launch(Dispatchers.Default) { store.deleteBranch("br_del") }
        withTimeout(5_000L) { deleteStarted.await() }
        callerJob.cancelAndJoin()
        releaseDelete.complete(Unit)

        // Store-owned deletion coroutine must complete and fire the epoch-fenced callback.
        assertEquals("br_del", withTimeout(5_000L) { deletedDeferred.await() })
        assertEquals(listOf("br_keep"), store.state.value.searchResults.map { it.id })
        store.close()
    }

    @Test
    fun sessionPanelOpenSurvivesCallerCancellationWithoutPermanentSpinner() = runBlocking {
        val treeStarted = CompletableDeferred<Unit>()
        val releaseTree = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().contains("/tree") -> {
                    treeStarted.complete(Unit)
                    runBlocking { releaseTree.await() }
                    jsonResponse("""{"tree_id":"t1","branches":[]}""")
                }
                request.path.orEmpty().contains("/tasks") ->
                    jsonResponse("""{"tasks":[],"subagents":[]}""")
                request.path.orEmpty().contains("/files") ->
                    jsonResponse("""{"files":[]}""")
                request.path.orEmpty().contains("/monitors") ->
                    jsonResponse("""{"monitors":[]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SessionPanelStore(
            resourcesClient = SessionResourcesClient(httpClient),
            treeClient = ConversationTreeClient(httpClient),
            dispatcher = Dispatchers.Default,
        )

        val callerJob = launch(Dispatchers.Default) { store.open(treeId = "t1", branchId = "b1") }
        withTimeout(5_000L) { treeStarted.await() }
        callerJob.cancelAndJoin()
        releaseTree.complete(Unit)

        val settled = withTimeout(5_000L) { store.state.first { it.isOpen && !it.isLoading } }
        assertEquals("t1", settled.boundTreeId)
        assertEquals("b1", settled.boundBranchId)
        assertNull(settled.errorMessage)
        store.close()
    }

    @Test
    fun environmentsStoreIgnoresStaleDirectoryListingAfterEnvSwitch() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().contains("/environments/env-a/files") ->
                    jsonResponse("""{"current_path":"/a","entries":[{"name":"a.txt","path":"/a/a.txt","is_dir":false}]}""")
                        .setBodyDelay(80, TimeUnit.MILLISECONDS)
                request.path.orEmpty().contains("/environments/env-b/files") ->
                    jsonResponse("""{"current_path":"/b","entries":[{"name":"b.txt","path":"/b/b.txt","is_dir":false}]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = EnvironmentsStore(EnvironmentsClient(httpClient), StandardTestDispatcher(testScheduler))
        store.selectEnvironment("env-a")
        val jobA = store.browseRemoteFiles("env-a", "/a")
        testScheduler.runCurrent()

        store.selectEnvironment("env-b")
        val jobB = store.browseRemoteFiles("env-b", "/b")
        jobB.join()
        jobA.join()

        assertEquals("env-b", store.state.value.selectedEnvironmentId)
        assertEquals("/b", store.state.value.remotePath)
        assertEquals(listOf("b.txt"), store.state.value.remoteFiles.map { it.name })
        store.close()
    }

    @Test
    fun terminalSendReturnsFalseWithExplicitErrorWhenDisconnected() {
        val store = TerminalSessionStore(TerminalSessionClient(httpClient))
        store.toggleCtrl()
        assertFalse(store.sendText("c"))
        assertTrue("Latched modifier should remain intact on disconnected send", store.state.value.ctrlLatched)
        assertNotNull(store.state.value.errorMessage)
        store.clearError()
        assertNull(store.state.value.errorMessage)
        assertFalse(store.sendRawBytes(byteArrayOf(0x0D)))
        assertNotNull(store.state.value.errorMessage)
        store.close()
    }

    @Test
    fun settingsStoreRetainsInMemoryDraftsAcrossLayoutAndClearsOnDiscardOrScopeReset() {
        val store = SettingsStore(SettingsAdminClient(httpClient))
        val genDraft = GeneralSettingsDraft("120", "5", "30", "auto")
        val webDraft = WebSearchSettingsDraft(
            method = "provider", model = "", provider = "tavily",
            fetchMethod = "auto", fetchProvider = "", apiKeyInputs = mapOf("tavily" to "tvly-secret"),
        )
        store.updateGeneralDraft(genDraft)
        store.updateWebSearchDraft(webDraft)
        store.markDirty(true)

        assertEquals(genDraft, store.state.value.generalDraft)
        assertEquals(webDraft, store.state.value.webSearchDraft)
        assertTrue(store.state.value.isDirty)
        assertEquals(0L, store.state.value.discardSeq)

        store.requestDiscardAllDrafts()
        assertNull(store.state.value.generalDraft)
        assertNull(store.state.value.webSearchDraft)
        assertFalse(store.state.value.isDirty)
        assertEquals(1L, store.state.value.discardSeq)

        store.updateGeneralDraft(genDraft)
        store.resetForScope(ServerIdentityScope("s2", "u2"))
        assertNull(store.state.value.generalDraft)
        assertEquals(0L, store.state.value.discardSeq)
        store.close()
    }

    @Test
    fun settingsStoreLiveRouteEditorDraftsLoadFlagsAndVersionedSaves() = runBlocking {
        val policyStarted = CompletableDeferred<Unit>()
        val releasePolicy = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/auth/userinfo" ->
                    jsonResponse("""{"sub":"u1","name":"Alice"}""")
                request.method == "GET" && request.path == "/api/routing-policy" ->
                    jsonResponse("""{"sticky_ttl_sec":60,"slow_ttft_sec":5,"first_frame_sec":20,"slow_action":"auto"}""")
                request.method == "PUT" && request.path == "/api/routing-policy" -> {
                    policyStarted.complete(Unit)
                    runBlocking { releasePolicy.await() }
                    jsonResponse("""{"sticky_ttl_sec":120,"slow_ttft_sec":5,"first_frame_sec":20,"slow_action":"auto"}""")
                }
                request.method == "GET" && request.path == "/api/tools/web-settings" ->
                    jsonResponse("""{"method":"auto","provider":"","fetch_method":"auto","fetch_provider":"","keys":{}}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        assertFalse(store.state.value.hasLoadedAccountPolicy)
        assertFalse(store.state.value.hasLoadedWebSearch)

        store.loadAccountAndPreferences().join()
        store.loadWebSearch().join()
        assertTrue(store.state.value.hasLoadedAccountPolicy)
        assertTrue(store.state.value.hasLoadedWebSearch)

        // In-memory route and channel draft with API key survive layout transitions and clear on scope reset.
        store.setActiveSectionSlug("channels")
        store.setActiveEditorKey("channel:new")
        store.putEditorDraft("channel:new", SettingsChannelDraft(routeKey = "channel:new", nameInput = "MyGW", apiKeyInput = "sk-mem-only"))
        assertEquals("channels", store.state.value.activeSectionSlug)
        assertEquals("channel:new", store.state.value.activeEditorKey)
        assertEquals("sk-mem-only", (store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft).apiKeyInput)

        // Mid-save draft mutation bumps draftRevision so completing the older save preserves newer dirty state.
        store.updateGeneralDraft(GeneralSettingsDraft("120", "5", "20", "auto"))
        store.markDirty(true)
        val submittedRev = store.state.value.draftRevision
        val saveJob = store.updateRoutingPolicy(RoutingPolicy(stickyTtlSec = 120), submittedDraftRevision = submittedRev)
        withTimeout(5_000L) { policyStarted.await() }
        store.updateGeneralDraft(GeneralSettingsDraft("240", "5", "20", "auto"))
        releasePolicy.complete(Unit)
        saveJob.join()

        assertTrue("Newer edit during save must keep isDirty=true", store.state.value.isDirty)
        assertEquals("240", store.state.value.generalDraft?.stickyTtlText)

        store.resetForScope(ServerIdentityScope("s-other", "u-other"))
        assertNull(store.state.value.activeSectionSlug)
        assertNull(store.state.value.activeEditorKey)
        assertTrue(store.state.value.editorDrafts.isEmpty())
        assertFalse(store.state.value.hasLoadedAccountPolicy)
        assertFalse(store.state.value.hasLoadedWebSearch)
        store.close()
    }

    @Test
    fun chatBranchWireParentNoAndTreeClientHeadNodeIdArePopulated() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when (request.path) {
                "/api/branches/b1/messages" -> jsonResponse(
                    """
                    {
                      "branch_id": "b1",
                      "tree_id": "t1",
                      "more": false,
                      "messages": [
                        {"no":1,"parent_no":0,"branch_id":"b1","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hi"}]}},
                        {"no":2,"parent_no":1,"branch_id":"b1","node":{"id":"n2","role":"assistant","parts":[{"t":"text","text":"yo"}]}}
                      ]
                    }
                    """.trimIndent(),
                )
                "/api/trees/t1/messages" -> jsonResponse(
                    """{"tree_id":"t1","branches":[{"branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","node":{"id":"11111111-2222-3333-4444-555555555555","role":"user","parts":[{"type":"text","text":"hi"}]}}]}]}""",
                )
                "/api/trees/t1/map" -> jsonResponse(
                    """{"tree":"t1","root":"b1","branches":[{"id":"b1","head":1,"leaf":"11111111-2222-3333-4444-555555555555"},{"id":"b-empty","head":0}],"leaves":["b1"]}""",
                )
                else -> MockResponse().setResponseCode(404)
            }
        }
        val branchClient = ChatBranchClient(httpClient, SSEClient(httpClient))
        val window = branchClient.loadMessages("b1")
        assertEquals(0L, window.messages[0].parentNo)
        assertEquals(1L, window.messages[1].parentNo)

        val treeClient = ConversationTreeClient(httpClient)
        val snap = treeClient.fetchConversationTree("t1")
        val b1 = snap.branches.first { it.id == "b1" }
        val bEmpty = snap.branches.first { it.id == "b-empty" }
        assertEquals("11111111-2222-3333-4444-555555555555", b1.headNodeId)
        assertEquals(true, b1.hasMessages)
        assertNull(bEmpty.headNodeId)
        assertEquals(false, bEmpty.hasMessages)
    }

    @Test
    fun chatSessionStoreSharesAdmissionLockBetweenSendAndFork() = runBlocking {
        val forkStarted = CompletableDeferred<Unit>()
        val releaseFork = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") && request.method == "GET" ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse("""{"items":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path == "/api/trees/t1/fork" -> {
                    forkStarted.complete(Unit)
                    runBlocking { releaseFork.await() }
                    jsonResponse("""{"run":"r2","exec":"e2","tree":"t1","branch":"b2"}""")
                }
                request.path.orEmpty().startsWith("/api/branches/b2/events") ->
                    MockResponse().setResponseCode(200).setHeader("Content-Type", "text/event-stream").setBody("")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        assertTrue(store.openBranch("b1", treeId = "t1"))

        val forkDef = async(Dispatchers.Default) { store.forkAndSend(content = "forked", fromRoot = true, idempotencyKey = "fk-1") }
        withTimeout(5_000L) { forkStarted.await() }
        assertTrue(store.isForkSubmitting.value)
        assertTrue(store.sendInFlight.value)

        // Normal non-queued send on the same branch is rejected while fork is in flight.
        val concurrentSend = store.sendMessageWithOutcome(content = "normal")
        assertEquals(RunAdmissionOutcome.Duplicate, concurrentSend)

        releaseFork.complete(Unit)
        assertEquals("b2", forkDef.await()?.branchId)
        assertFalse(store.isForkSubmitting.value)
        store.close()
    }

    @Test
    fun environmentsStoreAtomicTransitionClearsStaleDetailsOnAutoSwitchAndPreservesOnSameId() = runTest {
        var catalogRound = 0
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path == "/api/environments" -> {
                    catalogRound++
                    if (catalogRound == 1) {
                        jsonResponse("""[{"id":"sb-1","world_id":"w-1","kind":"container","name":"Env1","state":"running"},{"id":"sb-2","world_id":"w-2","kind":"container","name":"Env2","state":"running"}]""")
                    } else {
                        jsonResponse("""[{"id":"sb-2","world_id":"w-2","kind":"container","name":"Env2","state":"running"}]""")
                    }
                }
                request.path.orEmpty().contains("/environments/w-1/files") ->
                    jsonResponse("""{"current_path":"/work","entries":[{"name":"one.txt","path":"/work/one.txt","is_dir":false}]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = EnvironmentsStore(EnvironmentsClient(httpClient), StandardTestDispatcher(testScheduler))
        store.refreshCatalog().join()
        assertEquals("w-1", store.state.value.selectedEnvironmentId)
        store.browseRemoteFiles("w-1", "/work").join()
        assertEquals(listOf("one.txt"), store.state.value.remoteFiles.map { it.name })
        val genBeforeSameSelect = store.state.value.detailGeneration

        // Re-selecting the same environment ID must be non-destructive.
        store.selectEnvironment("w-1")
        assertEquals(listOf("one.txt"), store.state.value.remoteFiles.map { it.name })
        assertEquals(genBeforeSameSelect, store.state.value.detailGeneration)

        // Automatic fallback when w-1 disappears clears remote files, resets path to w-2's root, and bumps detailGeneration.
        store.refreshCatalog().join()
        assertEquals("w-2", store.state.value.selectedEnvironmentId)
        assertTrue(store.state.value.remoteFiles.isEmpty())
        assertEquals("/tmp/work", store.state.value.remotePath)
        assertTrue(store.state.value.detailGeneration > genBeforeSameSelect)
        store.close()
    }

    @Test
    fun conversationListSingleBranchRollbackPreservesOtherBranchesAndMapLoadClearsSpinner() = runBlocking {
        val deleteStarted = CompletableDeferred<Unit>()
        val releaseDelete = CompletableDeferred<Unit>()
        val mapStarted = CompletableDeferred<Unit>()
        val releaseMap = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/activity/list") -> jsonResponse(
                    """{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"One"},{"branch_id":"b2","tree_id":"t1","title":"Two"}]}}}""",
                )
                request.method == "DELETE" && request.path == "/api/branches/b1" -> {
                    deleteStarted.complete(Unit)
                    runBlocking { releaseDelete.await() }
                    MockResponse().setResponseCode(500).setBody("""{"error":"fail"}""")
                }
                request.method == "DELETE" && request.path == "/api/branches/b2" -> MockResponse().setResponseCode(204)
                request.path == "/api/trees/t1/messages" -> {
                    mapStarted.complete(Unit)
                    runBlocking { releaseMap.await() }
                    jsonResponse("""{"tree_id":"t1","branches":[]}""")
                }
                request.path == "/api/trees/t1/map" -> jsonResponse("""{"tree":"t1","root":"b1","branches":[{"id":"b1","head":0}],"leaves":["b1"]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val listStore = ConversationListStore(
            activityClient = ActivityStreamClient(httpClient, SSEClient(httpClient)),
            lastCache = LastConversationCache(FakeSharedPreferences()),
            dispatcher = Dispatchers.Default,
        )
        listStore.refresh()
        val failDelete = listStore.deleteBranchAsync("b1")
        withTimeout(5_000L) { deleteStarted.await() }
        assertTrue(listStore.deleteBranch("b2"))
        releaseDelete.complete(Unit)
        failDelete.join()
        // Failing b1 rollback must restore ONLY b1 and must NOT resurrect deleted b2.
        assertEquals(listOf("b1"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id })
        listStore.close()

        // ConversationMapStore load survives caller cancellation and never leaves isLoading stuck.
        val mapStore = ConversationMapStore(ConversationTreeClient(httpClient), Dispatchers.Default)
        val caller = launch(Dispatchers.Default) { mapStore.loadMap("t1") }
        withTimeout(5_000L) { mapStarted.await() }
        caller.cancelAndJoin()
        releaseMap.complete(Unit)
        val settled = withTimeout(5_000L) { mapStore.state.first { it.isOpen && !it.isLoading } }
        assertEquals("t1", settled.treeId)
        mapStore.close()
    }

    @Test
    fun terminalSessionClientUnboundedBufferNeverDropsExitOrClosedUnderBurst() = runBlocking {
        val burstCount = 200
        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        repeat(burstCount) { i -> webSocket.send("line-$i\n".encodeUtf8()) }
                        webSocket.send("""{"type":"exit","exitCode":0}""")
                        webSocket.close(1000, "done")
                    }
                },
            ),
        )
        val client = TerminalSessionClient(httpClient)
        val events = withTimeout(10_000L) { client.connect(envId = "w1", cols = 80, rows = 24).toList() }
        val outputCount = events.count { it is TerminalInboundEvent.OutputBytes }
        assertEquals(burstCount, outputCount)
        assertTrue(events.any { it is TerminalInboundEvent.Exit && it.code == 0 })
        assertTrue(events.any { it is TerminalInboundEvent.Closed })
    }

    @Test
    fun backendHexNodeIdsCanonicalInboxDecodingAndForkIdempotencyWorkCorrectly() {
        val hexNodeId = "n0123456789abcdef0123456789ABCDEF"
        val uuidNodeId = "550e8400-e29b-41d4-a716-446655440000"
        val inboxNodeId = "in-item_42"
        assertTrue(isValidServerNodeId(hexNodeId))
        assertTrue(isValidServerNodeId(uuidNodeId))
        assertTrue(isValidServerNodeId(inboxNodeId))
        assertFalse(isValidServerNodeId("local-123"))
        assertFalse(isValidServerNodeId("optimistic_1"))
        assertEquals(hexNodeId, resolveForkTarget(hexNodeId, null, false, emptyList())?.fromNodeId)
        assertEquals(inboxNodeId, resolveForkTarget(inboxNodeId, null, false, emptyList())?.fromNodeId)

        // Canonical inbox TurnView preserves inline base64 images as data URIs and re-encodes them via "data" (not "key").
        val canonicalJson = Json.parseToJsonElement(
            """{"text":"follow up","images":[{"key":"uploads/a.png","url":"https://cdn.example/a.png","mime_type":"image/png","quoted_ref":"attachment:/a.png"},{"data":"iVBORw0KGgo=","mime_type":"image/png"}]}""",
        ).jsonObject
        val decoded = InboxTurnWire(item = "it-1", branch = "br-1", deliver = "next_call", status = "queued", message = canonicalJson).toDomain()
        assertEquals("follow up", decoded.text)
        assertFalse(decoded.hasUnrestorableAttachments)
        assertEquals(2, decoded.attachments.size)
        assertEquals("uploads/a.png", decoded.attachments[0].remoteRef)
        assertEquals("data:image/png;base64,iVBORw0KGgo=", decoded.attachments[1].remoteRef)
        val outbound = buildOutboundMessageWire("follow up", buildOutboundParts("follow up", listOf(decoded.attachments[1])))
        val inlineImgWire = outbound.parts?.first { it["t"]?.toString() == "\"image\"" }
        assertEquals("\"iVBORw0KGgo=\"", inlineImgWire?.get("data")?.toString())
        assertNull(inlineImgWire?.get("key"))

        // Unrestorable image attachment flags hasUnrestorableAttachments = true so recall refuses destructive DELETE.
        val brokenJson = Json.parseToJsonElement("""{"text":"keep me","images":[{"mime_type":"image/png"}]}""").jsonObject
        val brokenTurn = InboxTurnWire(item = "it-2", branch = "br-1", deliver = "run_end", status = "queued", message = brokenJson).toDomain()
        assertTrue(brokenTurn.hasUnrestorableAttachments)

        // Fork idempotency tracker reuses key on identical failed retry and mints fresh key on edited retry.
        val scope = ServerIdentityScope("srv", "u")
        val tracker = SubmitIdempotencyTracker()
        val fpA = ForkSubmitFingerprint(scope, 1L, "br-1", hexNodeId, null, false, "first try", emptyList(), AgentSelectionPayload(model = "m1"), null)
        val first = tracker.acquire(fpA)
        tracker.release(fpA, first.idemKey, RunAdmissionOutcome.Failed(), first.isIdenticalRetry)
        val retrySame = tracker.acquire(fpA)
        assertEquals(first.idemKey, retrySame.idemKey)
        assertTrue(retrySame.isIdenticalRetry)
        val fpEdited = fpA.copy(content = "edited retry")
        val retryEdited = tracker.acquire(fpEdited)
        assertFalse(retryEdited.isIdenticalRetry)
        assertTrue(retryEdited.idemKey != first.idemKey)
        val fpWithParts = fpA.copy(parts = listOf(MessagePart.Text("first try")))
        assertTrue(tracker.acquire(fpWithParts).idemKey != first.idemKey)
    }

    @Test
    fun mapPostLayoutCloseGuardDeferredCancellationListPendingDeleteFilterAndCloudEnvCallbacks() = runBlocking {
        val mapFetched = CompletableDeferred<Unit>()
        val releaseMap = CompletableDeferred<Unit>()
        val deleteStarted = CompletableDeferred<Unit>()
        val releaseDelete = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path == "/api/trees/t-race/messages" -> {
                    mapFetched.complete(Unit)
                    runBlocking { releaseMap.await() }
                    jsonResponse("""{"tree_id":"t-race","branches":[]}""")
                }
                request.path == "/api/trees/t-race/map" -> jsonResponse("""{"tree":"t-race","root":"b1","branches":[{"id":"b1","head":0}],"leaves":["b1"]}""")
                request.path.orEmpty().startsWith("/api/activity/list") ->
                    jsonResponse("""{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"Keep"},{"branch_id":"b2","tree_id":"t1","title":"FailDel"}]}}}""")
                request.method == "DELETE" && request.path == "/api/branches/b2" -> {
                    deleteStarted.complete(Unit)
                    runBlocking { releaseDelete.await() }
                    MockResponse().setResponseCode(500).setBody("""{"error":"boom"}""")
                }
                request.method == "DELETE" && request.path == "/api/machines/m-1" -> MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }

        // Closing map while fetch/layout is in flight never reopens map and unblocks loadMap() waiter cleanly.
        val mapStore = ConversationMapStore(ConversationTreeClient(httpClient), Dispatchers.Default)
        val mapWaiter = async(Dispatchers.Default) { mapStore.loadMap("t-race") }
        withTimeout(5_000L) { mapFetched.await() }
        mapStore.closeMap()
        releaseMap.complete(Unit)
        assertFalse(withTimeout(5_000L) { mapWaiter.await() })
        assertFalse(mapStore.state.value.isOpen)
        mapStore.close()

        // Closed SessionPanelStore unblocks refresh() waiter immediately via Job cancellation propagation.
        val panelStore = SessionPanelStore(SessionResourcesClient(httpClient), ConversationTreeClient(httpClient), Dispatchers.Default)
        panelStore.close()
        assertFalse(withTimeout(5_000L) { panelStore.refresh("t-race", "b1") })

        // ConversationListStore filters pendingDeleteIds during concurrent refresh and persists rollback to cache.
        val prefs = FakeSharedPreferences()
        val cache = LastConversationCache(prefs)
        val scope = ServerIdentityScope("srv", "u")
        val listStore = ConversationListStore(ActivityStreamClient(httpClient, SSEClient(httpClient)), cache, Dispatchers.Default)
        listStore.restoreFromCache(scope)
        listStore.refresh()
        val delJob = listStore.deleteBranchAsync("b2")
        withTimeout(5_000L) { deleteStarted.await() }
        // Concurrent refresh while b2 delete is in flight must keep b2 hidden.
        listStore.refresh()
        assertEquals(listOf("b1"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id })
        // Rollback on 500 restores b2 AND persists reconciled list back to cache.
        releaseDelete.complete(Unit)
        delJob.join()
        assertEquals(setOf("b1", "b2"), cache.loadSnapshot(scope).conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.close()

        // CloudSpaceStore retains and clears pendingModalDraft across scope resets.
        val cloudStore = CloudSpaceStore(CloudSpaceClient(httpClient), Dispatchers.Default)
        cloudStore.setPendingModalDraft(CloudSpaceModalDraft.NewFolder(nameInput = "docs"))
        assertTrue(cloudStore.state.value.pendingModalDraft is CloudSpaceModalDraft.NewFolder)
        cloudStore.resetForScope(scope)
        assertNull(cloudStore.state.value.pendingModalDraft)
        cloudStore.close()

        // EnvironmentsStore invokes onEnvironmentRemoved callback on unpairMachine success.
        val removed = mutableListOf<String>()
        val envStore = EnvironmentsStore(EnvironmentsClient(httpClient), Dispatchers.Default) { removed += it }
        envStore.unpairMachine("m-1").join()
        assertEquals(listOf("m-1"), removed)
        envStore.close()
    }

    @Test
    fun confirmedDeletedIdsPreventStaleRefreshResurrectionAndMapRetainsLayoutDuringCloseAnimation() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/activity/list") ->
                    jsonResponse("""{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"Keep"},{"branch_id":"b2","tree_id":"t1","title":"Gone"}]}}}""")
                request.method == "DELETE" && request.path == "/api/branches/b2" -> MockResponse().setResponseCode(204)
                request.path == "/api/trees/t-map/messages" ->
                    jsonResponse("""{"tree_id":"t-map","branches":[{"branch_id":"b1","messages":[{"no":1,"parent_no":0,"branch_id":"b1","node":{"id":"n1","role":"user","parts":[{"t":"text","text":"hello"}]}}]}]}""")
                request.path == "/api/trees/t-map/map" ->
                    jsonResponse("""{"tree":"t-map","root":"b1","branches":[{"id":"b1","head":1,"leaf":"n1"}],"leaves":["b1"]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val listStore = ConversationListStore(
            ActivityStreamClient(httpClient, SSEClient(httpClient)),
            LastConversationCache(FakeSharedPreferences()),
            Dispatchers.Default,
        )
        listStore.refresh()
        assertTrue(listStore.deleteBranch("b2"))
        // Subsequent stale refresh still returning b2 must never resurrect b2.
        listStore.refresh()
        assertEquals(listOf("b1"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id })
        // Scope reset clears confirmedDeletedIds.
        listStore.resetForScope(ServerIdentityScope("srv", "u2"))
        listStore.refresh()
        assertEquals(setOf("b1", "b2"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.close()

        // ConversationMapStore preserves camera across layout and retains last non-null layout during close animation.
        val mapStore = ConversationMapStore(ConversationTreeClient(httpClient), Dispatchers.Default)
        assertTrue(mapStore.loadMap("t-map"))
        assertNotNull(mapStore.state.value.layout)
        mapStore.updateCameraSnapshot("t-map", 42f, -18f, 1.35f)
        assertEquals(1.35f, mapStore.cameraSnapshotFor("t-map")?.zoom ?: 0f, 0.001f)
        mapStore.closeMap()
        assertFalse(mapStore.state.value.isOpen)
        assertNotNull("Layout must remain non-null during close animation", mapStore.state.value.layout)
        mapStore.clearAfterCloseAnimation()
        assertNull(mapStore.state.value.layout)
        mapStore.close()
    }

    @Test
    fun openNewDraftPreservesAccountQueuedFileCacheAndStaleAdmittedClearsOriginDraft() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "DELETE" && request.path == "/api/inbox/it-acc" -> MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }
        val sessionStore = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        val doc = DraftAttachment("d1", "plan.pdf", "application/pdf", 128L, remoteRef = "u/o1/plan.pdf", storageKey = "u/o1/plan.pdf")
        sessionStore.cacheQueuedFileAttachments("idem-1", "it-other", listOf(doc))
        assertTrue(sessionStore.withdrawQueuedTurn("it-acc"))

        // openNewDraft() resets active branch UI WITHOUT wiping account-scoped queued file cache or recall tombstones.
        sessionStore.openNewDraft()
        assertNull(sessionStore.state.value.branchId)
        assertEquals(listOf("d1"), sessionStore.cachedQueuedFileAttachments("it-other", "idem-1").map { it.id })
        assertNull(sessionStore.reconcileQueuedTurn(QueuedTurn(id = "it-acc", branchId = "b1", text = "already recalled")))

        // resetForScope() DOES wipe account-scoped caches and tombstones.
        sessionStore.resetForScope(ServerIdentityScope("srv", "u2"))
        assertTrue(sessionStore.cachedQueuedFileAttachments("it-other", "idem-1").isEmpty())
        assertNotNull(sessionStore.reconcileQueuedTurn(QueuedTurn(id = "it-acc", branchId = "b1", text = "fresh scope")))
        sessionStore.close()

        // Stale(admitted = true) clears origin branch's submitted draft snapshot while preserving metadata,
        // and openNewDraft (advanceVersion = true) prevents stale first-turn send from clearing or adopting NEW.
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()))
        draftStore.loadDraft(scope, "br-origin")
        draftStore.setImageGenParams(ImageGenParams(aspectRatio = "16:9")); draftStore.enterShareSelection(setOf("m1"))
        draftStore.setQuote("quoted line"); draftStore.updateText("queued while switching")
        val snap = draftStore.captureSubmissionSnapshot(scope)
        draftStore.loadDraft(scope, "br-other"); draftStore.updateText("other branch text")
        draftStore.clearSubmittedDraftIfUnchanged(snap, adoptedBranchId = null, adoptIfChanged = false)
        assertEquals("other branch text", draftStore.state.value.text)
        draftStore.loadDraft(scope, "br-origin")
        assertEquals("", draftStore.state.value.text); assertNull(draftStore.state.value.quotedMessagePreview)
        assertEquals("16:9", draftStore.state.value.imageGenParams.aspectRatio); assertTrue(draftStore.state.value.shareSelectionMode)
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY); draftStore.updateText("first turn")
        val newSnap = draftStore.captureSubmissionSnapshot(scope)
        draftStore.loadDraft(scope, NEW_CONVERSATION_DRAFT_KEY, advanceVersion = true)
        draftStore.clearSubmittedDraftIfUnchanged(newSnap, adoptedBranchId = null, adoptIfChanged = false)
        assertEquals(NEW_CONVERSATION_DRAFT_KEY, draftStore.state.value.activeBranchKey); assertEquals("first turn", draftStore.state.value.text)
        draftStore.close()
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse().setResponseCode(code).setHeader("Content-Type", "application/json").setBody(body)
}
