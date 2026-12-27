package com.mochy.android.app

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.util.Log
import androidx.core.app.Person
import androidx.core.content.pm.ShortcutInfoCompat
import androidx.core.content.pm.ShortcutManagerCompat
import androidx.core.graphics.drawable.IconCompat
import com.mochy.android.R
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationSummary
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/**
 * Publishes top recent conversations as dynamic launcher and Direct Share shortcuts using
 * `ShortcutManagerCompat` under category `com.mochy.android.category.SHARE_TARGET`.
 *
 * Serializes publish and clear operations with a [Mutex] and re-verifies auth state right
 * before calling `setDynamicShortcuts` so logout can never be raced by an in-flight publish.
 */
class ShortcutPublisher(
    context: Context,
) {
    private val appContext: Context = context.applicationContext
    private val lock = Any()
    private val shortcutMutex = Mutex()
    private val clearGeneration = AtomicLong(0L)
    private val pendingClearAll = AtomicBoolean(false)
    private val publishedIdsByScope = HashMap<ServerIdentityScope, Set<String>>()
    private val signatureByScope = HashMap<ServerIdentityScope, String>()

    @Volatile
    private var activeScope: ServerIdentityScope? = null

    suspend fun publishRecentConversations(
        conversations: List<ConversationSummary>,
        scope: ServerIdentityScope? = activeScope,
        isAuthCurrent: () -> Boolean = { true },
    ) {
        if (scope == null) {
            clearAllSuspended()
            return
        }
        val capturedClearGen = clearGeneration.get()
        try {
            shortcutMutex.withLock {
                if (pendingClearAll.get() || clearGeneration.get() != capturedClearGen || !isAuthCurrent()) {
                    flushPendingClearIfNeededLocked()
                    return
                }
                val candidates = selectShortcutCandidates(conversations)
                val maxPerActivity = try {
                    ShortcutManagerCompat.getMaxShortcutCountPerActivity(appContext)
                } catch (e: RuntimeException) {
                    Log.w(TAG, "Unable to query max shortcut count", e)
                    MAX_DYNAMIC_SHORTCUTS + STATIC_SHORTCUT_FALLBACK_COUNT
                }
                val staticCount = queryStaticShortcutCount()
                val maxDynamic = computeDynamicShortcutLimit(maxPerActivity, staticCount)
                val selected = candidates.take(maxDynamic)
                if (selected.isEmpty()) {
                    clearForScopeLocked(scope)
                    flushPendingClearIfNeededLocked()
                    return
                }

                val signature = "${scope.storageKey}|" + selected.joinToString("|") { "${it.id}:${it.title}" }
                val previousIds = synchronized(lock) {
                    if (activeScope == scope && signatureByScope[scope] == signature) return
                    publishedIdsByScope[scope].orEmpty()
                }

                val icon = try {
                    IconCompat.createWithResource(appContext, R.mipmap.ic_launcher_round)
                } catch (e: RuntimeException) {
                    Log.w(TAG, "Unable to load shortcut icon resource", e)
                    null
                }

                val shortcuts = selected.mapIndexed { index, branch ->
                    val label = branch.title.trim().ifBlank { "未命名对话" }
                    val shortLabel = label.take(MAX_SHORT_LABEL_LENGTH)
                    val intent = Intent(Intent.ACTION_VIEW, Uri.parse("mochy://branch/${Uri.encode(branch.id)}"))
                        .setClass(appContext, MainActivity::class.java)
                    val builder = ShortcutInfoCompat.Builder(appContext, shortcutIdForBranch(branch.id))
                        .setShortLabel(shortLabel)
                        .setLongLabel(label.take(MAX_LONG_LABEL_LENGTH))
                        .setIntent(intent)
                        .setLongLived(true)
                        .setRank(index)
                        .setCategories(SHARE_CATEGORIES)
                        .setPerson(Person.Builder().setName(shortLabel).build())
                    if (icon != null) builder.setIcon(icon)
                    builder.build()
                }

                // Re-verify auth and clear generation immediately before mutating system shortcuts.
                if (pendingClearAll.get() || clearGeneration.get() != capturedClearGen || !isAuthCurrent()) {
                    flushPendingClearIfNeededLocked()
                    return
                }

                val applied = try {
                    ShortcutManagerCompat.setDynamicShortcuts(appContext, shortcuts)
                } catch (e: RuntimeException) {
                    Log.w(TAG, "Failed publishing dynamic share shortcuts", e)
                    false
                }
                if (pendingClearAll.getAndSet(false) || clearGeneration.get() != capturedClearGen || !isAuthCurrent()) {
                    clearAllLocked()
                    return
                }
                if (!applied) return

                val nextIds = shortcuts.map { it.id }.toSet()
                synchronized(lock) {
                    activeScope = scope
                    publishedIdsByScope[scope] = nextIds
                    signatureByScope[scope] = signature
                }
                val droppedIds = (previousIds - nextIds).toList()
                if (droppedIds.isNotEmpty()) {
                    retireShortcuts(droppedIds)
                }
                flushPendingClearIfNeededLocked()
            }
        } finally {
            drainPendingClearAll()
        }
    }

    fun isPublishedShortcut(shortcutId: String?, scope: ServerIdentityScope?): Boolean {
        val normalized = shortcutId?.trim()?.takeIf { it.isNotEmpty() } ?: return false
        if (scope == null) return false
        return synchronized(lock) {
            normalized in publishedIdsByScope[scope].orEmpty()
        }
    }

    fun verifiedBranchIdForShortcut(shortcutId: String?, scope: ServerIdentityScope?): String? {
        if (!isPublishedShortcut(shortcutId, scope)) return null
        return branchIdFromShortcutId(shortcutId)
    }

    suspend fun clearForScopeSuspended(scope: ServerIdentityScope?) {
        clearGeneration.incrementAndGet()
        try {
            shortcutMutex.withLock {
                if (scope == null) clearAllLocked() else clearForScopeLocked(scope)
                flushPendingClearIfNeededLocked()
            }
        } finally {
            drainPendingClearAll()
        }
    }

    suspend fun clearAllSuspended() {
        clearGeneration.incrementAndGet()
        try {
            shortcutMutex.withLock {
                pendingClearAll.set(false)
                clearAllLocked()
            }
        } finally {
            drainPendingClearAll()
        }
    }

    fun clearAll() {
        clearGeneration.incrementAndGet()
        pendingClearAll.set(true)
        drainPendingClearAll()
    }

    private fun drainPendingClearAll() {
        while (pendingClearAll.get() && shortcutMutex.tryLock()) {
            try {
                flushPendingClearIfNeededLocked()
            } finally {
                shortcutMutex.unlock()
            }
        }
    }

    private fun flushPendingClearIfNeededLocked() {
        if (pendingClearAll.getAndSet(false)) {
            clearAllLocked()
        }
    }

    private fun clearForScopeLocked(scope: ServerIdentityScope) {
        val departedIds = synchronized(lock) {
            if (activeScope == scope) activeScope = null
            signatureByScope.remove(scope)
            publishedIdsByScope.remove(scope).orEmpty().toList()
        }
        val allIds = (departedIds + queryPersistedManagedShortcutIds()).distinct()
        removeDynamicShortcutsBestEffort()
        if (allIds.isNotEmpty()) {
            retireShortcuts(allIds)
        }
    }

    private fun clearAllLocked() {
        val departedIds = synchronized(lock) {
            activeScope = null
            signatureByScope.clear()
            val all = publishedIdsByScope.values.flatten().distinct()
            publishedIdsByScope.clear()
            all
        }
        val allIds = (departedIds + queryPersistedManagedShortcutIds()).distinct()
        removeDynamicShortcutsBestEffort()
        if (allIds.isNotEmpty()) {
            retireShortcuts(allIds)
        }
    }

    private fun queryPersistedManagedShortcutIds(): List<String> = try {
        val flags = ShortcutManagerCompat.FLAG_MATCH_DYNAMIC or
            ShortcutManagerCompat.FLAG_MATCH_CACHED or
            ShortcutManagerCompat.FLAG_MATCH_PINNED
        filterManagedShortcutIds(ShortcutManagerCompat.getShortcuts(appContext, flags).map { it.id })
    } catch (e: RuntimeException) {
        Log.w(TAG, "Unable to query persisted shortcuts for cleanup", e)
        emptyList()
    }

    private fun queryStaticShortcutCount(): Int = try {
        ShortcutManagerCompat.getShortcuts(appContext, ShortcutManagerCompat.FLAG_MATCH_MANIFEST).size
    } catch (e: RuntimeException) {
        Log.w(TAG, "Unable to query manifest shortcut count", e)
        STATIC_SHORTCUT_FALLBACK_COUNT
    }

    private fun removeDynamicShortcutsBestEffort() {
        try {
            ShortcutManagerCompat.removeAllDynamicShortcuts(appContext)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed clearing dynamic shortcuts", e)
        }
    }

    private fun retireShortcuts(shortcutIds: List<String>) {
        try {
            ShortcutManagerCompat.removeLongLivedShortcuts(appContext, shortcutIds)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed removing long-lived shortcuts", e)
        }
        try {
            ShortcutManagerCompat.disableShortcuts(appContext, shortcutIds, DISABLED_REASON)
        } catch (e: RuntimeException) {
            Log.w(TAG, "Failed disabling pinned shortcuts", e)
        }
    }

    companion object {
        const val SHARE_TARGET_CATEGORY: String = "com.mochy.android.category.SHARE_TARGET"
        const val SHORTCUT_PREFIX: String = "branch_"
        private const val MAX_DYNAMIC_SHORTCUTS = 4
        private const val STATIC_SHORTCUT_FALLBACK_COUNT = 1
        private const val MAX_SHORT_LABEL_LENGTH = 18
        private const val MAX_LONG_LABEL_LENGTH = 40
        private const val DISABLED_REASON = "已切换账号或退出登录"
        private const val TAG = "ShortcutPublisher"
        private val SHARE_CATEGORIES: Set<String> = setOf(SHARE_TARGET_CATEGORY)

        fun shortcutIdForBranch(branchId: String): String = "$SHORTCUT_PREFIX$branchId"

        fun branchIdFromShortcutId(shortcutId: String?): String? {
            val trimmed = shortcutId?.trim()?.takeIf { it.startsWith(SHORTCUT_PREFIX) } ?: return null
            return trimmed.removePrefix(SHORTCUT_PREFIX).takeIf { AppDeepLinkRouter.isSafeBranchDeepLinkId(it) }
        }

        internal fun filterManagedShortcutIds(ids: Iterable<String>): List<String> =
            ids.filter { it.startsWith(SHORTCUT_PREFIX) }.distinct()

        internal fun computeDynamicShortcutLimit(maxPerActivity: Int, staticCount: Int): Int =
            (maxPerActivity - staticCount.coerceAtLeast(0)).coerceIn(0, MAX_DYNAMIC_SHORTCUTS)

        internal fun selectShortcutCandidates(conversations: List<ConversationSummary>): List<BranchSummary> =
            conversations.asSequence()
                .flatMap { it.branches.asSequence() }
                .filter { !it.isSubagent && AppDeepLinkRouter.isSafeBranchDeepLinkId(it.id) }
                .sortedByDescending { it.updatedAtMs }
                .distinctBy { it.id }
                .take(MAX_DYNAMIC_SHORTCUTS)
                .toList()
    }
}
