package com.mochy.android.features.settings

import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.session.ChannelConfig
import com.mochy.android.domain.session.ChannelMutationRequest
import com.mochy.android.domain.session.ChannelProbeRequest
import com.mochy.android.domain.session.ChannelProbeResult
import com.mochy.android.domain.session.CompactionThresholdMode
import com.mochy.android.domain.session.ModelChannelBinding
import com.mochy.android.domain.session.ModelMutationRequest
import com.mochy.android.domain.session.ThinkingLevelsPatch
import com.mochy.android.stores.AgentCatalogStore
import com.mochy.android.stores.SettingsStore
import com.mochy.android.stores.state.SettingsChannelDraft
import com.mochy.android.transport.api.AgentCatalogClient
import com.mochy.android.domain.session.ModelPriorityRef
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.http.HTTPClient
import androidx.compose.ui.unit.dp
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class SettingsSaveCallbacksTest {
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
    fun saveCallbacks_reportRealSuccessAndFailureOutcomesAndTriStateCatalogRoutes() = runTest {
        server.enqueue(jsonResponse("""{"id":"m-9","key":"model-think","version":1,"name":"Model Think","context_window":128000,"thinking_levels":["off","low","high"],"official_thinking_levels":null}""", code = 201))
        server.enqueue(jsonResponse(body = """{"error":"name_conflict"}""", code = 409))
        server.enqueue(jsonResponse(body = """{"error":"agent_invalid"}""", code = 400))

        val dispatcher = StandardTestDispatcher(testScheduler)
        val settingsStore = SettingsStore(SettingsAdminClient(httpClient), dispatcher)

        var modelOk: Boolean? = null; var modelErr: String? = "unset"
        settingsStore.saveModel(
            ModelMutationRequest(key = "model-think", name = "Model Think", thinkingLevels = ThinkingLevelsPatch.Custom(listOf("off", "low", "high"))),
            onComplete = { ok, err -> modelOk = ok; modelErr = err },
        ).join()
        assertEquals(true, modelOk); assertNull(modelErr)
        val createReq = server.takeRequest()
        assertEquals("POST", createReq.method); assertEquals("/api/catalog", createReq.path)
        val createBody = Json.parseToJsonElement(createReq.body.readUtf8()).jsonObject
        assertEquals("model-think", createBody["key"]?.jsonPrimitive?.content)
        assertFalse("POST /api/catalog must omit version", createBody.containsKey("version"))
        assertEquals("sweet", createBody["compaction_mode"]?.jsonPrimitive?.content)
        val levels = createBody["thinking_levels"] as JsonArray
        assertEquals(listOf("off", "low", "high"), levels.map { (it as JsonPrimitive).content })

        var channelOk: Boolean? = null; var channelErr: String? = null
        settingsStore.saveChannel(
            ChannelMutationRequest(name = "Dup", baseUrl = "https://dup.example.com/v1"),
            onComplete = { ok, err -> channelOk = ok; channelErr = err },
        ).join()
        assertEquals(false, channelOk); assertNotNull(channelErr)
        server.takeRequest()

        val catalogStore = AgentCatalogStore(AgentCatalogClient(httpClient), dispatcher)
        var agentOk: Boolean? = null; var agentErr: String? = null
        catalogStore.saveCustomAgent(
            spec = AgentSpec(name = "Bad", modelId = "model-think"),
            onComplete = { ok, err -> agentOk = ok; agentErr = err },
        ).join()
        assertEquals(false, agentOk); assertNotNull(agentErr)
    }

    @Test
    fun catalogRoutes_separateResourceIdFromKeyAndSerializeTriStateThinkingLevels() = runTest {
        val modelWire = { version: Int, thinkingJson: String ->
            """{"id":"cat-42","key":"model-alpha","version":$version,"name":"Model Alpha","context_window":128000,"thinking_levels":$thinkingJson,"official_thinking_levels":null}"""
        }
        server.enqueue(jsonResponse("[${modelWire(1, "null")}]"))
        for (v in 2..3) server.enqueue(jsonResponse(modelWire(v, "null")))
        for (v in 4..7) server.enqueue(jsonResponse(modelWire(v, """["off","high"]""")))
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(jsonResponse("""[{"id":"preset-1","name":"Preset Null Ladder","context_window":64000,"official_thinking_levels":null}]"""))

        val client = SettingsAdminClient(httpClient)
        assertEquals(listOf("model-alpha"), client.listModels().map { it.id })
        val listReq = server.takeRequest(); assertEquals("GET", listReq.method); assertEquals("/api/models", listReq.path)

        client.updateModel(
            "model-alpha",
            ModelMutationRequest(key = "model-alpha", name = "Model Alpha", compactionMode = "full", thinkingLevels = ThinkingLevelsPatch.Unchanged, version = 1L),
        )
        val unchangedReq = server.takeRequest(); assertEquals("PATCH", unchangedReq.method); assertEquals("/api/catalog/cat-42", unchangedReq.path)
        val unchangedJson = Json.parseToJsonElement(unchangedReq.body.readUtf8()) as JsonObject
        assertFalse("PATCH /api/catalog/{id} must omit key", unchangedJson.containsKey("key"))
        assertEquals("full", unchangedJson["compaction_mode"]?.jsonPrimitive?.content)
        assertFalse("Expected thinking_levels omitted when Unchanged", unchangedJson.containsKey("thinking_levels"))

        client.updateModel(
            "model-alpha",
            ModelMutationRequest(key = "model-alpha", name = "Model Alpha", compactionMode = "custom", compactionThreshold = 64_000, thinkingLevels = ThinkingLevelsPatch.ResetToDefault, version = 2L),
        )
        val resetReq = server.takeRequest(); assertEquals("PATCH", resetReq.method); assertEquals("/api/catalog/cat-42", resetReq.path)
        val resetJson = Json.parseToJsonElement(resetReq.body.readUtf8()) as JsonObject
        assertFalse("PATCH /api/catalog/{id} must omit key", resetJson.containsKey("key"))
        assertEquals("custom", resetJson["compaction_mode"]?.jsonPrimitive?.content)
        assertTrue("Expected thinking_levels key present for ResetToDefault", resetJson.containsKey("thinking_levels"))
        assertEquals(JsonNull, resetJson["thinking_levels"])

        client.updateModelChannelBindings("model-alpha", 3L, true, listOf(ModelChannelBinding(channelId = "ch-1", upstreamModelId = "up-alpha")))
        server.takeRequest().also { assertEquals("PATCH", it.method); assertEquals("/api/catalog/cat-42", it.path) }
        client.bindModelToChannel("model-alpha", 4L, "ch-1", "up-alpha", listOf("openai"))
        server.takeRequest().also { assertEquals("POST", it.method); assertEquals("/api/catalog/cat-42/bind", it.path) }
        client.updateModelBindingFormats("model-alpha", 5L, "ch-1", "up-alpha", listOf("openairesponses"))
        server.takeRequest().also { assertEquals("PUT", it.method); assertEquals("/api/catalog/cat-42/bindings", it.path) }
        client.unbindModelFromChannel("model-alpha", 6L, "ch-1", "up-alpha")
        server.takeRequest().also { assertEquals("POST", it.method); assertEquals("/api/catalog/cat-42/unbind", it.path) }
        client.deleteModel("model-alpha", 7L)
        server.takeRequest().also { assertEquals("DELETE", it.method); assertEquals("/api/catalog/cat-42?version=7", it.path) }

        val presets = AgentCatalogClient(httpClient).fetchModelPresets()
        assertEquals(1, presets.size); assertTrue(presets.first().thinkingLadder.isEmpty())
    }

    @Test
    fun bindingDiff_chainsVersionsAcrossUnbindBindAndPriorityOrderAndRestoresOrder() = runTest {
        val modelResp = { version: Int, mode: String, orderJson: String ->
            """{"id":"cat-9","key":"model-route","version":$version,"name":"Model Route","context_window":128000,"compaction_mode":"$mode","official_thinking_levels":null,"priority":{"enabled":true,"order":$orderJson}}"""
        }
        server.enqueue(jsonResponse("""[${modelResp(1, "sweet", """[{"channel":"ch-2","upstream":"up-2"},{"channel":"ch-1","upstream":"up-1"}]""")}]"""))
        server.enqueue(jsonResponse(modelResp(2, "full", """[{"channel":"ch-2","upstream":"up-2"}]""")))
        server.enqueue(jsonResponse(modelResp(3, "custom", """[{"channel":"ch-2","upstream":"up-2"},{"channel":"ch-3","upstream":"up-3"}]""")))
        server.enqueue(jsonResponse(modelResp(4, "sweet", """[{"channel":"ch-3","upstream":"up-3"},{"channel":"ch-2","upstream":"up-2"}]""")))

        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadModels().join()
        assertEquals(CompactionThresholdMode.SWEET_SPOT, store.state.value.models.first().compactionMode)
        val savedOrder = store.priorityOrderFor("model-route")
        assertEquals(listOf(ModelPriorityRef("ch-2", "up-2"), ModelPriorityRef("ch-1", "up-1")), savedOrder)
        val restored = resolveInitialBindings(
            modelId = "model-route",
            channels = listOf(
                ChannelConfig(id = "ch-1", name = "C1", baseUrl = "https://c1.example", priority = 0, bindings = listOf(ModelChannelBinding("ch-1", "model-route", "up-1"))),
                ChannelConfig(id = "ch-2", name = "C2", baseUrl = "https://c2.example", priority = 1, bindings = listOf(ModelChannelBinding("ch-2", "model-route", "up-2"))),
            ),
            priorityOrder = savedOrder,
        )
        assertEquals(listOf("ch-2", "ch-1"), restored.map { it.channelId })
        server.takeRequest()

        store.updateBindings(
            modelId = "model-route", version = 1L, priorityEnabled = true,
            initialBindings = listOf(ModelChannelBinding("ch-2", "model-route", "up-2", "openai"), ModelChannelBinding("ch-1", "model-route", "up-1", "openai")),
            orderedBindings = listOf(ModelChannelBinding("ch-3", "model-route", "up-3", "openairesponses"), ModelChannelBinding("ch-2", "model-route", "up-2", "openai")),
        ).join()

        val unbindReq = server.takeRequest(); assertEquals("/api/catalog/cat-9/unbind", unbindReq.path)
        val unbindJson = Json.parseToJsonElement(unbindReq.body.readUtf8()).jsonObject
        assertEquals(1, unbindJson["version"]?.jsonPrimitive?.int); assertEquals("ch-1", unbindJson["channel"]?.jsonPrimitive?.content)

        val bindReq = server.takeRequest(); assertEquals("/api/catalog/cat-9/bind", bindReq.path)
        val bindJson = Json.parseToJsonElement(bindReq.body.readUtf8()).jsonObject
        assertEquals(2, bindJson["version"]?.jsonPrimitive?.int); assertEquals("ch-3", bindJson["channel"]?.jsonPrimitive?.content)

        val patchReq = server.takeRequest(); assertEquals("PATCH", patchReq.method); assertEquals("/api/catalog/cat-9", patchReq.path)
        val patchJson = Json.parseToJsonElement(patchReq.body.readUtf8()).jsonObject
        assertEquals(3, patchJson["version"]?.jsonPrimitive?.int)
        assertEquals(listOf("ch-3", "ch-2"), patchJson["priority"]?.jsonObject?.get("order")?.jsonArray?.map { it.jsonObject["channel"]?.jsonPrimitive?.content })
    }

    @Test
    fun saveController_ignoresStaleOutcomesAndKeepsEditorOpenWhenEditedInFlight() {
        val controller = SettingsSaveController()
        val editorA = controller.beginInstance()
        val submitA1 = controller.beginSubmit(editorA)
        val submitA2 = controller.beginSubmit(editorA)

        var completed = 0
        assertFalse(controller.handleSubmissionOutcome(editorA, submitA1, true, null) { completed++ })
        assertEquals(0, completed)

        val editorB = controller.beginInstance()
        assertFalse(controller.handleSubmissionOutcome(editorA, submitA2, true, null) { completed++ })
        assertFalse(controller.handleSubmissionOutcome(editorA, submitA2, false, "old error") { completed++ })
        assertEquals(0, completed)
        assertNull(controller.validationError)

        val submitB1 = controller.beginSubmit(editorB)
        controller.markEdited()
        var keptOpen = false
        assertTrue(
            controller.handleSubmissionOutcome(
                instanceId = editorB,
                submitVersion = submitB1,
                ok = true,
                errorMessage = null,
                editedDuringSave = true,
                onSavedWhileEditing = { keptOpen = true },
            ) { completed++ },
        )
        assertTrue(keptOpen)
        assertEquals(0, completed)

        val submitB2 = controller.beginSubmit(editorB)
        assertTrue(
            controller.handleSubmissionOutcome(
                instanceId = editorB,
                submitVersion = submitB2,
                ok = true,
                errorMessage = null,
                editedDuringSave = false,
            ) { completed++ },
        )
        assertEquals(1, completed)
    }

    @Test
    fun webSearchProviderOptionsStaySeparateAndSettingsInnerWidthMatches672dp() {
        val fetchOptions = resolveWebSearchProviderOptions(
            serverProviders = emptyList(),
            defaults = DEFAULT_FETCH_PROVIDER_IDS,
            selectedProvider = "jina",
        ).map { it.first }
        assertEquals(DEFAULT_FETCH_PROVIDER_IDS, fetchOptions)
        assertFalse("brave" in fetchOptions)

        val serverSearch = resolveWebSearchProviderOptions(
            serverProviders = listOf("brave", "exa"),
            defaults = DEFAULT_SEARCH_PROVIDER_IDS,
            selectedProvider = "brave",
        ).map { it.first }
        assertEquals(listOf("brave", "exa"), serverSearch)

        assertEquals(672.dp, SETTINGS_CONTENT_MAX_WIDTH)
        assertEquals(16.dp, SETTINGS_CONTENT_HORIZONTAL_PADDING)
        assertEquals(704.dp, SETTINGS_PADDED_CONTAINER_MAX_WIDTH)
    }

    @Test
    fun channelCreateUpdateProbeUnlinkedAndAgentEnvPolicyMatchExactBackendWireSchemas() = runTest {
        val channelResp = { version: Int ->
            """{"id":"ch-9","version":$version,"name":"GW","base_url":"https://gw.example/v1","formats":["openai","openairesponses"],"state":"enabled"}"""
        }
        server.enqueue(jsonResponse(channelResp(1), 201))
        server.enqueue(jsonResponse(channelResp(1), 201))
        server.enqueue(jsonResponse(channelResp(2)))
        server.enqueue(jsonResponse(channelResp(3)))
        server.enqueue(jsonResponse("""{"auth":"ok","models":[{"id":"up-1","match":"mdl-1"},{"id":"up-2","match":""}]}"""))
        server.enqueue(jsonResponse("""{"auth":"ok","models":[{"id":"up-key"}]}"""))
        server.enqueue(jsonResponse("""{"auth":"ok","models":[{"id":"up-3"}]}"""))
        server.enqueue(jsonResponse(channelResp(4), 201))
        server.enqueue(jsonResponse("""{"id":"ag-1","version":1,"spec":{"name":"Def","model":"m1","env_policy":""}}""", 201))
        server.enqueue(jsonResponse("""{"id":"ag-2","version":1,"spec":{"name":"Iso","model":"m1","env_policy":"isolated","default_lock_env":true}}""", 201))
        server.enqueue(jsonResponse("""{"agents":[{"id":"ag-legacy","version":2,"spec":{"name":"LegacyLock","model":"m1","env_policy":"","default_lock_env":true}}]}"""))
        server.enqueue(jsonResponse("""{"id":"ag-legacy","version":3,"spec":{"name":"LegacyLock","model":"m1","env_policy":"isolated","default_lock_env":true}}"""))

        val adminClient = SettingsAdminClient(httpClient)

        // 1. POST /api/channels with key -> key.plain, location.kind=server, never top-level api_key.
        adminClient.createChannel(
            ChannelMutationRequest(
                name = "GW", baseUrl = "https://gw.example/v1", formats = listOf("openai", "openairesponses"),
                apiKey = "sk-live", inlineImages = true, clientKey = "gw-key",
            ),
        )
        val createWithKey = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertEquals("gw-key", createWithKey["client_key"]?.jsonPrimitive?.content)
        assertEquals("server", createWithKey["location"]?.jsonObject?.get("kind")?.jsonPrimitive?.content)
        assertEquals("sk-live", createWithKey["key"]?.jsonObject?.get("plain")?.jsonPrimitive?.content)
        assertFalse(createWithKey.containsKey("api_key"))
        assertFalse(createWithKey.containsKey("no_key"))

        // 2. POST /api/channels without key -> no_key=true, no key or api_key.
        adminClient.createChannel(ChannelMutationRequest(name = "GW", baseUrl = "https://gw.example/v1", apiKey = null))
        val createNoKey = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertTrue(createNoKey["no_key"]?.jsonPrimitive?.boolean == true)
        assertFalse(createNoKey.containsKey("key"))
        assertFalse(createNoKey.containsKey("api_key"))

        // 3. PATCH /api/channels/{id} with key -> endpoint.base_url + key.plain, never top-level base_url/api_key.
        adminClient.updateChannel("ch-9", ChannelMutationRequest(name = "GW2", baseUrl = "https://gw2.example/v1", formats = listOf("anthropic"), apiKey = "sk-rot", version = 1L))
        val patchWithKey = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertEquals(1, patchWithKey["version"]?.jsonPrimitive?.int)
        assertEquals("https://gw2.example/v1", patchWithKey["endpoint"]?.jsonObject?.get("base_url")?.jsonPrimitive?.content)
        assertEquals("sk-rot", patchWithKey["key"]?.jsonObject?.get("plain")?.jsonPrimitive?.content)
        assertFalse(patchWithKey.containsKey("base_url"))
        assertFalse(patchWithKey.containsKey("api_key"))

        // 4. PATCH /api/channels/{id} with blank key omits key object.
        adminClient.updateChannel("ch-9", ChannelMutationRequest(name = "GW2", baseUrl = "https://gw2.example/v1", apiKey = "", version = 2L))
        val patchNoKey = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertFalse(patchNoKey.containsKey("key"))

        // 5. Unedited saved channel sends saved probe; key-only edit & URL edit both send draft probe omitting channel ID.
        val editDraft = SettingsChannelDraft(
            routeKey = "channel:id:ch-9", resourceId = "ch-9", isEdit = true,
            initialBaseUrl = "https://gw.example/v1", initialFormats = listOf("openai"),
            baseUrlInput = "https://gw.example/v1", selectedFormats = listOf("openai"), apiKeyInput = "",
        )
        val savedProbeResult = adminClient.probeChannel(editDraft.buildProbeRequest())
        val savedProbeJson = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertEquals("ch-9", savedProbeJson["channel"]?.jsonPrimitive?.content)
        assertFalse(savedProbeJson.containsKey("base_url"))
        assertFalse(savedProbeJson.containsKey("api_key"))
        assertEquals("mdl-1", savedProbeResult.matchForUpstream("up-1"))
        assertNull(savedProbeResult.matchForUpstream("up-2"))

        val keyOnlyEditDraft = editDraft.copy(apiKeyInput = "sk-test")
        assertTrue(keyOnlyEditDraft.hasConnectionChanges)
        adminClient.probeChannel(keyOnlyEditDraft.buildProbeRequest())
        val keyProbeJson = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertFalse("Key-only edit must send draft probe without channel ID", keyProbeJson.containsKey("channel"))
        assertEquals("https://gw.example/v1", keyProbeJson["base_url"]?.jsonPrimitive?.content)
        assertEquals("sk-test", keyProbeJson["api_key"]?.jsonPrimitive?.content)

        val editedUrlDraft = editDraft.copy(baseUrlInput = "https://new-host.example/v1")
        adminClient.probeChannel(editedUrlDraft.buildProbeRequest())
        val draftProbeJson = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject
        assertFalse("Edited URL must send draft probe without channel ID", draftProbeJson.containsKey("channel"))
        assertEquals("https://new-host.example/v1", draftProbeJson["base_url"]?.jsonPrimitive?.content)
        assertEquals("server", draftProbeJson["location"]?.jsonObject?.get("kind")?.jsonPrimitive?.content)
        assertTrue(draftProbeJson["endpoints"] is JsonObject)

        // 6. POST /api/channels/{id}/unlinked advances channel version.
        val unlinked = adminClient.addChannelUnlinkedModel("ch-9", 3L, "up-2", listOf("openai"))
        assertEquals(4L, unlinked.version)
        val unlinkedReq = server.takeRequest()
        assertEquals("/api/channels/ch-9/unlinked", unlinkedReq.path)
        val unlinkedBody = Json.parseToJsonElement(unlinkedReq.body.readUtf8()).jsonObject
        assertEquals(3, unlinkedBody["version"]?.jsonPrimitive?.int)
        assertEquals("up-2", unlinkedBody["upstream"]?.jsonPrimitive?.content)

        // 7. AgentCatalogClient preserves default_lock_env across fetch and update and serializes "" / "isolated".
        val agentClient = AgentCatalogClient(httpClient)
        agentClient.createCustomAgent(AgentSpec(name = "Def", modelId = "m1", envPolicy = AgentEnvironmentPolicy.DEFAULT))
        val defSpec = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject["spec"]!!.jsonObject
        assertEquals("", defSpec["env_policy"]?.jsonPrimitive?.content)
        assertEquals(false, defSpec["default_lock_env"]?.jsonPrimitive?.boolean)

        agentClient.createCustomAgent(AgentSpec(name = "Iso", modelId = "m1", envPolicy = AgentEnvironmentPolicy.ISOLATED))
        val isoSpec = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject["spec"]!!.jsonObject
        assertEquals("isolated", isoSpec["env_policy"]?.jsonPrimitive?.content)
        assertEquals(true, isoSpec["default_lock_env"]?.jsonPrimitive?.boolean)

        val fetchedAgents = agentClient.fetchAgents().presets
        assertEquals(AgentEnvironmentPolicy.ISOLATED, fetchedAgents.single().spec.envPolicy)
        server.takeRequest()
        agentClient.updateCustomAgent("ag-legacy", 2L, fetchedAgents.single().spec)
        val updatedSpec = Json.parseToJsonElement(server.takeRequest().body.readUtf8()).jsonObject["spec"]!!.jsonObject
        assertEquals("isolated", updatedSpec["env_policy"]?.jsonPrimitive?.content)
        assertEquals(true, updatedSpec["default_lock_env"]?.jsonPrimitive?.boolean)
    }

    @Test
    fun channelProbeClosure_autoSelectsImportedOnly_clearsOnFailure_persistsDraft_andCommitsPatchVersion() = runTest {
        val bindPaths = mutableListOf<String>()
        val unlinkedBodies = mutableListOf<String>()
        var patchCount = 0
        var unlinkedFailOnce = true
        var probeCall = 0
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/models" -> jsonResponse(
                    """[{"id":"cat-imp","key":"imported-m","version":5,"name":"Imported","context_window":128000}]""",
                )
                request.method == "GET" && request.path == "/api/channels" -> jsonResponse(
                    """[{"id":"ch-1","version":3,"name":"Renamed","base_url":"https://a.example","formats":["openai"],"state":"enabled","bindings":[{"model":"cat-imp","model_key":"imported-m","upstream":"up-imp","formats":["openai"]}],"unlinked":[{"upstream":"up-preset","formats":["openai"]}]}]""",
                )
                request.method == "GET" && request.path == "/api/channels/presets" -> jsonResponse("[]")
                request.method == "POST" && request.path == "/api/channels/probe" -> {
                    probeCall += 1
                    when (probeCall) {
                        1, 2 -> jsonResponse(
                            """{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"},{"id":"up-preset","match":"unimported-builtin-preset"},{"id":"up-raw"}]}""",
                        )
                        3 -> jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"},{"id":"up-preset","match":"unimported-builtin-preset"}]}""")
                        else -> MockResponse().setResponseCode(500).setBody("""{"error":"upstream_down"}""")
                    }
                }
                request.method == "PATCH" && request.path == "/api/channels/ch-1" -> {
                    patchCount += 1
                    jsonResponse("""{"id":"ch-1","version":2,"name":"Renamed","base_url":"https://a.example","formats":["openai"],"state":"enabled"}""")
                }
                request.method == "POST" && request.path == "/api/catalog/cat-imp/bind" -> {
                    bindPaths.add(request.path.orEmpty())
                    jsonResponse("""{"id":"cat-imp","key":"imported-m","version":6,"name":"Imported","context_window":128000}""")
                }
                request.method == "POST" && request.path == "/api/channels/ch-1/unlinked" -> {
                    val body = request.body.readUtf8()
                    if (unlinkedFailOnce) {
                        unlinkedFailOnce = false
                        MockResponse().setResponseCode(500).setBody("""{"error":"transient"}""")
                    } else {
                        unlinkedBodies.add(body)
                        jsonResponse("""{"id":"ch-1","version":3,"name":"Renamed","base_url":"https://a.example","formats":["openai"],"state":"enabled","unlinked":[{"upstream":"up-preset","formats":["openai"]}]}""", 201)
                    }
                }
                else -> MockResponse().setResponseCode(404)
            }
        }

        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadModels().join()

        // 1. First probe on channel:new auto-selects ONLY imported-m (NOT unimported-builtin-preset); second probe respects deselection.
        val newDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "New", baseUrlInput = "https://a.example")
        store.ensureEditorDraft("channel:new", newDraft)
        store.probeChannel(newDraft.buildProbeRequest(), newDraft.probeKey, newDraft.draftInstanceId).join()
        val afterFirstProbe = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
        assertEquals(setOf("up-imp"), afterFirstProbe.selectedRemoteModels)
        assertTrue(afterFirstProbe.hasAutoSelectedProbeModels)

        store.putEditorDraft("channel:new", afterFirstProbe.copy(selectedRemoteModels = emptySet()))
        store.probeChannel(afterFirstProbe.buildProbeRequest(), afterFirstProbe.probeKey, afterFirstProbe.draftInstanceId).join()
        val afterSecondProbe = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
        assertTrue("Second probe must not re-select manually cleared models", afterSecondProbe.selectedRemoteModels.isEmpty())

        // 2. Unedited saved channel persisted via ensureEditorDraft keeps stable draftInstanceId & probe result across shell switches.
        val savedDraft = SettingsChannelDraft(
            routeKey = "channel:id:ch-1", resourceId = "ch-1", resourceVersion = 1L, isEdit = true,
            initialName = "Old", initialBaseUrl = "https://a.example",
        )
        store.ensureEditorDraft("channel:id:ch-1", savedDraft)
        store.probeChannel(savedDraft.buildProbeRequest(), savedDraft.probeKey, savedDraft.draftInstanceId).join()
        val survived = store.state.value.editorDrafts["channel:id:ch-1"] as SettingsChannelDraft
        assertEquals(savedDraft.draftInstanceId, survived.draftInstanceId)
        assertNotNull(store.state.value.probeResultFor(survived.probeKey, survived.probeSignature))

        // 3. PATCH + bind (imported -> /api/catalog/cat-imp/bind; unimported preset -> /api/channels/ch-1/unlinked):
        //    PATCH commits version=2 immediately before bindings so partial-bind failure retries WITHOUT re-PATCHing!
        val editWithModels = survived.copy(nameInput = "Renamed", selectedRemoteModels = setOf("up-imp", "up-preset"))
        store.putEditorDraft("channel:id:ch-1", editWithModels)
        store.saveChannel(
            request = ChannelMutationRequest(name = "Renamed", baseUrl = "https://a.example", version = 1L),
            channelId = "ch-1", submittedDraftRevision = store.state.value.draftRevisionFor("channel:id:ch-1"),
            editorRouteKey = "channel:id:ch-1", submittedDraftInstanceId = editWithModels.draftInstanceId,
            selectedRemoteModels = editWithModels.selectedRemoteModels,
        ).join()
        assertEquals(1, patchCount)
        assertEquals(listOf("/api/catalog/cat-imp/bind"), bindPaths)
        val afterPartialEdit = store.state.value.editorDrafts["channel:id:ch-1"] as SettingsChannelDraft
        assertEquals(2L, afterPartialEdit.resourceVersion)
        assertEquals(setOf("up-preset"), afterPartialEdit.selectedRemoteModels)
        assertEquals(2L, store.state.value.channels.first { it.id == "ch-1" }.version)
        assertNotNull(store.state.value.probeResultFor(afterPartialEdit.probeKey, afterPartialEdit.probeSignature))

        // Retry binds ONLY remaining up-preset via /unlinked at version 2 (no second PATCH) and refreshes linkedModelCount!
        store.saveChannel(
            request = ChannelMutationRequest(name = "Renamed", baseUrl = "https://a.example", version = afterPartialEdit.resourceVersion),
            channelId = "ch-1", submittedDraftRevision = store.state.value.draftRevisionFor("channel:id:ch-1"),
            editorRouteKey = "channel:id:ch-1", submittedDraftInstanceId = afterPartialEdit.draftInstanceId,
            selectedRemoteModels = afterPartialEdit.selectedRemoteModels,
        ).join()
        assertEquals(1, patchCount)
        assertEquals(1, unlinkedBodies.size)
        assertTrue(unlinkedBodies.single().contains("\"version\":2"))
        assertEquals(1, store.state.value.channels.first { it.id == "ch-1" }.linkedModelCount)

        // 4. Probe failure (HTTP 500) removes stale probe entry immediately.
        store.probeChannel(ChannelProbeRequest(channel = "ch-1"), targetKey = "ch-1", draftInstanceId = savedDraft.draftInstanceId).join()
        assertNull(store.state.value.probes["ch-1"])
        assertNotNull(store.state.value.errorMessage)
        store.close()
    }

    @Test
    fun channelPartialBindKeepsSelectableProbeModelsVisibleAndFetchesCatalogOnceWhenEmpty() = runTest {
        val probe = ChannelProbeResult(reachable = true, authStatus = "ok", remoteModels = listOf("up-imp", "up-extra"))
        val partialDraft = SettingsChannelDraft(
            routeKey = "channel:new", resourceId = "ch-1", resourceVersion = 2L, isEdit = true,
            selectedRemoteModels = emptySet(), boundRemoteModels = setOf("up-imp"),
        )
        // Never hide unbound probed models when selectedRemoteModels becomes empty after partial bind failure.
        assertEquals(listOf("up-extra"), partialDraft.selectableProbeModels(probe))
        // Existing edit channel with valid probe also shows unbound models even with empty selectedRemoteModels.
        val existingChannel = ChannelConfig(
            id = "ch-1", name = "GW", baseUrl = "https://gw.example",
            bindings = listOf(ModelChannelBinding("ch-1", "mdl-1", "up-imp")),
        )
        val cleanEditDraft = SettingsChannelDraft(routeKey = "channel:id:ch-1", resourceId = "ch-1", isEdit = true)
        assertEquals(listOf("up-extra"), cleanEditDraft.selectableProbeModels(probe, existingChannel))
        assertTrue(cleanEditDraft.copy(readOnlyManaged = true).selectableProbeModels(probe, existingChannel).isEmpty())
        // When all probed remote models are already bound/unlinked, selectableProbeModels returns emptyList() (never falls back to all).
        val allBoundChannel = existingChannel.copy(unlinkedModels = listOf("up-extra"))
        assertTrue(cleanEditDraft.selectableProbeModels(probe, allBoundChannel).isEmpty())

        // saveChannel performs one-shot GET /api/models when state.models is empty before classifying bind vs /unlinked.
        var modelsGetCount = 0
        val bindPaths = mutableListOf<String>()
        val unlinkedPaths = mutableListOf<String>()
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels/probe" ->
                    jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"},{"id":"up-extra"}]}""")
                request.method == "POST" && request.path == "/api/channels" ->
                    jsonResponse("""{"id":"ch-fresh","version":1,"name":"Fresh","base_url":"https://f.example","formats":["openai"]}""", 201)
                request.method == "GET" && request.path == "/api/models" -> {
                    modelsGetCount += 1
                    jsonResponse("""[{"id":"cat-99","key":"imported-m","version":4,"name":"Imported","context_window":128000}]""")
                }
                request.method == "POST" && request.path == "/api/catalog/cat-99/bind" -> {
                    bindPaths += request.path.orEmpty()
                    jsonResponse("""{"id":"cat-99","key":"imported-m","version":5,"name":"Imported","context_window":128000}""")
                }
                request.method == "POST" && request.path == "/api/channels/ch-fresh/unlinked" -> {
                    unlinkedPaths += request.body.readUtf8()
                    jsonResponse("""{"id":"ch-fresh","version":2,"name":"Fresh","base_url":"https://f.example","formats":["openai"]}""", 201)
                }
                request.method == "GET" && request.path == "/api/channels" ->
                    jsonResponse("""[{"id":"ch-fresh","version":2,"name":"Fresh","base_url":"https://f.example","formats":["openai"]}]""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        assertTrue(store.state.value.models.isEmpty())
        val draft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Fresh", baseUrlInput = "https://f.example")
        store.putEditorDraft("channel:new", draft)
        store.probeChannel(draft.buildProbeRequest(), draft.probeKey, draft.draftInstanceId).join()
        val withSelection = (store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft)
            .copy(selectedRemoteModels = setOf("up-imp", "up-extra"))
        store.putEditorDraft("channel:new", withSelection)
        store.saveChannel(
            request = ChannelMutationRequest(name = "Fresh", baseUrl = "https://f.example"),
            channelId = null, submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
            editorRouteKey = "channel:new", submittedDraftInstanceId = withSelection.draftInstanceId,
            selectedRemoteModels = withSelection.selectedRemoteModels,
        ).join()
        assertEquals(1, modelsGetCount)
        assertEquals(listOf("/api/catalog/cat-99/bind"), bindPaths)
        assertEquals(1, unlinkedPaths.size)
        assertTrue(unlinkedPaths.single().contains("up-extra"))
        store.close()
    }

    @Test
    fun channelSaveAbortsBindingWhenCatalogFetchFailsAndRetriesCleanlyOnceCatalogRecovers() = runTest {
        var createCount = 0
        var failModelsOnce = true
        val bindPaths = mutableListOf<String>()
        val unlinkedPaths = mutableListOf<String>()
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels/probe" ->
                    jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"}]}""")
                request.method == "POST" && request.path == "/api/channels" -> {
                    createCount += 1
                    jsonResponse("""{"id":"ch-cat","version":1,"name":"Cat","base_url":"https://c.example","formats":["openai"]}""", 201)
                }
                request.method == "GET" && request.path == "/api/models" -> if (failModelsOnce) {
                    failModelsOnce = false
                    MockResponse().setResponseCode(503).setBody("""{"error":"catalog_unavailable"}""")
                } else {
                    jsonResponse("""[{"id":"cat-55","key":"imported-m","version":2,"name":"Imported","context_window":128000}]""")
                }
                request.method == "POST" && request.path == "/api/catalog/cat-55/bind" -> {
                    bindPaths += request.path.orEmpty()
                    jsonResponse("""{"id":"cat-55","key":"imported-m","version":3,"name":"Imported","context_window":128000}""")
                }
                request.method == "POST" && request.path == "/api/channels/ch-cat/unlinked" -> {
                    unlinkedPaths += request.body.readUtf8()
                    jsonResponse("""{"id":"ch-cat","version":2,"name":"Cat","base_url":"https://c.example","formats":["openai"]}""", 201)
                }
                request.method == "GET" && request.path == "/api/channels" ->
                    jsonResponse("""[{"id":"ch-cat","version":1,"name":"Cat","base_url":"https://c.example","formats":["openai"]}]""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        val draft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "Cat", baseUrlInput = "https://c.example")
        store.putEditorDraft("channel:new", draft)
        store.probeChannel(draft.buildProbeRequest(), draft.probeKey, draft.draftInstanceId).join()
        val withSel = (store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft)
            .copy(selectedRemoteModels = setOf("up-imp"))
        store.putEditorDraft("channel:new", withSel)

        // First save creates channel then aborts binding when GET /api/models fails (zero /unlinked misclassification!).
        var firstOk: Boolean? = null
        store.saveChannel(
            request = ChannelMutationRequest(name = "Cat", baseUrl = "https://c.example"),
            channelId = null, submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
            editorRouteKey = "channel:new", submittedDraftInstanceId = withSel.draftInstanceId,
            selectedRemoteModels = withSel.selectedRemoteModels,
            onComplete = { ok, _ -> firstOk = ok },
        ).join()
        assertEquals(false, firstOk)
        assertEquals(1, createCount)
        assertTrue("Catalog fetch failure must NOT misclassify models as unlinked", unlinkedPaths.isEmpty())
        assertTrue(bindPaths.isEmpty())
        val pendingDraft = store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
        assertEquals("ch-cat", pendingDraft.resourceId)
        assertEquals(setOf("up-imp"), pendingDraft.selectedRemoteModels)

        // Retry skips duplicate createChannel and binds imported model accurately once catalog recovers.
        var retryOk: Boolean? = null
        store.saveChannel(
            request = ChannelMutationRequest(name = "Cat", baseUrl = "https://c.example", version = pendingDraft.resourceVersion),
            channelId = pendingDraft.resourceId, submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"),
            editorRouteKey = "channel:new", submittedDraftInstanceId = pendingDraft.draftInstanceId,
            selectedRemoteModels = pendingDraft.selectedRemoteModels,
            onComplete = { ok, _ -> retryOk = ok },
        ).join()
        assertEquals(true, retryOk)
        assertEquals(1, createCount)
        assertEquals(listOf("/api/catalog/cat-55/bind"), bindPaths)
        assertTrue(unlinkedPaths.isEmpty())
        store.close()
    }

    @Test
    fun channelSaveCapturesProbeSynchronouslyAndSkipsBindingIfConnectionDiverged() = runTest {
        val bindPaths = mutableListOf<String>(); val unlinkedPaths = mutableListOf<String>()
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels/probe" -> jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"}]}""")
                request.method == "POST" && request.path == "/api/channels" -> jsonResponse("""{"id":"ch-sync","version":1,"name":"S","base_url":"https://a.example","formats":["openai"]}""", 201)
                request.method == "GET" && request.path == "/api/models" -> jsonResponse("""[{"id":"cat-1","key":"imported-m","version":2,"name":"Imported","context_window":128000}]""")
                request.method == "POST" && request.path == "/api/catalog/cat-1/bind" -> { bindPaths += request.path.orEmpty(); jsonResponse("""{"id":"cat-1","key":"imported-m","version":3,"name":"Imported","context_window":128000}""") }
                request.method == "POST" && request.path == "/api/channels/ch-sync/unlinked" -> { unlinkedPaths += request.body.readUtf8(); jsonResponse("""{"id":"ch-sync","version":2,"name":"S","base_url":"https://a.example","formats":["openai"]}""", 201) }
                request.method == "GET" && request.path == "/api/channels" -> jsonResponse("""[{"id":"ch-sync","version":1,"name":"S","base_url":"https://a.example","formats":["openai"]}]""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val store = SettingsStore(SettingsAdminClient(httpClient), StandardTestDispatcher(testScheduler))
        val draft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "S", baseUrlInput = "https://a.example")
        store.putEditorDraft("channel:new", draft)
        store.probeChannel(draft.buildProbeRequest(), draft.probeKey, draft.draftInstanceId).join()
        val withSel = (store.state.value.editorDrafts["channel:new"] as SettingsChannelDraft).copy(selectedRemoteModels = setOf("up-imp"))
        store.putEditorDraft("channel:new", withSel)

        // 1. Mutating baseUrl BEFORE coroutine starts diverges connection signature -> skip binding (0 bind, 0 unlinked)!
        val divergedJob = store.saveChannel(
            request = ChannelMutationRequest(name = "S", baseUrl = "https://a.example"), channelId = null,
            submittedDraftRevision = store.state.value.draftRevisionFor("channel:new"), editorRouteKey = "channel:new",
            submittedDraftInstanceId = withSel.draftInstanceId, selectedRemoteModels = withSel.selectedRemoteModels,
        )
        store.putEditorDraft("channel:new", withSel.copy(baseUrlInput = "https://other.example"))
        divergedJob.join()
        assertTrue("Diverged connection must skip binding", bindPaths.isEmpty() && unlinkedPaths.isEmpty())

        // 2. Non-connection edit (nameInput only) BEFORE coroutine starts retains synchronously captured probe and binds accurately!
        val draft2 = SettingsChannelDraft(routeKey = "channel:new2", nameInput = "S", baseUrlInput = "https://a.example")
        store.putEditorDraft("channel:new2", draft2)
        store.probeChannel(draft2.buildProbeRequest(), draft2.probeKey, draft2.draftInstanceId).join()
        val withSel2 = (store.state.value.editorDrafts["channel:new2"] as SettingsChannelDraft).copy(selectedRemoteModels = setOf("up-imp"))
        store.putEditorDraft("channel:new2", withSel2)
        val sameConnJob = store.saveChannel(
            request = ChannelMutationRequest(name = "S", baseUrl = "https://a.example"), channelId = null,
            submittedDraftRevision = store.state.value.draftRevisionFor("channel:new2"), editorRouteKey = "channel:new2",
            submittedDraftInstanceId = withSel2.draftInstanceId, selectedRemoteModels = withSel2.selectedRemoteModels,
        )
        store.putEditorDraft("channel:new2", withSel2.copy(nameInput = "RenamedOnly"))
        sameConnJob.join()
        assertEquals(listOf("/api/catalog/cat-1/bind"), bindPaths)
        assertTrue(unlinkedPaths.isEmpty())
        store.close()
    }

    @Test
    fun channelSaveAbortsBindAfterListModelsDriftAndRefreshesCatalogOn409Conflict() = runBlocking {
        // 1. Editing baseUrl while GET /api/models is in flight aborts binding after listModels resumes.
        val modelsStarted = CompletableDeferred<Unit>()
        val releaseModels = CompletableDeferred<Unit>()
        val driftBinds = mutableListOf<String>()
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "POST" && request.path == "/api/channels/probe" -> jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"}]}""")
                request.method == "POST" && request.path == "/api/channels" -> jsonResponse("""{"id":"ch-drift","version":1,"name":"D","base_url":"https://a.example","formats":["openai"]}""", 201)
                request.method == "GET" && request.path == "/api/models" -> {
                    modelsStarted.complete(Unit); runBlocking { releaseModels.await() }
                    jsonResponse("""[{"id":"cat-1","key":"imported-m","version":2,"name":"Imported","context_window":128000}]""")
                }
                request.method == "POST" && request.path == "/api/catalog/cat-1/bind" -> { driftBinds += request.path.orEmpty(); jsonResponse("""{"id":"cat-1","key":"imported-m","version":3,"name":"Imported","context_window":128000}""") }
                else -> MockResponse().setResponseCode(404)
            }
        }
        val driftStore = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        val driftDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "D", baseUrlInput = "https://a.example")
        driftStore.putEditorDraft("channel:new", driftDraft)
        driftStore.probeChannel(driftDraft.buildProbeRequest(), driftDraft.probeKey, driftDraft.draftInstanceId).join()
        val driftSel = (driftStore.state.value.editorDrafts["channel:new"] as SettingsChannelDraft).copy(selectedRemoteModels = setOf("up-imp"))
        driftStore.putEditorDraft("channel:new", driftSel)
        val driftJob = driftStore.saveChannel(
            request = ChannelMutationRequest(name = "D", baseUrl = "https://a.example"), channelId = null,
            submittedDraftRevision = driftStore.state.value.draftRevisionFor("channel:new"), editorRouteKey = "channel:new",
            submittedDraftInstanceId = driftSel.draftInstanceId, selectedRemoteModels = driftSel.selectedRemoteModels,
        )
        withTimeout(5_000L) { modelsStarted.await() }
        val liveAfterCreate = driftStore.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
        driftStore.putEditorDraft("channel:new", liveAfterCreate.copy(baseUrlInput = "https://changed.example"))
        releaseModels.complete(Unit)
        driftJob.join()
        assertTrue("Connection drift during listModels must abort binding", driftBinds.isEmpty())
        driftStore.close()

        // 2. HTTP 409 on bindModelToChannel refreshes cached catalog models so immediate retry submits version 2!
        var modelListCalls = 0
        val bindVersions = mutableListOf<Int>()
        server.dispatcher = object : okhttp3.mockwebserver.Dispatcher() {
            override fun dispatch(request: okhttp3.mockwebserver.RecordedRequest): MockResponse = when {
                request.method == "GET" && request.path == "/api/models" -> {
                    val ver = if (++modelListCalls == 1) 1 else 2
                    jsonResponse("""[{"id":"cat-409","key":"imported-m","version":$ver,"name":"Imported","context_window":128000}]""")
                }
                request.method == "POST" && request.path == "/api/channels/probe" -> jsonResponse("""{"auth":"ok","models":[{"id":"up-imp","match":"imported-m"}]}""")
                request.method == "POST" && request.path == "/api/channels" -> jsonResponse("""{"id":"ch-409","version":1,"name":"C","base_url":"https://a.example","formats":["openai"]}""", 201)
                request.method == "POST" && request.path == "/api/catalog/cat-409/bind" -> {
                    val v = Json.parseToJsonElement(request.body.readUtf8()).jsonObject["version"]!!.jsonPrimitive.int
                    bindVersions += v
                    if (v == 1) MockResponse().setResponseCode(409).setBody("""{"error":"version_conflict"}""")
                    else jsonResponse("""{"id":"cat-409","key":"imported-m","version":3,"name":"Imported","context_window":128000}""")
                }
                request.method == "GET" && request.path == "/api/channels" -> jsonResponse("""[{"id":"ch-409","version":1,"name":"C","base_url":"https://a.example","formats":["openai"]}]""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val conflictStore = SettingsStore(SettingsAdminClient(httpClient), Dispatchers.Default)
        conflictStore.loadModels().join()
        assertEquals(1L, conflictStore.state.value.models.single().version)
        val cDraft = SettingsChannelDraft(routeKey = "channel:new", nameInput = "C", baseUrlInput = "https://a.example")
        conflictStore.putEditorDraft("channel:new", cDraft)
        conflictStore.probeChannel(cDraft.buildProbeRequest(), cDraft.probeKey, cDraft.draftInstanceId).join()
        val cSel = (conflictStore.state.value.editorDrafts["channel:new"] as SettingsChannelDraft).copy(selectedRemoteModels = setOf("up-imp"))
        conflictStore.putEditorDraft("channel:new", cSel)
        var firstOk: Boolean? = null
        conflictStore.saveChannel(
            request = ChannelMutationRequest(name = "C", baseUrl = "https://a.example"), channelId = null,
            submittedDraftRevision = conflictStore.state.value.draftRevisionFor("channel:new"), editorRouteKey = "channel:new",
            submittedDraftInstanceId = cSel.draftInstanceId, selectedRemoteModels = cSel.selectedRemoteModels,
            onComplete = { ok, _ -> firstOk = ok },
        ).join()
        assertEquals(false, firstOk)
        assertEquals(2L, conflictStore.state.value.models.single().version)
        val retryDraft = conflictStore.state.value.editorDrafts["channel:new"] as SettingsChannelDraft
        var retryOk: Boolean? = null
        conflictStore.saveChannel(
            request = ChannelMutationRequest(name = "C", baseUrl = "https://a.example", version = retryDraft.resourceVersion), channelId = retryDraft.resourceId,
            submittedDraftRevision = conflictStore.state.value.draftRevisionFor("channel:new"), editorRouteKey = "channel:new",
            submittedDraftInstanceId = retryDraft.draftInstanceId, selectedRemoteModels = retryDraft.selectedRemoteModels,
            onComplete = { ok, _ -> retryOk = ok },
        ).join()
        assertEquals(true, retryOk)
        assertEquals(listOf(1, 2), bindVersions)
        conflictStore.close()
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse()
            .setResponseCode(code)
            .setHeader("Content-Type", "application/json")
            .setBody(body)
}
