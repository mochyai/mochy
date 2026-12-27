package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentPreset
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.WebSearchPreferences
import com.mochy.android.transport.api.AgentCatalogClient
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.stores.state.GeneralSettingsDraft
import com.mochy.android.stores.state.SettingsAgentDraft
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.stores.state.SettingsDraftSlots
import com.mochy.android.stores.state.SettingsModelDraft
import com.mochy.android.stores.state.WebSearchSettingsDraft
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.http.HTTPClient
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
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

class SettingsStoreTest {
    private lateinit var server: MockWebServer
    private lateinit var httpClient: HTTPClient

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        val baseUrl = server.url("").toString().trimEnd('/')
        httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "test-token" },
        )
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun channelsLoadProbeAndCrud_updatesStateCorrectly() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/channels" -> jsonResponse(
                    """
                    [
                      {
                        "id": "ch-1",
                        "version": 2,
                        "name": "Primary Gateway",
                        "base_url": "https://api.example.com/v1",
                        "formats": ["openai"],
                        "state": "enabled"
                      }
                    ]
                    """.trimIndent(),
                )
                request.method == "GET" && request.path == "/api/channels/presets" -> jsonResponse(
                    """
                    [
                      {
                        "id": "preset-1",
                        "name": "Gateway Preset",
                        "region": "global",
                        "default_base_url": "https://gateway.example.com/v1",
                        "formats": ["openai"]
                      }
                    ]
                    """.trimIndent(),
                )
                request.method == "POST" && request.path == "/api/channels/probe" -> jsonResponse(
                    """
                    {
                      "auth": "ok",
                      "models": [
                        { "id": "model-alpha", "context_window": 200000 }
                      ]
                    }
                    """.trimIndent(),
                )
                request.method == "POST" && request.path == "/api/channels" -> jsonResponse(
                    """
                    {
                      "id": "ch-2",
                      "version": 1,
                      "name": "Backup Gateway",
                      "base_url": "https://backup.example.com/v1",
                      "formats": ["openairesponses"],
                      "state": "enabled"
                    }
                    """.trimIndent(),
                    code = 201,
                )
                request.method == "DELETE" && request.path.orEmpty().startsWith("/api/channels/ch-1") ->
                    MockResponse().setResponseCode(204)
                else -> MockResponse().setResponseCode(404)
            }
        }

        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadChannels().join()
        assertEquals(1, store.state.value.channels.size)
        assertEquals("Primary Gateway", store.state.value.channels.first().name)
        assertEquals(1, store.state.value.channelPresets.size)

        store.probeChannel(
            request = ChannelProbeRequest(channel = "ch-1", baseUrl = "https://api.example.com/v1"),
        ).join()
        val probe = store.state.value.probes["ch-1"]?.result
        assertNotNull(probe)
        assertTrue(probe!!.reachable)
        assertEquals(listOf("model-alpha"), probe.remoteModels)
        assertEquals(200_000, probe.detectedContextWindow)

        store.saveChannel(
            ChannelMutationRequest(
                name = "Backup Gateway",
                baseUrl = "https://backup.example.com/v1",
                formats = listOf("openairesponses"),
            ),
        ).join()
        assertEquals(2, store.state.value.channels.size)

        store.deleteChannel(channelId = "ch-1", version = 2L).join()
        assertEquals(listOf("ch-2"), store.state.value.channels.map { it.id })
        assertNull(store.state.value.probes["ch-1"])
    }

    @Test
    fun modelsCrudBindingsUsageAndWebSearch_roundTripAndResetOnScopeChange() = runTest {
        server.enqueue(
            jsonResponse(
                """
                [
                  {
                    "id": "m-1",
                    "key": "model-pro",
                    "version": 1,
                    "name": "Model Pro",
                    "context_window": 128000,
                    "compaction_mode": "sweet_spot"
                  }
                ]
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "id": "m-2",
                  "key": "model-fast",
                  "version": 1,
                  "name": "Model Fast",
                  "context_window": 64000,
                  "compaction_mode": "full_window"
                }
                """.trimIndent(),
                code = 201,
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "id": "m-2",
                  "key": "model-fast",
                  "version": 2,
                  "name": "Model Fast",
                  "context_window": 64000,
                  "priority": { "enabled": true }
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(
            jsonResponse(
                """
                [
                  {
                    "user_id": "u-1",
                    "user_name": "Alice",
                    "model": "model-pro",
                    "calls": 12,
                    "prompt_tokens": 1200,
                    "completion_tokens": 800,
                    "cached_tokens": 300,
                    "total_tokens": 2000,
                    "failures": 0,
                    "cost_usd": 0.55
                  }
                ]
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "method": "provider",
                  "model": "",
                  "provider": "search-provider",
                  "fetch_method": "auto",
                  "fetch_provider": "",
                  "keys": { "search-provider": true }
                }
                """.trimIndent(),
            ),
        )

        val dispatcher = StandardTestDispatcher(testScheduler)
        val store = SettingsStore(SettingsAdminClient(httpClient), dispatcher)

        store.loadModels().join()
        assertEquals(listOf("model-pro"), store.state.value.models.map { it.id })

        store.markDirty(true)
        assertTrue(store.state.value.isDirty)
        store.saveModel(ModelMutationRequest(key = "model-fast", name = "Model Fast", contextWindow = 64_000)).join()
        assertFalse(store.state.value.isDirty)
        assertEquals(2, store.state.value.models.size)

        store.updateBindings(
            modelId = "model-fast",
            version = 1L,
            priorityEnabled = true,
            orderedBindings = listOf(ModelChannelBinding(channelId = "ch-1", upstreamModelId = "upstream-fast")),
        ).join()
        assertTrue(store.state.value.models.first { it.id == "model-fast" }.customRouteOrder)

        store.deleteModel(modelId = "model-pro", version = 1L).join()
        assertEquals(listOf("model-fast"), store.state.value.models.map { it.id })

        store.loadUsage(fromIso = "2026-12-01T00:00:00Z", toIso = "2026-12-25T00:00:00Z").join()
        val usage = store.state.value.usageReport
        assertNotNull(usage)
        assertEquals(1, usage!!.rows.size)
        assertEquals(2000L, usage.totals.totalTokens)
        assertEquals(0.55, usage.totals.estimatedCostUsd, 0.0001)

        store.saveWebSearch(
            preferences = WebSearchPreferences(method = "provider", provider = "search-provider"),
            updatedKeys = mapOf("search-provider" to "test-provider-token"),
        ).join()
        assertEquals("search-provider", store.state.value.webSearch.provider)
        assertTrue("search-provider" in store.state.value.webSearch.savedKeyProviders)

        val pendingJob = store.loadDevices()
        store.resetForScope(ServerIdentityScope(serverId = "srv-next", userSub = "user-next"))
        testScheduler.runCurrent()

        assertTrue(pendingJob.isCancelled)
        assertTrue(store.state.value.models.isEmpty())
        assertTrue(store.state.value.channels.isEmpty())
        assertNull(store.state.value.usageReport)
        assertNull(store.state.value.account)
    }

    @Test
    fun agentCatalogStore_loadsRoutePlanAndPerformsCustomAgentCrud() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "hops": [
                    { "channel": "ch-1", "name": "Gateway A", "available": true, "sticky": true }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "id": "agent-reviewer",
                  "version": 1,
                  "spec": {
                    "name": "Reviewer",
                    "description": "Code reviewer",
                    "instructions": "Review carefully",
                    "model": "model-pro",
                    "thinking": "high",
                    "tool_groups": ["web"],
                    "skills": ["diff"],
                    "env_policy": "isolated"
                  }
                }
                """.trimIndent(),
                code = 201,
            ),
        )
        server.enqueue(MockResponse().setResponseCode(204))

        val store = AgentCatalogStore(AgentCatalogClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadRoutePlan(modelId = "model-pro", branchId = "br-1", thinking = "high").join()
        assertEquals("ch-1", store.state.value.routePlan?.viaChannelId)
        assertTrue(store.state.value.routePlan?.stickyCached == true)

        store.saveCustomAgent(
            spec = AgentSpec(
                name = "Reviewer",
                description = "Code reviewer",
                modelId = "model-pro",
                thinkingTier = "high",
                systemPrompt = "Review carefully",
                tools = listOf("web"),
                skills = listOf("diff"),
                envPolicy = AgentEnvironmentPolicy.ISOLATED,
            ),
            id = "agent-reviewer",
        ).join()
        assertEquals(1, store.state.value.agents.size)
        assertEquals("Reviewer", store.state.value.agents.first().name)

        store.deleteCustomAgent(id = "agent-reviewer", version = 1L).join()
        assertTrue(store.state.value.agents.isEmpty())

        store.resetForScope(ServerIdentityScope(serverId = "s2", userSub = "u2"))
        assertNull(store.state.value.routePlan)
    }

    @Test
    fun settingsStoreMutationEpochBlocksStaleRefreshAndMergeOnSavePreservesNewerEdits() = runBlocking {
        val getStarted = CompletableDeferred<Unit>()
        val releaseGet = CompletableDeferred<Unit>()
        val saveStarted = CompletableDeferred<Unit>()
        val releaseSave = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/channels" -> {
                    getStarted.complete(Unit)
                    runBlocking { releaseGet.await() }
                    jsonResponse("""[{"id":"ch-1","name":"Stale Server Name","base_url":"https://old.example.com","api_formats":["openai_chat"],"version":1}]""")
                }
                request.method == "GET" && request.path == "/api/channels/presets" -> jsonResponse("[]")
                request.method == "PATCH" && request.path == "/api/channels/ch-1" -> {
                    saveStarted.complete(Unit)
                    runBlocking { releaseSave.await() }
                    jsonResponse("""{"id":"ch-1","name":"Saved Name","base_url":"https://new.example.com","api_formats":["openai_chat"],"version":2}""")
                }
                request.method == "PUT" && request.path == "/api/tools/web-settings" ->
                    jsonResponse("""{"method":"provider","provider":"tavily","fetch_method":"provider","fetch_provider":"tavily","saved_key_providers":["tavily"]}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        try {
            val routeKey = "channel:ch-1"
            store.putEditorDraft(
                routeKey,
                SettingsChannelDraft(
                    routeKey = routeKey,
                    resourceId = "ch-1",
                    resourceVersion = 1L,
                    isEdit = true,
                    initialName = "Old Name",
                    initialBaseUrl = "https://old.example.com",
                    nameInput = "Saved Name",
                    baseUrlInput = "https://new.example.com",
                    apiKeyInput = "submitted-key",
                ),
            )
            val submittedRev = store.state.value.draftRevision

            // Start slow refresh GET before save starts.
            val slowLoad = store.loadChannels()
            withTimeout(5_000L) { getStarted.await() }

            // Start channel save, then simulate user editing nameInput while save is in flight.
            val saveJob = store.saveChannel(
                request = ChannelMutationRequest(name = "Saved Name", baseUrl = "https://new.example.com", apiKey = "submitted-key", version = 1L),
                channelId = "ch-1",
                submittedDraftRevision = submittedRev,
                editorRouteKey = routeKey,
                submittedApiKey = "submitted-key",
            )
            withTimeout(5_000L) { saveStarted.await() }
            store.putEditorDraft(
                routeKey,
                (store.state.value.editorDrafts[routeKey] as SettingsChannelDraft).copy(nameInput = "Newer Unsaved Edit"),
            )

            // Finish save: merges version=2 & baseline, clears submittedApiKey, preserves Newer Unsaved Edit!
            releaseSave.complete(Unit)
            saveJob.join()
            val merged = store.state.value.editorDrafts[routeKey] as SettingsChannelDraft
            assertEquals(2L, merged.resourceVersion)
            assertEquals("Saved Name", merged.initialName)
            assertEquals("Newer Unsaved Edit", merged.nameInput)
            assertEquals("", merged.apiKeyInput)
            assertTrue(merged.isDirty)
            assertTrue(store.state.value.isDirty)

            // Release slow GET started prior to save: mutationEpoch prevents clobbering saved channel!
            releaseGet.complete(Unit)
            slowLoad.join()
            assertEquals("Saved Name", store.state.value.channels.single().name)
            assertEquals(2L, store.state.value.channels.single().version)

            // WebSearch shared per-provider apiKeyInputs & clearedProviders merge on newer revision.
            store.updateWebSearchDraft(
                WebSearchSettingsDraft(
                    method = "provider",
                    model = "",
                    provider = "tavily",
                    fetchMethod = "provider",
                    fetchProvider = "tavily",
                    apiKeyInputs = mapOf("tavily" to "tv-key", "exa" to "exa-next"),
                    clearedProviders = setOf("firecrawl"),
                ),
            )
            val staleWebRev = store.state.value.draftRevision - 1L
            store.saveWebSearch(
                preferences = WebSearchPreferences(method = "provider", provider = "tavily", fetchMethod = "provider", fetchProvider = "tavily"),
                updatedKeys = mapOf("tavily" to "tv-key", "firecrawl" to ""),
                submittedDraftRevision = staleWebRev,
            ).join()
            val remainingWeb = store.state.value.webSearchDraft
            assertNotNull(remainingWeb)
            assertEquals(mapOf("exa" to "exa-next"), remainingWeb!!.apiKeyInputs)
            assertTrue(remainingWeb.clearedProviders.isEmpty())

            // SettingsAgentDraft tracks initialMemory & selectedMemorySections dirtiness accurately.
            val cleanAgent = SettingsAgentDraft(
                routeKey = "agent:a1",
                initialMemory = listOf("profile"),
                selectedMemorySections = setOf("profile"),
            )
            assertFalse(cleanAgent.isDirty)
            assertTrue(cleanAgent.copy(selectedMemorySections = setOf("profile", "prefs")).isDirty)
        } finally {
            store.close()
        }
    }

    @Test
    fun agentCatalogStoreSaveAgentPresetAwaitReturnsTypedResultOnSuccessAndFailure() = runTest {
        server.enqueue(
            jsonResponse(
                """{"id":"ag-new","version":1,"spec":{"name":"Helper","model":"m1","thinking":"medium"}}""",
                code = 201,
            ),
        )
        server.enqueue(MockResponse().setResponseCode(409).setBody("""{"error":"conflict"}"""))

        val store = AgentCatalogStore(AgentCatalogClient(httpClient), StandardTestDispatcher(testScheduler))
        val ok = store.saveAgentPresetAwait(spec = AgentSpec(name = "Helper", modelId = "m1", thinkingTier = "medium"))
        assertTrue(ok.isSuccess)
        assertEquals("ag-new", ok.getOrThrow().id)

        val err = store.saveAgentPresetAwait(
            spec = AgentSpec(name = "Helper", modelId = "m1", thinkingTier = "high"),
            id = "ag-new",
            version = 1L,
        )
        assertTrue(err.isFailure)
        store.close()
    }

    @Test
    fun draftInstanceIdGuardsAbandonedCreatesAndProbeInvalidationAndChannelModelBindingAndWebProviders() = runBlocking {
        val createStarted = CompletableDeferred<Unit>()
        val releaseCreate = CompletableDeferred<Unit>()
        val probe1Started = CompletableDeferred<Unit>()
        val releaseProbe1 = CompletableDeferred<Unit>()
        val boundPaths = mutableListOf<String>()
        val unlinkedPaths = mutableListOf<String>()

        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels" -> {
                    val body = request.body.readUtf8()
                    if (body.contains("Abandoned")) {
                        createStarted.complete(Unit)
                        runBlocking { releaseCreate.await() }
                        jsonResponse("""{"id":"ch-abandoned","version":1,"name":"Abandoned","base_url":"https://old.example","formats":["openai"]}""", 201)
                    } else {
                        jsonResponse("""{"id":"ch-created","version":1,"name":"WithModels","base_url":"https://new.example","formats":["openai"]}""", 201)
                    }
                }
                request.method == "POST" && request.path == "/api/channels/probe" -> {
                    val body = request.body.readUtf8()
                    if (body.contains("https://stale.example")) {
                        probe1Started.complete(Unit)
                        runBlocking { releaseProbe1.await() }
                        jsonResponse("""{"auth":"ok","models":[{"id":"stale-model"}]}""")
                    } else {
                        jsonResponse("""{"auth":"ok","models":[{"id":"model-existing","match":"model-existing"},{"id":"vendor/unmatched-x"}]}""")
                    }
                }
                request.method == "GET" && request.path == "/api/models" -> jsonResponse(
                    """[{"id":"cat-1","key":"model-existing","version":3,"name":"Existing","context_window":128000}]""",
                )
                request.method == "POST" && request.path == "/api/catalog/cat-1/bind" -> {
                    boundPaths.add(request.path.orEmpty())
                    jsonResponse("""{"id":"cat-1","key":"model-existing","version":4,"name":"Existing","context_window":128000}""")
                }
                request.method == "POST" && request.path == "/api/channels/ch-created/unlinked" -> {
                    unlinkedPaths.add(request.body.readUtf8())
                    jsonResponse("""{"id":"ch-created","version":2,"name":"WithModels","base_url":"https://new.example","formats":["openai"]}""", 201)
                }
                request.method == "GET" && request.path == "/api/tools/web-settings" -> jsonResponse(
                    """
                    {
                      "method": "provider",
                      "provider": "brave",
                      "fetch_method": "provider",
                      "fetch_provider": "jina",
                      "keys": { "brave": true, "jina": true },
                      "providers": ["brave", "exa"],
                      "fetch_providers": ["jina", "firecrawl"]
                    }
                    """.trimIndent(),
                )
                else -> MockResponse().setResponseCode(404)
            }
        }

        val store = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        try {
            // 1. Abandoned channel:new save never merges its ID/version into a freshly opened channel:new draft.
            val oldDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Abandoned", baseUrlInput = "https://old.example")
            store.putEditorDraft("channel:new", oldDraft)
            val revOld = store.state.value.draftRevisionFor("channel:new")
            val abandonedSave = store.saveChannel(
                request = ChannelMutationRequest(name = "Abandoned", baseUrl = "https://old.example"),
                channelId = null,
                submittedDraftRevision = revOld,
                editorRouteKey = "channel:new",
                submittedDraftInstanceId = oldDraft.draftInstanceId,
            )
            withTimeout(5_000L) { createStarted.await() }

            // User abandons old form and opens fresh channel:new with new draftInstanceId.
            val freshDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Fresh", baseUrlInput = "https://fresh.example")
            store.putEditorDraft("channel:new", freshDraft)
            releaseCreate.complete(Unit)
            abandonedSave.join()

            val currentDraft = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
            assertEquals(freshDraft.draftInstanceId, currentDraft.draftInstanceId)
            assertNull(currentDraft.resourceId)
            assertFalse(currentDraft.isEdit)
            assertEquals("Fresh", currentDraft.nameInput)

            // Same draftInstanceId isolation holds for SettingsModelDraft.
            val m1 = SettingsModelDraft(routeKey = "model:new", keyInput = "m-a", nameInput = "Model A")
            val m2 = SettingsModelDraft(routeKey = "model:new", keyInput = "m-b", nameInput = "Model B")
            assertTrue(m1.draftInstanceId != m2.draftInstanceId)

            // 2. Editing another slot (GENERAL) does not bump channel:new's per-slot revision.
            val channelSlotRev = store.state.value.draftRevisionFor("channel:new")
            store.updateGeneralDraft(GeneralSettingsDraft("300", "15", "60", "prompt"))
            assertEquals(channelSlotRev, store.state.value.draftRevisionFor("channel:new"))
            assertTrue(store.state.value.draftRevisionFor(SettingsDraftSlots.GENERAL) > channelSlotRev)

            // 3. Probe generation + signature invalidation immediately resets isProbing and ignores stale responses.
            val probeDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "WithModels", baseUrlInput = "https://stale.example")
            store.putEditorDraft("channel:new", probeDraft)
            val staleProbe = store.probeChannel(
                probeDraft.buildProbeRequest(),
                targetKey = probeDraft.probeKey,
                draftInstanceId = probeDraft.draftInstanceId,
            )
            withTimeout(5_000L) { probe1Started.await() }
            assertTrue(store.state.value.isProbing)
            assertFalse(store.state.value.isLoading)

            // User edits baseUrlInput while probe 1 is in flight -> resets isProbing immediately before response arrives.
            val updatedDraft = probeDraft.copy(baseUrlInput = "https://new.example")
            store.putEditorDraft("channel:new", updatedDraft)
            assertFalse(store.state.value.isProbing)
            releaseProbe1.complete(Unit)
            staleProbe.join()
            assertNull(store.state.value.probeResultFor(updatedDraft.probeKey, updatedDraft.probeSignature))
            assertNull(store.state.value.probes[updatedDraft.probeKey])

            // Fresh probe succeeds: matched model binds via /api/catalog/{id}/bind, unmatched via /api/channels/{id}/unlinked.
            store.loadModels().join()
            store.probeChannel(
                updatedDraft.buildProbeRequest(),
                targetKey = updatedDraft.probeKey,
                draftInstanceId = updatedDraft.draftInstanceId,
            ).join()
            val validProbe = store.state.value.probeResultFor(updatedDraft.probeKey, updatedDraft.probeSignature)
            assertNotNull(validProbe)
            assertEquals(listOf("model-existing", "vendor/unmatched-x"), validProbe!!.remoteModels)

            val selectedDraft = updatedDraft.copy(selectedRemoteModels = setOf("model-existing", "vendor/unmatched-x"))
            store.putEditorDraft("channel:new", selectedDraft)
            store.saveChannel(
                request = ChannelMutationRequest(name = "WithModels", baseUrl = "https://new.example"),
                channelId = null,
                submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
                editorRouteKey = "channel:new",
                submittedDraftInstanceId = selectedDraft.draftInstanceId,
                selectedRemoteModels = selectedDraft.selectedRemoteModels,
            ).join()
            assertEquals(listOf("/api/catalog/cat-1/bind"), boundPaths)
            assertEquals(1, unlinkedPaths.size)
            assertTrue(unlinkedPaths.single().contains("vendor/unmatched-x"))
            assertEquals(4L, store.state.value.models.first { it.id == "model-existing" }.version)
            // Global isDirty stays true because GENERAL draft is still live after channel:new cleared!
            assertTrue(store.state.value.isDirty)

            // 4. WebSearch parses searchProviders and fetchProviders separately without leaking brave into fetch.
            store.loadWebSearch().join()
            val web = store.state.value.webSearch
            assertEquals(listOf("brave", "exa"), web.searchProviders)
            assertEquals(listOf("jina", "firecrawl"), web.fetchProviders)
            assertFalse("brave" in web.fetchProviders)
            assertTrue("brave" in web.savedKeyProviders)
        } finally {
            store.close()
        }
    }

    @Test
    fun partialBindRetrySkipsDuplicateCreateAndIsolatesAgentDraftAndUneditedProbeReopen() = runBlocking {
        var createCount = 0
        var unlinkedAttempts = 0
        val uneditedProbeStarted = CompletableDeferred<Unit>()
        val releaseUneditedProbe = CompletableDeferred<Unit>()
        var probeCall = 0

        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/models" -> jsonResponse("[]")
                request.method == "POST" && request.path == "/api/channels" -> {
                    createCount += 1
                    jsonResponse("""{"id":"ch-once","version":1,"name":"Once","base_url":"https://once.example","formats":["openai"]}""", 201)
                }
                request.method == "POST" && request.path == "/api/channels/ch-once/unlinked" -> {
                    unlinkedAttempts += 1
                    val body = request.body.readUtf8()
                    when {
                        body.contains("u-1") -> jsonResponse("""{"id":"ch-once","version":2,"name":"Once","base_url":"https://once.example","formats":["openai"]}""", 201)
                        body.contains("u-2") && unlinkedAttempts == 2 -> MockResponse().setResponseCode(500).setBody("""{"error":"transient"}""")
                        body.contains("u-2") && body.contains("\"version\":2") -> jsonResponse("""{"id":"ch-once","version":3,"name":"Once","base_url":"https://once.example","formats":["openai"]}""", 201)
                        else -> MockResponse().setResponseCode(409)
                    }
                }
                request.method == "POST" && request.path == "/api/channels/probe" -> {
                    probeCall += 1
                    when (probeCall) {
                        1 -> jsonResponse("""{"auth":"ok","models":[{"id":"u-1"},{"id":"u-2"},{"id":"u-drop"}]}""")
                        2 -> jsonResponse("""{"auth":"ok","models":[{"id":"u-1"},{"id":"u-2"}]}""")
                        else -> {
                            uneditedProbeStarted.complete(Unit)
                            runBlocking { releaseUneditedProbe.await() }
                            jsonResponse("""{"auth":"ok","models":[{"id":"late-model"}]}""")
                        }
                    }
                }
                else -> MockResponse().setResponseCode(404)
            }
        }

        val store = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        try {
            val draft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Once", baseUrlInput = "https://once.example")
            store.putEditorDraft("channel:new", draft)
            store.probeChannel(draft.buildProbeRequest(), draft.probeKey, draft.draftInstanceId).join()
            val selectedAll = draft.copy(selectedRemoteModels = setOf("u-1", "u-2", "u-drop"))
            store.putEditorDraft("channel:new", selectedAll)
            // Re-probing with narrower model set intersects selectedRemoteModels cleanly (drops u-drop).
            store.probeChannel(selectedAll.buildProbeRequest(), selectedAll.probeKey, selectedAll.draftInstanceId).join()
            val intersected = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
            assertEquals(setOf("u-1", "u-2"), intersected.selectedRemoteModels)

            // First save creates channel once, links u-1 (version 1->2), fails on u-2.
            val rev = store.state.value.draftRevisionFor("channel:new")
            store.saveChannel(
                request = ChannelMutationRequest(name = "Once", baseUrl = "https://once.example"),
                channelId = null, submittedDraftRevision = rev, editorRouteKey = "channel:new",
                submittedDraftInstanceId = intersected.draftInstanceId, selectedRemoteModels = intersected.selectedRemoteModels,
            ).join()
            assertEquals(1, createCount)
            val afterPartial = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
            assertTrue(afterPartial.isEdit)
            assertEquals("ch-once", afterPartial.resourceId)
            assertEquals(2L, afterPartial.resourceVersion)
            assertEquals(setOf("u-2"), afterPartial.selectedRemoteModels)
            assertEquals(1, store.state.value.channels.size)
            // Migrated probe preserves BOTH result and updated signature so remaining models stay visible on retry.
            assertNotNull(store.state.value.probeResultFor(afterPartial.probeKey, afterPartial.probeSignature))

            // Retrying binds ONLY remaining u-2 at version 2 without calling createChannel again.
            store.saveChannel(
                request = ChannelMutationRequest(name = "Once", baseUrl = "https://once.example", version = afterPartial.resourceVersion),
                channelId = afterPartial.resourceId, submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
                editorRouteKey = "channel:new", submittedDraftInstanceId = afterPartial.draftInstanceId,
                selectedRemoteModels = afterPartial.selectedRemoteModels,
            ).join()
            assertEquals(1, createCount)
            assertEquals(3L, store.state.value.channels.single().version)
            assertNull(store.state.value.editorDrafts["channel:new"])

            // Unedited channel exit invalidates in-flight probe even when no editorDraft was stored.
            val lateProbe = store.probeChannel(ChannelProbeRequest(channel = "ch-once"), targetKey = "ch-once", draftInstanceId = "inst-old")
            withTimeout(5_000L) { uneditedProbeStarted.await() }
            store.removeEditorDraft("channel:id:ch-once", probeKey = "ch-once")
            assertFalse(store.state.value.isProbing)
            releaseUneditedProbe.complete(Unit)
            lateProbe.join()
            assertNull(store.state.value.probes["ch-once"])

            // SettingsAgentDraft draftInstanceId blocks late save merge into a reopened agent:new draft.
            val oldAgent = SettingsAgentDraft(routeKey = "agent:new", nameInput = "Old")
            val newAgent = SettingsAgentDraft(routeKey = "agent:new", nameInput = "Fresh")
            assertTrue(oldAgent.draftInstanceId != newAgent.draftInstanceId)
            store.putEditorDraft("agent:new", newAgent)
            store.mergeSavedAgentDraft(
                routeKey = "agent:new", submittedDraftRevision = null, submittedDraftInstanceId = oldAgent.draftInstanceId,
                savedPreset = AgentPreset(id = "ag-old", version = 1L, spec = AgentSpec(name = "Old", modelId = "m1")),
            )
            val liveAgent = store.state.value.editorDrafts["agent:new"] as SettingsAgentDraft
            assertEquals(newAgent.draftInstanceId, liveAgent.draftInstanceId)
            assertEquals("Fresh", liveAgent.nameInput)
            assertNull(liveAgent.resourceId)
        } finally {
            store.close()
        }
    }

    @Test
    fun channelSaveDoesNotMigrateStaleProbeWhenConnectionParamsEditedInFlight() = runBlocking {
        val createStarted = CompletableDeferred<Unit>()
        val releaseCreate = CompletableDeferred<Unit>()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels/probe" ->
                    jsonResponse("""{"auth":"ok","models":[{"id":"m-old"}]}""")
                request.method == "POST" && request.path == "/api/channels" -> {
                    createStarted.complete(Unit); runBlocking { releaseCreate.await() }
                    jsonResponse("""{"id":"ch-migr","version":1,"name":"Migr","base_url":"https://a.example","formats":["openai"]}""", 201)
                }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        try {
            val draftA = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Migr", baseUrlInput = "https://a.example")
            store.putEditorDraft("channel:new", draftA)
            store.probeChannel(draftA.buildProbeRequest(), draftA.probeKey, draftA.draftInstanceId).join()
            assertNotNull(store.state.value.probeResultFor(draftA.probeKey, draftA.probeSignature))
            val selectedA = (store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft).copy(selectedRemoteModels = setOf("m-old"))
            store.putEditorDraft("channel:new", selectedA)
            val saveJob = store.saveChannel(
                request = ChannelMutationRequest(name = "Migr", baseUrl = "https://a.example"),
                channelId = null, submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
                editorRouteKey = "channel:new", submittedDraftInstanceId = selectedA.draftInstanceId,
                selectedRemoteModels = selectedA.selectedRemoteModels,
            )
            withTimeout(5_000L) { createStarted.await() }
            // Edit Base URL while createChannel is in flight -> invalidates old probe and MUST NOT migrate probe or restore stale selectedRemoteModels!
            val draftB = selectedA.copy(baseUrlInput = "https://b.example")
            store.putEditorDraft("channel:new", draftB)
            releaseCreate.complete(Unit)
            saveJob.join()
            val merged = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
            assertEquals("ch-migr", merged.resourceId); assertEquals("https://b.example", merged.baseUrlInput)
            assertTrue("Stale selectedRemoteModels must be cleared on connection signature mismatch", merged.selectedRemoteModels.isEmpty())
            assertNull(store.state.value.probes["ch-migr"])
            assertNull(store.state.value.probeResultFor(merged.probeKey, merged.probeSignature))
        } finally {
            store.close()
        }
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse()
            .setResponseCode(code)
            .setHeader("Content-Type", "application/json")
            .setBody(body)
}
