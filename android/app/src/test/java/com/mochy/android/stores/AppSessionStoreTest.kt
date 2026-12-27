package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.transport.api.CapabilitiesClient
import com.mochy.android.transport.auth.AuthSessionClient
import com.mochy.android.transport.auth.InMemoryCredentialStore
import com.mochy.android.transport.auth.ServerRegistryPersistence
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.local.FakeSharedPreferences
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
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

class AppSessionStoreTest {
    private lateinit var server: MockWebServer
    private lateinit var credentialStore: InMemoryCredentialStore
    private lateinit var registryPersistence: ServerRegistryPersistence

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        credentialStore = InMemoryCredentialStore()
        registryPersistence = ServerRegistryPersistence(FakeSharedPreferences())
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    private fun TestScope.buildStore(
        baseUrlOverride: (() -> String)? = null,
        clockMs: () -> Long = { 1_700_000_000_000L },
    ): AppSessionStore {
        lateinit var store: AppSessionStore
        val httpClient = HTTPClient(
            baseUrlProvider = { baseUrlOverride?.invoke() ?: store.currentBaseUrl() },
            bearerTokenProvider = { store.currentBearerToken() },
        )
        store = AppSessionStore(
            capabilitiesClient = CapabilitiesClient(httpClient),
            authClient = AuthSessionClient(httpClient),
            credentialStore = credentialStore,
            registryPersistence = registryPersistence,
            dispatcher = StandardTestDispatcher(testScheduler),
            clockMs = clockMs,
        )
        return store
    }

    @Test
    fun probeServerBlocksLocalDesktopModeWithoutSettingErrorBanner() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"form":"desktop","identity":"local","cloud_space":false}"""),
        )
        val store = buildStore()
        try {
            val baseUrl = server.url("/").toString().trimEnd('/')
            val caps = store.probeServer(baseUrl)

            assertNotNull(caps)
            assertTrue(caps!!.isLocalDesktopOnly)
            assertTrue(store.state.value.isLocalDesktopBlocked)
            assertNull(store.state.value.errorMessage)
            assertEquals(AuthStatus.Unauthenticated, store.state.value.authStatus)

            val authorizeUrl = store.preparePkceAuthorizeUrl(baseUrl, caps, displayName = "Local Desktop")
            assertNull(authorizeUrl)
            assertNull(registryPersistence.loadPendingAuth())
        } finally {
            store.close()
        }
    }

    @Test
    fun pkceStateMismatchRejectsCallbackAndValidStateStoresBearerToken() = runTest {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val caps = DeploymentCapabilities(form = "cloud", identity = "oidc", cloudSpace = true, push = true)
        val store = buildStore()
        try {
            val authorizeUrl = store.preparePkceAuthorizeUrl(baseUrl, caps, displayName = "Cloud Prod")
            assertNotNull(authorizeUrl)
            assertTrue(authorizeUrl!!.startsWith("$baseUrl/api/auth/authorize?"))
            assertEquals(AuthStatus.Authenticating, store.state.value.authStatus)
            val pending = registryPersistence.loadPendingAuth()
            assertNotNull(pending)

            // Reject callback with mismatched state before any token exchange occurs.
            val rejected = store.handleAuthCallbackUri("mochy://auth/callback?code=abc&state=wrong-state")
            assertFalse(rejected)
            assertEquals(0, server.requestCount)
            assertNotNull(store.state.value.errorMessage)

            // Re-prepare PKCE handshake and complete with valid state + token exchange + userinfo.
            val secondAuthorizeUrl = store.preparePkceAuthorizeUrl(baseUrl, caps, displayName = "Cloud Prod")
            assertNotNull(secondAuthorizeUrl)
            val validPending = registryPersistence.loadPendingAuth()!!

            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .setBody("""{"access_token":"tok-live-999","token_type":"Bearer","expires_in":3600}"""),
            )
            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .setBody("""{"sub":"user-42","name":"Alice","email":"alice@example.test","is_admin":true}"""),
            )

            val ok = store.handleAuthCallbackUri(
                "mochy://auth/callback?code=auth-code-123&state=${validPending.challengePair.state}",
            )
            assertTrue(ok)
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals("user-42", store.state.value.activeUser?.sub)
            assertNull(registryPersistence.loadPendingAuth())

            val expectedScope = ServerIdentityScope(validPending.serverId, "user-42")
            assertEquals(expectedScope, store.state.value.activeScope)
            assertEquals("tok-live-999", credentialStore.readAccessToken(expectedScope))

            val tokenReq = server.takeRequest()
            assertEquals("/api/auth/token", tokenReq.path)
            assertNull(tokenReq.getHeader("Authorization"))

            val userReq = server.takeRequest()
            assertEquals("/api/auth/userinfo", userReq.path)
            assertEquals("Bearer tok-live-999", userReq.getHeader("Authorization"))
        } finally {
            store.close()
        }
    }

    @Test
    fun switchServerIsolatesScopesAndRestoresCachedUser() = runTest {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val serverA = ServerProfile(id = "srv-a", displayName = "Alpha", baseUrl = baseUrl, lastUserSub = "u-a")
        val serverB = ServerProfile(id = "srv-b", displayName = "Beta", baseUrl = baseUrl, lastUserSub = "u-b")
        val scopeA = ServerIdentityScope("srv-a", "u-a")
        val scopeB = ServerIdentityScope("srv-b", "u-b")

        registryPersistence.saveServers(listOf(serverA, serverB))
        registryPersistence.saveActiveScope(scopeA)
        registryPersistence.saveCachedUserInfo(scopeA, UserInfo(sub = "u-a", name = "User A"))
        registryPersistence.saveCachedUserInfo(scopeB, UserInfo(sub = "u-b", name = "User B"))
        credentialStore.writeAccessToken(scopeA, "token-a")
        credentialStore.writeAccessToken(scopeB, "token-b")

        val store = buildStore()
        try {
            store.restoreSavedSession()
            assertEquals(scopeA, store.state.value.activeScope)
            assertEquals("User A", store.state.value.activeUser?.name)
            assertEquals("token-a", store.currentBearerToken())

            val switched = store.switchServer("srv-b")
            assertTrue(switched)
            assertEquals(scopeB, store.state.value.activeScope)
            assertEquals("Beta", store.state.value.activeServer?.displayName)
            assertEquals("User B", store.state.value.activeUser?.name)
            assertEquals("token-b", store.currentBearerToken())
            assertEquals(scopeB, registryPersistence.loadActiveScope())
        } finally {
            store.close()
        }
    }

    @Test
    fun offlineServerErrorRetainsCachedSessionWhileHttp401ExpiresIt() = runTest {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val profile = ServerProfile(id = "srv-1", displayName = "Home", baseUrl = baseUrl, lastUserSub = "u-1")
        val scope = ServerIdentityScope("srv-1", "u-1")
        registryPersistence.saveServers(listOf(profile))
        registryPersistence.saveActiveScope(scope)
        registryPersistence.saveCachedUserInfo(scope, UserInfo(sub = "u-1", name = "Cached User"))
        credentialStore.writeAccessToken(scope, "cached-token")

        val store = buildStore()
        try {
            // Server 503 / transient outage must NOT expire session.
            server.enqueue(MockResponse().setResponseCode(503).setBody("""{"error":"unavailable"}"""))
            val bgVerify = store.restoreSavedSession()
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals("Cached User", store.state.value.activeUser?.name)

            bgVerify!!.join()
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertTrue(store.state.value.isProvisionalOffline)
            assertEquals("cached-token", credentialStore.readAccessToken(scope))

            // HTTP 401 is the sole condition that expires the session and clears credentials.
            server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"unauthorized"}"""))
            store.verifyActiveSession()
            assertEquals(AuthStatus.SessionExpired, store.state.value.authStatus)
            assertNull(store.state.value.activeScope)
            assertNull(credentialStore.readAccessToken(scope))
            assertEquals(AppSessionStore.DEFAULT_EXPIRED_MESSAGE, store.state.value.errorMessage)
        } finally {
            store.close()
        }
    }

    @Test
    fun addingSecondServerWhileAuthenticatedPreservesActiveSessionAndRoutesCallbackToNewServer() = runTest {
        val serverAUrl = "https://server-a.example.test"
        val serverBUrl = server.url("/").toString().trimEnd('/')
        val profileA = ServerProfile(id = "srv-a", displayName = "Server A", baseUrl = serverAUrl, lastUserSub = "u-a")
        val scopeA = ServerIdentityScope("srv-a", "u-a")
        registryPersistence.saveServers(listOf(profileA))
        registryPersistence.saveActiveScope(scopeA)
        registryPersistence.saveCachedUserInfo(scopeA, UserInfo(sub = "u-a", name = "User A"))
        credentialStore.writeAccessToken(scopeA, "token-a-secret")

        val store = buildStore()
        try {
            // Restore signed-in session on Server A (don't await verify against fake host).
            val bgVerify = store.restoreSavedSession()
            bgVerify?.cancel()
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(serverAUrl, store.currentBaseUrl())

            // Start PKCE handshake for Server B while signed into Server A.
            val capsB = DeploymentCapabilities(form = "single", identity = "builtin")
            val authorizeUrl = store.preparePkceAuthorizeUrl(serverBUrl, capsB, displayName = "Server B")
            assertNotNull(authorizeUrl)
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertTrue(store.state.value.isSigningIn)
            // Active baseUrl MUST remain Server A so background traffic never leaks Server A's token to Server B!
            assertEquals(serverAUrl, store.currentBaseUrl())
            assertEquals("token-a-secret", store.currentBearerToken())

            val pending = registryPersistence.loadPendingAuth()!!
            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .setBody("""{"access_token":"token-b-live","token_type":"Bearer","expires_in":3600}"""),
            )
            server.enqueue(
                MockResponse()
                    .setResponseCode(200)
                    .setBody("""{"sub":"u-b","name":"User B","email":"b@example.test"}"""),
            )

            assertTrue(store.handleAuthCallbackUri("mochy://auth/callback?code=code-b&state=${pending.challengePair.state}"))
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertFalse(store.state.value.isSigningIn)
            assertEquals("u-b", store.state.value.activeUser?.sub)
            assertEquals(serverBUrl, store.currentBaseUrl())
            assertEquals("token-b-live", store.currentBearerToken())

            val tokenReq = server.takeRequest()
            assertEquals("/api/auth/token", tokenReq.path)
            assertNull(tokenReq.getHeader("Authorization"))
            val userReq = server.takeRequest()
            assertEquals("/api/auth/userinfo", userReq.path)
            assertEquals("Bearer token-b-live", userReq.getHeader("Authorization"))
        } finally {
            store.close()
        }
    }

    @Test
    fun staleUnauthorized401IsIgnoredWhenBaseUrlOrTokenDoesNotMatchActiveScope() = runTest {
        val serverAUrl = "https://server-a.example.test"
        val profileA = ServerProfile(id = "srv-a", displayName = "Server A", baseUrl = serverAUrl, lastUserSub = "u-a")
        val scopeA = ServerIdentityScope("srv-a", "u-a")
        registryPersistence.saveServers(listOf(profileA))
        registryPersistence.saveActiveScope(scopeA)
        registryPersistence.saveCachedUserInfo(scopeA, UserInfo(sub = "u-a", name = "User A"))
        credentialStore.writeAccessToken(scopeA, "live-token-a")

        val store = buildStore()
        try {
            val bgVerify = store.restoreSavedSession()
            bgVerify?.cancel()
            val epochBefore = store.authEpoch
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)

            // Mismatched server URL must be ignored.
            store.onUnauthorized401(failedBaseUrl = "https://server-old.example.test", failedToken = "live-token-a")
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(epochBefore, store.authEpoch)
            assertEquals("live-token-a", credentialStore.readAccessToken(scopeA))

            // Mismatched token on same server must be ignored.
            store.onUnauthorized401(failedBaseUrl = serverAUrl, failedToken = "expired-old-token")
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(epochBefore, store.authEpoch)
            assertEquals("live-token-a", credentialStore.readAccessToken(scopeA))

            // Matching server URL and token expires the active session and advances authEpoch.
            store.onUnauthorized401(failedBaseUrl = "$serverAUrl/", failedToken = "live-token-a")
            assertEquals(AuthStatus.SessionExpired, store.state.value.authStatus)
            assertTrue(store.authEpoch > epochBefore)
            assertNull(store.state.value.activeScope)
            assertNull(credentialStore.readAccessToken(scopeA))
        } finally {
            store.close()
        }
    }

    @Test
    fun atomicAuthSnapshot401GuardRejectsStaleEpochOrScopeAndClearsMatchingSnapshot() = runTest {
        val serverAUrl = "https://server-a.example.test"
        val profileA = ServerProfile(id = "srv-a", displayName = "Server A", baseUrl = serverAUrl, lastUserSub = "u-a")
        val scopeA = ServerIdentityScope("srv-a", "u-a")
        registryPersistence.saveServers(listOf(profileA))
        registryPersistence.saveActiveScope(scopeA)
        registryPersistence.saveCachedUserInfo(scopeA, UserInfo(sub = "u-a", name = "User A"))
        credentialStore.writeAccessToken(scopeA, "snap-token-a")

        val store = buildStore()
        try {
            store.restoreSavedSession()?.cancel()
            val liveSnap = store.currentAuthSnapshot()
            assertEquals(serverAUrl, liveSnap.serverUrl)
            assertEquals(scopeA, liveSnap.scope)
            assertEquals("snap-token-a", liveSnap.token)

            // Stale epoch is ignored even with matching URL, scope, and token.
            store.onUnauthorized401(liveSnap.copy(epoch = liveSnap.epoch - 1))
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals("snap-token-a", credentialStore.readAccessToken(scopeA))

            // Mismatched scope is ignored.
            store.onUnauthorized401(liveSnap.copy(scope = ServerIdentityScope("srv-a", "u-other")))
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals("snap-token-a", credentialStore.readAccessToken(scopeA))

            // Exact matching snapshot clears credentials atomically and advances epoch.
            store.onUnauthorized401(liveSnap)
            assertEquals(AuthStatus.SessionExpired, store.state.value.authStatus)
            assertTrue(store.authEpoch > liveSnap.epoch)
            assertNull(store.state.value.activeScope)
            assertNull(credentialStore.readAccessToken(scopeA))
        } finally {
            store.close()
        }
    }
}
