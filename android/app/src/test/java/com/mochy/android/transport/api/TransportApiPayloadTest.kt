package com.mochy.android.transport.api

import com.mochy.android.domain.chat.AGUIEvent
import com.mochy.android.domain.chat.AgentSelectionPayload
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.session.AgentEnvironmentPolicy
import com.mochy.android.domain.session.AgentSpec
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import com.mochy.android.domain.workspace.PushDeviceRegistration
import com.mochy.android.domain.workspace.SandboxRuntimeState
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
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

/**
 * Unit tests covering L1 domain API payload serialization, HTTP 409 conflict decoding
 * (`delete_impact_changed`, `world_busy`), Go `internal/push/httpapi` JSON alignment,
 * AG-UI SSE frame decoding, and `terminal.v1` URL / origin construction.
 */
class TransportApiPayloadTest {
    private lateinit var server: MockWebServer
    private lateinit var httpClient: HTTPClient
    private lateinit var sseClient: SSEClient

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        val baseUrl = server.url("").toString().trimEnd('/')
        httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "bearer-test-token" },
        )
        sseClient = SSEClient(httpClient)
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun pushClient_putDevice_sendsExactThreeFieldGoPayload() = runTest {
        server.enqueue(MockResponse().setResponseCode(204))
        val client = PushClient(httpClient)
        val mixedCaseToken = "fCm_Token-AaBbCcDdEeFfGgHhIiJjKkLlMmNnOoPpQqRrSsTt0123456789:XYZ"

        client.registerDevice(
            deviceId = "android-device-01",
            deviceToken = mixedCaseToken,
            environment = PushDeviceRegistration.ENV_PRODUCTION,
        )

        val recorded = server.takeRequest()
        assertEquals("PUT", recorded.method)
        assertEquals("/api/push/devices/android-device-01", recorded.path)
        assertEquals("Bearer bearer-test-token", recorded.getHeader("Authorization"))

        val bodyObj = Json.parseToJsonElement(recorded.body.readUtf8()) as JsonObject
        assertEquals(setOf("platform", "environment", "device_token"), bodyObj.keys)
        assertEquals("android", (bodyObj["platform"] as JsonPrimitive).contentOrNull)
        assertEquals("production", (bodyObj["environment"] as JsonPrimitive).contentOrNull)
        assertEquals(mixedCaseToken, (bodyObj["device_token"] as JsonPrimitive).contentOrNull)
    }

    @Test
    fun pushClient_deleteDevice_targetsExactGoRoute() = runTest {
        server.enqueue(MockResponse().setResponseCode(204))
        val client = PushClient(httpClient)

        client.unregisterDevice("android-device-01")

        val recorded = server.takeRequest()
        assertEquals("DELETE", recorded.method)
        assertEquals("/api/push/devices/android-device-01", recorded.path)
    }

    @Test
    fun cloudSpaceClient_delete409ImpactChanged_returnsRefreshedImpact() = runTest {
        val conflictBody = """
            {
              "error": "delete_impact_changed",
              "message": "file references changed",
              "impact": {
                "affected_files": 3,
                "session_count": 2,
                "total_refs": 5,
                "sibling_copies": 1,
                "impact_token": "tok_refreshed_987"
              }
            }
        """.trimIndent()
        server.enqueue(
            MockResponse()
                .setResponseCode(409)
                .setHeader("Content-Type", "application/json")
                .setBody(conflictBody),
        )
        val client = CloudSpaceClient(httpClient)

        val result = client.deleteEntry(
            entryId = "f_entry_42",
            isDir = false,
            force = true,
            impactToken = "tok_stale_123",
        )

        val recorded = server.takeRequest()
        assertEquals("DELETE", recorded.method)
        assertTrue(recorded.path.orEmpty().startsWith("/api/cloud-space/entries/f_entry_42"))
        assertTrue(recorded.path.orEmpty().contains("force=true"))
        assertTrue(recorded.path.orEmpty().contains("impact_token=tok_stale_123"))

        assertTrue(result is CloudSpaceDeleteResult.ConflictImpactChanged)
        val conflict = result as CloudSpaceDeleteResult.ConflictImpactChanged
        assertEquals(3, conflict.impact.affectedFiles)
        assertEquals(2, conflict.impact.sessionCount)
        assertEquals(5, conflict.impact.totalRefs)
        assertEquals(1, conflict.impact.siblingCopies)
        assertEquals("tok_refreshed_987", conflict.impact.impactToken)
        assertTrue(conflict.impact.requiresForceConfirmation)
    }

    @Test
    fun cloudSpaceClient_uploadBatch_executesPlanPutAndCommit() = runTest {
        val putUrl = server.url("/signed/upload/obj_1").toString()
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    {
                      "files": [
                        {
                          "rel": "notes.txt",
                          "status": "upload",
                          "object_id": "obj_1",
                          "upload_url": "$putUrl",
                          "headers": { "X-Upload-Sig": "sig-abc" }
                        },
                        {
                          "rel": "existing.txt",
                          "status": "unchanged"
                        }
                      ],
                      "expires_in": 300
                    }
                    """.trimIndent(),
                ),
        )
        server.enqueue(MockResponse().setResponseCode(200))
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    {
                      "files": [
                        {
                          "id": "entry_notes",
                          "name": "notes.txt",
                          "path": "Docs/notes.txt",
                          "is_dir": false,
                          "size": 11,
                          "content_type": "text/plain",
                          "created_at": "2026-12-25T10:00:00Z"
                        }
                      ]
                    }
                    """.trimIndent(),
                ),
        )

        val client = CloudSpaceClient(httpClient)
        val outcome = client.uploadBatch(
            targetDirPath = "Docs",
            files = listOf(
                CloudSpaceUploadInput("notes.txt", "hello world".toByteArray(), "text/plain"),
                CloudSpaceUploadInput("existing.txt", "same".toByteArray(), "text/plain"),
            ),
        )

        assertEquals(1, outcome.uploadedEntries.size)
        assertEquals("Docs/notes.txt", outcome.uploadedEntries.first().path)
        assertEquals(listOf("existing.txt"), outcome.deduplicatedPaths)
        assertTrue(outcome.rejectedErrors.isEmpty())

        val planReq = server.takeRequest()
        assertEquals("POST", planReq.method)
        assertEquals("/api/cloud-space/upload-plan", planReq.path)

        val putReq = server.takeRequest()
        assertEquals("PUT", putReq.method)
        assertEquals("/signed/upload/obj_1", putReq.path)
        assertEquals("sig-abc", putReq.getHeader("X-Upload-Sig"))
        assertNull(putReq.getHeader("Authorization"))
        assertEquals("hello world", putReq.body.readUtf8())

        val commitReq = server.takeRequest()
        assertEquals("POST", commitReq.method)
        assertEquals("/api/cloud-space/commit", commitReq.path)
        assertTrue(commitReq.body.readUtf8().contains("\"obj_1\""))
    }

    @Test
    fun environmentsClient_sleep409WorldBusy_decodesActiveHolds() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(409)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    {
                      "error": "world_busy",
                      "message": "environment has active operations",
                      "active_holds": ["run", "terminal", "bg_exec"]
                    }
                    """.trimIndent(),
                ),
        )
        val client = EnvironmentsClient(httpClient)

        val result = client.sleepEnvironment("world-alpha")

        val recorded = server.takeRequest()
        assertEquals("POST", recorded.method)
        assertEquals("/api/environments/world-alpha/sleep", recorded.path)
        assertTrue(result is EnvironmentLifecycleResult.Busy)
        val busy = result as EnvironmentLifecycleResult.Busy
        assertEquals("world_busy", busy.conflict.error)
        assertEquals(listOf("run", "terminal", "bg_exec"), busy.conflict.activeHolds)
        assertEquals("对话运行中、终端会话、后台命令", busy.conflict.chineseSummary)
    }

    @Test
    fun environmentsClient_listAndWake_parsesSandboxAndMachine() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    [
                      {
                        "id": "sb-1",
                        "world_id": "w-1",
                        "kind": "container",
                        "persistent": true,
                        "is_default": true,
                        "name": "Dev Box",
                        "state": "sleeping",
                        "cpu_cores": 4.0,
                        "memory_bytes": 8589934592
                      },
                      {
                        "id": "m-1",
                        "kind": "user_machine",
                        "name": "Studio Mac",
                        "hostname": "studio.local",
                        "os": "darwin",
                        "arch": "arm64",
                        "state": "running",
                        "work_dir": "/workspace"
                      }
                    ]
                    """.trimIndent(),
                ),
        )
        val client = EnvironmentsClient(httpClient)
        val catalog = client.fetchEnvironmentsCatalog()

        assertEquals(1, catalog.sandboxes.size)
        assertEquals("w-1", catalog.sandboxes.first().id)
        assertEquals(SandboxRuntimeState.SLEEPING, catalog.sandboxes.first().state)
        assertEquals(8192, catalog.sandboxes.first().memoryMib)
        assertEquals(1, catalog.machines.size)
        assertTrue(catalog.machines.first().online)
    }

    @Test
    fun capabilitiesClient_fetchCapabilities_omitsAuthHeader() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    {
                      "form": "cloud",
                      "identity": "oidc",
                      "sandboxes": ["docker"],
                      "cloud_space": true,
                      "machines_enabled": true,
                      "push": true
                    }
                    """.trimIndent(),
                ),
        )
        val client = CapabilitiesClient(httpClient)
        val caps = client.fetchCapabilities()

        val recorded = server.takeRequest()
        assertEquals("/api/capabilities", recorded.path)
        assertNull(recorded.getHeader("Authorization"))
        assertEquals("cloud", caps.form)
        assertTrue(caps.cloudSpace)
        assertTrue(caps.push)
        assertTrue(caps.showEnvironmentsTab)
    }

    @Test
    fun chatBranchClient_sendAndStreamAgui_decodesProtocolFrames() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(202)
                .setHeader("Content-Type", "application/json")
                .setBody("""{"run":"run-1","tree":"tree-1","branch":"br-1","queued":false}"""),
        )
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(
                    "id: 1.1\n" +
                        "data: {\"type\":\"RUN_STARTED\",\"threadId\":\"tree-1\",\"runId\":\"run-1\",\"protocolVersion\":\"1.0\"}\n\n" +
                        "id: 1.2\n" +
                        "data: {\"type\":\"TEXT_MESSAGE_CONTENT\",\"messageId\":\"msg-1\",\"delta\":\"Hello\"}\n\n",
                ),
        )
        val client = ChatBranchClient(httpClient, sseClient)

        val admitted = client.sendMessage(
            branchId = "br-1",
            request = SendTurnRequest(
                idempotencyKey = "key-1",
                content = "Hi",
                agent = AgentSelectionPayload(model = "gpt-5", thinking = "high"),
                deliver = QueuedDeliveryMode.RUN_END,
            ),
        )
        assertEquals("run-1", admitted.runId)
        assertEquals("br-1", admitted.branchId)

        val sendReq = server.takeRequest()
        assertEquals("/api/branches/br-1/messages", sendReq.path)
        val sentJson = Json.parseToJsonElement(sendReq.body.readUtf8()) as JsonObject
        assertEquals("key-1", (sentJson["key"] as JsonPrimitive).contentOrNull)
        assertEquals("run_end", (sentJson["deliver"] as JsonPrimitive).contentOrNull)

        val frames = client.streamBranchEvents(branchId = "br-1", cursor = "1.0", lastEventId = "1.0").toList()
        val streamReq = server.takeRequest()
        assertTrue(streamReq.path.orEmpty().startsWith("/api/branches/br-1/events"))
        assertTrue(streamReq.path.orEmpty().contains("profile=3"))
        assertTrue(streamReq.path.orEmpty().contains("remnant=1"))
        assertEquals("1.0", streamReq.getHeader("Last-Event-ID"))
        assertEquals(2, frames.size)
        assertTrue(frames[0].event is AGUIEvent.RunStarted)
        val delta = frames[1].event as AGUIEvent.TextMessageContent
        assertEquals("Hello", delta.delta)
    }

    @Test
    fun settingsAdminClient_usageSummaryAndTimeZone_alignWithGoWireFormat() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody("""{"time_zone":"Asia/Shanghai"}"""),
        )
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    [
                      {
                        "user_id": "u-1",
                        "user_name": "Alice",
                        "model": "claude-sonnet",
                        "calls": 10,
                        "prompt_tokens": 1000,
                        "completion_tokens": 500,
                        "cached_tokens": 200,
                        "total_tokens": 1500,
                        "failures": 1,
                        "cost_usd": 0.42
                      }
                    ]
                    """.trimIndent(),
                ),
        )
        val client = SettingsAdminClient(httpClient)
        assertEquals("Asia/Shanghai", client.updateTimeZone("Asia/Shanghai"))
        val tzReq = server.takeRequest()
        assertEquals("PUT", tzReq.method)
        assertEquals("/api/user/time-zone", tzReq.path)

        val report = client.fetchUsageSummary()
        assertEquals(1, report.rows.size)
        assertEquals(1500L, report.totals.totalTokens)
        assertEquals(1L, report.totals.failedCount)
        assertEquals(0.42, report.totals.estimatedCostUsd, 0.0001)
    }

    @Test
    fun agentCatalogAndTerminalUrlBuilders_encodeSpecCorrectly() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(201)
                .setHeader("Content-Type", "application/json")
                .setBody(
                    """
                    {
                      "id": "custom-1",
                      "version": 1,
                      "spec": {
                        "name": "Reviewer",
                        "description": "Code reviewer",
                        "instructions": "Be thorough",
                        "model": "m-1",
                        "model_key": "claude-sonnet",
                        "thinking": "high",
                        "tool_groups": ["web"],
                        "skills": ["diff"],
                        "memory_sections": ["prefs"],
                        "env_policy": "isolated"
                      }
                    }
                    """.trimIndent(),
                ),
        )
        val catalogClient = AgentCatalogClient(httpClient)
        val created = catalogClient.createCustomAgent(
            AgentSpec(
                name = "Reviewer",
                description = "Code reviewer",
                modelId = "claude-sonnet",
                thinkingTier = "high",
                systemPrompt = "Be thorough",
                tools = listOf("web"),
                skills = listOf("diff"),
                memorySections = listOf("prefs"),
                envPolicy = AgentEnvironmentPolicy.ISOLATED,
            ),
        )
        assertEquals("custom-1", created.id)
        assertEquals(AgentEnvironmentPolicy.ISOLATED, created.spec.envPolicy)

        val wsUrl = TerminalSessionClient.buildTerminalWebSocketUrl(
            baseUrl = "https://mochy.example.com:8443",
            envId = "env-1",
            cols = 120,
            rows = 40,
        )
        assertEquals("wss://mochy.example.com:8443/api/environments/env-1/terminal?cols=120&rows=40", wsUrl)
        assertEquals("https://mochy.example.com:8443", TerminalSessionClient.deriveOriginHeader("https://mochy.example.com:8443/prefix"))

        val outboundWithParts = buildOutboundMessageWire(
            content = "ignored",
            parts = listOf(
                MessagePart.Text("caption"),
                MessagePart.ImageAttachment(id = "img-1", ref = "u/o1/sample.png", mimeType = "image/png"),
            ),
        )
        assertNull(outboundWithParts.content)
        assertNotNull(outboundWithParts.parts)
        assertFalse(outboundWithParts.parts.isNullOrEmpty())
        assertEquals(MessageRole.USER, MessageRole.USER)
    }

    @Test
    fun chatBranchClient_inboxAndQuestions404_returnEmptyLists() = runTest {
        server.enqueue(MockResponse().setResponseCode(404).setBody("""{"error":"branch not found"}"""))
        server.enqueue(MockResponse().setResponseCode(404).setBody("""{"error":"branch not found"}"""))
        val client = ChatBranchClient(httpClient, sseClient)

        assertTrue(client.listQueuedTurns("missing-branch").isEmpty())
        val interactions = client.listPendingInteractions("missing-branch")
        assertTrue(interactions.questions.isEmpty())
        assertTrue(interactions.gateApprovals.isEmpty())
    }

    @Test
    fun capabilitiesClient_probeServer_omitsAuthAndReusesSharedClient() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "application/json")
                .setBody("""{"form":"single","identity":"local","cloud_space":true}"""),
        )
        val probeTarget = server.url("").toString().trimEnd('/')
        val primaryClient = HTTPClient(
            baseUrlProvider = { "https://primary.invalid" },
            bearerTokenProvider = { "must-not-leak" },
        )
        val client = CapabilitiesClient(primaryClient)
        val caps = client.probeServer(probeTarget)

        val recorded = server.takeRequest()
        assertEquals("/api/capabilities", recorded.path)
        assertNull(recorded.getHeader("Authorization"))
        assertEquals("single", caps.form)
        assertTrue(caps.cloudSpace)
    }

    @Test
    fun activityStreamClient_usesGetByDefaultAndPostWhenLimitOrKnownProvided() = runTest {
        val ssePayload = "event: snapshot\ndata: {\"trees\":{},\"next_cursor\":\"c1\"}\n\n"
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(ssePayload),
        )
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(ssePayload),
        )
        val client = ActivityStreamClient(httpClient, sseClient)

        val getEvents = client.streamActivity().toList()
        assertEquals(1, getEvents.size)
        val getReq = server.takeRequest()
        assertEquals("GET", getReq.method)
        assertEquals("/api/activity/stream", getReq.path)

        val postEvents = client.streamActivity(limit = 50, known = mapOf("tree-1" to 4L)).toList()
        assertEquals(1, postEvents.size)
        val postReq = server.takeRequest()
        assertEquals("POST", postReq.method)
        assertEquals("/api/activity/stream", postReq.path)
        val bodyObj = Json.parseToJsonElement(postReq.body.readUtf8()) as JsonObject
        assertEquals(setOf("limit", "known"), bodyObj.keys)
        assertEquals("50", (bodyObj["limit"] as JsonPrimitive).contentOrNull)
        val knownObj = bodyObj["known"] as JsonObject
        assertEquals("4", (knownObj["tree-1"] as JsonPrimitive).contentOrNull)
    }

    @Test
    fun terminalSessionClient_closesSupersededSocketOnConcurrentCloseAndFiresScoped401() = runTest {
        val serverBase = server.url("").toString().trimEnd('/')
        var capturedBase: String? = null
        var capturedToken: String? = null

        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))
        val client = TerminalSessionClient(
            httpClient = HTTPClient(
                baseUrlProvider = { serverBase },
                bearerTokenProvider = { "term-token" },
            ),
            onUnauthorizedWithContext = { base, token ->
                capturedBase = base
                capturedToken = token
            },
        )
        val events = client.connect(envId = "env-1", cols = 80, rows = 24).toList()
        assertTrue(events.any { it is TerminalInboundEvent.Error })
        assertEquals(serverBase, capturedBase)
        assertEquals("term-token", capturedToken)

        // Calling close() during an open WebSocket connect must tear down the superseded socket.
        server.enqueue(MockResponse().withWebSocketUpgrade(object : okhttp3.WebSocketListener() {}))
        val job = launch {
            client.connect(envId = "env-2", cols = 80, rows = 24).toList()
        }
        client.close(reason = "user cancelled")
        job.cancel()
        assertFalse(client.sendInput("ls\n".toByteArray()))
        assertFalse(client.sendResize(100, 30))
    }
}
