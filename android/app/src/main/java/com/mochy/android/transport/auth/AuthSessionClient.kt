package com.mochy.android.transport.auth

import android.util.Log
import com.mochy.android.domain.auth.TokenExchangeRequest
import com.mochy.android.domain.auth.TokenResponse
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.HttpRequestSpec
import kotlinx.serialization.SerializationException

/**
 * L1 authentication session client handling PKCE code exchange (`/api/auth/token`),
 * authenticated userinfo fetch (`/api/auth/userinfo`), and best-effort logout (`/api/auth/logout`).
 *
 * Accepts optional [baseUrlOverride] and [bearerTokenOverride] so adding a secondary server while
 * signed in never mutates the active server's base URL or leaks credentials across servers.
 */
class AuthSessionClient(
    private val httpClient: HTTPClient,
) {
    suspend fun exchangeCode(
        request: TokenExchangeRequest,
        baseUrlOverride: String? = null,
    ): TokenResponse {
        val payload = httpClient.json.encodeToString(TokenExchangeRequest.serializer(), request)
        val path = resolveEndpoint(baseUrlOverride, TOKEN_PATH)
        val responseText = httpClient.postJsonText(
            path = path,
            jsonBody = payload,
            requiresAuth = false,
        )
        return try {
            httpClient.json.decodeFromString(TokenResponse.serializer(), responseText)
        } catch (e: SerializationException) {
            throw ApiError.Serialization("Failed to decode token exchange response", e)
        } catch (e: IllegalArgumentException) {
            throw ApiError.Serialization("Invalid token exchange response payload", e)
        }
    }

    suspend fun fetchUserInfo(
        baseUrlOverride: String? = null,
        bearerTokenOverride: String? = null,
    ): UserInfo {
        val path = resolveEndpoint(baseUrlOverride, USER_INFO_PATH)
        val trimmedOverrideToken = bearerTokenOverride?.trim()?.takeIf { it.isNotEmpty() }
        val responseText = if (trimmedOverrideToken != null) {
            httpClient.executeRaw(
                HttpRequestSpec(
                    method = "GET",
                    path = path,
                    headers = mapOf("Authorization" to "Bearer $trimmedOverrideToken"),
                    requiresAuth = false,
                ),
            ).bodyText
        } else {
            httpClient.getText(path = path, requiresAuth = true)
        }
        return try {
            httpClient.json.decodeFromString(UserInfo.serializer(), responseText)
        } catch (e: SerializationException) {
            throw ApiError.Serialization("Failed to decode userinfo response", e)
        } catch (e: IllegalArgumentException) {
            throw ApiError.Serialization("Invalid userinfo response payload", e)
        }
    }

    suspend fun logout() {
        try {
            httpClient.postJsonText(
                path = LOGOUT_PATH,
                jsonBody = null,
                requiresAuth = true,
            )
        } catch (e: ApiError.Http) {
            if (e.isNotFound || e.isUnauthorized) {
                Log.i(TAG, "Ignoring ${e.statusCode} during server logout")
                return
            }
            Log.w(TAG, "Unexpected HTTP ${e.statusCode} during server logout", e)
            throw e
        }
    }

    private fun resolveEndpoint(baseUrlOverride: String?, routePath: String): String {
        val normalized = baseUrlOverride?.trim()?.trimEnd('/').orEmpty()
        return if (normalized.isNotEmpty()) "$normalized$routePath" else routePath
    }

    companion object {
        private const val TAG = "AuthSessionClient"
        const val TOKEN_PATH: String = "/api/auth/token"
        const val USER_INFO_PATH: String = "/api/auth/userinfo"
        const val LOGOUT_PATH: String = "/api/auth/logout"
    }
}
