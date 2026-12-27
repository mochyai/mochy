package com.mochy.android.transport.auth

import android.content.Context
import android.content.SharedPreferences
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.PKCEChallengePair
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.transport.http.HTTPClient
import java.nio.charset.StandardCharsets
import java.util.Base64
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.builtins.ListSerializer
import kotlinx.serialization.json.Json

/**
 * Persisted OAuth2 PKCE challenge pair + target server ID surviving Custom Tabs process handoff.
 */
@Serializable
data class PendingAuthHandover(
    @SerialName("server_id")
    val serverId: String,
    @SerialName("challenge_pair")
    val challengePair: PKCEChallengePair,
    @SerialName("created_at_epoch_ms")
    val createdAtEpochMs: Long = 0L,
)

/**
 * Local registry persistence for saved [ServerProfile] entries, active [ServerIdentityScope],
 * pending PKCE login state, and last-known [UserInfo] snapshots for cold-start restoration.
 */
class ServerRegistryPersistence(
    private val prefs: SharedPreferences,
    private val json: Json = HTTPClient.DefaultJson,
) {
    constructor(
        context: Context,
        prefsName: String = DEFAULT_PREFS_NAME,
        json: Json = HTTPClient.DefaultJson,
    ) : this(
        prefs = context.getSharedPreferences(prefsName, Context.MODE_PRIVATE),
        json = json,
    )

    fun loadServers(): List<ServerProfile> {
        val raw = prefs.getString(KEY_SERVERS, null) ?: return emptyList()
        return try {
            json.decodeFromString(ListSerializer(ServerProfile.serializer()), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt saved servers JSON; returning empty list", e)
            emptyList()
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid saved servers payload; returning empty list", e)
            emptyList()
        }
    }

    fun saveServers(servers: List<ServerProfile>) {
        val encoded = json.encodeToString(ListSerializer(ServerProfile.serializer()), servers)
        prefs.edit().putString(KEY_SERVERS, encoded).apply()
    }

    fun upsertServer(profile: ServerProfile): List<ServerProfile> {
        val current = loadServers().toMutableList()
        val existingIdx = current.indexOfFirst { it.id == profile.id }
        if (existingIdx >= 0) {
            current[existingIdx] = profile
        } else {
            current.add(profile)
        }
        saveServers(current)
        return current
    }

    fun removeServer(serverId: String): List<ServerProfile> {
        val updated = loadServers().filterNot { it.id == serverId }
        saveServers(updated)
        clearServerState(serverId)
        return updated
    }

    fun loadActiveScope(): ServerIdentityScope? {
        val raw = prefs.getString(KEY_ACTIVE_SCOPE, null) ?: return null
        return try {
            json.decodeFromString(ServerIdentityScope.serializer(), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt active scope JSON; clearing", e)
            null
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid active scope payload; clearing", e)
            null
        }
    }

    fun saveActiveScope(scope: ServerIdentityScope?) {
        val editor = prefs.edit()
        if (scope == null) {
            editor.remove(KEY_ACTIVE_SCOPE)
        } else {
            editor.putString(
                KEY_ACTIVE_SCOPE,
                json.encodeToString(ServerIdentityScope.serializer(), scope),
            )
        }
        editor.apply()
    }

    fun loadPendingAuth(): PendingAuthHandover? {
        val raw = prefs.getString(KEY_PENDING_AUTH, null) ?: return null
        return try {
            json.decodeFromString(PendingAuthHandover.serializer(), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt pending PKCE auth JSON; ignoring", e)
            null
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid pending PKCE auth payload; ignoring", e)
            null
        }
    }

    fun savePendingAuth(
        serverId: String,
        challengePair: PKCEChallengePair,
        createdAtEpochMs: Long = System.currentTimeMillis(),
    ) {
        val handover = PendingAuthHandover(
            serverId = serverId,
            challengePair = challengePair,
            createdAtEpochMs = createdAtEpochMs,
        )
        prefs.edit()
            .putString(KEY_PENDING_AUTH, json.encodeToString(PendingAuthHandover.serializer(), handover))
            .apply()
    }

    fun clearPendingAuth() {
        prefs.edit().remove(KEY_PENDING_AUTH).apply()
    }

    fun loadCachedUserInfo(scope: ServerIdentityScope): UserInfo? {
        val raw = prefs.getString(userInfoKey(scope), null) ?: return null
        return try {
            json.decodeFromString(UserInfo.serializer(), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt cached UserInfo JSON; ignoring", e)
            null
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid cached UserInfo payload; ignoring", e)
            null
        }
    }

    fun saveCachedUserInfo(scope: ServerIdentityScope, userInfo: UserInfo?) {
        val editor = prefs.edit()
        val key = userInfoKey(scope)
        if (userInfo == null) {
            editor.remove(key)
        } else {
            editor.putString(key, json.encodeToString(UserInfo.serializer(), userInfo))
        }
        editor.apply()
    }

    fun clearServerState(serverId: String) {
        val editor = prefs.edit()
        val active = loadActiveScope()
        if (active?.serverId == serverId) {
            editor.remove(KEY_ACTIVE_SCOPE)
        }
        val pending = loadPendingAuth()
        if (pending?.serverId == serverId) {
            editor.remove(KEY_PENDING_AUTH)
        }
        val prefix = "$USER_INFO_PREFIX${encodeKeySegment(serverId)}."
        for (key in prefs.all.keys) {
            if (key.startsWith(prefix)) {
                editor.remove(key)
            }
        }
        editor.apply()
    }

    companion object {
        private const val TAG = "ServerRegistryPersist"
        private const val KEY_SERVERS = "registry.servers"
        private const val KEY_ACTIVE_SCOPE = "registry.active_scope"
        private const val KEY_PENDING_AUTH = "registry.pending_pkce_auth"
        private const val USER_INFO_PREFIX = "registry.userinfo."

        const val DEFAULT_PREFS_NAME: String = "mochy_server_registry"

        private val urlKeyEncoder = Base64.getUrlEncoder().withoutPadding()

        private fun encodeKeySegment(raw: String): String =
            urlKeyEncoder.encodeToString(raw.toByteArray(StandardCharsets.UTF_8))

        private fun userInfoKey(scope: ServerIdentityScope): String =
            "$USER_INFO_PREFIX${encodeKeySegment(scope.serverId)}.${encodeKeySegment(scope.userSub)}"
    }
}
