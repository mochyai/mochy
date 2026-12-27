package com.mochy.android.app

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.QueuedTurn
import com.mochy.android.domain.chat.buildInlineImageDataUri
import com.mochy.android.domain.chat.decodeInlineImageDataUriBytes
import com.mochy.android.domain.chat.hasValidInlineImageBase64
import com.mochy.android.domain.chat.isPlainStorageKey
import com.mochy.android.domain.chat.parseInlineImageDataUri
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.BranchAgentSelection
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.stores.QueuedFileCachePersistence
import com.mochy.android.stores.state.BranchSelectionSyncCoordinator
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.jsonArray
import com.mochy.android.stores.AgentCatalogUiState
import com.mochy.android.stores.ChatSessionStore
import com.mochy.android.stores.ConversationListStore
import com.mochy.android.stores.DraftStore
import com.mochy.android.stores.DraftUiState
import com.mochy.android.stores.ShareExportState
import com.mochy.android.transport.api.ActivityStreamClient
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.InboxTurnWire
import com.mochy.android.transport.api.buildOutboundMessageWire
import com.mochy.android.transport.api.parseBranchMessagesWindow
import com.mochy.android.transport.api.toDomain
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import com.mochy.android.transport.local.LastConversationCache
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class ChatSessionAndContinuityHardeningTest {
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
    fun storageKeyVsAttachmentRefAndQuotedExclusivityAndUniqueHistoryAndInboxIds() {
        val historyJson = Json.parseToJsonElement(
            """
            {
              "branch_id": "b1",
              "tree_id": "t1",
              "more": false,
              "messages": [
                {
                  "no": 1,
                  "parent_no": 0,
                  "branch_id": "b1",
                  "node": {
                    "id": "n0123456789abcdef0123456789abcdef",
                    "role": "user",
                    "parts": [
                      {"t":"image","ref":"attachment:/n0123456789abcdef0123456789abcdef/0","key":"u/o1/real.png","mime":"image/png"},
                      {"t":"image","ref":"attachment:/n0123456789abcdef0123456789abcdef/1","quoted_ref":"attachment:/n00000000000000000000000000000001/2","key":"u/o1/quoted.png","mime":"image/png"},
                      {"t":"image","ref":"attachment:/n0123456789abcdef0123456789abcdef/2","data":"iVBORw0KGgo=","mime":"image/png"},
                      {"t":"image","ref":"attachment:/n0123456789abcdef0123456789abcdef/3","data":"iVBORw0KGgo=","mime":"image/png"},
                      {"t":"image","ref":"attachment:/n0123456789abcdef0123456789abcdef/4","mime":"image/png"}
                    ]
                  }
                }
              ]
            }
            """.trimIndent(),
        ).jsonObject
        val window = parseBranchMessagesWindow(historyJson, defaultBranchId = "b1")
        val imgs = window.messages.single().parts.filterIsInstance<MessagePart.ImageAttachment>()
        assertEquals(5, imgs.size)

        // Unique per-part IDs prevent identical inline PNG collisions.
        assertEquals(5, imgs.map { it.id }.toSet().size)
        assertEquals("n0123456789abcdef0123456789abcdef-att-2", imgs[2].id)
        assertEquals("n0123456789abcdef0123456789abcdef-att-3", imgs[3].id)

        // Outbound wire emits strictly "key" from storageKey (never attachment:/ ref),
        // "quoted" ({node, idx}) exclusively without "key"/"data", and "data" for inline base64.
        val wire = buildOutboundMessageWire("edit", imgs)
        val parts = wire.parts!!
        assertEquals(4, parts.size) // 5th image has bare attachment:/ ref with no key/data/quoted and is never sent as key.
        assertEquals("u/o1/real.png", parts[0]["key"]?.jsonPrimitive?.content)
        assertNull(parts[0]["quoted"])
        assertNull(parts[0]["data"])

        assertNull(parts[1]["key"])
        assertNull(parts[1]["data"])
        val quotedObj = parts[1]["quoted"]!!.jsonObject
        assertEquals("n00000000000000000000000000000001", quotedObj["node"]?.jsonPrimitive?.content)
        assertEquals("2", quotedObj["idx"]?.jsonPrimitive?.content)

        assertEquals("iVBORw0KGgo=", parts[2]["data"]?.jsonPrimitive?.content)
        assertNull(parts[2]["key"])
        assertEquals("iVBORw0KGgo=", parts[3]["data"]?.jsonPrimitive?.content)

        // Consecutive inline-image recalls from distinct inbox items never collide in DraftStore.
        val turnA = InboxTurnWire(
            item = "it-1",
            branch = "b1",
            message = Json.parseToJsonElement("""{"text":"one","images":[{"data":"iVBORw0KGgo=","mime_type":"image/png"}]}""").jsonObject,
        ).toDomain()
        val turnB = InboxTurnWire(
            item = "it-2",
            branch = "b1",
            message = Json.parseToJsonElement("""{"text":"two","images":[{"data":"iVBORw0KGgo=","mime_type":"image/png"}]}""").jsonObject,
        ).toDomain()
        assertEquals("it-1-img-0", turnA.attachments.single().id)
        assertEquals("it-2-img-0", turnB.attachments.single().id)
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()))
        draftStore.loadDraft(scope, "b1")
        draftStore.restoreQueuedInput(turnA.text, turnA.attachments)
        draftStore.restoreQueuedInput(turnB.text, turnB.attachments)
        assertEquals(listOf("it-2-img-0", "it-1-img-0"), draftStore.state.value.attachments.map { it.id })
        draftStore.close()
    }

    @Test
    fun recalledItemTombstoneBlocksStaleRefreshAndCachesLocalQueuedFiles() = runBlocking {
        val refreshStarted = CompletableDeferred<Unit>()
        val releaseStaleRefresh = CompletableDeferred<Unit>()
        var inboxCalls = 0
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> {
                    inboxCalls++
                    if (inboxCalls == 2) {
                        refreshStarted.complete(Unit)
                        runBlocking { releaseStaleRefresh.await() }
                    }
                    jsonResponse(
                        """{"items":[{"item":"it-1","branch":"b1","key":"sub-1","deliver":"run_end","status":"queued","message":{"text":"with doc"}},{"item":"it-2","branch":"b1","key":"sub-2","deliver":"run_end","status":"queued","message":{"text":"keep"}}]}""",
                    )
                }
                request.method == "DELETE" && request.path == "/api/inbox/it-1" -> MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        val localDoc = DraftAttachment(
            id = "doc-1", name = "spec.pdf", mimeType = "application/pdf",
            sizeBytes = 512L, remoteRef = "u/o1/spec.pdf", storageKey = "u/o1/spec.pdf",
        )
        store.cacheQueuedFileAttachments(idempotencyKey = "sub-1", itemId = "it-1", fileAttachments = listOf(localDoc))
        assertTrue(store.openBranch("b1", treeId = "t1"))

        // Cached non-image file is merged into server TurnView even though inbox JSON omits file parts.
        val queuedIt1 = store.state.value.queuedTurns.first { it.id == "it-1" }
        assertEquals(listOf("doc-1"), queuedIt1.attachments.map { it.id })

        // Start a refresh that will return stale it-1, recall it-1 while refresh is in flight, then release refresh.
        val staleRefresh = async(Dispatchers.Default) { store.refreshQueuedTurns() }
        withTimeout(5_000L) { refreshStarted.await() }
        assertTrue(store.withdrawQueuedTurn("it-1"))
        releaseStaleRefresh.complete(Unit)
        assertTrue(staleRefresh.await())
        assertEquals(listOf("it-2"), store.state.value.queuedTurns.map { it.id })

        // Scope reset clears recall tombstones.
        store.resetForScope(ServerIdentityScope("srv", "u2"))
        assertTrue(store.openBranch("b1", treeId = "t1"))
        assertEquals(listOf("it-1", "it-2"), store.state.value.queuedTurns.map { it.id })
        store.close()
    }

    @Test
    fun nullableToolsAndSkillsInheritFromPresetVsExplicitEmptyInClientAndSendHelpers() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when (request.path) {
                "/api/branches/b-inherit/agent-selection" ->
                    jsonResponse("""{"selection":{"preset_id":"ag-1","model":"m1","thinking":"high"},"version":2}""")
                "/api/branches/b-empty/agent-selection" ->
                    jsonResponse("""{"selection":{"preset_id":"ag-1","model":"m1","thinking":"high","tools":[],"skills":[]},"version":3}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val client = ChatBranchClient(httpClient, SSEClient(httpClient))
        val inherited = client.getBranchAgentSelection("b-inherit")
        assertNull(inherited.tools)
        assertNull(inherited.skills)
        val explicitEmpty = client.getBranchAgentSelection("b-empty")
        assertNotNull(explicitEmpty.tools)
        assertTrue(explicitEmpty.tools!!.isEmpty())
        assertNotNull(explicitEmpty.skills)
        assertTrue(explicitEmpty.skills!!.isEmpty())

        val preset = AgentPreset(
            id = "ag-1",
            version = 1L,
            spec = AgentSpec(name = "Dev", modelId = "m1", tools = listOf("bash", "web"), skills = listOf("review")),
        )
        val catalog = AgentCatalogUiState(agentPresets = listOf(preset))
        val draft = DraftUiState(selectedAgentId = "ag-1")

        // When activeSelection.tools/skills are null, send/fork keeps them null so preset inheritance is never materialized.
        val inheritedPayload = buildAgentSelectionPayload(draft, catalog, WorkMode.AGENT, activeSelection = inherited)
        assertNull(inheritedPayload.tools)
        assertNull(inheritedPayload.skills)

        // When activeSelection.tools/skills are explicit emptyList(), send/fork honors emptyList() without falling back.
        val clearedPayload = buildAgentSelectionPayload(draft, catalog, WorkMode.AGENT, activeSelection = explicitEmpty)
        assertEquals(emptyList<String>(), clearedPayload.tools)
        assertEquals(emptyList<String>(), clearedPayload.skills)

        // Switching Agent A -> Agent B MUST NOT carry Agent A's thinking/tools/skills overrides onto Agent B.
        val presetB = AgentPreset(
            id = "ag-2",
            version = 1L,
            spec = AgentSpec(name = "Writer", modelId = "m2", thinkingTier = "low", tools = listOf("web"), skills = listOf("edit")),
        )
        val catalogAB = AgentCatalogUiState(agentPresets = listOf(preset, presetB))
        val selectionA = BranchAgentSelection(agentId = "ag-1", modelId = "m1", thinkingTier = "xhigh", tools = listOf("bash"), skills = listOf("review"))
        val switchedToB = buildAgentSelectionPayload(DraftUiState(selectedAgentId = "ag-2"), catalogAB, WorkMode.AGENT, activeSelection = selectionA)
        assertEquals("ag-2", switchedToB.presetId)
        assertEquals("m2", switchedToB.model)
        assertEquals("low", switchedToB.thinking)
        assertNull(switchedToB.tools)
        assertNull(switchedToB.skills)

        // When no presetId is bound in Agent mode, never emit orphan tool/skill overrides.
        val orphanSelection = BranchAgentSelection(agentId = null, modelId = "m2", thinkingTier = "high", tools = listOf("bash"), skills = listOf("review"))
        val unboundPayload = buildAgentSelectionPayload(DraftUiState(selectedModelId = "m2", selectedAgentId = null), catalogAB, WorkMode.AGENT, activeSelection = orphanSelection)
        assertNull(unboundPayload.presetId)
        assertNull(unboundPayload.tools)
        assertNull(unboundPayload.skills)
    }

    @Test
    fun imageWirePrefersKeyOverPreviewDataAndInlineDataUriDecodesLocally() {
        val pngBase64 = "iVBORw0KGgo="
        val pngDataUri = "data:image/png;base64,$pngBase64"
        val withBothKeyAndPreview = MessagePart.ImageAttachment(
            id = "img-both",
            ref = "attachment:/n0123456789abcdef0123456789abcdef/0",
            storageKey = "u/o1/real.png",
            inlineDataUri = pngDataUri,
            mimeType = "image/png",
        )
        val wire = buildOutboundMessageWire("check", listOf(withBothKeyAndPreview))
        val imgPart = wire.parts!!.single()
        assertEquals("u/o1/real.png", imgPart["key"]?.jsonPrimitive?.content)
        assertNull("Preview data must never be sent when storageKey is present", imgPart["data"])

        val decoded = decodeInlineImageDataUriBytes(pngDataUri)
        assertNotNull(decoded)
        assertEquals(8, decoded!!.size)
        assertEquals(0x89.toByte(), decoded[0])
        assertEquals('P'.code.toByte(), decoded[1])
        assertEquals('N'.code.toByte(), decoded[2])
        assertEquals('G'.code.toByte(), decoded[3])
        assertNull(decodeInlineImageDataUriBytes("u/o1/real.png"))
        assertNull(decodeInlineImageDataUriBytes("data:image/png;base64,!!!"))
    }

    @Test
    fun failedRecallDeleteNeverHidesTurnAndSucceededRecallRejectsDuplicateWithdraw() = runBlocking {
        val deleteAttempts = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") ->
                    jsonResponse("""{"items":[{"item":"it-1","branch":"b1","key":"sub-1","deliver":"run_end","status":"queued","message":{"text":"queued msg"}}]}""")
                request.method == "DELETE" && request.path == "/api/inbox/it-1" -> {
                    if (deleteAttempts.incrementAndGet() == 1) MockResponse().setResponseCode(500).setBody("""{"error":"boom"}""")
                    else MockResponse().setResponseCode(204)
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        val localDoc = DraftAttachment("doc-9", "notes.txt", "text/plain", 42L, remoteRef = "u/o1/notes.txt", storageKey = "u/o1/notes.txt")
        store.cacheQueuedFileAttachments("sub-1", "it-1", listOf(localDoc))
        assertTrue(store.openBranch("b1", treeId = "t1"))

        // Failed DELETE must NOT mark recalledItemIds or hide it-1.
        assertFalse(store.withdrawQueuedTurn("it-1"))
        assertTrue(store.refreshQueuedTurns())
        assertEquals(listOf("it-1"), store.state.value.queuedTurns.map { it.id })
        val reconciledBefore = store.reconcileQueuedTurn(QueuedTurn(id = "it-1", branchId = "b1", text = "queued msg", submissionKey = "sub-1"))
        assertEquals(listOf("doc-9"), reconciledBefore?.attachments?.map { it.id })

        // Succeeded DELETE marks recalledItemIds, blocks duplicate withdraw without hitting network, and reconciles to null.
        assertTrue(store.withdrawQueuedTurn("it-1"))
        assertFalse(store.withdrawQueuedTurn("it-1"))
        assertEquals(2, deleteAttempts.get())
        assertNull(store.reconcileQueuedTurn(QueuedTurn(id = "it-1", branchId = "b1", text = "queued msg", submissionKey = "sub-1")))
        assertTrue(store.refreshQueuedTurns())
        assertTrue(store.state.value.queuedTurns.isEmpty())
        store.close()
    }

    @Test
    fun branchSelectionPutsSerializeCoalesceRapidTogglesAndPreserveDirtySelectionAcrossRefresh() = runBlocking {
        val put1Started = CompletableDeferred<Unit>()
        val releasePut1 = CompletableDeferred<Unit>()
        val put2Started = CompletableDeferred<Unit>()
        val releasePut2 = CompletableDeferred<Unit>()
        val recordedPutBodies = CopyOnWriteArrayList<String>()
        val putCount = AtomicInteger(0)
        var failNextPut = false
        var serverGetVersion = 1L

        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse("""{"items":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.method == "GET" && request.path == "/api/branches/b1/agent-selection" ->
                    jsonResponse("""{"selection":{"preset_id":"ag-1","model":"m1","thinking":"medium","tools":["a"]},"version":$serverGetVersion}""")
                request.method == "PUT" && request.path == "/api/branches/b1/agent-selection" -> {
                    val body = request.body.readUtf8()
                    recordedPutBodies += body
                    if (failNextPut) {
                        MockResponse().setResponseCode(500).setBody("""{"error":"offline"}""")
                    } else {
                        when (putCount.incrementAndGet()) {
                            1 -> {
                                put1Started.complete(Unit)
                                runBlocking { releasePut1.await() }
                                jsonResponse("""{"selection":{"preset_id":"ag-1","model":"m1","thinking":"medium","tools":["a","b"]},"version":2}""")
                            }
                            else -> {
                                put2Started.complete(Unit)
                                runBlocking { releasePut2.await() }
                                jsonResponse("""{"selection":{"preset_id":"ag-1","model":"m1","thinking":"medium","tools":["b","c"]},"version":3}""")
                            }
                        }
                    }
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        assertTrue(store.openBranch("b1", treeId = "t1"))
        assertEquals(1L, store.state.value.activeSelection?.version)

        val base = store.state.value.activeSelection!!
        // Toggle 1 starts PUT #1 (expected_version = 1).
        store.updateBranchAgentSelection(base.copy(tools = listOf("a", "b")))
        withTimeout(5_000L) { put1Started.await() }
        // Rapid Toggles 2 & 3 while PUT #1 is in flight coalesce into a single PUT #2.
        store.updateBranchAgentSelection(base.copy(tools = listOf("a", "b", "c")))
        store.updateBranchAgentSelection(base.copy(tools = listOf("b", "c")))
        assertEquals(1, recordedPutBodies.size)

        // Release PUT #1 -> stale response advances version to 2 WITHOUT overwriting newer local ["b","c"].
        releasePut1.complete(Unit)
        withTimeout(5_000L) { put2Started.await() }
        assertEquals(listOf("b", "c"), store.state.value.activeSelection?.tools)
        assertEquals(2L, store.state.value.activeSelection?.version)
        assertTrue(store.state.value.activeSelection?.hasUnsavedOverrides == true)

        // PUT #2 must carry expected_version = 2 and the coalesced tools ["b","c"].
        val put2Json = Json.parseToJsonElement(recordedPutBodies[1]).jsonObject
        assertEquals("2", put2Json["expected_version"]?.jsonPrimitive?.content)
        assertEquals(listOf("b", "c"), put2Json["selection"]!!.jsonObject["tools"]!!.jsonArray.map { it.jsonPrimitive.content })

        releasePut2.complete(Unit)
        val settled = withTimeout(5_000L) { store.state.first { it.activeSelection?.hasUnsavedOverrides == false && it.activeSelection?.version == 3L } }
        assertEquals(listOf("b", "c"), settled.activeSelection?.tools)
        assertEquals(2, recordedPutBodies.size)

        // Uncommitted local dirtySelection survives foreground refresh while advancing server version.
        failNextPut = true
        serverGetVersion = 5L
        store.updateBranchAgentSelection(settled.activeSelection!!.copy(tools = listOf("c")))
        withTimeout(5_000L) {
            while (recordedPutBodies.size < 3) kotlinx.coroutines.delay(10)
        }
        store.handleForeground().join()
        assertEquals(listOf("c"), store.state.value.activeSelection?.tools)
        assertEquals(5L, store.state.value.activeSelection?.version)
        assertTrue(store.state.value.activeSelection?.hasUnsavedOverrides == true)
        store.close()
    }

    @Test
    fun conversationListDeleteCancellationRollsBackDeletedBranchId() = runBlocking {
        val deleteStarted = CompletableDeferred<Unit>()
        val releaseDelete = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/activity/list") ->
                    jsonResponse("""{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"One"},{"branch_id":"b2","tree_id":"t1","title":"Two"}]}}}""")
                request.method == "DELETE" && request.path == "/api/branches/b2" -> {
                    deleteStarted.complete(Unit)
                    runBlocking { releaseDelete.await() }
                    MockResponse().setResponseCode(204)
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val listStore = ConversationListStore(
            activityClient = ActivityStreamClient(httpClient, SSEClient(httpClient)),
            lastCache = LastConversationCache(FakeSharedPreferences()),
            dispatcher = Dispatchers.Default,
        )
        listStore.refresh()
        val deleteJob = listStore.deleteBranchAsync("b2")
        withTimeout(5_000L) { deleteStarted.await() }
        assertEquals(listOf("b1"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id })

        // Cancelling the store delete job rolls back deletedBranchIds so b2 is restored and visible on refresh.
        deleteJob.cancelAndJoin()
        releaseDelete.complete(Unit)
        assertEquals(setOf("b1", "b2"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.refresh()
        assertEquals(setOf("b1", "b2"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.close()
    }

    @Test
    fun navigationPersistenceExplicitlyPersistsIsExplicitNewDraftDistinctFromImplicitDraft() {
        val scope = ServerIdentityScope("srv_1", "u_1")
        // Implicit empty draft (Regular shell default with remembered == null) -> isExplicitNewDraft = false.
        val implicitNav = AppNavigationState()
        implicitNav.syncLayoutMode(isRegularShell = true, hasDraftContent = false)
        assertTrue(implicitNav.state.value.isComposingNewDraft)
        assertFalse(implicitNav.state.value.isExplicitNewDraft)
        val savedImplicit = implicitNav.saveSnapshotToMap(scope)
        assertEquals("false", savedImplicit[AppNavigationState.KEY_IS_EXPLICIT_NEW_DRAFT])

        val restoredImplicit = AppNavigationState()
        restoredImplicit.restoreSnapshotFromMap(savedImplicit)
        assertTrue(restoredImplicit.state.value.isComposingNewDraft)
        assertFalse(restoredImplicit.state.value.isExplicitNewDraft)

        // Explicit new draft -> isExplicitNewDraft = true persists cleanly across process restore.
        val explicitNav = AppNavigationState()
        explicitNav.openNewDraft()
        val savedExplicit = explicitNav.saveSnapshotToMap(scope)
        assertEquals("true", savedExplicit[AppNavigationState.KEY_IS_EXPLICIT_NEW_DRAFT])

        val restoredExplicit = AppNavigationState()
        restoredExplicit.restoreSnapshotFromMap(savedExplicit)
        assertTrue(restoredExplicit.state.value.isComposingNewDraft)
        assertTrue(restoredExplicit.state.value.isExplicitNewDraft)
    }

    @Test
    fun coldStartQueuedFileCachePersistsPerAccountAndPrunesOnRecallAndDelivery() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse(
                    """{"items":[{"item":"it-cold-1","branch":"b1","key":"idem-cold-1","deliver":"run_end","status":"queued","message":{"text":"with pdf"}}]}""",
                )
                request.method == "DELETE" && request.path == "/api/inbox/it-cold-1" -> MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }
        val prefs = FakeSharedPreferences()
        val persistence = QueuedFileCachePersistence(DraftPersistence(prefs))
        val scopeA = ServerIdentityScope("srv", "acct-a")
        val scopeB = ServerIdentityScope("srv", "acct-b")
        val doc1 = DraftAttachment("doc-1", "spec.pdf", "application/pdf", 512L, remoteRef = "u/o1/spec.pdf", storageKey = "u/o1/spec.pdf")
        val doc2 = DraftAttachment("doc-2", "done.pdf", "application/pdf", 256L, remoteRef = "u/o1/done.pdf", storageKey = "u/o1/done.pdf")

        // Session 1: persist queued non-image files under account A.
        val store1 = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store1.resetForScope(scopeA)
        store1.cacheQueuedFileAttachments("idem-cold-1", null, listOf(doc1), branchId = "b1")
        store1.cacheQueuedFileAttachments("idem-cold-1", "it-cold-1", listOf(doc1), branchId = "b1")
        store1.cacheQueuedFileAttachments("idem-cold-2", "it-cold-2", listOf(doc2), branchId = "b1")
        store1.close()

        // Session 2 (cold start): account B sees nothing; account A restores doc1 and prunes delivered doc2.
        val store2 = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store2.resetForScope(scopeB)
        assertTrue(store2.cachedQueuedFileAttachments("it-cold-1", "idem-cold-1").isEmpty())
        store2.resetForScope(scopeA)
        assertTrue(store2.openBranch("b1", treeId = "t1"))
        assertEquals(listOf("doc-1"), store2.state.value.queuedTurns.single().attachments.map { it.id })
        assertTrue("Delivered item absent from server inbox must be pruned", store2.cachedQueuedFileAttachments("it-cold-2", "idem-cold-2").isEmpty())
        assertTrue(store2.withdrawQueuedTurn("it-cold-1", submissionKey = "idem-cold-1"))
        store2.close()

        // Session 3 (cold start after recall & delivery): persistence is completely pruned for account A.
        val store3 = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default, queuedFilePersistence = persistence)
        store3.resetForScope(scopeA)
        assertTrue(store3.cachedQueuedFileAttachments("it-cold-1", "idem-cold-1").isEmpty())
        assertTrue(store3.cachedQueuedFileAttachments("it-cold-2", "idem-cold-2").isEmpty())
        store3.close()
    }

    @Test
    fun recallAccountEpochFencingBlocksDelayedSuccessAnd409ErrorAcrossScopeReset() = runBlocking {
        val okStarted = CompletableDeferred<Unit>()
        val releaseOk = CompletableDeferred<Unit>()
        val errStarted = CompletableDeferred<Unit>()
        val releaseErr = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "DELETE" && request.path == "/api/inbox/it-a-ok" -> {
                    okStarted.complete(Unit); runBlocking { releaseOk.await() }
                    MockResponse().setResponseCode(204)
                }
                request.method == "DELETE" && request.path == "/api/inbox/it-a-409" -> {
                    errStarted.complete(Unit); runBlocking { releaseErr.await() }
                    MockResponse().setResponseCode(409).setBody("""{"error":"already_delivered"}""")
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        store.resetForScope(ServerIdentityScope("srv", "acct-a"))
        val okDef = async(Dispatchers.Default) { store.withdrawQueuedTurn("it-a-ok", submissionKey = "sub-a-1") }
        val errDef = async(Dispatchers.Default) { store.withdrawQueuedTurn("it-a-409", submissionKey = "sub-a-2") }
        withTimeout(5_000L) { okStarted.await(); errStarted.await() }

        // Switch to account B while both account A recalls are in flight.
        store.resetForScope(ServerIdentityScope("srv", "acct-b"))
        releaseOk.complete(Unit); releaseErr.complete(Unit)
        assertFalse(okDef.await())
        assertFalse(errDef.await())
        assertNull("Delayed 409 from account A must never leak into account B", store.state.value.errorMessage)
        assertNotNull(
            "Delayed success from account A must never tombstone account B",
            store.reconcileQueuedTurn(QueuedTurn(id = "it-a-ok", branchId = "b1", text = "acct b item")),
        )
        store.close()
    }

    @Test
    fun submissionKeyRecallAndDraftUnchangedMatchingPreventDuplicatePrependAndResurrection() = runBlocking {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/messages") ->
                    jsonResponse("""{"branch_id":"b1","tree_id":"t1","more":false,"messages":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/questions") -> jsonResponse("""{"questions":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/agent-selection") -> MockResponse().setResponseCode(404)
                request.path.orEmpty().startsWith("/api/runs/active") -> jsonResponse("""{"runs":[]}""")
                request.path.orEmpty().startsWith("/api/branches/b1/inbox") -> jsonResponse(
                    """{"items":[{"item":"it-delayed","branch":"b1","key":"idem-delayed","deliver":"run_end","status":"queued","message":{"text":"queued body"}}]}""",
                )
                request.method == "DELETE" && request.path == "/api/inbox/it-delayed" -> MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }
        val scope = ServerIdentityScope("srv", "u1")
        val draftStore = DraftStore(DraftPersistence(FakeSharedPreferences()))
        draftStore.loadDraft(scope, "b1")
        draftStore.updateText("queued body")
        val snap = draftStore.captureSubmissionSnapshot(scope)
        // A -> B -> A preserves exact unchanged snapshot so pre-POST recall skips duplicate prepend.
        draftStore.loadDraft(scope, "b2")
        assertTrue(draftStore.matchesUnchangedSubmission(snap))
        draftStore.loadDraft(scope, "b1")
        assertTrue(draftStore.matchesUnchangedSubmission(snap))
        draftStore.updateText("edited after submit")
        assertFalse(draftStore.matchesUnchangedSubmission(snap))
        draftStore.close()

        val store = ChatSessionStore(ChatBranchClient(httpClient, SSEClient(httpClient)), Dispatchers.Default)
        assertTrue(store.withdrawQueuedTurn("it-delayed", submissionKey = "idem-delayed"))
        assertTrue(store.isQueuedTurnRecalled("other-id", "idem-delayed"))
        assertTrue(store.openBranch("b1", treeId = "t1"))
        assertTrue("Recalled submission key must never be resurrected on branch load", store.state.value.queuedTurns.isEmpty())
        store.close()
    }

    @Test
    fun branchSelectionCoordinatorWorkerTokenAndMonotonicVersionAndPreEntryDeleteRollback() = runTest {
        val sync = BranchSelectionSyncCoordinator()
        val v1 = BranchAgentSelection(agentId = "ag-1", modelId = "m1", thinkingTier = "low", tools = listOf("a"), version = 1L)
        val v2 = v1.copy(tools = listOf("a", "b"), version = 2L)
        val e1 = sync.enqueueLocalUpdate("b1", v1.copy(tools = listOf("a", "b")), fallbackVersion = 1L)
        val w1 = e1.workerId!!
        val pending1 = sync.nextPendingPut("b1", w1)!!
        assertEquals(1L, pending1.expectedVersion)
        // onPutSucceeded must NOT clear workerRunning prematurely; second toggle while w1 still owns lock must not spawn w2.
        assertFalse(sync.onPutSucceeded("b1", w1, pending1.revision, v2))
        val e2 = sync.enqueueLocalUpdate("b1", v2.copy(tools = listOf("c")), fallbackVersion = 2L)
        assertNull("Worker 1 still holds lock until onWorkerExited", e2.workerId)
        assertTrue(sync.onWorkerExited("b1", w1))
        val w2 = sync.claimWorkerIfNewerDirty("b1", handledRevision = pending1.revision)
        assertNotNull("Newer dirty update arriving before onWorkerExited must spawn follow-up worker", w2)
        // Stale workerId exit must never clear active worker 2.
        assertFalse(sync.onWorkerExited("b1", w1))
        assertNotNull(sync.nextPendingPut("b1", w2!!))
        assertTrue(sync.onWorkerExited("b1", w2))
        // Stale server GET (v1 < confirmed v2) must be ignored once dirty is cleared.
        val p2 = sync.enqueueLocalUpdate("b1", v2.copy(tools = listOf("c")), fallbackVersion = 2L)
        val w3 = p2.workerId!!
        val pend3 = sync.nextPendingPut("b1", w3)!!
        sync.onPutSucceeded("b1", w3, pend3.revision, v2)
        sync.onWorkerExited("b1", w3)
        val reconciled = sync.reconcileServerSelection("b1", v1, current = v2)
        assertEquals(2L, reconciled?.version)
        assertEquals(listOf("a", "b"), reconciled?.tools)

        // ConversationListStore.deleteBranchAsync cancelled BEFORE coroutine body entry still rolls back deletedBranchIds.
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/activity/list") ->
                    jsonResponse("""{"trees":{"t1":{"version":1,"branches":[{"branch_id":"b1","tree_id":"t1","title":"One"},{"branch_id":"b2","tree_id":"t1","title":"Two"}]}}}""")
                else -> MockResponse().setResponseCode(204)
            }
        }
        val listStore = ConversationListStore(
            ActivityStreamClient(httpClient, SSEClient(httpClient)),
            LastConversationCache(FakeSharedPreferences()),
            StandardTestDispatcher(testScheduler),
        )
        listStore.refresh()
        val delJob = listStore.deleteBranchAsync("b2")
        assertEquals(listOf("b1"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id })
        delJob.cancel()
        testScheduler.advanceUntilIdle()
        assertEquals(setOf("b1", "b2"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.refresh()
        assertEquals(setOf("b1", "b2"), listStore.state.value.conversations.flatMap { it.branches }.map { it.id }.toSet())
        listStore.close()
    }

    @Test
    fun chatModelsRejectsUriSchemesInStorageKeysAndValidatesRealBase64Bytes() {
        for (good in listOf("u/o1/real.png", "uploads/2026/a:b.png", "0123:abc")) {
            assertTrue("Expected isPlainStorageKey to accept '$good'", isPlainStorageKey(good))
        }
        for (bad in listOf(
            "data:broken", "DATA:image/png;base64,!!!", "content://media/1", "file:///tmp/a.png",
            "http:bad", "https://ex/a.png", "blob:https://ex/1", "attachment:/n1/0", "/abs/path",
            "space:/docs/a.png", "ftp://host/a.png", "javascript:alert(1)", "custom+v1.0-scheme:foo", "mailto:a@b",
        )) {
            assertFalse("Expected isPlainStorageKey to reject '$bad'", isPlainStorageKey(bad))
        }
        for (badB64 in listOf("====", "abcde", "ab=c", "AAAA", "!!!")) {
            assertFalse("Expected hasValidInlineImageBase64 to reject '$badB64'", hasValidInlineImageBase64(badB64))
            assertNull(buildInlineImageDataUri("image/png", badB64))
            assertNull(parseInlineImageDataUri("data:image/png;base64,$badB64"))
            assertNull(decodeInlineImageDataUriBytes("data:image/png;base64,$badB64"))
        }
        assertTrue(hasValidInlineImageBase64("iVBORw0KGgo="))
        assertEquals(8, decodeInlineImageDataUriBytes("data:image/png;base64,iVBORw0KGgo=")?.size)
    }

    @Test
    fun pendingInboundShareQueuePreservesFifoOrderAndStreamingSkipsShareDiffWhenInactive() = runBlocking {
        // 1. Pre-login share FIFO queue preserves consecutive shares A then B instead of overwriting A.
        val queue = PendingInboundShareQueue()
        val shareA = InboundSharePayload(text = "Share A")
        val shareB = InboundSharePayload(text = "Share B")
        val directC = InboundSharePayload(text = "Direct C", directShareBranchId = "b1")
        queue.enqueue(shareA)
        queue.enqueue(shareB)
        assertEquals(listOf(shareA, shareB), queue.queue.value)
        assertEquals(shareA, queue.head.value)
        // Consuming an unrelated direct-share payload leaves queued [A, B] intact.
        queue.consume(directC)
        assertEquals(listOf(shareA, shareB), queue.queue.value)
        // Consuming A advances head to B; dismissing B empties the queue.
        queue.consume(shareA)
        assertEquals(listOf(shareB), queue.queue.value)
        assertEquals(shareB, queue.head.value)
        queue.dismissHead()
        assertTrue(queue.queue.value.isEmpty())
        assertNull(queue.head.value)

        // 1b. Synchronous arrival-slot reservation keeps A ahead of faster B and cancels failed slots cleanly.
        val seqA = queue.reserveArrivalSlot()
        val seqB = queue.reserveArrivalSlot()
        val fastB = InboundSharePayload(text = "Fast B", items = listOf(InboundShareItem("file:///b.txt", "b.txt", "text/plain", 4L)))
        queue.completeArrivalSlot(seqB, fastB)
        assertNull("Head must wait for earlier reserved slot A", queue.head.value)
        assertEquals(listOf("file:///b.txt"), queue.allStagedUris())
        queue.completeArrivalSlot(seqA, shareA)
        assertEquals(listOf(shareA, fastB), queue.queue.value)
        assertEquals(shareA, queue.head.value)
        val seqFail = queue.reserveArrivalSlot()
        val seqAfter = queue.reserveArrivalSlot()
        queue.completeArrivalSlot(seqAfter, shareB)
        queue.cancelArrivalSlot(seqFail)
        assertEquals(listOf(shareA, fastB, shareB), queue.queue.value)

        // 1c. Deep-link protection validates target & capabilities before prompting to discard Settings drafts.
        val noTabsCaps = DeploymentCapabilities(cloudSpace = false, sandboxes = emptyList(), machinesEnabled = false)
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://branch/"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://branch/.."))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://chat/invalid"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://settings/unknown-section"))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://files?path=docs", noTabsCaps))
        assertFalse(AppInboundRouter.isDestinationChangingDeepLink("mochy://environments", noTabsCaps))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://chat/new", noTabsCaps))
        assertTrue(AppInboundRouter.isDestinationChangingDeepLink("mochy://settings/models", noTabsCaps))
        val idleExport = ShareExportState(renderKey = "rk-1", isExportActionRunning = false)
        assertFalse(idleExport == idleExport.copy(isExportActionRunning = true))

        // 2. ChatSessionStreaming skips visible-message diffing & callback unless shareSelectionMode is active.
        val sseBody = buildString {
            append("id: e1\ndata: {\"type\":\"TEXT_MESSAGE_START\",\"messageId\":\"m-stream-1\",\"role\":\"assistant\"}\n\n")
            append("id: e2\ndata: {\"type\":\"TEXT_MESSAGE_CONTENT\",\"messageId\":\"m-stream-1\",\"delta\":\"hello\"}\n\n")
            append("id: e3\ndata: {\"type\":\"TEXT_MESSAGE_END\",\"messageId\":\"m-stream-1\"}\n\n")
            append("id: e4\ndata: {\"type\":\"RUN_FINISHED\",\"runId\":\"r1\"}\n\n")
        }
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path.orEmpty().startsWith("/api/branches/b1/events") ->
                    MockResponse().setResponseCode(200).setHeader("Content-Type", "text/event-stream").setBody(sseBody)
                else -> MockResponse().setResponseCode(404)
            }
        }
        val appendedIds = CopyOnWriteArrayList<String>()
        var shareSelectionActive = false
        val store = ChatSessionStore(
            chatClient = ChatBranchClient(httpClient, SSEClient(httpClient)),
            dispatcher = Dispatchers.Default,
            onVisibleMessagesAppended = { _, ids -> appendedIds.addAll(ids) },
            isShareSelectionActive = { shareSelectionActive },
        )
        store.startEventStream("b1").join()
        assertTrue("Inactive shareSelectionMode must skip visible-message append callback", appendedIds.isEmpty())

        shareSelectionActive = true
        store.startEventStream("b2").join()
        // Re-stream on b1 with share selection enabled -> callback receives newly arrived visible ID.
        store.openNewDraft()
        store.startEventStream("b1").join()
        assertTrue("Active shareSelectionMode must forward newly arrived visible message IDs", "m-stream-1" in appendedIds)
        store.close()
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse()
            .setResponseCode(code)
            .setHeader("Content-Type", "application/json")
            .setBody(body)
}
