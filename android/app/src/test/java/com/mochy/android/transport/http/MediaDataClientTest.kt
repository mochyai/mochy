package com.mochy.android.transport.http

import java.nio.file.Files
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.runBlocking
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okio.Buffer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test

class MediaDataClientTest {
    private lateinit var server: MockWebServer
    private lateinit var tempCacheDir: java.io.File

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        tempCacheDir = Files.createTempDirectory("mochy-media-cache-test").toFile()
    }

    @After
    fun tearDown() {
        server.shutdown()
        tempCacheDir.deleteRecursively()
    }

    @Test
    fun cachesInMemoryAndOnDiskWithServerIsolation() = runBlocking {
        val imageBytes = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A)
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(imageBytes)))
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(byteArrayOf(7, 8, 9))))

        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "media-token" },
        )
        val mediaClient = MediaDataClient(
            httpClient = httpClient,
            cacheDir = tempCacheDir,
            maxMemoryBytes = 1024,
        )

        val first = mediaClient.loadBytes("server-a", "/api/blob/img-1")
        val second = mediaClient.loadBytes("server-a", "/api/blob/img-1")
        assertArrayEquals(imageBytes, first)
        assertArrayEquals(imageBytes, second)
        assertEquals(1, server.requestCount)
        assertEquals("Bearer media-token", server.takeRequest().getHeader("Authorization"))

        // Cold instance hits disk cache without another HTTP round-trip.
        val coldClient = MediaDataClient(
            httpClient = httpClient,
            cacheDir = tempCacheDir,
            maxMemoryBytes = 1024,
        )
        assertArrayEquals(imageBytes, coldClient.loadBytes("server-a", "/api/blob/img-1"))
        assertEquals(1, server.requestCount)

        // Different server key is isolated from server-a.
        val serverBBytes = coldClient.loadBytes("server-b", "/api/blob/img-1")
        assertArrayEquals(byteArrayOf(7, 8, 9), serverBBytes)
        assertEquals(2, server.requestCount)

        // Clearing server-a evicts server-a but keeps server-b cached.
        coldClient.clearServerCache("server-a")
        assertArrayEquals(byteArrayOf(7, 8, 9), coldClient.loadBytes("server-b", "/api/blob/img-1"))
        assertEquals(2, server.requestCount)

        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(byteArrayOf(42))))
        assertArrayEquals(byteArrayOf(42), coldClient.loadBytes("server-a", "/api/blob/img-1"))
        assertEquals(3, server.requestCount)
    }

    @Test
    fun omitsBearerTokenForExternalOriginAbsoluteUrl() = runBlocking {
        val externalBytes = byteArrayOf(1, 2, 3)
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(externalBytes)))

        val httpClient = HTTPClient(
            baseUrlProvider = { "https://different-origin.invalid" },
            bearerTokenProvider = { "must-not-leak" },
        )
        val mediaClient = MediaDataClient(httpClient = httpClient, cacheDir = null)

        val loaded = mediaClient.loadBytes("server-a", server.url("/cdn/avatar.png").toString())
        assertArrayEquals(externalBytes, loaded)
        val req = server.takeRequest()
        assertNull(req.getHeader("Authorization"))
    }

    @Test
    fun rejectsDownloadsExceedingMaxDownloadBytes() = runBlocking {
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(ByteArray(32) { 1 })))
        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )
        val mediaClient = MediaDataClient(
            httpClient = httpClient,
            cacheDir = tempCacheDir,
            maxDownloadBytes = 16L,
        )

        try {
            mediaClient.loadBytes("server-a", "/api/blob/huge")
            fail("Expected ApiError.Network for oversized media download")
        } catch (e: ApiError.Network) {
            assertTrue(e.detail.contains("exceeds limit"))
        }
    }

    @Test
    fun evictsOldestDiskEntriesAndLeavesNoTempFilesOnConcurrentWrites() = runBlocking {
        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )
        val mediaClient = MediaDataClient(
            httpClient = httpClient,
            cacheDir = tempCacheDir,
            maxMemoryBytes = 0,
            maxDiskBytes = 20L,
            maxDownloadBytes = 100L,
        )

        repeat(4) {
            server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(ByteArray(8) { it.toByte() })))
        }
        val results = (0 until 4).map { idx ->
            async { mediaClient.loadBytes("server-a", "/api/blob/item-$idx") }
        }.awaitAll()
        assertEquals(4, results.size)

        val allFiles = tempCacheDir.walkTopDown().filter { it.isFile }.toList()
        assertTrue("No lingering .tmp files expected", allFiles.none { it.name.endsWith(".tmp") })
        assertTrue("Disk cache should be bounded to <= 20 bytes", allFiles.sumOf { it.length() } <= 20L)
    }

    @Test
    fun evictsOversizedStaleDiskEntryAndRefetches() = runBlocking {
        val httpClient = HTTPClient(
            baseUrlProvider = { server.url("/").toString().trimEnd('/') },
            bearerTokenProvider = { "tok" },
        )
        val serverDir = java.io.File(tempCacheDir, MediaDataClient.sha256Hex("server-a"))
        val scopeDir = java.io.File(serverDir, MediaDataClient.sha256Hex("anon")).apply { mkdirs() }
        val cacheKey = MediaDataClient.cacheEntryKey("server-a", "anon", "/api/blob/img")
        java.io.File(scopeDir, cacheKey).writeBytes(ByteArray(64) { 9 })

        val fresh = byteArrayOf(1, 2, 3)
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(fresh)))
        val mediaClient = MediaDataClient(
            httpClient = httpClient,
            cacheDir = tempCacheDir,
            maxDownloadBytes = 16L,
        )
        assertArrayEquals(fresh, mediaClient.loadBytes("server-a", "/api/blob/img"))
        assertEquals(1, server.requestCount)
    }

    @Test
    fun capturesAuthSnapshotOnceForSameOriginCheckAnd401() = runBlocking {
        val serverBase = server.url("/").toString().trimEnd('/')
        val reads = java.util.concurrent.atomic.AtomicInteger(0)
        var captured401: AuthSnapshot? = null
        val snapshot = AuthSnapshot(
            serverUrl = serverBase,
            scope = com.mochy.android.domain.ServerIdentityScope("srv-m", "u-m"),
            token = "media-snap-tok",
            epoch = 17L,
        )
        server.enqueue(MockResponse().setResponseCode(401).setBody("""{"error":"expired"}"""))
        val httpClient = HTTPClient(
            baseUrlProvider = { error("must not call baseUrlProvider") },
            bearerTokenProvider = { error("must not call bearerTokenProvider") },
            authSnapshotProvider = {
                reads.incrementAndGet()
                snapshot
            },
            onUnauthorizedSnapshot = { captured401 = it },
        )
        val mediaClient = MediaDataClient(httpClient = httpClient, cacheDir = null)
        try {
            mediaClient.loadBytes("srv-m", "$serverBase/api/blob/protected")
            fail("Expected ApiError.Http 401")
        } catch (e: ApiError.Http) {
            assertTrue(e.isUnauthorized)
        }
        assertEquals(1, reads.get())
        assertEquals("Bearer media-snap-tok", server.takeRequest().getHeader("Authorization"))
        assertEquals(snapshot, captured401)
    }

    @Test
    fun isolatesCacheByUserSubAndRejectsStaleWritebackAfterSnapshotOrGenerationChange() = runBlocking {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val snapA = AuthSnapshot(
            serverUrl = baseUrl,
            scope = com.mochy.android.domain.ServerIdentityScope("srv-shared", "user-a"),
            token = "tok-a",
            epoch = 1L,
        )
        val snapB = AuthSnapshot(
            serverUrl = baseUrl,
            scope = com.mochy.android.domain.ServerIdentityScope("srv-shared", "user-b"),
            token = "tok-b",
            epoch = 2L,
        )
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(byteArrayOf(1, 1, 1))))
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(byteArrayOf(2, 2, 2))))

        val httpClient = HTTPClient(baseUrlProvider = { baseUrl }, bearerTokenProvider = { null })
        val mediaClient = MediaDataClient(httpClient = httpClient, cacheDir = tempCacheDir)

        assertArrayEquals(
            byteArrayOf(1, 1, 1),
            mediaClient.loadBytes("srv-shared", "/api/blob/private", authSnapshot = snapA),
        )
        assertArrayEquals(
            byteArrayOf(2, 2, 2),
            mediaClient.loadBytes("srv-shared", "/api/blob/private", authSnapshot = snapB),
        )
        assertEquals(2, server.requestCount)
        assertEquals("Bearer tok-a", server.takeRequest().getHeader("Authorization"))
        assertEquals("Bearer tok-b", server.takeRequest().getHeader("Authorization"))

        // Cold instance also keeps user-a and user-b strictly separated on disk.
        val coldClient = MediaDataClient(httpClient = httpClient, cacheDir = tempCacheDir)
        assertArrayEquals(
            byteArrayOf(1, 1, 1),
            coldClient.loadBytes("srv-shared", "/api/blob/private", authSnapshot = snapA),
        )
        assertArrayEquals(
            byteArrayOf(2, 2, 2),
            coldClient.loadBytes("srv-shared", "/api/blob/private", authSnapshot = snapB),
        )
        assertEquals(2, server.requestCount)

        // Flipping snapshot validity during fetch discards stale bytes and skips caching.
        val activeEpoch = java.util.concurrent.atomic.AtomicLong(1L)
        val snapC = snapA.copy(scope = com.mochy.android.domain.ServerIdentityScope("srv-shared", "user-c"), epoch = 1L)
        server.enqueue(MockResponse().setResponseCode(200).setBody(Buffer().write(byteArrayOf(9, 9))))
        try {
            coldClient.loadBytes(
                serverKey = "srv-shared",
                pathOrUrl = "/api/blob/raced",
                urlResolver = { path ->
                    activeEpoch.set(2L)
                    path
                },
                authSnapshot = snapC,
                isSnapshotCurrent = { it.epoch == activeEpoch.get() },
            )
            fail("Expected CancellationException when auth snapshot changes during fetch")
        } catch (_: kotlinx.coroutines.CancellationException) {
            // Expected cancellation prevents leaking stale bytes.
        }
        assertEquals(2, server.requestCount)

        // Cache generation bump during urlResolver also cancels and prevents resurrection.
        val snapD = snapA.copy(scope = com.mochy.android.domain.ServerIdentityScope("srv-shared", "user-d"), epoch = 2L)
        try {
            coldClient.loadBytes(
                serverKey = "srv-shared",
                pathOrUrl = "/api/blob/cleared",
                urlResolver = { path ->
                    coldClient.clearServerCache("srv-shared")
                    path
                },
                authSnapshot = snapD,
            )
            fail("Expected CancellationException when server cache is cleared during load")
        } catch (_: kotlinx.coroutines.CancellationException) {
            // Expected cancellation prevents resurrecting cleared cache entries.
        }
    }
}
