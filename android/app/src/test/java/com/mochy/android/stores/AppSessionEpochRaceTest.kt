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
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.async
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class AppSessionEpochRaceTest {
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

    private fun TestScope.buildStore(): AppSessionStore {
        lateinit var store: AppSessionStore
        val httpClient = HTTPClient(
            baseUrlProvider = { store.currentBaseUrl() },
            bearerTokenProvider = { store.currentBearerToken() },
            authSnapshotProvider = { store.currentAuthSnapshot() },
        )
        store = AppSessionStore(
            capabilitiesClient = CapabilitiesClient(httpClient),
            authClient = AuthSessionClient(httpClient),
            credentialStore = credentialStore,
            registryPersistence = registryPersistence,
            dispatcher = StandardTestDispatcher(testScheduler),
            clockMs = { 1_700_000_000_000L },
        )
        return store
    }

    @Test
    fun lateSignOutFromAccountACannotWipeSwitchedAccountB() = runTest {
        val logoutStarted = CountDownLatch(1)
        val releaseLogout = CountDownLatch(1)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when (request.path) {
                "/api/auth/logout" -> {
                    logoutStarted.countDown()
                    releaseLogout.await(3, TimeUnit.SECONDS)
                    MockResponse().setResponseCode(200).setBody("{}")
                }
                "/api/auth/userinfo" -> MockResponse().setResponseCode(200).setBody("""{"sub":"u-b","name":"User B"}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val baseUrl = server.url("/").toString().trimEnd('/')
        val profileA = ServerProfile(id = "srv-a", displayName = "A", baseUrl = baseUrl, lastUserSub = "u-a")
        val profileB = ServerProfile(id = "srv-b", displayName = "B", baseUrl = baseUrl, lastUserSub = "u-b")
        val scopeA = ServerIdentityScope("srv-a", "u-a")
        val scopeB = ServerIdentityScope("srv-b", "u-b")
        registryPersistence.saveServers(listOf(profileA, profileB))
        registryPersistence.saveActiveScope(scopeA)
        registryPersistence.saveCachedUserInfo(scopeA, UserInfo(sub = "u-a", name = "User A"))
        registryPersistence.saveCachedUserInfo(scopeB, UserInfo(sub = "u-b", name = "User B"))
        credentialStore.writeAccessToken(scopeA, "tok-a")
        credentialStore.writeAccessToken(scopeB, "tok-b")

        val store = buildStore()
        try {
            store.restoreSavedSession()?.cancel()
            assertEquals(scopeA, store.state.value.activeScope)

            val signOutJob = async { store.signOut() }
            testScheduler.runCurrent()
            assertTrue(logoutStarted.await(3, TimeUnit.SECONDS))

            assertTrue(store.switchServer("srv-b"))
            assertEquals(scopeB, store.state.value.activeScope)

            releaseLogout.countDown()
            signOutJob.await()

            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(scopeB, store.state.value.activeScope)
            assertEquals("tok-b", credentialStore.readAccessToken(scopeB))
            assertEquals("tok-a", credentialStore.readAccessToken(scopeA))
        } finally {
            releaseLogout.countDown()
            store.close()
        }
    }

    @Test
    fun latePkceCallbackExchangeIsRejectedAfterSwitchOrCancel() = runTest {
        val tokenStarted = CountDownLatch(1)
        val releaseToken = CountDownLatch(1)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse = when (request.path) {
                "/api/auth/token" -> {
                    tokenStarted.countDown()
                    releaseToken.await(3, TimeUnit.SECONDS)
                    MockResponse().setResponseCode(200).setBody("""{"access_token":"late-tok","token_type":"Bearer","expires_in":3600}""")
                }
                "/api/auth/userinfo" -> MockResponse().setResponseCode(200).setBody("""{"sub":"u-late","name":"Late User"}""")
                else -> MockResponse().setResponseCode(404)
            }
        }
        val baseUrl = server.url("/").toString().trimEnd('/')
        val profileB = ServerProfile(id = "srv-b", displayName = "B", baseUrl = "https://server-b.example.test", lastUserSub = "u-b")
        val scopeB = ServerIdentityScope("srv-b", "u-b")
        registryPersistence.saveServers(listOf(profileB))
        registryPersistence.saveCachedUserInfo(scopeB, UserInfo(sub = "u-b", name = "User B"))
        credentialStore.writeAccessToken(scopeB, "tok-b")

        val store = buildStore()
        try {
            val caps = DeploymentCapabilities(form = "single", identity = "builtin")
            assertNotNull(store.preparePkceAuthorizeUrl(baseUrl, caps, displayName = "Server A"))
            val pending = registryPersistence.loadPendingAuth()!!

            val exchangeJob = async {
                store.handleAuthCallbackUri("mochy://auth/callback?code=code-late&state=${pending.challengePair.state}")
            }
            testScheduler.runCurrent()
            assertTrue(tokenStarted.await(3, TimeUnit.SECONDS))

            assertTrue(store.switchServer("srv-b"))
            assertEquals(scopeB, store.state.value.activeScope)

            releaseToken.countDown()
            assertFalse(exchangeJob.await())

            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(scopeB, store.state.value.activeScope)
            assertEquals("tok-b", credentialStore.readAccessToken(scopeB))
        } finally {
            releaseToken.countDown()
            store.close()
        }
    }

    @Test
    fun switchServerClearsPersistedPkceSoLateCallbackCannotHijackTargetServer() = runTest {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val profileB = ServerProfile(id = "srv-b", displayName = "B", baseUrl = baseUrl, lastUserSub = "u-b")
        val scopeB = ServerIdentityScope("srv-b", "u-b")
        registryPersistence.saveServers(listOf(profileB))
        registryPersistence.saveCachedUserInfo(scopeB, UserInfo(sub = "u-b", name = "User B"))
        credentialStore.writeAccessToken(scopeB, "tok-b")
        server.enqueue(MockResponse().setResponseCode(200).setBody("""{"sub":"u-b","name":"User B"}"""))

        val store = buildStore()
        try {
            val caps = DeploymentCapabilities(form = "single", identity = "builtin")
            assertNotNull(store.preparePkceAuthorizeUrl(baseUrl, caps, displayName = "Server A"))
            val pending = registryPersistence.loadPendingAuth()
            assertNotNull(pending)

            assertTrue(store.switchServer("srv-b"))
            assertEquals(null, registryPersistence.loadPendingAuth())
            assertEquals(scopeB, store.state.value.activeScope)

            val callbackResult = store.handleAuthCallbackUri(
                "mochy://auth/callback?code=code-a&state=${pending!!.challengePair.state}",
            )
            assertFalse(callbackResult)
            assertEquals(AuthStatus.Authenticated, store.state.value.authStatus)
            assertEquals(scopeB, store.state.value.activeScope)
            assertEquals("tok-b", credentialStore.readAccessToken(scopeB))
            assertEquals(0, server.requestCount)
        } finally {
            store.close()
        }
    }
}
