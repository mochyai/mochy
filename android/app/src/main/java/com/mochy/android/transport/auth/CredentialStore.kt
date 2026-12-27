package com.mochy.android.transport.auth

import com.mochy.android.domain.ServerIdentityScope

/**
 * Scope-isolated persistence contract for OAuth2 Bearer access and optional refresh tokens.
 * Every credential entry is strictly partitioned by `(serverId, userSub)`.
 */
interface CredentialStore {
    fun readAccessToken(scope: ServerIdentityScope): String?
    fun writeAccessToken(scope: ServerIdentityScope, token: String, refreshToken: String? = null)
    fun readRefreshToken(scope: ServerIdentityScope): String?
    fun deleteCredentials(scope: ServerIdentityScope)
    fun clearServer(serverId: String)
}
