package com.mochy.android.stores

import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.AuthCallbackOutcome
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.PKCE
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.domain.auth.TokenExchangeRequest
import com.mochy.android.stores.state.AppSessionHelpers
import com.mochy.android.transport.auth.AuthSessionClient
import com.mochy.android.transport.auth.CredentialStore
import com.mochy.android.transport.auth.PendingAuthHandover
import com.mochy.android.transport.auth.ServerRegistryPersistence
import com.mochy.android.transport.http.ApiError
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update

/**
 * Coordinates OAuth2 PKCE authorize URL preparation, handover persistence, and epoch-fenced
 * callback token exchange under [AppSessionStore]'s shared [authLock] so cancelled or
 * superseded logins can never overwrite a newer active account.
 */
internal class AppSessionPkceFlow(
    private val authClient: AuthSessionClient,
    private val credentialStore: CredentialStore,
    private val registryPersistence: ServerRegistryPersistence,
    private val state: MutableStateFlow<AppSessionUiState>,
    private val authLock: Any,
    private val authEpochCounter: AtomicLong,
    private val clockMs: () -> Long,
    private val onResetScopeOwner: () -> Unit,
) {
    private var pendingGeneration: Long = 0L
    private var pendingStartAuthEpoch: Long? = null

    fun preparePkceAuthorizeUrl(
        baseUrl: String,
        capabilities: DeploymentCapabilities,
        displayName: String? = null,
    ): String? {
        if (capabilities.isLocalDesktopOnly) {
            state.update { it.copy(probedCapabilities = capabilities, isLocalDesktopBlocked = true, errorMessage = null) }
            return null
        }
        val normalized = ServerUrlNormalizer.normalize(baseUrl) ?: run {
            state.update { it.copy(errorMessage = "请输入有效的服务器地址") }
            return null
        }
        val pair = PKCE.generateChallengePair()
        val authorizeUrl = PKCE.buildAuthorizeUrl(normalized, pair.codeChallenge, pair.state)
        synchronized(authLock) {
            val profile = AppSessionHelpers.buildOrUpdateProfile(
                savedServers = state.value.savedServers,
                normalizedBaseUrl = normalized,
                capabilities = capabilities,
                displayName = displayName,
            )
            val updatedServers = registryPersistence.upsertServer(profile)
            registryPersistence.savePendingAuth(profile.id, pair, clockMs())
            pendingGeneration += 1L
            pendingStartAuthEpoch = authEpochCounter.get()
            state.update {
                val nextStatus = if (it.activeScope != null) AuthStatus.Authenticated else AuthStatus.Authenticating
                it.copy(
                    savedServers = updatedServers,
                    pendingPkce = pair,
                    pendingServerId = profile.id,
                    isSigningIn = true,
                    probedCapabilities = capabilities,
                    probedBaseUrl = normalized,
                    isLocalDesktopBlocked = false,
                    authStatus = nextStatus,
                    errorMessage = null,
                )
            }
        }
        return authorizeUrl
    }

    fun cancelPendingAuth() = synchronized(authLock) {
        clearPendingLocked(errorMessage = null)
    }

    fun invalidatePendingLocked() {
        pendingGeneration += 1L
        pendingStartAuthEpoch = null
        registryPersistence.clearPendingAuth()
    }

    suspend fun handleAuthCallbackUri(uriString: String): Boolean {
        val captured = synchronized(authLock) {
            val pending = loadPendingHandoverLocked() ?: return false
            val outcome = PKCE.parseAuthCallback(uriString, expectedState = pending.challengePair.state)
            if (outcome !is AuthCallbackOutcome.Authorized) {
                clearPendingLocked(AppSessionHelpers.callbackFailureMessage(outcome))
                return false
            }
            val servers = state.value.savedServers.ifEmpty { registryPersistence.loadServers() }
            val pendingBaseUrl = servers.firstOrNull { it.id == pending.serverId }?.baseUrl
                ?: state.value.activeServer?.baseUrl
            val expectedEpoch = pendingStartAuthEpoch ?: authEpochCounter.get()
            CapturedCallback(
                pending = pending,
                code = outcome.code,
                baseUrl = pendingBaseUrl,
                expectedPendingGen = pendingGeneration,
                expectedAuthEpoch = expectedEpoch,
            )
        }
        return try {
            val tokenRes = authClient.exchangeCode(
                TokenExchangeRequest(
                    code = captured.code,
                    codeVerifier = captured.pending.challengePair.codeVerifier,
                ),
                captured.baseUrl,
            )
            val userInfo = authClient.fetchUserInfo(captured.baseUrl, tokenRes.accessToken)
            commitLoginIfCurrent(
                serverId = captured.pending.serverId,
                accessToken = tokenRes.accessToken,
                userInfo = userInfo,
                expectedPendingGen = captured.expectedPendingGen,
                expectedAuthEpoch = captured.expectedAuthEpoch,
            )
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiError) {
            Log.w(TAG, "OAuth2 PKCE token exchange or userinfo fetch failed", e)
            synchronized(authLock) {
                if (pendingGeneration == captured.expectedPendingGen &&
                    authEpochCounter.get() == captured.expectedAuthEpoch
                ) {
                    clearPendingLocked(e.message)
                }
            }
            false
        }
    }

    private fun commitLoginIfCurrent(
        serverId: String,
        accessToken: String,
        userInfo: UserInfo,
        expectedPendingGen: Long,
        expectedAuthEpoch: Long,
    ): Boolean = synchronized(authLock) {
        if (pendingGeneration != expectedPendingGen || authEpochCounter.get() != expectedAuthEpoch) {
            Log.i(TAG, "Ignoring stale PKCE login completion for superseded auth epoch")
            return@synchronized false
        }
        val servers = state.value.savedServers.ifEmpty { registryPersistence.loadServers() }
        val target = servers.firstOrNull { it.id == serverId } ?: run {
            Log.i(TAG, "Ignoring PKCE login completion for removed server profile")
            clearPendingLocked(errorMessage = null)
            return@synchronized false
        }
        val newScope = ServerIdentityScope(serverId, userInfo.sub)
        credentialStore.writeAccessToken(newScope, accessToken)
        registryPersistence.saveCachedUserInfo(newScope, userInfo)
        registryPersistence.saveActiveScope(newScope)
        invalidatePendingLocked()
        val updatedServers = registryPersistence.upsertServer(
            AppSessionHelpers.markProfileConnected(target, userInfo, clockMs()),
        )
        authEpochCounter.incrementAndGet()
        onResetScopeOwner()
        state.value = AppSessionUiState(
            savedServers = updatedServers,
            activeServer = updatedServers.firstOrNull { it.id == serverId },
            activeUser = userInfo,
            activeScope = newScope,
            authStatus = AuthStatus.Authenticated,
        )
        true
    }

    private fun loadPendingHandoverLocked(): PendingAuthHandover? {
        registryPersistence.loadPendingAuth()?.let { return it }
        val snap = state.value
        val pair = snap.pendingPkce
        val srvId = snap.pendingServerId
        if (pair == null || srvId == null) {
            state.update { it.copy(errorMessage = "没有正在进行的登录会话") }
            return null
        }
        return PendingAuthHandover(srvId, pair, clockMs())
    }

    private fun clearPendingLocked(errorMessage: String?) {
        invalidatePendingLocked()
        state.update { cur ->
            cur.copy(
                pendingPkce = null,
                pendingServerId = null,
                isSigningIn = false,
                authStatus = if (cur.activeScope != null) AuthStatus.Authenticated else AuthStatus.Unauthenticated,
                errorMessage = errorMessage,
            )
        }
    }

    private data class CapturedCallback(
        val pending: PendingAuthHandover,
        val code: String,
        val baseUrl: String?,
        val expectedPendingGen: Long,
        val expectedAuthEpoch: Long,
    )

    private companion object {
        const val TAG = "AppSessionPkceFlow"
    }
}
