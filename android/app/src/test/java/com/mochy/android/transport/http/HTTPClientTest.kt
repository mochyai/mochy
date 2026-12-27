package com.mochy.android.transport.http

import java.util.concurrent.atomic.AtomicInteger
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class HTTPClientTest {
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
    fun attachesBearerUserAgentAndNonNullQueryParams() = runBlocking {
        server.enqueue(MockResponse().setResponseCode(200).setBody("""{"ok":true}"""))
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok-secret-123" },
        )

        val response = client.getText(
            path = "/api/conversations",
            query = linkedMapOf("limit" to "20", "cursor" to null, "q" to "hello"),
        )

        assertEquals("""{"ok":true}""", response)
        val recorded = server.takeRequest()
        assertEquals("GET", recorded.method)
        assertEquals("/api/conversations?limit=20&q=hello", recorded.path)
        assertEquals("Bearer tok-secret-123", recorded.getHeader("Authorization"))
        assertEquals(HTTPClient.USER_AGENT, recorded.getHeader("User-Agent"))
    }

    @Test
    fun triggersOnUnauthorizedOnlyWhenRequiresAuthIsTrue() = runBlocking {
        val unauthorizedCount = AtomicInteger(0)
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "expired-token" },
            onUnauthorized = { unauthorizedCount.incrementAndGet() },
        )

        server.enqueue(
            MockResponse()
                .setResponseCode(401)
                .setBody("""{"error":"not authenticated"}"""),
        )
        try {
            client.getText("/api/auth/userinfo", requiresAuth = true)
            fail("Expected ApiError.Http on 401")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
            assertEquals("not authenticated", e.errorCode)
        }
        assertEquals(1, unauthorizedCount.get())

        server.enqueue(
            MockResponse()
                .setResponseCode(401)
                .setBody("""{"code":"INVALID_GRANT","error":"bad code"}"""),
        )
        try {
            client.postJsonText("/api/auth/token", jsonBody = """{}""", requiresAuth = false)
            fail("Expected ApiError.Http on unauthenticated 401")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
            assertEquals("INVALID_GRANT", e.errorCode)
        }
        val unauthReq = server.takeRequest()
        assertEquals("Bearer expired-token", unauthReq.getHeader("Authorization"))
        val publicReq = server.takeRequest()
        assertNull(publicReq.getHeader("Authorization"))
        assertEquals(1, unauthorizedCount.get())
    }

    @Test
    fun parsesConflictAndNotFoundErrorCodes() = runBlocking {
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "valid-tok" },
        )

        server.enqueue(
            MockResponse()
                .setResponseCode(409)
                .setBody("""{"code":"BRANCH_BUSY","error":"run already active"}"""),
        )
        try {
            client.postJsonText("/api/branches/b1/run", jsonBody = """{"text":"hi"}""")
            fail("Expected 409 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertTrue(e.isConflict)
            assertFalse(e.isNotFound)
            assertEquals("BRANCH_BUSY", e.errorCode)
        }

        server.enqueue(MockResponse().setResponseCode(404).setBody("not found"))
        try {
            client.deleteText("/api/branches/missing")
            fail("Expected 404 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertTrue(e.isNotFound)
            assertNull(e.errorCode)
        }
    }

    @Test
    fun supportsJsonPutPatchAndDeleteBodies() = runBlocking {
        server.enqueue(MockResponse().setResponseCode(200).setBody("put-ok"))
        server.enqueue(MockResponse().setResponseCode(200).setBody("patch-ok"))
        server.enqueue(MockResponse().setResponseCode(200).setBody("del-ok"))
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )

        assertEquals("put-ok", client.putJsonText("/api/settings", jsonBody = """{"a":1}"""))
        assertEquals("patch-ok", client.patchJsonText("/api/branches/1", jsonBody = """{"title":"x"}"""))
        assertEquals("del-ok", client.deleteText("/api/items/1", jsonBody = """{"force":true}"""))

        val putReq = server.takeRequest()
        assertEquals("PUT", putReq.method)
        assertEquals("""{"a":1}""", putReq.body.readUtf8())

        val patchReq = server.takeRequest()
        assertEquals("PATCH", patchReq.method)
        assertEquals("""{"title":"x"}""", patchReq.body.readUtf8())

        val delReq = server.takeRequest()
        assertEquals("DELETE", delReq.method)
        assertEquals("""{"force":true}""", delReq.body.readUtf8())
    }

    @Test
    fun putAbsoluteUrlBytesOmitsBearerAndDoesNotFireUnauthorized() = runBlocking {
        val unauthorizedCount = AtomicInteger(0)
        val client = HTTPClient(
            baseUrlProvider = { "https://mochy.invalid" },
            bearerTokenProvider = { "mochy-session-token" },
            onUnauthorized = { unauthorizedCount.incrementAndGet() },
        )

        val payload = byteArrayOf(0x01, 0x02, 0x03, 0x04)
        server.enqueue(MockResponse().setResponseCode(200).setHeader("ETag", "\"abc123\""))

        val uploadUrl = server.url("/presigned/object?sig=xyz").toString()
        val resp = client.putAbsoluteUrlBytes(
            absoluteUrl = uploadUrl,
            bytes = payload,
            contentType = "image/png",
            headers = mapOf("x-amz-acl" to "private"),
        )

        assertEquals(200, resp.statusCode)
        assertEquals("\"abc123\"", resp.headers["ETag"])
        val recorded = server.takeRequest()
        assertEquals("PUT", recorded.method)
        assertEquals("/presigned/object?sig=xyz", recorded.path)
        assertNull(recorded.getHeader("Authorization"))
        assertEquals("private", recorded.getHeader("x-amz-acl"))
        assertTrue(recorded.getHeader("Content-Type").orEmpty().startsWith("image/png"))
        assertArrayEquals(payload, recorded.body.readByteArray())

        server.enqueue(MockResponse().setResponseCode(401).setBody("expired presigned URL"))
        try {
            client.putAbsoluteUrlBytes(uploadUrl, payload, "image/png")
            fail("Expected 401 from presigned URL")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
        }
        assertEquals(0, unauthorizedCount.get())
    }

    @Test
    fun wrapsDisconnectFailureIntoNetworkError() = runBlocking {
        server.enqueue(MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AT_START))
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )

        try {
            client.getText("/api/capabilities", requiresAuth = false)
            fail("Expected ApiError.Network")
        } catch (e: ApiError.Network) {
            assertTrue(e.detail.isNotBlank())
        }
    }

    @Test
    fun scopedUnauthorizedCallbackReceivesDispatchedBaseUrlAndTokenWithoutDoubleFiring() = runBlocking {
        val fallbackCount = AtomicInteger(0)
        var capturedBaseUrl: String? = null
        var capturedToken: String? = null
        val serverBase = server.url("/").toString().trimEnd('/')
        var currentBase = serverBase
        var currentToken = "stale-token"

        val client = HTTPClient(
            baseUrlProvider = { currentBase },
            bearerTokenProvider = {
                val dispatched = currentToken
                // Simulate switching server/token immediately after dispatch begins.
                currentBase = "https://other.invalid"
                currentToken = "fresh-token"
                dispatched
            },
            onUnauthorized = { fallbackCount.incrementAndGet() },
            onUnauthorizedWithContext = { base, token ->
                capturedBaseUrl = base
                capturedToken = token
            },
        )

        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))
        try {
            client.getText("/api/auth/userinfo")
            fail("Expected 401 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
            assertEquals("expired", e.userMessage)
        }

        assertEquals(serverBase, capturedBaseUrl)
        assertEquals("stale-token", capturedToken)
        assertEquals(0, fallbackCount.get())
    }

    @Test
    fun getBytesEnforcesMaxBytesLimitOnDeclaredAndChunkedResponses() = runBlocking {
        val client = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )

        server.enqueue(MockResponse().setResponseCode(200).setBody("1234567890"))
        try {
            client.getBytes("/api/blob/big", maxBytes = 5L)
            fail("Expected ApiError.Network when Content-Length exceeds limit")
        } catch (e: ApiError.Network) {
            assertTrue(e.detail.contains("exceeds limit"))
        }

        server.enqueue(MockResponse().setResponseCode(200).setChunkedBody("1234567890", 4))
        try {
            client.getBytes("/api/blob/chunked-big", maxBytes = 5L)
            fail("Expected ApiError.Network when chunked stream exceeds limit")
        } catch (e: ApiError.Network) {
            assertTrue(e.detail.contains("limit"))
        }

        server.enqueue(MockResponse().setResponseCode(200).setBody("12345"))
        assertArrayEquals("12345".toByteArray(), client.getBytes("/api/blob/ok", maxBytes = 5L))
    }

    @Test
    fun apiErrorHttpParsesEnvelopesForbiddenFlagAndCleanFallback() {
        val nested = ApiError.Http(
            statusCode = 403,
            body = """{"error":{"code":"FORBIDDEN","message":"无权访问此资源"}}""",
            errorCode = "FORBIDDEN",
        )
        assertTrue(nested.isForbidden)
        assertEquals("无权访问此资源", nested.userMessage)
        assertEquals("无权访问此资源", nested.message)

        val topMessage = ApiError.Http(
            statusCode = 409,
            body = """{"error":"delete_impact_changed","message":"file references changed"}""",
        )
        assertEquals("file references changed", topMessage.userMessage)

        val stringError = ApiError.Http(statusCode = 401, body = """{"error":"not authenticated"}""")
        assertEquals("not authenticated", stringError.userMessage)

        val htmlError = ApiError.Http(statusCode = 502, body = "<html><body>Bad Gateway</body></html>")
        assertEquals("请求失败 (HTTP 502)", htmlError.userMessage)

        val brokenJson = ApiError.Http(statusCode = 500, body = "{not valid json")
        assertEquals("请求失败 (HTTP 500)", brokenJson.userMessage)
    }

    @Test
    fun getTextUnauthenticatedAbsoluteOmitsBearerAndReusesSharedClient() = runBlocking {
        val unauthorizedCount = AtomicInteger(0)
        val client = HTTPClient(
            baseUrlProvider = { "https://primary.invalid" },
            bearerTokenProvider = { "secret-tok" },
            onUnauthorized = { unauthorizedCount.incrementAndGet() },
        )
        server.enqueue(MockResponse().setResponseCode(200).setBody("""{"form":"cloud"}"""))
        val raw = client.getTextUnauthenticatedAbsolute(server.url("/api/capabilities").toString())
        assertEquals("""{"form":"cloud"}""", raw)
        assertNull(server.takeRequest().getHeader("Authorization"))

        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"denied"}"""))
        try {
            client.getTextUnauthenticatedAbsolute(server.url("/api/capabilities").toString())
            fail("Expected 401 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
        }
        assertEquals(0, unauthorizedCount.get())
    }
}
