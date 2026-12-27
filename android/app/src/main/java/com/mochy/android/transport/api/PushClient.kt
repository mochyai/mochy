package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.PushDeviceRegistration
import com.mochy.android.transport.http.HTTPClient
import kotlinx.serialization.encodeToString

/**
 * Registers and removes Android push notification device tokens via `/api/push/devices/{deviceId}`,
 * matching the strict 3-field JSON contract of Go `internal/push/httpapi/httpapi.go`.
 */
class PushClient(
    private val httpClient: HTTPClient,
) {
    /**
     * Registers or refreshes [deviceToken] for [deviceId] using strict `platform = "android"`
     * and preserves token casing verbatim.
     */
    suspend fun registerDevice(
        deviceId: String,
        deviceToken: String,
        environment: String = PushDeviceRegistration.ENV_PRODUCTION,
    ) {
        require(PushDeviceRegistration.isValidDeviceId(deviceId)) {
            "Invalid push device ID: $deviceId"
        }
        val validatedToken = PushDeviceRegistration.normalizeAndValidateAndroidToken(deviceToken)
            ?: throw IllegalArgumentException("Invalid Android push device token format")
        val normalizedEnv = when (environment) {
            PushDeviceRegistration.ENV_PRODUCTION,
            PushDeviceRegistration.ENV_SANDBOX,
            -> environment
            else -> throw IllegalArgumentException("Unsupported push environment: $environment")
        }
        val payload = PushDeviceRegistration(
            platform = PushDeviceRegistration.PLATFORM_ANDROID,
            environment = normalizedEnv,
            deviceToken = validatedToken,
        )
        val body = httpClient.json.encodeToString(payload)
        httpClient.putJsonText(
            path = "/api/push/devices/${encodePathSegment(deviceId)}",
            jsonBody = body,
        )
    }

    /**
     * Unregisters [deviceId] from server push notifications on sign-out or notification opt-out.
     */
    suspend fun unregisterDevice(deviceId: String) {
        require(PushDeviceRegistration.isValidDeviceId(deviceId)) {
            "Invalid push device ID: $deviceId"
        }
        httpClient.deleteText(
            path = "/api/push/devices/${encodePathSegment(deviceId)}",
        )
    }
}
