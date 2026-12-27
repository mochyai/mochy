package com.mochy.android.transport.api

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.stores.TerminalSessionStore
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okio.ByteString.Companion.encodeUtf8
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class TerminalSessionSnapshotTest {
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
    fun connectCapturesAuthSnapshotOnceAndForwardsExactEpochOn401() = runTest {
        val serverBase = server.url("").toString().trimEnd('/')
        val snapshotReads = AtomicInteger(0)
        var capturedSnapshot: AuthSnapshot? = null
        val expectedSnapshot = AuthSnapshot(
            serverUrl = serverBase,
            scope = ServerIdentityScope("srv-term", "u-term"),
            token = "term-epoch-tok",
            epoch = 99L,
        )
        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))
        val client = TerminalSessionClient(
            httpClient = HTTPClient(
                baseUrlProvider = { error("must not call baseUrlProvider") },
                bearerTokenProvider = { error("must not call bearerTokenProvider") },
                authSnapshotProvider = {
                    snapshotReads.incrementAndGet()
                    expectedSnapshot
                },
            ),
            onUnauthorizedSnapshot = { capturedSnapshot = it },
        )

        val events = client.connect(envId = "env-snap", cols = 80, rows = 24).toList()
        assertTrue(events.any { it is TerminalInboundEvent.Error })
        assertEquals(1, snapshotReads.get())
        assertEquals(expectedSnapshot, capturedSnapshot)
        assertEquals("Bearer term-epoch-tok", server.takeRequest().getHeader("Authorization"))
    }

    @Test
    fun boundedTerminalEventQueueCapsOutputBytesWhileDeliveringControlEventsReliably() = runTest {
        val queue = BoundedTerminalEventQueue(maxQueuedBytes = 16)
        assertTrue(queue.enqueue(TerminalInboundEvent.Connected))
        assertTrue(queue.enqueue(TerminalInboundEvent.OutputBytes("0123456789".encodeToByteArray()))) // 10B
        assertTrue(queue.enqueue(TerminalInboundEvent.OutputBytes("abcdefghij".encodeToByteArray()))) // 10B -> evicts first
        assertTrue(queue.bufferedOutputBytes <= 16)
        assertTrue(queue.enqueue(TerminalInboundEvent.Exit(0)))
        assertTrue(queue.enqueue(TerminalInboundEvent.Closed))
        queue.close()

        val drained = mutableListOf<TerminalInboundEvent>()
        queue.drainTo { drained.add(it) }

        assertEquals(TerminalInboundEvent.Connected, drained.first())
        val outputs = drained.filterIsInstance<TerminalInboundEvent.OutputBytes>()
        assertEquals(1, outputs.size)
        assertEquals("abcdefghij", outputs.first().bytes.decodeToString())
        assertTrue(drained.any { it is TerminalInboundEvent.Exit && it.code == 0 })
        assertEquals(TerminalInboundEvent.Closed, drained.last())
        assertEquals(0, queue.bufferedOutputBytes)
    }

    @Test
    fun terminalSessionStoreExposesScrollbackAndScreenLinesInViewportSnapshot() = runBlocking {
        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        val payload = (1..10).joinToString("\r\n") { "LINE-$it" }
                        webSocket.send(payload.encodeUtf8())
                        webSocket.close(1000, "done")
                    }
                },
            ),
        )
        val serverBase = server.url("").toString().trimEnd('/')
        val http = HTTPClient(baseUrlProvider = { serverBase }, bearerTokenProvider = { "tok" })
        val store = TerminalSessionStore(TerminalSessionClient(http), Dispatchers.Default)
        try {
            val job = store.connect(envId = "env-scroll", cols = 20, rows = 4)
            val live = withTimeout(5_000L) {
                store.state.first { it.viewportSnapshot.scrollbackLines.isNotEmpty() }
            }
            withTimeout(5_000L) { job.join() }
            assertTrue(live.viewportSnapshot.scrollbackLines.size >= 6)
            assertEquals(4, live.viewportSnapshot.screenLines.size)
            assertEquals(
                live.viewportSnapshot.scrollbackLines.size + live.viewportSnapshot.screenLines.size,
                live.viewportSnapshot.totalLines,
            )
            assertFalse(live.viewportSnapshot.isAlternateScreen)
            val firstScrollbackText = live.viewportSnapshot.lineAt(0).take(6).joinToString("") { it.text }
            assertEquals("LINE-1", firstScrollbackText)
        } finally {
            store.close()
        }
    }

    @Test
    fun boundedTerminalEventQueueEvictsOnUtf8CharacterBoundariesAndResetsResidualState() = runTest {
        // 1. Oversized single chunk whose truncation offset lands inside a 3-byte CJK character ('好').
        val phrase = "你好世界!".encodeToByteArray() // 3+3+3+3+1 = 13 bytes
        val singleQueue = BoundedTerminalEventQueue(maxQueuedBytes = 8) // start = 5 (continuation byte of '好')
        assertTrue(singleQueue.enqueue(TerminalInboundEvent.OutputBytes(phrase)))
        singleQueue.close()
        val singleOut = mutableListOf<TerminalInboundEvent>()
        singleQueue.drainTo { singleOut.add(it) }
        val trimmed = singleOut.single() as TerminalInboundEvent.OutputBytes
        assertTrue(trimmed.resyncAfterDrop)
        assertEquals("世界!", trimmed.bytes.decodeToString())
        assertFalse(trimmed.bytes.decodeToString().contains('\uFFFD'))

        // 2. Evicting an older chunk split mid-character drops orphaned leading continuation bytes in next chunk.
        val multiQueue = BoundedTerminalEventQueue(maxQueuedBytes = 10)
        val zhong = "中".encodeToByteArray() // 3 bytes: E4 B8 AD
        val chunk1 = "123456".encodeToByteArray() + zhong.copyOfRange(0, 2) // 8 bytes
        val chunk2 = byteArrayOf(zhong[2]) + "ok".encodeToByteArray() // 3 bytes -> 8 + 3 > 10 -> evicts chunk1
        assertTrue(multiQueue.enqueue(TerminalInboundEvent.OutputBytes(chunk1)))
        assertTrue(multiQueue.enqueue(TerminalInboundEvent.OutputBytes(chunk2)))
        multiQueue.close()
        val multiOut = mutableListOf<TerminalInboundEvent>()
        multiQueue.drainTo { multiOut.add(it) }
        val resynced = multiOut.single() as TerminalInboundEvent.OutputBytes
        assertTrue(resynced.resyncAfterDrop)
        assertEquals("ok", resynced.bytes.decodeToString())

        // 3. completeUtf8PrefixLength holds trailing incomplete UTF-8 sequences cleanly for decoder reset.
        val incomplete = "A".encodeToByteArray() + zhong.copyOfRange(0, 2)
        assertEquals(1, completeUtf8PrefixLength(incomplete))
        assertEquals(4, completeUtf8PrefixLength("A中".encodeToByteArray()))
    }
}
