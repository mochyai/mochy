package com.mochy.android.transport.api

import com.mochy.android.domain.auth.DeploymentCapabilities
import com.mochy.android.domain.auth.ServerUrlNormalizer
import com.mochy.android.transport.http.ApiError
import com.mochy.android.transport.http.HTTPClient

/**
 * Queries public deployment capabilities from `GET /api/capabilities` for both the active
 * server session and unauthenticated onboarding probes against arbitrary server base URLs.
 */
class CapabilitiesClient(
    private val httpClient: HTTPClient,
) {
    /**
     * Fetches capabilities for the currently configured server without attaching auth credentials.
     */
    suspend fun fetchCapabilities(): DeploymentCapabilities {
        val raw = httpClient.getText(
            path = "/api/capabilities",
            requiresAuth = false,
        )
        return httpClient.decodeJson<DeploymentCapabilities>(raw, "capabilities")
    }

    /**
     * Probes an arbitrary candidate server URL during onboarding before persisting a profile.
     */
    suspend fun probeServer(baseUrl: String): DeploymentCapabilities {
        val normalized = ServerUrlNormalizer.normalize(baseUrl)
            ?: throw ApiError.Network("Invalid server URL: $baseUrl")
        val raw = httpClient.getTextUnauthenticatedAbsolute("$normalized/api/capabilities")
        return httpClient.decodeJson<DeploymentCapabilities>(raw, "server capabilities probe")
    }
}
