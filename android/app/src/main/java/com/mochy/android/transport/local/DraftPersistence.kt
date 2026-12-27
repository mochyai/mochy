package com.mochy.android.transport.local

import android.content.Context
import android.content.SharedPreferences
import android.util.Log
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.NEW_CONVERSATION_DRAFT_KEY
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.transport.http.HTTPClient
import java.nio.charset.StandardCharsets
import java.util.Base64
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json

/**
 * Serializable composer draft holding unsent message text and staged [DraftAttachment] entries.
 */
@Serializable
data class ComposerDraft(
    val text: String = "",
    val attachments: List<DraftAttachment> = emptyList(),
    @SerialName("updated_at_epoch_ms")
    val updatedAtEpochMs: Long = 0L,
) {
    val isEmpty: Boolean
        get() = text.isEmpty() && attachments.isEmpty()
}

/**
 * Persists per-[ServerIdentityScope] composer drafts keyed by `branchId` (or [NEW_CONVERSATION_KEY])
 * in [SharedPreferences], supporting seamless draft adoption when a new branch is created.
 */
class DraftPersistence(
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

    fun loadDraft(
        scope: ServerIdentityScope,
        branchKey: String = NEW_CONVERSATION_KEY,
    ): ComposerDraft? {
        val raw = prefs.getString(draftKey(scope, normalizeBranchKey(branchKey)), null) ?: return null
        return try {
            val draft = json.decodeFromString(ComposerDraft.serializer(), raw)
            if (draft.isEmpty) null else draft
        } catch (e: SerializationException) {
            Log.w(TAG, "Corrupt composer draft JSON; ignoring", e)
            null
        } catch (e: IllegalArgumentException) {
            Log.w(TAG, "Invalid composer draft payload; ignoring", e)
            null
        }
    }

    fun saveDraft(
        scope: ServerIdentityScope,
        branchKey: String = NEW_CONVERSATION_KEY,
        text: String,
        attachments: List<DraftAttachment> = emptyList(),
        updatedAtEpochMs: Long = System.currentTimeMillis(),
    ) {
        val normalizedKey = normalizeBranchKey(branchKey)
        val draft = ComposerDraft(
            text = text,
            attachments = attachments,
            updatedAtEpochMs = updatedAtEpochMs,
        )
        val prefKey = draftKey(scope, normalizedKey)
        if (draft.isEmpty) {
            prefs.edit().remove(prefKey).apply()
            return
        }
        val encoded = json.encodeToString(ComposerDraft.serializer(), draft)
        prefs.edit().putString(prefKey, encoded).apply()
    }

    fun deleteDraft(
        scope: ServerIdentityScope,
        branchKey: String = NEW_CONVERSATION_KEY,
    ) {
        prefs.edit().remove(draftKey(scope, normalizeBranchKey(branchKey))).apply()
    }

    /**
     * Atomically migrates a draft from [fromBranchKey] (typically [NEW_CONVERSATION_KEY]) to
     * [toBranchId] when the server accepts the first message and allocates a formal branch ID.
     */
    fun adoptDraft(
        scope: ServerIdentityScope,
        fromBranchKey: String,
        toBranchId: String,
    ): ComposerDraft? {
        val sourceKey = normalizeBranchKey(fromBranchKey)
        val targetKey = normalizeBranchKey(toBranchId)
        if (sourceKey == targetKey) {
            return loadDraft(scope, targetKey)
        }
        val existing = loadDraft(scope, sourceKey) ?: return null
        val encoded = json.encodeToString(ComposerDraft.serializer(), existing)
        prefs.edit()
            .putString(draftKey(scope, targetKey), encoded)
            .remove(draftKey(scope, sourceKey))
            .apply()
        return existing
    }

    fun listDraftKeys(scope: ServerIdentityScope): Set<String> {
        val prefix = scopePrefix(scope)
        val results = LinkedHashSet<String>()
        for (key in prefs.all.keys) {
            if (!key.startsWith(prefix)) continue
            val encodedBranch = key.removePrefix(prefix)
            val decoded = try {
                String(urlKeyDecoder.decode(encodedBranch), StandardCharsets.UTF_8)
            } catch (e: IllegalArgumentException) {
                Log.w(TAG, "Skipping malformed draft branch key segment", e)
                continue
            }
            results.add(decoded)
        }
        return results
    }

    fun clearScope(scope: ServerIdentityScope) {
        val prefix = scopePrefix(scope)
        val matching = prefs.all.keys.filter { it.startsWith(prefix) }
        if (matching.isEmpty()) return
        val editor = prefs.edit()
        for (key in matching) {
            editor.remove(key)
        }
        editor.apply()
    }

    fun clearServer(serverId: String) {
        val prefix = "$DRAFT_PREFIX${encodeKeySegment(serverId)}."
        val matching = prefs.all.keys.filter { it.startsWith(prefix) }
        if (matching.isEmpty()) return
        val editor = prefs.edit()
        for (key in matching) {
            editor.remove(key)
        }
        editor.apply()
    }

    companion object {
        private const val TAG = "DraftPersistence"
        private const val DRAFT_PREFIX = "draft."

        const val NEW_CONVERSATION_KEY: String = NEW_CONVERSATION_DRAFT_KEY
        const val DEFAULT_PREFS_NAME: String = "mochy_composer_drafts"

        private val urlKeyEncoder = Base64.getUrlEncoder().withoutPadding()
        private val urlKeyDecoder = Base64.getUrlDecoder()

        private fun normalizeBranchKey(raw: String): String =
            raw.trim().ifEmpty { NEW_CONVERSATION_KEY }

        private fun encodeKeySegment(raw: String): String =
            urlKeyEncoder.encodeToString(raw.toByteArray(StandardCharsets.UTF_8))

        private fun scopePrefix(scope: ServerIdentityScope): String =
            "$DRAFT_PREFIX${encodeKeySegment(scope.serverId)}.${encodeKeySegment(scope.userSub)}."

        private fun draftKey(scope: ServerIdentityScope, branchKey: String): String =
            "${scopePrefix(scope)}${encodeKeySegment(branchKey)}"
    }
}
