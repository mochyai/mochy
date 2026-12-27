package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.stores.state.AppSessionHelpers
import com.mochy.android.transport.api.CapabilitiesClient
import com.mochy.android.transport.auth.AuthSessionClient
import com.mochy.android.transport.auth.CredentialStore
import com.mochy.android.transport.auth.ServerRegistryPersistence
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.AuthSnapshot
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update

/**
 * Owns saved server profiles, capability probes, cache-first session restoration, multi-server
 * switching, auth epoch fencing, and stale-safe logout / HTTP 401 expiry.
 * Delegates OAuth2 PKCE handover and exchange serialization to [AppSessionPkceFlow].
 */
class AppSessionStore(
    private val capabilitiesClient: CapabilitiesClient,
    private val authClient: AuthSessionClient,
    private val credentialStore: CredentialStore,
    private val registryPersistence: ServerRegistryPersistence,
    dispatcher: CoroutineDispatcher = Dispatchers.Default,
    private val clockMs: () -> Long = System::currentTimeMillis,
    private val onServerRemoved: ((String) -> Unit)? = null,
) {
    private val scopeOwner = ScopedCoroutineOwner(dispatcher)
    private val authLock = Any()
    private val authEpochCounter = AtomicLong(0L)
    val authEpoch: Long get() = authEpochCounter.get()

    private val _state = MutableStateFlow(AppSessionUiState())
    val state: StateFlow<AppSessionUiState> = _state.asStateFlow()

    private val pkceFlow = AppSessionPkceFlow(
        authClient, credentialStore, registryPersistence, _state,
        authLock, authEpochCounter, clockMs, onResetScopeOwner = { scopeOwner.reset() },
    )

    fun currentBaseUrl(): String = currentAuthSnapshot().serverUrl
    fun currentBearerToken(): String? = currentAuthSnapshot().token

    fun currentAuthSnapshot(): AuthSnapshot = synchronized(authLock) {
        val cur = _state.value
        val scope = cur.activeScope
        AuthSnapshot(
            serverUrl = cur.activeServer?.baseUrl.orEmpty(),
            scope = scope,
            token = scope?.let { credentialStore.readAccessToken(it) }?.trim()?.ifEmpty { null },
            epoch = authEpochCounter.get(),
        )
    }

    fun restoreSavedSession(): Job? {
        val restoredAuthenticated = synchronized(authLock) {
            authEpochCounter.incrementAndGet()
            val servers = registryPersistence.loadServers()
            val savedScope = registryPersistence.loadActiveScope()
            val pending = registryPersistence.loadPendingAuth()
            val matched = savedScope?.let { s -> servers.firstOrNull { it.id == s.serverId } }
            val token = savedScope?.let { credentialStore.readAccessToken(it) }?.takeIf { it.isNotBlank() }
            if (savedScope != null && matched != null && token != null) {
                _state.value = AppSessionUiState(
                    savedServers = servers, activeServer = matched, activeScope = savedScope,
                    activeUser = registryPersistence.loadCachedUserInfo(savedScope),
                    pendingPkce = pending?.challengePair, pendingServerId = pending?.serverId,
                    authStatus = AuthStatus.Authenticated,
                )
                true
            } else {
                _state.value = AppSessionUiState(
                    savedServers = servers, activeServer = matched ?: servers.firstOrNull(),
                    pendingPkce = pending?.challengePair, pendingServerId = pending?.serverId,
                )
                false
            }
        }
        return if (restoredAuthenticated) {
            scopeOwner.launchGuarded { isCurrent -> if (isCurrent()) verifyActiveSession() }
        } else null
    }

    suspend fun verifyActiveSession() {
        val snapshot = currentAuthSnapshot()
        val scope = snapshot.scope ?: return
        val token = snapshot.token ?: return
        var lastFailure: Throwable? = null
        for (attempt in 0..VERIFY_RETRY_COUNT) {
            if (authEpochCounter.get() != snapshot.epoch) return
            try {
                val userInfo = authClient.fetchUserInfo(snapshot.serverUrl.ifBlank { null }, token)
                applyVerifiedUser(scope, userInfo, snapshot.epoch)
                return
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError.Http) {
                if (e.isUnauthorized) {
                    onUnauthorized401(snapshot)
                    return
                }
                lastFailure = e
                break
            } catch (e: ApiError) {
                lastFailure = e
                if (attempt < VERIFY_RETRY_COUNT) delay(VERIFY_RETRY_DELAY_MS)
            }
        }
        Log.w(TAG, "Background session verification deferred while offline", lastFailure)
        synchronized(authLock) {
            _state.update { cur ->
                if (authEpochCounter.get() == snapshot.epoch && cur.activeScope == scope && cur.authStatus == AuthStatus.Authenticated) {
                    cur.copy(isProvisionalOffline = true)
                } else cur
            }
        }
    }

    suspend fun probeServer(rawUrl: String): DeploymentCapabilities? {
        val normalized = ServerUrlNormalizer.normalize(rawUrl) ?: run {
            _state.update { it.copy(errorMessage = "请输入有效的服务器地址", isLocalDesktopBlocked = false) }
            return null
        }
        val prevStatus = _state.value.authStatus
        _state.update {
            it.copy(authStatus = AuthStatus.Probing, probedCapabilities = null, probedBaseUrl = normalized, isLocalDesktopBlocked = false, errorMessage = null)
        }
        return try {
            val caps = capabilitiesClient.probeServer(normalized)
            _state.update {
                it.copy(authStatus = restoreIdleStatus(prevStatus), probedCapabilities = caps, probedBaseUrl = normalized, isLocalDesktopBlocked = caps.isLocalDesktopOnly, errorMessage = null)
            }
            caps
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "Server capability probe failed for $normalized", e)
            _state.update { it.copy(authStatus = restoreIdleStatus(prevStatus), probedCapabilities = null, isLocalDesktopBlocked = false, errorMessage = e.message) }
            null
        }
    }

    fun preparePkceAuthorizeUrl(baseUrl: String, capabilities: DeploymentCapabilities, displayName: String? = null): String? =
        pkceFlow.preparePkceAuthorizeUrl(baseUrl, capabilities, displayName)

    fun cancelPendingAuth() = pkceFlow.cancelPendingAuth()

    suspend fun handleAuthCallbackUri(uriString: String): Boolean = pkceFlow.handleAuthCallbackUri(uriString)

    fun switchServer(serverId: String): Boolean {
        val shouldVerify = synchronized(authLock) {
            val servers = _state.value.savedServers.ifEmpty { registryPersistence.loadServers() }
            val target = servers.firstOrNull { it.id == serverId } ?: return false
            authEpochCounter.incrementAndGet()
            pkceFlow.invalidatePendingLocked()
            scopeOwner.reset()
            val scope = target.lastUserSub?.takeIf { it.isNotBlank() }?.let { ServerIdentityScope(target.id, it) }
            val hasToken = scope?.let { credentialStore.readAccessToken(it) }?.isNotBlank() == true
            if (scope != null && hasToken) {
                registryPersistence.saveActiveScope(scope)
                _state.value = AppSessionUiState(
                    savedServers = servers, activeServer = target, activeScope = scope,
                    activeUser = registryPersistence.loadCachedUserInfo(scope), authStatus = AuthStatus.Authenticated,
                )
                true
            } else {
                registryPersistence.saveActiveScope(null)
                _state.value = AppSessionUiState(savedServers = servers, activeServer = target, authStatus = AuthStatus.Unauthenticated)
                false
            }
        }
        if (shouldVerify) scopeOwner.launchGuarded { isCurrent -> if (isCurrent()) verifyActiveSession() }
        return true
    }

    fun removeServer(serverId: String) = synchronized(authLock) {
        credentialStore.clearServer(serverId)
        onServerRemoved?.invoke(serverId)
        val remaining = registryPersistence.removeServer(serverId)
        if (_state.value.pendingServerId == serverId) {
            pkceFlow.invalidatePendingLocked()
        }
        if (_state.value.activeServer?.id == serverId || _state.value.activeScope?.serverId == serverId) {
            authEpochCounter.incrementAndGet()
            pkceFlow.invalidatePendingLocked()
            scopeOwner.reset()
            _state.value = AppSessionUiState(savedServers = remaining, activeServer = remaining.firstOrNull())
        } else {
            _state.update {
                it.copy(
                    savedServers = remaining,
                    pendingPkce = if (it.pendingServerId == serverId) null else it.pendingPkce,
                    pendingServerId = if (it.pendingServerId == serverId) null else it.pendingServerId,
                )
            }
        }
    }

    suspend fun signOut() {
        val snapshot = currentAuthSnapshot()
        val scope = snapshot.scope
        if (scope != null && snapshot.token != null && authEpochCounter.get() == snapshot.epoch) {
            try {
                authClient.logout()
            } catch (e: CancellationException) {
                throw e
            } catch (e: ApiError) {
                Log.w(TAG, "Best-effort server logout failed; proceeding with local sign-out", e)
            }
        }
        synchronized(authLock) {
            if (authEpochCounter.get() != snapshot.epoch || _state.value.activeScope != scope) {
                Log.i(TAG, "Ignoring stale logout completion after auth epoch changed")
                return@synchronized
            }
            scope?.let { credentialStore.deleteCredentials(it) }
            clearSessionStateLocked(status = AuthStatus.Unauthenticated, errorMessage = null)
        }
    }

    fun onUnauthorized401(reason: String = DEFAULT_EXPIRED_MESSAGE) = synchronized(authLock) {
        _state.value.activeScope?.let { credentialStore.deleteCredentials(it) }
        clearSessionStateLocked(status = AuthStatus.SessionExpired, errorMessage = reason)
    }

    fun onUnauthorized401(snapshot: AuthSnapshot, reason: String = DEFAULT_EXPIRED_MESSAGE) {
        if (!clearIfMatchesLocked(snapshot.scope, snapshot.epoch, snapshot.serverUrl, snapshot.token, reason)) {
            Log.i(TAG, "Ignoring stale HTTP 401 for inactive auth snapshot")
        }
    }

    fun onUnauthorized401(failedBaseUrl: String?, failedToken: String?, reason: String = DEFAULT_EXPIRED_MESSAGE) {
        if (!clearIfMatchesLocked(null, null, failedBaseUrl, failedToken, reason)) {
            Log.i(TAG, "Ignoring stale HTTP 401 for inactive server/token")
        }
    }

    private fun clearIfMatchesLocked(
        expectedScope: ServerIdentityScope?,
        expectedEpoch: Long?,
        failedBaseUrl: String?,
        failedToken: String?,
        reason: String,
    ): Boolean = synchronized(authLock) {
        val cur = _state.value
        val activeScope = cur.activeScope ?: return@synchronized false
        if (expectedEpoch != null && expectedEpoch != authEpochCounter.get()) return@synchronized false
        if (expectedScope != null && expectedScope != activeScope) return@synchronized false
        val matches = AppSessionHelpers.matchesActiveScope(
            true, cur.activeServer?.baseUrl.orEmpty(), credentialStore.readAccessToken(activeScope), failedBaseUrl, failedToken,
        )
        if (!matches) return@synchronized false
        credentialStore.deleteCredentials(activeScope)
        clearSessionStateLocked(status = AuthStatus.SessionExpired, errorMessage = reason)
        true
    }

    fun resetForScope(scope: ServerIdentityScope?) = synchronized(authLock) {
        authEpochCounter.incrementAndGet()
        pkceFlow.invalidatePendingLocked()
        scopeOwner.reset()
        if (scope == null) {
            _state.update { cur ->
                val status = if (cur.authStatus == AuthStatus.SessionExpired) AuthStatus.SessionExpired else AuthStatus.Unauthenticated
                cur.copy(activeUser = null, activeScope = null, isProvisionalOffline = false, authStatus = status)
            }
            return@synchronized
        }
        _state.update { cur ->
            cur.copy(
                activeServer = cur.savedServers.firstOrNull { it.id == scope.serverId } ?: cur.activeServer,
                activeUser = registryPersistence.loadCachedUserInfo(scope),
                activeScope = scope, isProvisionalOffline = false,
            )
        }
    }

    fun close() = scopeOwner.close()

    private fun clearSessionStateLocked(status: AuthStatus, errorMessage: String?) {
        authEpochCounter.incrementAndGet()
        pkceFlow.invalidatePendingLocked()
        scopeOwner.reset()
        registryPersistence.saveActiveScope(null)
        _state.update {
            it.copy(
                activeUser = null, activeScope = null, pendingPkce = null, pendingServerId = null,
                isSigningIn = false, authStatus = status, isProvisionalOffline = false, errorMessage = errorMessage,
            )
        }
    }

    private fun applyVerifiedUser(prevScope: ServerIdentityScope, freshUser: UserInfo, expectedEpoch: Long) = synchronized(authLock) {
        if (authEpochCounter.get() != expectedEpoch) return@synchronized
        val targetScope = if (freshUser.sub.isNotBlank() && freshUser.sub != prevScope.userSub) {
            val token = credentialStore.readAccessToken(prevScope)
            val updated = ServerIdentityScope(prevScope.serverId, freshUser.sub)
            if (!token.isNullOrBlank()) {
                credentialStore.writeAccessToken(updated, token)
                credentialStore.deleteCredentials(prevScope)
            }
            registryPersistence.saveActiveScope(updated)
            authEpochCounter.incrementAndGet()
            updated
        } else prevScope
        registryPersistence.saveCachedUserInfo(targetScope, freshUser)
        _state.update { cur ->
            if (cur.activeScope != prevScope) cur else cur.copy(
                activeScope = targetScope, activeUser = freshUser, authStatus = AuthStatus.Authenticated,
                isProvisionalOffline = false, errorMessage = null,
            )
        }
    }

    private fun restoreIdleStatus(prev: AuthStatus): AuthStatus = when {
        _state.value.activeScope != null -> AuthStatus.Authenticated
        prev == AuthStatus.SessionExpired -> AuthStatus.SessionExpired
        else -> AuthStatus.Unauthenticated
    }

    companion object {
        private const val TAG = "AppSessionStore"
        private const val VERIFY_RETRY_COUNT = 2
        private const val VERIFY_RETRY_DELAY_MS = 400L
        const val DEFAULT_EXPIRED_MESSAGE: String = "登录已失效，请重新登录"
    }
}
