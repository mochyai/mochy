package com.mochy.android.transport.http

import android.util.Log
import java.io.File
import java.io.IOException
import java.nio.charset.StandardCharsets
import java.security.MessageDigest
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull

/**
 * Authenticated image and binary asset loader with `(serverId, userSub, path)` isolated
 * in-memory LRU caching, bounded download size, generation-fenced disk caching, and eviction.
 */
class MediaDataClient(
    private val httpClient: HTTPClient,
    private val cacheDir: File? = null,
    private val maxMemoryBytes: Int = DEFAULT_MAX_MEMORY_BYTES,
    private val maxDiskBytes: Long = DEFAULT_MAX_DISK_BYTES,
    private val maxDownloadBytes: Long = DEFAULT_MAX_DOWNLOAD_BYTES,
) {
    private class MemoryEntry(
        val serverKey: String,
        val bytes: ByteArray,
    )

    private val stateLock = Any()
    private val diskLock = Any()
    private val serverEpochs = HashMap<String, Long>()
    private val memoryCache = LinkedHashMap<String, MemoryEntry>(32, 0.75f, true)
    private var currentMemoryBytes: Long = 0L

    init {
        require(maxMemoryBytes >= 0) { "maxMemoryBytes must be non-negative" }
        require(maxDiskBytes >= 0L) { "maxDiskBytes must be non-negative" }
        require(maxDownloadBytes > 0L) { "maxDownloadBytes must be positive" }
    }

    suspend fun loadBytes(
        serverKey: String,
        pathOrUrl: String,
        urlResolver: (suspend (String) -> String)? = null,
        authSnapshot: AuthSnapshot? = null,
        isSnapshotCurrent: ((AuthSnapshot) -> Boolean)? = null,
    ): ByteArray {
        val normalizedServer = serverKey.trim()
        val normalizedPath = pathOrUrl.trim()
        require(normalizedServer.isNotEmpty()) { "serverKey must not be blank" }
        require(normalizedPath.isNotEmpty()) { "pathOrUrl must not be blank" }

        val snapshot = authSnapshot?.let {
            it.copy(
                serverUrl = it.serverUrl.trim().trimEnd('/'),
                token = it.token?.trim()?.ifEmpty { null },
            )
        } ?: httpClient.readAuthSnapshot(includeToken = true)

        val effectiveServer = snapshot.scope?.serverId?.trim()?.takeIf { it.isNotEmpty() } ?: normalizedServer
        val userSegment = userSegmentFor(snapshot)
        val cacheKey = cacheEntryKey(effectiveServer, userSegment, normalizedPath)
        val capturedEpoch = currentEpoch(effectiveServer)

        fun ensureValid() {
            if (currentEpoch(effectiveServer) != capturedEpoch || isSnapshotCurrent?.invoke(snapshot) == false) {
                throw CancellationException("Media cache generation or auth snapshot changed")
            }
        }

        ensureValid()
        readFromMemory(cacheKey, effectiveServer, capturedEpoch)?.let {
            ensureValid()
            return it
        }

        val fromDisk = readFromDisk(effectiveServer, userSegment, cacheKey)
        if (fromDisk != null) {
            ensureValid()
            putInMemory(cacheKey, effectiveServer, fromDisk, capturedEpoch, snapshot, isSnapshotCurrent)
            ensureValid()
            return fromDisk.copyOf()
        }

        val fetchTarget = urlResolver?.invoke(normalizedPath)?.trim()?.ifEmpty { normalizedPath } ?: normalizedPath
        ensureValid()
        val attachAuth = shouldAttachAuth(fetchTarget, snapshot.serverUrl)
        val fetched = httpClient.getBytesWithSnapshot(
            snapshot = snapshot,
            path = fetchTarget,
            requiresAuth = attachAuth,
            maxBytes = maxDownloadBytes,
        )
        ensureValid()
        putInMemory(cacheKey, effectiveServer, fetched, capturedEpoch, snapshot, isSnapshotCurrent)
        writeToDisk(effectiveServer, userSegment, cacheKey, fetched, capturedEpoch, snapshot, isSnapshotCurrent)
        ensureValid()
        return fetched.copyOf()
    }

    fun clearServerCache(serverKey: String) {
        val normalizedServer = serverKey.trim()
        if (normalizedServer.isEmpty()) return

        synchronized(diskLock) {
            synchronized(stateLock) {
                serverEpochs[normalizedServer] = (serverEpochs[normalizedServer] ?: 0L) + 1L
                val iterator = memoryCache.entries.iterator()
                while (iterator.hasNext()) {
                    val entry = iterator.next().value
                    if (entry.serverKey == normalizedServer) {
                        currentMemoryBytes = (currentMemoryBytes - entry.bytes.size).coerceAtLeast(0L)
                        iterator.remove()
                    }
                }
            }
            val serverDir = serverCacheDir(normalizedServer) ?: return
            if (serverDir.exists() && !serverDir.deleteRecursively()) {
                Log.w(TAG, "Failed to delete media disk cache directory for server key")
            }
        }
    }

    private fun currentEpoch(serverKey: String): Long = synchronized(stateLock) {
        serverEpochs[serverKey] ?: 0L
    }

    private fun readFromMemory(cacheKey: String, serverKey: String, expectedEpoch: Long): ByteArray? =
        synchronized(stateLock) {
            if ((serverEpochs[serverKey] ?: 0L) != expectedEpoch) return@synchronized null
            memoryCache[cacheKey]?.bytes?.copyOf()
        }

    private fun putInMemory(
        cacheKey: String,
        serverKey: String,
        bytes: ByteArray,
        expectedEpoch: Long,
        snapshot: AuthSnapshot,
        isSnapshotCurrent: ((AuthSnapshot) -> Boolean)?,
    ) {
        if (maxMemoryBytes <= 0 || bytes.size > maxMemoryBytes) return
        if (isSnapshotCurrent?.invoke(snapshot) == false) return
        val storedCopy = bytes.copyOf()
        synchronized(stateLock) {
            if ((serverEpochs[serverKey] ?: 0L) != expectedEpoch) return
            val existing = memoryCache.remove(cacheKey)
            if (existing != null) {
                currentMemoryBytes = (currentMemoryBytes - existing.bytes.size).coerceAtLeast(0L)
            }
            memoryCache[cacheKey] = MemoryEntry(serverKey = serverKey, bytes = storedCopy)
            currentMemoryBytes += storedCopy.size

            val iterator = memoryCache.entries.iterator()
            while (currentMemoryBytes > maxMemoryBytes && iterator.hasNext()) {
                val eldest = iterator.next().value
                currentMemoryBytes = (currentMemoryBytes - eldest.bytes.size).coerceAtLeast(0L)
                iterator.remove()
            }
        }
    }

    private suspend fun readFromDisk(serverKey: String, userSegment: String, cacheKey: String): ByteArray? {
        val scopeDir = scopeCacheDir(serverKey, userSegment) ?: return null
        val file = File(scopeDir, cacheKey)
        return withContext(Dispatchers.IO) {
            if (!file.isFile) return@withContext null
            if (file.length() > maxDownloadBytes) {
                Log.w(TAG, "Evicting oversized cached media entry $cacheKey")
                if (!file.delete()) {
                    Log.w(TAG, "Failed to delete oversized cached media entry $cacheKey")
                }
                return@withContext null
            }
            try {
                file.readBytes()
            } catch (e: IOException) {
                Log.w(TAG, "Failed to read cached media entry $cacheKey", e)
                null
            }
        }
    }

    private suspend fun writeToDisk(
        serverKey: String,
        userSegment: String,
        cacheKey: String,
        bytes: ByteArray,
        expectedEpoch: Long,
        snapshot: AuthSnapshot,
        isSnapshotCurrent: ((AuthSnapshot) -> Boolean)?,
    ) {
        if (maxDiskBytes <= 0L || bytes.size > maxDiskBytes) return
        val scopeDir = scopeCacheDir(serverKey, userSegment) ?: return
        withContext(Dispatchers.IO) {
            if (currentEpoch(serverKey) != expectedEpoch || isSnapshotCurrent?.invoke(snapshot) == false) {
                return@withContext
            }
            val temp = File(scopeDir, "$cacheKey.${UUID.randomUUID()}.tmp")
            try {
                if (!scopeDir.exists() && !scopeDir.mkdirs()) {
                    Log.w(TAG, "Failed to create media disk cache directory")
                    return@withContext
                }
                temp.writeBytes(bytes)
                if (isSnapshotCurrent?.invoke(snapshot) == false) {
                    if (temp.exists() && !temp.delete()) {
                        Log.w(TAG, "Failed to delete stale temporary media cache file")
                    }
                    return@withContext
                }
                synchronized(diskLock) {
                    if (currentEpoch(serverKey) != expectedEpoch) {
                        if (temp.exists() && !temp.delete()) {
                            Log.w(TAG, "Failed to delete stale temporary media cache file")
                        }
                        return@withContext
                    }
                    if (!scopeDir.exists() && !scopeDir.mkdirs()) {
                        Log.w(TAG, "Failed to recreate media disk cache directory")
                        return@withContext
                    }
                    val target = File(scopeDir, cacheKey)
                    if (!temp.renameTo(target)) {
                        target.writeBytes(bytes)
                        if (temp.exists() && !temp.delete()) {
                            Log.w(TAG, "Failed to clean up temporary media cache file")
                        }
                    }
                    evictDiskCacheIfNeededLocked()
                }
            } catch (e: IOException) {
                Log.w(TAG, "Failed to write cached media entry $cacheKey", e)
                if (temp.exists() && !temp.delete()) {
                    Log.w(TAG, "Failed to clean up temporary media cache file after error")
                }
            }
        }
    }

    private fun evictDiskCacheIfNeededLocked() {
        val root = cacheDir ?: return
        val files = root.walkTopDown()
            .filter { it.isFile && !it.name.endsWith(".tmp") }
            .toList()
        var totalBytes = files.sumOf { it.length() }
        if (totalBytes <= maxDiskBytes) return
        for (candidate in files.sortedBy { it.lastModified() }) {
            if (totalBytes <= maxDiskBytes) break
            val size = candidate.length()
            if (candidate.delete()) {
                totalBytes -= size
            } else {
                Log.w(TAG, "Failed to evict media disk cache entry ${candidate.name}")
            }
        }
    }

    private fun serverCacheDir(serverKey: String): File? {
        val root = cacheDir ?: return null
        return File(root, sha256Hex(serverKey))
    }

    private fun scopeCacheDir(serverKey: String, userSegment: String): File? {
        val serverDir = serverCacheDir(serverKey) ?: return null
        return File(serverDir, sha256Hex(userSegment))
    }

    /**
     * Attaches the Mochy Bearer token for relative paths and same-origin URLs, while omitting it
     * for third-party hosts so credentials never leak to external domains.
     */
    private fun shouldAttachAuth(pathOrUrl: String, snapshotBaseUrl: String): Boolean {
        if (!pathOrUrl.startsWith("http://", ignoreCase = true) &&
            !pathOrUrl.startsWith("https://", ignoreCase = true)
        ) {
            return true
        }
        val target = pathOrUrl.toHttpUrlOrNull() ?: return false
        val base = snapshotBaseUrl.trim().toHttpUrlOrNull() ?: return false
        return target.scheme.equals(base.scheme, ignoreCase = true) &&
            target.host.equals(base.host, ignoreCase = true) &&
            target.port == base.port
    }

    companion object {
        private const val TAG = "MediaDataClient"
        const val DEFAULT_MAX_MEMORY_BYTES: Int = 16 * 1024 * 1024
        const val DEFAULT_MAX_DISK_BYTES: Long = 128L * 1024 * 1024
        const val DEFAULT_MAX_DOWNLOAD_BYTES: Long = 25L * 1024 * 1024

        internal fun userSegmentFor(snapshot: AuthSnapshot): String {
            val userSub = snapshot.scope?.userSub?.trim().orEmpty()
            return if (userSub.isNotEmpty()) "u:$userSub" else "anon"
        }

        internal fun cacheEntryKey(serverKey: String, userSegment: String, normalizedPath: String): String =
            sha256Hex("$serverKey\u0000$userSegment\u0000$normalizedPath")

        internal fun sha256Hex(input: String): String {
            val digest = MessageDigest.getInstance("SHA-256")
                .digest(input.toByteArray(StandardCharsets.UTF_8))
            val hex = StringBuilder(digest.size * 2)
            for (b in digest) {
                val v = b.toInt() and 0xFF
                hex.append(HEX_CHARS[v ushr 4])
                hex.append(HEX_CHARS[v and 0x0F])
            }
            return hex.toString()
        }

        private val HEX_CHARS = charArrayOf(
            '0', '1', '2', '3', '4', '5', '6', '7',
            '8', '9', 'a', 'b', 'c', 'd', 'e', 'f',
        )
    }
}
