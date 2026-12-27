package com.mochy.android.stores

import android.content.Context
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.transport.local.DraftPersistence

/**
 * Lightweight account-scoped persistence for locally enqueued non-image file attachments whose
 * metadata is omitted by server inbox TurnViews, backed by an isolated L1 [DraftPersistence]
 * store (with pure in-memory fallback when [persistence] is `null` in unit tests).
 */
class QueuedFileCachePersistence(
    private val persistence: DraftPersistence? = null,
) {
    constructor(context: Context) : this(DraftPersistence(context, DEFAULT_PREFS_NAME))

    internal data class Entry(
        val idemKey: String,
        val branchId: String?,
        val itemId: String?,
        val files: List<DraftAttachment>,
    )

    internal fun save(
        scope: ServerIdentityScope,
        idemKey: String,
        branchId: String?,
        itemId: String?,
        files: List<DraftAttachment>,
    ) {
        val store = persistence ?: return
        val key = idemKey.trim()
        val nonImages = files.filterNot { it.isImage }
        if (key.isEmpty() || nonImages.isEmpty()) return
        store.saveDraft(
            scope = scope,
            branchKey = key,
            text = encodeMeta(branchId, itemId),
            attachments = nonImages,
        )
    }

    internal fun delete(scope: ServerIdentityScope, idemKey: String) {
        val store = persistence ?: return
        val key = idemKey.trim()
        if (key.isEmpty()) return
        store.deleteDraft(scope = scope, branchKey = key)
    }

    internal fun loadScope(scope: ServerIdentityScope): List<Entry> {
        val store = persistence ?: return emptyList()
        val entries = ArrayList<Entry>()
        for (key in store.listDraftKeys(scope)) {
            val draft = store.loadDraft(scope, key) ?: continue
            val files = draft.attachments.filterNot { it.isImage }
            if (files.isEmpty()) continue
            val (branchId, itemId) = decodeMeta(draft.text)
            entries += Entry(idemKey = key, branchId = branchId, itemId = itemId, files = files)
        }
        return entries
    }

    internal fun clearScope(scope: ServerIdentityScope) {
        persistence?.clearScope(scope)
    }

    companion object {
        const val DEFAULT_PREFS_NAME: String = "mochy_queued_file_cache"
        private const val META_PREFIX = "qfc1:"

        private fun encodeMeta(branchId: String?, itemId: String?): String {
            val b = branchId?.trim()?.replace('\n', ' ').orEmpty()
            val i = itemId?.trim()?.replace('\n', ' ').orEmpty()
            return "$META_PREFIX$b\n$i"
        }

        private fun decodeMeta(raw: String): Pair<String?, String?> {
            if (!raw.startsWith(META_PREFIX)) return null to raw.trim().takeIf { it.isNotEmpty() }
            val body = raw.removePrefix(META_PREFIX)
            val idx = body.indexOf('\n')
            if (idx < 0) return body.trim().takeIf { it.isNotEmpty() } to null
            val b = body.substring(0, idx).trim().takeIf { it.isNotEmpty() }
            val i = body.substring(idx + 1).trim().takeIf { it.isNotEmpty() }
            return b to i
        }
    }
}
