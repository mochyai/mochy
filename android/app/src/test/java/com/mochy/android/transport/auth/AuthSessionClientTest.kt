package com.mochy.android.transport.auth

import com.mochy.android.domain.auth.TokenExchangeRequest
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class AuthSessionClientTest {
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
    fun exchangeCodePostsDirectlyToAuthTokenWithoutAuthHeaderAndPropagatesErrors() = runBlocking {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"access_token":"bearer-abc","token_type":"Bearer","expires_in":3600}"""),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { "https://active-server.invalid" },
            bearerTokenProvider = { "active-server-token" },
        )
        val authClient = AuthSessionClient(httpClient)
        val secondaryBaseUrl = server.url("/").toString().trimEnd('/')

        val token = authClient.exchangeCode(
            request = TokenExchangeRequest(
                code = "one-time-code",
                codeVerifier = "verifier-0123456789abcdefghijklmnopqrstuvwxyzABC",
            ),
            baseUrlOverride = secondaryBaseUrl,
        )

        assertEquals("bearer-abc", token.accessToken)
        assertEquals("Bearer", token.tokenType)
        assertEquals(3600L, token.expiresIn)

        val firstReq = server.takeRequest()
        assertEquals("/api/auth/token", firstReq.path)
        assertNull(firstReq.getHeader("Authorization"))

        server.enqueue(MockResponse().setResponseCode(400).setBody("""{"error":"invalid_grant"}"""))
        try {
            authClient.exchangeCode(
                request = TokenExchangeRequest(
                    code = "bad-code",
                    codeVerifier = "verifier-0123456789abcdefghijklmnopqrstuvwxyzABC",
                ),
                baseUrlOverride = secondaryBaseUrl,
            )
            fail("Expected 400 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertEquals(400, e.statusCode)
        }
        assertEquals(2, server.requestCount)
    }

    @Test
    fun fetchUserInfoUsesAuthUserinfoAndRespectsBaseUrlAndBearerOverride() = runBlocking {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"sub":"u-42","name":"Mochy User","email":"user@example.test","is_admin":true}"""),
        )

        val httpClient = HTTPClient(
            baseUrlProvider = { "https://active-server.invalid" },
            bearerTokenProvider = { "old-server-token" },
        )
        val authClient = AuthSessionClient(httpClient)

        val user = authClient.fetchUserInfo(
            baseUrlOverride = server.url("/").toString().trimEnd('/'),
            bearerTokenOverride = "new-server-token",
        )
        assertEquals("u-42", user.sub)
        assertEquals("Mochy User", user.name)
        assertTrue(user.isAdmin)

        val req = server.takeRequest()
        assertEquals("/api/auth/userinfo", req.path)
        assertEquals("Bearer new-server-token", req.getHeader("Authorization"))
    }

    @Test
    fun logoutIgnores404And401ButPropagatesServerErrors() = runBlocking {
        server.enqueue(MockResponse().setResponseCode(404))
        server.enqueue(MockResponse().setResponseCode(401))
        server.enqueue(MockResponse().setResponseCode(500).setBody("""{"code":"INTERNAL_ERROR"}"""))

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "session-tok" },
        )
        val authClient = AuthSessionClient(httpClient)

        authClient.logout()
        authClient.logout()

        try {
            authClient.logout()
            fail("Expected 500 ApiError.Http")
        } catch (e: ApiError.Http) {
            assertEquals(500, e.statusCode)
        }
        assertEquals(3, server.requestCount)
    }
}
