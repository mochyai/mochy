package com.mochy.android.stores

import com.mochy.android.domain.chat.AGUIEvent
import com.mochy.android.domain.chat.AGUIStreamReducer
import com.mochy.android.domain.chat.AGUIStreamState
import com.mochy.android.domain.workspace.BranchFocusTarget
import com.mochy.android.domain.workspace.BranchWorldMount
import com.mochy.android.domain.workspace.DraftBranchEnvironment
import com.mochy.android.domain.workspace.InitialBranchEnvironment
import com.mochy.android.domain.workspace.InitialBranchFocus
import com.mochy.android.domain.workspace.StreamEnvironmentFocus
import com.mochy.android.domain.workspace.hasActiveFocus
import com.mochy.android.domain.workspace.parseEnvironmentToolFocus
import com.mochy.android.transport.TransportConfig
import com.mochy.android.transport.api.BranchEnvironmentClient
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.SendTurnRequest
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class BranchEnvironmentMultiMountTest {
    private lateinit var server: MockWebServer

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun draftEnvironmentSupportsMultiMountOfflineMountAndPreservesFocus() {
        val initial = DraftBranchEnvironment()
        val seeded = initial.resolveEffective(defaultMachineId = "m1", envLocked = false)
        assertEquals(listOf("m1"), seeded.mountedMachineIds)
        assertEquals(BranchFocusTarget.Machine("m1"), seeded.focus)

        // Mounting a second machine (even offline) keeps focus on m1.
        val withM2 = initial.mountMachine("m2", online = false, defaultMachineId = "m1", hasSandbox = false, envLocked = false)
        assertEquals(listOf("m1", "m2"), withM2.mountedMachineIds)
        assertEquals(BranchFocusTarget.Machine("m1"), withM2.focus)

        // Mounting a persistent workspace also keeps focus on m1.
        val withWorld = withM2.mountWorld(
            BranchWorldMount("w1", "DevBox", "persistent_workspace"),
            defaultMachineId = "m1",
            hasSandbox = true,
            envLocked = false,
        )
        assertEquals(listOf("w1"), withWorld.mountedWorlds.map { it.worldId })
        assertEquals(BranchFocusTarget.Machine("m1"), withWorld.focus)

        // Removing the default machine records it in unmountedMachineIds and skips offline m2,
        // falling back to the mounted workspace w1 instead of focusing an offline computer.
        val afterRemoveDefault = withWorld.unmountMachine("m1", onlineMachineIds = setOf("m1"), defaultMachineId = "m1", envLocked = false)
        assertEquals(listOf("m2"), afterRemoveDefault.mountedMachineIds)
        assertEquals(listOf("m1"), afterRemoveDefault.unmountedMachineIds)
        assertEquals(BranchFocusTarget.Sandbox("w1", "DevBox"), afterRemoveDefault.focus)

        val payload = afterRemoveDefault.toInitialEnvironment(defaultMachineId = "m1", envLocked = false)
        assertEquals(
            InitialBranchEnvironment(
                machineIds = listOf("m2"),
                worldIds = listOf("w1"),
                unmountedMachineIds = listOf("m1"),
                focus = InitialBranchFocus(kind = "sandbox", worldId = "w1"),
            ),
            payload,
        )
    }

    @Test
    fun mountAutoFocusesOnlyWhenNoActiveFocusAndTargetOnline() {
        val empty = DraftBranchEnvironment(edited = true, focus = BranchFocusTarget.None)
        assertFalse(hasActiveFocus(emptyList(), emptyList(), BranchFocusTarget.None, hasSandbox = false))

        // Mounting an offline machine without active focus does NOT focus it.
        val offlineMounted = empty.mountMachine("m_off", online = false, defaultMachineId = "", hasSandbox = false, envLocked = false)
        assertEquals(listOf("m_off"), offlineMounted.mountedMachineIds)
        assertEquals(BranchFocusTarget.None, offlineMounted.focus)

        // Mounting an online machine without active focus DOES auto-focus it.
        val onlineMounted = offlineMounted.mountMachine("m_on", online = true, defaultMachineId = "", hasSandbox = false, envLocked = false)
        assertEquals(listOf("m_off", "m_on"), onlineMounted.mountedMachineIds)
        assertEquals(BranchFocusTarget.Machine("m_on"), onlineMounted.focus)

        // Mounting the first workspace while focused only on implicit base_sandbox auto-focuses it.
        val firstWorld = empty.mountWorld(
            BranchWorldMount("w1", "DevBox", "persistent_workspace"),
            defaultMachineId = "",
            hasSandbox = true,
            envLocked = false,
        )
        assertEquals(BranchFocusTarget.Sandbox("w1", "DevBox"), firstWorld.focus)
    }

    @Test
    fun reducerParsesEnvironmentToolHopsAndPreservesReconnectEquivalence() {
        val machineJson = """{"environment_id":"m2","info":{"id":"m2","type":"user_machine","meta":{"name":"Studio"}}}"""
        val worldJson = """{"environment_id":"w_dev","info":{"id":"w_dev","type":"workspace","meta":{"name":"DevBox"}}}"""
        assertEquals(StreamEnvironmentFocus.Machine("m2"), parseEnvironmentToolFocus("Environment", machineJson))
        assertEquals(StreamEnvironmentFocus.Sandbox("w_dev", "DevBox"), parseEnvironmentToolFocus("use_environment", worldJson))
        assertNull(parseEnvironmentToolFocus("Environment", """{"error":"denied","environment_id":"m3","info":{"id":"m3","type":"user_machine"}}"""))

        val events = listOf(
            """{"type":"RUN_STARTED","threadId":"br-1","runId":"r1"}""",
            """{"type":"TOOL_CALL_START","toolCallId":"tc1","toolCallName":"Environment","parentMessageId":"a1"}""",
            """{"type":"TOOL_CALL_END","toolCallId":"tc1"}""",
            """{"type":"TOOL_CALL_RESULT","messageId":"tm1","toolCallId":"tc1","content":${Json.encodeToString(kotlinx.serialization.serializer<String>(), machineJson)}}""",
            """{"type":"TOOL_CALL_START","toolCallId":"tc2","toolCallName":"use_environment","parentMessageId":"a1"}""",
            """{"type":"TOOL_CALL_END","toolCallId":"tc2"}""",
            """{"type":"TOOL_CALL_RESULT","messageId":"tm2","toolCallId":"tc2","content":${Json.encodeToString(kotlinx.serialization.serializer<String>(), worldJson)}}""",
            """{"type":"CUSTOM","name":"machine_mount","value":{"machine_id":"m1"}}""",
        )

        var full = AGUIStreamState(branchId = "br-1")
        events.forEachIndexed { idx, raw ->
            full = AGUIStreamReducer.reduceRawJson(full, raw, sseEventId = "c-1", eventSeq = (idx + 1).toLong())
        }
        assertEquals(StreamEnvironmentFocus.Machine("m1"), full.latestEnvironmentFocus)

        // Verify reconnect replay equivalence at every cut point.
        for (cut in 1 until events.size) {
            var part = AGUIStreamState(branchId = "br-1")
            for (i in 0 until cut) {
                part = AGUIStreamReducer.reduceRawJson(part, events[i], sseEventId = "c-1", eventSeq = (i + 1).toLong())
            }
            var resumed = AGUIStreamReducer.prepareForReconnect(part)
            events.forEachIndexed { idx, raw ->
                resumed = AGUIStreamReducer.reduceRawJson(resumed, raw, sseEventId = "c-1", eventSeq = (idx + 1).toLong())
            }
            assertEquals("Reconnect equivalence failed at cut=$cut", full.copy(requestedOffset = resumed.requestedOffset), resumed)
        }
    }

    @Test
    fun createTreeSendsEnvironmentAndPanelStorePreservesFocusOnExistingBranch() = runTest {
        val http = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok_test" },
            config = TransportConfig(),
        )
        val chatClient = ChatBranchClient(http, SSEClient(http))
        val envClient = BranchEnvironmentClient(http)
        val panelStore = SessionPanelStore(
            resourcesClient = SessionResourcesClient(http),
            treeClient = ConversationTreeClient(http),
            dispatcher = Dispatchers.Unconfined,
            branchEnvClient = envClient,
        )

        // 1. POST /api/trees encodes multi-mount environment and omits legacy mount.
        server.enqueue(MockResponse().setResponseCode(202).setBody("""{"tree":"t1","branch":"b1","run":"r1","queued":false}"""))
        chatClient.createTreeAndSend(
            SendTurnRequest(
                idempotencyKey = "k1",
                content = "hi",
                mount = "legacy_ignored",
                environment = InitialBranchEnvironment(
                    machineIds = listOf("m1", "m2"),
                    worldIds = listOf("w1"),
                    unmountedMachineIds = listOf("m_old"),
                    focus = InitialBranchFocus(kind = "machine", machineId = "m1"),
                ),
            ),
        )
        val createReq = server.takeRequest()
        assertEquals("/api/trees", createReq.path)
        val bodyObj = Json.parseToJsonElement(createReq.body.readUtf8()) as JsonObject
        assertNull(bodyObj["mount"])
        val envObj = bodyObj["environment"]!!.jsonObject
        assertEquals(listOf("m1", "m2"), envObj["machine_ids"]!!.jsonArray.map { it.jsonPrimitive.content })
        assertEquals(listOf("w1"), envObj["world_ids"]!!.jsonArray.map { it.jsonPrimitive.content })
        assertEquals("m1", envObj["focus"]!!.jsonObject["machine_id"]!!.jsonPrimitive.content)

        // 2. Existing branch with active focus on m1: mounting m2 returns 204 No Content + follow-up GET,
        // and must NOT call PUT /focus.
        server.enqueue(MockResponse().setBody("""{"branch_id":"b1","tree_id":"t1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m1"},"mounts":[{"machine_id":"m1"}],"mounted_worlds":[{"world_id":"w1","name":"DevBox"}]}"""))
        panelStore.loadBranchEnvironmentAsync("b1")?.join()
        server.takeRequest()

        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(MockResponse().setBody("""{"branch_id":"b1","tree_id":"t1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m1"},"mounts":[{"machine_id":"m1"},{"machine_id":"m2"}],"mounted_worlds":[{"world_id":"w1","name":"DevBox"}]}"""))
        panelStore.mountMachine(branchId = "b1", machineId = "m2", online = true, hasSandbox = false, envLocked = false)?.join()
        val mountReq = server.takeRequest()
        val refetchAfterMount = server.takeRequest()
        assertEquals("/api/branches/b1/environment/mounts", mountReq.path)
        assertEquals("/api/branches/b1/environment", refetchAfterMount.path)
        assertEquals(BranchFocusTarget.Machine("m1"), panelStore.state.value.branchEnvironment?.focus)
        assertEquals(listOf("m1", "m2"), panelStore.state.value.branchEnvironment?.mountedMachineIds)

        // 3. Unmounting a workspace calls DELETE /world-mounts/{id} (204) + follow-up GET.
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(MockResponse().setBody("""{"branch_id":"b1","tree_id":"t1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m1"},"mounts":[{"machine_id":"m1"},{"machine_id":"m2"}],"mounted_worlds":[]}"""))
        panelStore.unmountWorld(branchId = "b1", worldId = "w1", onlineMachineIds = setOf("m1", "m2"), envLocked = false)?.join()
        val unmountWorldReq = server.takeRequest()
        val refetchAfterUnmount = server.takeRequest()
        assertEquals("/api/branches/b1/environment/world-mounts/w1", unmountWorldReq.path)
        assertEquals("/api/branches/b1/environment", refetchAfterUnmount.path)
        assertTrue(panelStore.state.value.branchEnvironment?.mountedWorlds?.isEmpty() == true)

        panelStore.close()
    }

    @Test
    fun offlineDefaultMachineStaysMountedUnfocusedAndMountChecksServerFocusAfterMount() = runTest {
        val draft = DraftBranchEnvironment()
        val offlineEffective = draft.resolveEffective(
            defaultMachineId = "m-off",
            envLocked = false,
            onlineMachineIds = setOf("m-on"),
        )
        assertEquals(listOf("m-off"), offlineEffective.mountedMachineIds)
        assertEquals(BranchFocusTarget.None, offlineEffective.focus)

        val offlineInit = draft.toInitialEnvironment(
            defaultMachineId = "m-off",
            envLocked = false,
            onlineMachineIds = setOf("m-on"),
        )
        assertEquals(listOf("m-off"), offlineInit?.machineIds)
        assertEquals("none", offlineInit?.focus?.kind)

        val http = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok_test" },
            config = TransportConfig(),
        )
        val panelStore = SessionPanelStore(
            resourcesClient = SessionResourcesClient(http),
            treeClient = ConversationTreeClient(http),
            dispatcher = Dispatchers.Unconfined,
            branchEnvClient = BranchEnvironmentClient(http),
        )
        // Panel has NOT loaded b-stale yet; server actually already focuses m-existing.
        // Mounting m-new must inspect the returned snapshot and NOT call PUT /focus.
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(MockResponse().setBody("""{"branch_id":"b-stale","tree_id":"t1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m-existing"},"mounts":[{"machine_id":"m-existing"},{"machine_id":"m-new"}]}"""))
        panelStore.mountMachine(branchId = "b-stale", machineId = "m-new", online = true, hasSandbox = false, envLocked = false)?.join()
        assertEquals("/api/branches/b-stale/environment/mounts", server.takeRequest().path)
        assertEquals("/api/branches/b-stale/environment", server.takeRequest().path)
        assertEquals(0, server.requestCount - 2)
        assertEquals(BranchFocusTarget.Machine("m-existing"), panelStore.state.value.branchEnvironment?.focus)
        panelStore.close()
    }
}
