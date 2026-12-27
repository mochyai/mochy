package com.mochy.android.stores

import com.mochy.android.domain.chat.GateApprovalStatus
import com.mochy.android.domain.chat.QuestionLifecycleStatus
import com.mochy.android.domain.chat.QueuedDeliveryMode
import com.mochy.android.domain.chat.RunPhase
import com.mochy.android.domain.chat.TodoChapterVisualStatus
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ChatSessionStoreTest {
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

    private fun TestScope.buildStore(): ChatSessionStore {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "tok-chat" },
        )
        val sseClient = SSEClient(httpClient)
        return ChatSessionStore(
            chatClient = ChatBranchClient(httpClient, sseClient),
            dispatcher = StandardTestDispatcher(testScheduler),
            clientIdProvider = { "android-test-client" },
            clockMs = { 1_700_000_000_000L },
        )
    }

    @Test
    fun openBranchLoadsMessagesAndSupplementalStateAndPaginatesOlder() = runTest {
        val messagesPage = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                return when {
                    path.startsWith("/api/branches/br-1/messages") -> {
                        if (messagesPage.getAndIncrement() == 0) {
                            MockResponse().setResponseCode(200).setBody(
                                """
                                {
                                  "branch_id": "br-1",
                                  "tree_id": "tree-1",
                                  "more": true,
                                  "messages": [
                                    {
                                      "no": 2,
                                      "parent_no": 1,
                                      "branch_id": "br-1",
                                      "created_at": "2026-12-25T10:01:00Z",
                                      "node": {"id": "m-2", "role": "assistant", "parts": [{"type": "text", "text": "Latest reply"}]}
                                    }
                                  ]
                                }
                                """.trimIndent(),
                            )
                        } else {
                            MockResponse().setResponseCode(200).setBody(
                                """
                                {
                                  "branch_id": "br-1",
                                  "tree_id": "tree-1",
                                  "more": false,
                                  "messages": [
                                    {
                                      "no": 1,
                                      "parent_no": 0,
                                      "branch_id": "br-1",
                                      "created_at": "2026-12-25T10:00:00Z",
                                      "node": {"id": "m-1", "role": "user", "parts": [{"type": "text", "text": "First prompt"}]}
                                    }
                                  ]
                                }
                                """.trimIndent(),
                            )
                        }
                    }
                    path.startsWith("/api/branches/br-1/inbox") -> MockResponse().setResponseCode(200).setBody(
                        """{"items":[{"item":"q-1","branch":"br-1","deliver":"run_end","status":"queued","key":"k-1","message":{"content":"Queued follow-up"}}]}""",
                    )
                    path.startsWith("/api/branches/br-1/questions") -> MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                    path.startsWith("/api/branches/br-1/agent-selection") -> MockResponse().setResponseCode(200).setBody(
                        """{"selection":{"model":"claude-sonnet","thinking":"high","chat":false},"version":1}""",
                    )
                    path.startsWith("/api/runs/active") -> MockResponse().setResponseCode(200).setBody("""{"runs":[]}""")
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }

        val store = buildStore()
        try {
            val opened = store.openBranch("br-1", branchTitle = "Design Review")
            assertTrue(opened)
            val ui = store.state.value
            assertEquals("tree-1", ui.treeId)
            assertEquals("br-1", ui.branchId)
            assertEquals("Design Review", ui.branchTitle)
            assertEquals(1, ui.messages.size)
            assertEquals("Latest reply", ui.messages.first().plainText)
            assertTrue(ui.hasMoreHistory)
            assertEquals(1, ui.queuedTurns.size)
            assertEquals("claude-sonnet", ui.activeSelection?.modelId)

            assertTrue(store.loadOlderMessages())
            assertEquals(listOf("m-1", "m-2"), store.state.value.messages.map { it.id })
            assertFalse(store.state.value.hasMoreHistory)
        } finally {
            store.close()
        }
    }

    @Test
    fun startEventStreamFoldsAguiEventsIntoMessagesTodoAndPhase() = runTest {
        val ssePayload = buildString {
            append("id: c-1\ndata: {\"type\":\"RUN_STARTED\",\"threadId\":\"tree-1\",\"runId\":\"run-1\",\"protocolVersion\":\"1.0\"}\n\n")
            append("id: c-2\ndata: {\"type\":\"REASONING_START\",\"messageId\":\"r-1\"}\n\n")
            append("id: c-3\ndata: {\"type\":\"REASONING_MESSAGE_CONTENT\",\"messageId\":\"r-1\",\"delta\":\"Thinking...\"}\n\n")
            append("id: c-4\ndata: {\"type\":\"REASONING_END\",\"messageId\":\"r-1\",\"durationMs\":1200}\n\n")
            append("id: c-5\ndata: {\"type\":\"TEXT_MESSAGE_START\",\"messageId\":\"msg-1\",\"role\":\"assistant\"}\n\n")
            append("id: c-6\ndata: {\"type\":\"TEXT_MESSAGE_CONTENT\",\"messageId\":\"msg-1\",\"delta\":\"Hello \"}\n\n")
            append("id: c-7\ndata: {\"type\":\"TEXT_MESSAGE_CONTENT\",\"messageId\":\"msg-1\",\"delta\":\"Mochy\"}\n\n")
            append("id: c-8\ndata: {\"type\":\"TEXT_MESSAGE_END\",\"messageId\":\"msg-1\"}\n\n")
            append("id: c-9\ndata: {\"type\":\"CUSTOM\",\"name\":\"todo_update\",\"value\":[{\"id\":\"t1\",\"content\":\"Ship stores\",\"status\":\"completed\"}]}\n\n")
            append("id: c-10\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"tree-1\",\"runId\":\"run-1\",\"outcome\":{\"type\":\"success\"}}\n\n")
        }
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(ssePayload),
        )

        val store = buildStore()
        try {
            val streamJob = store.startEventStream(branchId = "br-stream", runId = "run-1")
            streamJob.join()

            val ui = store.state.value
            assertEquals(RunPhase.SUCCEEDED, ui.runPhase)
            assertFalse(ui.isStreaming)
            val assistantMsg = ui.messages.firstOrNull { it.id == "msg-1" }
            assertNotNull(assistantMsg)
            assertEquals("Hello Mochy", assistantMsg!!.plainText)
            assertNotNull(ui.todoChapter)
            assertEquals(TodoChapterVisualStatus.COMPLETED, ui.todoChapter!!.status)
            assertEquals(1, ui.todoChapter!!.completedItemCount)

            val recorded = server.takeRequest()
            assertTrue(recorded.path.orEmpty().contains("/api/branches/br-stream/events"))
            assertTrue(recorded.path.orEmpty().contains("profile=3"))
            assertTrue(recorded.path.orEmpty().contains("remnant=1"))
        } finally {
            store.close()
        }
    }

    @Test
    fun stopQueueQuestionAndGateActionsUpdateStoreState() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                return when {
                    path.startsWith("/api/branches/br-2/messages") -> MockResponse().setResponseCode(200).setBody(
                        """{"branch_id":"br-2","tree_id":"tree-2","more":false,"messages":[]}""",
                    )
                    path.startsWith("/api/branches/br-2/inbox") -> MockResponse().setResponseCode(200).setBody(
                        """{"items":[{"item":"item-1","branch":"br-2","deliver":"run_end","status":"queued","key":"k-1","message":{"content":"Wait"}}]}""",
                    )
                    path.startsWith("/api/branches/br-2/questions") -> MockResponse().setResponseCode(200).setBody(
                        """
                        {
                          "questions": [
                            {
                              "id": "q-ask",
                              "branch": "br-2",
                              "kind": "question",
                              "prompts": [{"question": "Continue?", "options": [{"id": "yes", "label": "Yes"}]}]
                            },
                            {
                              "id": "g-mount",
                              "branch": "br-2",
                              "kind": "approval",
                              "subject": {"kind": "bash", "target": "Studio Mac"},
                              "prompt": {"reason": "Run tests"}
                            }
                          ]
                        }
                        """.trimIndent(),
                    )
                    path.startsWith("/api/branches/br-2/agent-selection") -> MockResponse().setResponseCode(404)
                    path.endsWith("/presence") -> MockResponse().setResponseCode(200).setBody("""{"ok":true}""")
                    path == "/api/inbox/item-1/delivery" -> MockResponse().setResponseCode(200).setBody(
                        """{"item":"item-1","branch":"br-2","deliver":"next_call","status":"queued","key":"k-1","message":{"content":"Wait"}}""",
                    )
                    path == "/api/inbox/item-1" && request.method == "DELETE" -> MockResponse().setResponseCode(204)
                    path == "/api/questions/q-ask/answer" -> MockResponse().setResponseCode(200).setBody("""{"outcome":"answered"}""")
                    path == "/api/questions/g-mount/answer" -> MockResponse().setResponseCode(200).setBody("""{"outcome":"approved"}""")
                    path.startsWith("/api/branches/br-2/cancel") -> MockResponse().setResponseCode(200).setBody("""{}""")
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }

        val store = buildStore()
        try {
            assertTrue(store.openBranch("br-2"))
            assertEquals(1, store.state.value.pendingQuestions.size)
            assertEquals(1, store.state.value.pendingGates.size)

            assertTrue(store.updateQueuedTurnDelivery("item-1", QueuedDeliveryMode.NEXT_CALL))
            assertEquals(QueuedDeliveryMode.NEXT_CALL, store.state.value.queuedTurns.first().mode)

            assertTrue(store.withdrawQueuedTurn("item-1"))
            assertTrue(store.state.value.queuedTurns.isEmpty())

            assertTrue(store.answerQuestion("q-ask", selectedLabels = listOf("Yes")))
            assertEquals(QuestionLifecycleStatus.ANSWERED, store.state.value.pendingQuestions.first().status)

            assertTrue(store.respondToGateApproval("g-mount", approve = true, scope = "session"))
            assertEquals(GateApprovalStatus.APPROVED, store.state.value.pendingGates.first().status)

            assertTrue(store.stopRun())
            assertEquals(RunPhase.CANCELLED, store.state.value.runPhase)
            assertFalse(store.state.value.isStreaming)
        } finally {
            store.close()
        }
    }

    @Test
    fun resetForScopeDeterministicallyCancelsActiveStreamAndClearsState() = runTest {
        server.enqueue(MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE))
        val store = buildStore()
        try {
            val streamJob = store.startEventStream(branchId = "br-live", runId = "run-live")
            testScheduler.runCurrent()
            assertTrue(store.state.value.isStreaming)
            assertFalse(streamJob.isCancelled)

            store.resetForScope(null)
            testScheduler.runCurrent()

            assertTrue(streamJob.isCancelled)
            assertFalse(store.state.value.isStreaming)
            assertNull(store.state.value.branchId)
            assertTrue(store.state.value.messages.isEmpty())
            assertEquals(RunPhase.IDLE, store.state.value.runPhase)
        } finally {
            store.close()
        }
    }

    @Test
    fun sendMessageRemovesOptimisticMessageOnFailureAndEmptyInboxSyncClearsGhosts() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                return when {
                    path.startsWith("/api/branches/br-opt/messages") && request.method == "POST" ->
                        MockResponse().setResponseCode(500).setBody("""{"error":"boom"}""")
                    path.startsWith("/api/branches/br-opt/messages") -> MockResponse().setResponseCode(200).setBody(
                        """{"branch_id":"br-opt","tree_id":"tree-opt","more":false,"messages":[]}""",
                    )
                    path.startsWith("/api/branches/br-opt/inbox") -> MockResponse().setResponseCode(200).setBody(
                        """{"items":[{"item":"q-old","branch":"br-opt","deliver":"run_end","status":"queued","key":"k-old","message":{"content":"Old"}}]}""",
                    )
                    path.startsWith("/api/branches/br-opt/questions") -> MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                    path.startsWith("/api/branches/br-opt/agent-selection") -> MockResponse().setResponseCode(404)
                    path.startsWith("/api/runs/active") -> MockResponse().setResponseCode(200).setBody("""{"runs":[]}""")
                    path.startsWith("/api/branches/br-opt/events") -> MockResponse()
                        .setResponseCode(200)
                        .setHeader("Content-Type", "text/event-stream")
                        .setBody("id: e-1\ndata: {\"type\":\"CUSTOM\",\"name\":\"inbox_sync\",\"value\":[]}\n\n")
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }

        val store = buildStore()
        try {
            assertTrue(store.openBranch("br-opt"))
            assertEquals(1, store.state.value.queuedTurns.size)

            val admitted = store.sendMessage("Will fail")
            assertNull(admitted)
            assertTrue(store.state.value.messages.none { it.id.startsWith("local-") })
            assertNotNull(store.state.value.errorMessage)

            val streamJob = store.startEventStream("br-opt")
            streamJob.join()
            assertTrue(store.state.value.queuedTurns.isEmpty())
        } finally {
            store.close()
        }
    }

    @Test
    fun streamReconnectsOnTransientErrorAndStopsImmediatelyOn401() = runTest {
        val eventAttempts = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                if (!path.startsWith("/api/branches/br-rc/events")) {
                    return MockResponse().setResponseCode(404)
                }
                return when (eventAttempts.getAndIncrement()) {
                    0 -> MockResponse().setResponseCode(503).setBody("""{"error":"transient"}""")
                    else -> MockResponse()
                        .setResponseCode(200)
                        .setHeader("Content-Type", "text/event-stream")
                        .setBody(
                            "id: rc-1\ndata: {\"type\":\"RUN_STARTED\",\"threadId\":\"t1\",\"runId\":\"r1\",\"protocolVersion\":\"1.0\"}\n\n" +
                                "id: rc-2\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t1\",\"runId\":\"r1\",\"outcome\":{\"type\":\"success\"}}\n\n",
                        )
                }
            }
        }

        val store = buildStore()
        try {
            val streamJob = store.startEventStream("br-rc")
            testScheduler.advanceTimeBy(1_000L)
            testScheduler.runCurrent()
            streamJob.join()
            assertEquals(2, eventAttempts.get())
            assertEquals(RunPhase.SUCCEEDED, store.state.value.runPhase)

            val unauthAttempts = AtomicInteger(0)
            server.dispatcher = object : Dispatcher() {
                override fun dispatch(request: RecordedRequest): MockResponse {
                    unauthAttempts.incrementAndGet()
                    return MockResponse().setResponseCode(401).setBody("""{"error":"unauthorized"}""")
                }
            }
            val unauthJob = store.startEventStream("br-401")
            unauthJob.join()
            assertEquals(1, unauthAttempts.get())
            assertFalse(store.state.value.isStreaming)
            assertNotNull(store.state.value.errorMessage)
        } finally {
            store.close()
        }
    }

    @Test
    fun rapidOpenBranchCancelsPreviousOpenAndKeepsLatestBranch() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                return when {
                    path.startsWith("/api/branches/br-a/messages") ->
                        MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                    path.startsWith("/api/branches/br-b/messages") -> MockResponse().setResponseCode(200).setBody(
                        """{"branch_id":"br-b","tree_id":"tree-b","more":false,"messages":[]}""",
                    )
                    path.startsWith("/api/branches/br-b/inbox") -> MockResponse().setResponseCode(200).setBody("""{"items":[]}""")
                    path.startsWith("/api/branches/br-b/questions") -> MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                    path.startsWith("/api/branches/br-b/agent-selection") -> MockResponse().setResponseCode(404)
                    path.startsWith("/api/runs/active") -> MockResponse().setResponseCode(200).setBody("""{"runs":[]}""")
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }

        val store = buildStore()
        try {
            val openA = async { store.openBranch("br-a") }
            testScheduler.runCurrent()
            val openB = async { store.openBranch("br-b") }
            assertTrue(openB.await())
            assertTrue(openA.isCancelled)
            assertEquals("br-b", store.state.value.branchId)
        } finally {
            store.close()
        }
    }
}
