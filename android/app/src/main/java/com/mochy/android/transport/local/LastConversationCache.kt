package com.mochy.android.transport.local

import android.content.Context
import android.content.SharedPreferences
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.transport.http.HTTPClient
import java.nio.charset.StandardCharsets
import java.util.Base64
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json

/**
 * Cold-start conversation cache snapshot partitioned by [ServerIdentityScope].
 */
@Serializable
data class LastConversationSnapshot(
    val conversations: List<ConversationSummary> = emptyList(),
    @SerialName("last_branch_id")
    val lastBranchId: String? = null,
    @SerialName("last_conversation_id")
    val lastConversationId: String? = null,
    @SerialName("updated_at_epoch_ms")
    val updatedAtEpochMs: Long = 0L,
)

/**
 * Persists per-[ServerIdentityScope] cached [ConversationSummary] lists and last active
 * `conversationId` / `branchId` so cold starts render immediately before network sync completes.
 */
class LastConversationCache(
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

    fun loadSnapshot(scope: ServerIdentityScope): LastConversationSnapshot {
        val raw = prefs.getString(scopeKey(scope), null) ?: return LastConversationSnapshot()
        return try {
            json.decodeFromString(LastConversationSnapshot.serializer(), raw)
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt cached conversation snapshot; returning empty snapshot", e)
            LastConversationSnapshot()
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid cached conversation snapshot; returning empty snapshot", e)
            LastConversationSnapshot()
        }
    }

    fun saveSnapshot(scope: ServerIdentityScope, snapshot: LastConversationSnapshot) {
        val encoded = json.encodeToString(LastConversationSnapshot.serializer(), snapshot)
        prefs.edit().putString(scopeKey(scope), encoded).apply()
    }

    fun saveConversations(
        scope: ServerIdentityScope,
        conversations: List<ConversationSummary>,
        updatedAtEpochMs: Long = System.currentTimeMillis(),
    ) {
        val current = loadSnapshot(scope)
        saveSnapshot(
            scope = scope,
            snapshot = current.copy(
                conversations = conversations,
                updatedAtEpochMs = updatedAtEpochMs,
            ),
        )
    }

    fun saveLastActiveSelection(
        scope: ServerIdentityScope,
        conversationId: String?,
        branchId: String?,
        updatedAtEpochMs: Long = System.currentTimeMillis(),
    ) {
        val current = loadSnapshot(scope)
        saveSnapshot(
            scope = scope,
            snapshot = current.copy(
                lastConversationId = conversationId?.takeIf { it.isNotBlank() },
                lastBranchId = branchId?.takeIf { it.isNotBlank() },
                updatedAtEpochMs = updatedAtEpochMs,
            ),
        )
    }

    fun clearScope(scope: ServerIdentityScope) {
        prefs.edit().remove(scopeKey(scope)).apply()
    }

    fun clearServer(serverId: String) {
        val prefix = "$SNAPSHOT_PREFIX${encodeKeySegment(serverId)}."
        val matching = prefs.all.keys.filter { it.startsWith(prefix) }
        if (matching.isEmpty()) return
        val editor = prefs.edit()
        for (key in matching) {
            editor.remove(key)
        }
        editor.apply()
    }

    companion object {
        private const val TAG = "LastConversationCache"
        private const val SNAPSHOT_PREFIX = "cache.conversations."

        const val DEFAULT_PREFS_NAME: String = "mochy_last_conversation_cache"

        private val urlKeyEncoder = Base64.getUrlEncoder().withoutPadding()

        private fun encodeKeySegment(raw: String): String =
            urlKeyEncoder.encodeToString(raw.toByteArray(StandardCharsets.UTF_8))

        private fun scopeKey(scope: ServerIdentityScope): String =
            "$SNAPSHOT_PREFIX${encodeKeySegment(scope.serverId)}.${encodeKeySegment(scope.userSub)}"
    }
}
