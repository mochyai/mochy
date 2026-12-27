package com.mochy.android.transport.http

import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.flow.take
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class SSEClientTest {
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
    fun parsesMultilineDataIdEventSkipsHeartbeatsAndSendsResumeHeaders() = runBlocking {
        val ssePayload = buildString {
            append(": keep-alive heartbeat\n\n")
            append("id: 1.42\n")
            append("event: agui\n")
            append("data: {\"line\":1}\n")
            append("data: {\"line\":2}\n\n")
            append(": another comment\n")
            append("data: plain-frame\n\n")
            append("data: truncated-without-blank-line")
        }
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(ssePayload),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "sse-token" },
        )
        val sseClient = SSEClient(httpClient)

        val frames = sseClient.stream(
            path = "/api/branches/b1/stream",
            query = mapOf("profile" to "3", "remnant" to "1"),
            lastEventId = "1.41",
        ).toList()

        assertEquals(2, frames.size)
        assertEquals(
            SseFrame(id = "1.42", event = "agui", data = "{\"line\":1}\n{\"line\":2}"),
            frames[0],
        )
        assertEquals(
            SseFrame(id = null, event = null, data = "plain-frame"),
            frames[1],
        )

        val recorded = server.takeRequest()
        assertEquals("GET", recorded.method)
        assertEquals("/api/branches/b1/stream?profile=3&remnant=1", recorded.path)
        assertEquals("text/event-stream", recorded.getHeader("Accept"))
        assertEquals("no-cache", recorded.getHeader("Cache-Control"))
        assertEquals("1.41", recorded.getHeader("Last-Event-ID"))
        assertEquals("Bearer sse-token", recorded.getHeader("Authorization"))
        assertEquals(HTTPClient.USER_AGENT, recorded.getHeader("User-Agent"))
    }

    @Test
    fun triggersOnUnauthorizedOn401Response() = runBlocking {
        val unauthorizedCount = AtomicInteger(0)
        server.enqueue(
            MockResponse()
                .setResponseCode(401)
                .setBody("""{"code":"UNAUTHORIZED","error":"session expired"}"""),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "bad-token" },
            onUnauthorized = { unauthorizedCount.incrementAndGet() },
        )
        val sseClient = SSEClient(httpClient)

        try {
            sseClient.stream("/api/activity/stream").toList()
            fail("Expected ApiError.Http on 401 SSE")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
            assertEquals("UNAUTHORIZED", e.errorCode)
        }
        assertEquals(1, unauthorizedCount.get())
    }

    @Test
    fun cancelsUnderlyingSocketImmediatelyWhenCollectorCancels() = runBlocking {
        // First frame fits inside the initial throttle quantum; remaining tail would stall for
        // ~12s unless collector cancellation immediately cancels the underlying OkHttp Call,
        // while keeping each server sleep quantum <= 1s so MockWebServer.shutdown() exits cleanly.
        val firstFrame = "id: 1\ndata: ready\n\n"
        val stalledTail = "data: " + "x".repeat(firstFrame.length * 12) + "\n\n"
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(firstFrame + stalledTail)
                .throttleBody(firstFrame.length.toLong(), 1L, TimeUnit.SECONDS),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "stream-token" },
        )
        val sseClient = SSEClient(httpClient)

        val received = withTimeout(3_000L) {
            sseClient.stream("/api/branches/live/stream").take(1).toList()
        }

        assertEquals(listOf(SseFrame(id = "1", event = null, data = "ready")), received)
    }

    @Test
    fun triggersNetworkErrorWhenIdleReadTimeoutExpires() = runBlocking {
        val firstFrame = "id: 1\ndata: ready\n\n"
        val stalledTail = "data: " + "x".repeat(firstFrame.length * 10) + "\n\n"
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setHeader("Content-Type", "text/event-stream")
                .setBody(firstFrame + stalledTail)
                .throttleBody(firstFrame.length.toLong(), 1L, TimeUnit.SECONDS),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "stream-token" },
        )
        val sseClient = SSEClient(httpClient, readTimeoutMillis = 250L)

        val received = mutableListOf<SseFrame>()
        try {
            sseClient.stream("/api/branches/live/stream").collect { received.add(it) }
            fail("Expected ApiError.Network after idle read timeout")
        } catch (e: ApiError.Network) {
            assertEquals(listOf(SseFrame(id = "1", event = null, data = "ready")), received)
        }
    }

    @Test
    fun scopedUnauthorizedCallbackReceivesDispatchedBaseUrlAndTokenOn401() = runBlocking {
        val serverBase = server.url("/").toString().trimEnd('/')
        var currentBase = serverBase
        var capturedBase: String? = null
        var capturedToken: String? = null

        val httpClient = HTTPClient(
            baseUrlProvider = { currentBase },
            bearerTokenProvider = {
                currentBase = "https://switched.invalid"
                "sse-stale-token"
            },
            onUnauthorizedWithContext = { base, token ->
                capturedBase = base
                capturedToken = token
            },
        )
        val sseClient = SSEClient(httpClient)
        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))

        try {
            sseClient.stream("/api/activity/stream").toList()
            fail("Expected ApiError.Http on 401")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
        }
        assertEquals(serverBase, capturedBase)
        assertEquals("sse-stale-token", capturedToken)
    }
}
