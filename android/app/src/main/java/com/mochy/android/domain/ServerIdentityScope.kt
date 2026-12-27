package com.mochy.android.domain

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

/**
 * Isolation key for every session-scoped state holder, cache entry, and active stream.
 * Switching either [serverId] or [userSub] requires cancelling the active session scope.
 */
@Serializable
data class ServerIdentityScope(
    val serverId: String,
    val userSub: String,
) {
    init {
        require(serverId.isNotBlank()) { "serverId must not be blank" }
        require(userSub.isNotBlank()) { "userSub must not be blank" }
    }

    val storageKey: String
        get() = "$serverId::$userSub"
}

/**
 * Minimal capability descriptor returned by `/api/capabilities` across server forms.
 */
@Serializable
data class ServerCapabilitiesSnapshot(
    val identity: String = "builtin",
    @SerialName("cloud_space")
    val cloudSpace: Boolean = false,
    @SerialName("machines_enabled")
    val machinesEnabled: Boolean = false,
) {
    val isDesktopLocalOnly: Boolean
        get() = identity == "local"
}
