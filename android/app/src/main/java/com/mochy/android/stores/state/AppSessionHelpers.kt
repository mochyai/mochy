package com.mochy.android.stores.state

import com.mochy.android.domain.auth.AuthCallbackOutcome
import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.domain.auth.UserInfo
import java.util.UUID

/**
 * Pure server-profile resolution and callback error helpers used by `AppSessionStore`.
 */
internal object AppSessionHelpers {
    fun buildOrUpdateProfile(
        savedServers: List<ServerProfile>,
        normalizedBaseUrl: String,
        capabilities: DeploymentCapabilities,
        displayName: String?,
    ): ServerProfile {
        val existing = savedServers.firstOrNull { it.baseUrl == normalizedBaseUrl }
        val trimmedName = displayName?.trim().orEmpty()
        return existing?.copy(
            displayName = trimmedName.ifEmpty { existing.displayName },
            identityKind = capabilities.identity,
        ) ?: ServerProfile(
            id = "srv-${UUID.randomUUID()}",
            displayName = trimmedName,
            baseUrl = normalizedBaseUrl,
            identityKind = capabilities.identity,
        )
    }

    fun markProfileConnected(
        profile: ServerProfile,
        userInfo: UserInfo,
        connectedAtMs: Long,
    ): ServerProfile = profile.copy(
        lastConnectedAtEpochMs = connectedAtMs,
        lastUserSub = userInfo.sub,
        lastUserLabel = userInfo.email.ifBlank { userInfo.name },
    )

    fun callbackFailureMessage(outcome: AuthCallbackOutcome): String = when (outcome) {
        is AuthCallbackOutcome.ProviderError -> outcome.errorDescription ?: outcome.error
        is AuthCallbackOutcome.InvalidCallback -> outcome.reason
        is AuthCallbackOutcome.Authorized -> ""
    }

    fun normalizeUrlForComparison(url: String): String =
        ServerUrlNormalizer.normalize(url) ?: url.trim().trimEnd('/').lowercase()

    fun matchesActiveScope(
        hasActiveScope: Boolean,
        currentBaseUrl: String,
        currentToken: String?,
        failedBaseUrl: String?,
        failedToken: String?,
    ): Boolean {
        if (!hasActiveScope) return false
        if (failedBaseUrl != null && normalizeUrlForComparison(currentBaseUrl) != normalizeUrlForComparison(failedBaseUrl)) {
            return false
        }
        if (failedToken != null && (currentToken == null || currentToken != failedToken)) {
            return false
        }
        return true
    }
}
