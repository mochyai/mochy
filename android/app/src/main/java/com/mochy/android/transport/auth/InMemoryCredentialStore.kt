package com.mochy.android.transport.auth

import com.mochy.android.domain.ServerIdentityScope
import java.util.concurrent.ConcurrentHashMap

/**
 * Thread-safe in-memory [CredentialStore] implementation used in JVM unit tests and ephemeral
 * verification harnesses alongside [KeystoreCredentialStore].
 */
class InMemoryCredentialStore : CredentialStore {
    private data class StoredCredentials(
        val accessToken: String,
        val refreshToken: String?,
    )

    private val entries = ConcurrentHashMap<ServerIdentityScope, StoredCredentials>()

    override fun readAccessToken(scope: ServerIdentityScope): String? =
        entries[scope]?.accessToken

    override fun writeAccessToken(
        scope: ServerIdentityScope,
        token: String,
        refreshToken: String?,
    ) {
        if (token.isBlank()) {
            entries.remove(scope)
            return
        }
        val normalizedRefresh = refreshToken?.takeIf { it.isNotBlank() }
        entries[scope] = StoredCredentials(
            accessToken = token,
            refreshToken = normalizedRefresh,
        )
    }

    override fun readRefreshToken(scope: ServerIdentityScope): String? =
        entries[scope]?.refreshToken

    override fun deleteCredentials(scope: ServerIdentityScope) {
        entries.remove(scope)
    }

    override fun clearServer(serverId: String) {
        entries.keys.removeIf { it.serverId == serverId }
    }
}
