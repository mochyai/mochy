package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.transport.api.ChatBranchClient
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class DraftTransactionAndQueueTest {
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
    fun httpClientReadsAuthSnapshotOnceAndPassesExactSnapshotOn401() = runTest {
        val reads = AtomicInteger(0)
        var captured: AuthSnapshot? = null
        val serverBase = server.url("/").toString().trimEnd('/')
        val scope = ServerIdentityScope("srv-1", "u-1")
        val dispatched = AuthSnapshot(serverUrl = serverBase, scope = scope, token = "tok-snap", epoch = 7L)

        val client = HTTPClient(
            baseUrlProvider = { error("must not call baseUrlProvider when authSnapshotProvider is set") },
            bearerTokenProvider = { error("must not call bearerTokenProvider when authSnapshotProvider is set") },
            authSnapshotProvider = {
                reads.incrementAndGet()
                dispatched
            },
            onUnauthorizedSnapshot = { captured = it },
        )

        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))
        try {
            client.getText("/api/auth/userinfo")
            fail("Expected 401")
        } catch (_: Exception) {
            // Expected HTTP 401
        }
        assertEquals(1, reads.get())
        assertEquals(dispatched, captured)
    }

    @Test
    fun clearSubmittedDraftIfUnchangedPreservesNewTypingAndSwitchedBranch() = runTest {
        val prefs = FakeSharedPreferences()
        val persistence = DraftPersistence(prefs)
        val scope = ServerIdentityScope("srv-1", "u-1")
        val store = DraftStore(
            draftPersistence = persistence,
            clockMs = { 1_700_000_000_000L },
            dispatcher = StandardTestDispatcher(testScheduler),
            persistDebounceMs = 0L,
        )
        try {
            store.loadDraft(scope, "br-1")
            store.updateText("first draft")
            store.flush()
            val snapshot1 = store.captureSubmissionSnapshot(scope)

            // Typing while send is in flight prevents clearing the newer draft.
            store.updateText("first draft + more typing")
            assertFalse(store.clearSubmittedDraftIfUnchanged(snapshot1))
            assertEquals("first draft + more typing", store.state.value.text)

            // Matching snapshot clears the draft cleanly.
            val snapshot2 = store.captureSubmissionSnapshot(scope)
            assertTrue(store.clearSubmittedDraftIfUnchanged(snapshot2))
            assertEquals("", store.state.value.text)
            assertNull(persistence.loadDraft(scope, "br-1"))

            // Switching to another branch before clear leaves the active switched-branch draft untouched.
            store.updateText("br1 submitted")
            store.flush()
            val br1Snap = store.captureSubmissionSnapshot(scope)
            store.loadDraft(scope, "br-2")
            store.updateText("br2 untouched")
            assertFalse(store.clearSubmittedDraftIfUnchanged(br1Snap))
            assertEquals("br-2", store.state.value.activeBranchKey)
            assertEquals("br2 untouched", store.state.value.text)
            assertNull(persistence.loadDraft(scope, "br-1"))
        } finally {
            store.close()
        }
    }

    @Test
    fun chatSessionStoreDeduplicatesConcurrentQueuedSendsAndReturnsStaleOnBranchShift() = runTest {
        val release = CountDownLatch(1)
        val postStarted = CountDownLatch(1)
        val postCount = AtomicInteger(0)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val path = request.path.orEmpty()
                return when {
                    path.startsWith("/api/branches/br-q/messages") && request.method == "POST" -> {
                        postCount.incrementAndGet()
                        postStarted.countDown()
                        release.await(3, TimeUnit.SECONDS)
                        MockResponse().setResponseCode(200).setBody(
                            """{"tree_id":"t1","branch_id":"br-q","queued":true,"exec_id":"e1","run_id":"r1"}""",
                        )
                    }
                    path.startsWith("/api/branches/br-q/inbox") -> MockResponse().setResponseCode(200).setBody("""{"items":[]}""")
                    path.startsWith("/api/branches/br-q/messages") -> MockResponse().setResponseCode(200).setBody(
                        """{"branch_id":"br-q","tree_id":"t1","more":false,"messages":[]}""",
                    )
                    path.startsWith("/api/branches/br-q/questions") -> MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                    path.startsWith("/api/branches/br-q/agent-selection") -> MockResponse().setResponseCode(404)
                    path.startsWith("/api/branches/br-other/messages") -> MockResponse().setResponseCode(200).setBody(
                        """{"branch_id":"br-other","tree_id":"t2","more":false,"messages":[]}""",
                    )
                    path.startsWith("/api/branches/br-other/inbox") -> MockResponse().setResponseCode(200).setBody("""{"items":[]}""")
                    path.startsWith("/api/branches/br-other/questions") -> MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                    path.startsWith("/api/branches/br-other/agent-selection") -> MockResponse().setResponseCode(404)
                    path.startsWith("/api/runs/active") -> MockResponse().setResponseCode(200).setBody("""{"runs":[]}""")
                    else -> MockResponse().setResponseCode(404)
                }
            }
        }

        val baseUrl = server.url("/").toString().trimEnd('/')
        val httpClient = HTTPClient(baseUrlProvider = { baseUrl }, bearerTokenProvider = { "tok" })
        val store = ChatSessionStore(
            chatClient = ChatBranchClient(httpClient, SSEClient(httpClient)),
            dispatcher = StandardTestDispatcher(testScheduler),
            clientIdProvider = { "android-test" },
        )
        try {
            assertTrue(store.openBranch("br-q"))
            val first = async { store.sendMessageWithOutcome("queued msg", queue = true, idempotencyKey = "idem-v1") }
            testScheduler.runCurrent()
            assertTrue(postStarted.await(3, TimeUnit.SECONDS))
            val duplicate = store.sendMessageWithOutcome("queued msg", queue = true, idempotencyKey = "idem-v1")
            assertEquals(RunAdmissionOutcome.Duplicate, duplicate)

            // Switch branches before first response returns -> Stale outcome.
            assertTrue(store.openBranch("br-other"))
            release.countDown()
            assertTrue(first.await() is RunAdmissionOutcome.Stale)
            assertEquals(1, postCount.get())
            assertEquals("br-other", store.state.value.branchId)
        } finally {
            release.countDown()
            store.close()
        }
    }

    @Test
    fun draftCoordinatorDeleteBeatsLateSaveAndSlotAttachmentUpdateSurvivesBranchSwitch() = runTest {
        val prefs = FakeSharedPreferences()
        val persistence = DraftPersistence(prefs)
        val scope = ServerIdentityScope("srv-1", "u-1")
        val owner = ScopedCoroutineOwner(StandardTestDispatcher(testScheduler))
        try {
            val coordinator = DraftPersistenceCoordinator(
                draftPersistence = persistence,
                scopeOwner = owner,
                clockMs = { 1_700_000_000_000L },
                persistDebounceMs = 500L,
            )
            val slot = DraftPersistenceCoordinator.DraftSlotKey(scope, "br-race")
            coordinator.scheduleSave(slot, version = 1L, text = "stale draft", attachments = emptyList())
            coordinator.deleteSlot(slot, upToVersion = 1L)

            // Even if a previously launched save wakes up late, it must not resurrect the deleted draft.
            assertFalse(coordinator.commitSaveIfCurrent(slot, version = 1L))
            testScheduler.advanceTimeBy(1_000L)
            testScheduler.runCurrent()
            assertNull(persistence.loadDraft(scope, "br-race"))

            // DraftStore.updateAttachmentInSlot updates the original draft after switching conversations.
            val store = DraftStore(
                draftPersistence = persistence,
                clockMs = { 1_700_000_000_000L },
                dispatcher = StandardTestDispatcher(testScheduler),
                persistDebounceMs = 0L,
            )
            try {
                store.loadDraft(scope, "br-upload")
                store.addAttachment(
                    com.mochy.android.domain.chat.DraftAttachment(
                        id = "att-1",
                        name = "doc.pdf",
                        mimeType = "application/pdf",
                        localUri = "file:///tmp/doc.pdf",
                        uploadProgress = 0.2f,
                    ),
                )
                store.flush()
                store.loadDraft(scope, "br-other")
                assertTrue(
                    store.updateAttachmentInSlot(scope, "br-upload", "att-1") {
                        it.copy(remoteRef = "s3/doc.pdf", uploadProgress = 1f, uploadError = null)
                    },
                )
                val updated = persistence.loadDraft(scope, "br-upload")?.attachments?.single()
                assertEquals("s3/doc.pdf", updated?.remoteRef)
                assertFalse(updated?.isUploading ?: true)
                assertEquals("br-other", store.state.value.activeBranchKey)
            } finally {
                store.close()
            }
        } finally {
            owner.close()
        }
    }

    @Test
    fun chatSessionStoreAbortsBeforeDispatchAndTracksMonotonicSendSequences() = runTest {
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when {
                request.path?.startsWith("/api/branches/br-seq/messages") == true && request.method == "POST" ->
                    MockResponse().setResponseCode(200).setBody("""{"tree_id":"t1","branch_id":"br-seq","queued":true,"exec_id":"e1","run_id":"r1"}""")
                request.path?.startsWith("/api/branches/br-seq/inbox") == true ->
                    MockResponse().setResponseCode(200).setBody("""{"items":[]}""")
                request.path?.startsWith("/api/branches/br-seq/messages") == true ->
                    MockResponse().setResponseCode(200).setBody("""{"branch_id":"br-seq","tree_id":"t1","more":false,"messages":[]}""")
                request.path?.startsWith("/api/branches/br-seq/questions") == true ->
                    MockResponse().setResponseCode(200).setBody("""{"questions":[]}""")
                request.path?.startsWith("/api/branches/br-seq/agent-selection") == true ->
                    MockResponse().setResponseCode(404)
                request.path?.startsWith("/api/runs/active") == true ->
                    MockResponse().setResponseCode(200).setBody("""{"runs":[]}""")
                else -> MockResponse().setResponseCode(500).setBody("""{"error":"boom"}""")
            }
        }
        val baseUrl = server.url("/").toString().trimEnd('/')
        val httpClient = HTTPClient(baseUrlProvider = { baseUrl }, bearerTokenProvider = { "tok" })
        val store = ChatSessionStore(
            chatClient = ChatBranchClient(httpClient, SSEClient(httpClient)),
            dispatcher = StandardTestDispatcher(testScheduler),
            clientIdProvider = { "android-test" },
        )
        try {
            assertTrue(store.openBranch("br-seq"))
            val aborted = store.sendMessageWithOutcome("blocked", shouldDispatch = { false })
            assertEquals(RunAdmissionOutcome.Aborted, aborted)
            assertEquals(0L, store.sendCompletionSeq.value)
            assertEquals(0L, store.sendFailureSeq.value)
            assertEquals(1L, store.sendSettledSeq.value)

            val accepted = store.sendMessageWithOutcome("ok", queue = true)
            assertTrue(accepted is RunAdmissionOutcome.Accepted)
            assertEquals(1L, store.sendCompletionSeq.value)
            assertEquals(2L, store.sendSettledSeq.value)

            store.recordSendFailure()
            assertEquals(1L, store.sendFailureSeq.value)
            assertEquals(3L, store.sendSettledSeq.value)
        } finally {
            store.close()
        }
    }

    @Test
    fun quoteAndSpaceRefChangesWithinDebounceDoNotDropTypedDraftTextAndAllBranchUrisAreExposed() = runTest {
        val persistence = DraftPersistence(FakeSharedPreferences())
        val scope = ServerIdentityScope("srv-1", "u-1")
        val store = DraftStore(
            draftPersistence = persistence,
            clockMs = { 1_700_000_000_000L },
            dispatcher = StandardTestDispatcher(testScheduler),
            persistDebounceMs = 250L,
        )
        try {
            store.loadDraft(scope, "br-quote")
            store.updateText("typed before quote")
            testScheduler.advanceTimeBy(100L)
            store.setQuote("quoted snippet")
            store.appendSpaceReference("docs/spec.md")
            testScheduler.advanceTimeBy(250L)
            testScheduler.runCurrent()

            assertEquals("typed before quote", persistence.loadDraft(scope, "br-quote")?.text)

            store.addAttachment(
                com.mochy.android.domain.chat.DraftAttachment(
                    id = "a1", name = "p1.png", mimeType = "image/png", localUri = "file:///cache/p1.png",
                ),
            )
            store.flush()
            store.loadDraft(scope, "br-second")
            store.addAttachment(
                com.mochy.android.domain.chat.DraftAttachment(
                    id = "a2", name = "p2.png", mimeType = "image/png", localUri = "file:///cache/p2.png",
                ),
            )
            assertEquals(setOf("file:///cache/p1.png", "file:///cache/p2.png"), store.allPersistedAttachmentUris())
        } finally {
            store.close()
        }
    }
}
