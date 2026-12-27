package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.transport.api.CloudSpaceClient
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import com.mochy.android.transport.http.HTTPClient
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class CloudSpaceStoreTest {
    private lateinit var server: MockWebServer
    private lateinit var httpClient: HTTPClient

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        val baseUrl = server.url("").toString().trimEnd('/')
        httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "test-token" },
        )
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    @Test
    fun directoryNavigationAndNavigateUp_updatesBreadcrumbsAndSortsEntries() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "Documents/Specs",
                  "total": 3,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "f-2", "name": "notes.md", "path": "Documents/Specs/notes.md", "is_dir": false, "size": 42 },
                    { "id": "f-3", "name": ".hidden", "path": "Documents/Specs/.hidden", "is_dir": false, "size": 10 },
                    { "id": "d-1", "name": "Archive", "path": "Documents/Specs/Archive", "is_dir": true }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "Documents",
                  "total": 1,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "d-specs", "name": "Specs", "path": "Documents/Specs", "is_dir": true }
                  ]
                }
                """.trimIndent(),
            ),
        )

        val store = CloudSpaceStore(CloudSpaceClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadDirectory("/Documents/Specs/").join()

        val sub = store.state.value
        assertEquals("Documents/Specs", sub.currentPath)
        assertEquals(listOf("~", "Documents", "Specs"), sub.breadcrumbs)
        assertEquals(listOf("Archive", "notes.md", ".hidden"), sub.entries.map { it.name })
        assertNull(sub.errorMessage)

        store.navigateUp().join()
        val parent = store.state.value
        assertEquals("Documents", parent.currentPath)
        assertEquals(listOf("~", "Documents"), parent.breadcrumbs)
        assertEquals(listOf("Specs"), parent.entries.map { it.name })

        store.loadDirectory("../secret").join()
        assertNotNull(store.state.value.errorMessage)
        assertEquals("Documents", store.state.value.currentPath)
    }

    @Test
    fun delete409ImpactChanged_refreshesPendingImpactAndRetriesWithNewToken() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "",
                  "total": 1,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "entry-42", "name": "report.pdf", "path": "report.pdf", "is_dir": false, "size": 2048 }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "affected_files": 1,
                  "session_count": 1,
                  "total_refs": 1,
                  "sibling_copies": 0,
                  "impact_token": "tok_initial"
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                body = """
                {
                  "error": "delete_impact_changed",
                  "impact": {
                    "affected_files": 1,
                    "session_count": 3,
                    "total_refs": 4,
                    "sibling_copies": 1,
                    "impact_token": "tok_refreshed"
                  }
                }
                """.trimIndent(),
                code = 409,
            ),
        )
        server.enqueue(MockResponse().setResponseCode(204))

        val store = CloudSpaceStore(CloudSpaceClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadDirectory("").join()
        val target = store.state.value.entries.single()

        store.requestDelete(target).join()
        assertEquals("tok_initial", store.state.value.pendingDeleteImpact?.impactToken)
        assertEquals(target, store.state.value.pendingDeleteTarget)
        assertFalse(store.state.value.deleteImpactRefreshed)

        store.confirmDelete(force = true).join()
        val afterConflict = store.state.value
        assertEquals(target, afterConflict.pendingDeleteTarget)
        assertEquals("tok_refreshed", afterConflict.pendingDeleteImpact?.impactToken)
        assertEquals(4, afterConflict.pendingDeleteImpact?.totalRefs)
        assertEquals(3, afterConflict.pendingDeleteImpact?.sessionCount)
        assertTrue(afterConflict.deleteImpactRefreshed)
        assertEquals(1, afterConflict.entries.size)

        store.confirmDelete(force = true).join()
        val afterRetry = store.state.value
        assertNull(afterRetry.pendingDeleteTarget)
        assertNull(afterRetry.pendingDeleteImpact)
        assertFalse(afterRetry.deleteImpactRefreshed)
        assertTrue(afterRetry.entries.isEmpty())

        server.takeRequest()
        server.takeRequest()
        val firstDelete = server.takeRequest()
        assertTrue(firstDelete.path.orEmpty().contains("impact_token=tok_initial"))
        val secondDelete = server.takeRequest()
        assertTrue(secondDelete.path.orEmpty().contains("impact_token=tok_refreshed"))
    }

    @Test
    fun batchSelectionUploadPreviewAndReferences_updateStoreState() = runTest {
        val uploadUrl = server.url("/signed/obj-1").toString()
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "Docs",
                  "total": 2,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "f-1", "name": "a.txt", "path": "Docs/a.txt", "is_dir": false, "size": 5 },
                    { "id": "f-2", "name": "b.txt", "path": "Docs/b.txt", "is_dir": false, "size": 6 }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse("""{"id":"f-1","name":"a.txt","path":"Archive/a.txt","is_dir":false,"size":5}"""),
        )
        server.enqueue(
            jsonResponse(
                """
                {
                  "files": [
                    { "rel": "new.txt", "status": "upload", "object_id": "obj-1", "upload_url": "$uploadUrl" }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(MockResponse().setResponseCode(200))
        server.enqueue(
            jsonResponse(
                """
                {
                  "files": [
                    { "id": "f-new", "name": "new.txt", "path": "Docs/new.txt", "is_dir": false, "size": 4 }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(MockResponse().setResponseCode(200).setBody("body"))
        server.enqueue(
            jsonResponse(
                """
                {
                  "references": [
                    { "branch_id": "br-10", "title": "Architecture Chat" }
                  ]
                }
                """.trimIndent(),
            ),
        )

        val store = CloudSpaceStore(CloudSpaceClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadDirectory("Docs").join()

        store.toggleSelection("f-1")
        assertTrue(store.state.value.isSelectionMode)
        assertEquals(setOf("f-1"), store.state.value.selectedEntryIds)

        store.batchMoveSelected("Archive").join()
        assertFalse(store.state.value.isSelectionMode)
        assertTrue(store.state.value.selectedEntryIds.isEmpty())
        assertEquals(listOf("f-2"), store.state.value.entries.map { it.id })

        store.uploadFiles(listOf(CloudSpaceUploadInput("new.txt", "data".toByteArray(), "text/plain"))).join()
        assertFalse(store.state.value.isUploading)
        assertTrue(store.state.value.entries.any { it.id == "f-new" })

        val preview = store.loadFileBytes("f-new")
        assertArrayEquals("body".toByteArray(), preview)

        store.loadSessionReferences("Docs/new.txt").join()
        assertEquals(1, store.state.value.sessionReferences.size)
        assertEquals("br-10", store.state.value.sessionReferences.first().branchId)
    }

    @Test
    fun resetForScope_cancelsInFlightJobsAndClearsAllState() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "Projects",
                  "total": 1,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "f-1", "name": "README.md", "path": "Projects/README.md", "is_dir": false }
                  ]
                }
                """.trimIndent(),
            ),
        )

        val dispatcher = StandardTestDispatcher(testScheduler)
        val store = CloudSpaceStore(CloudSpaceClient(httpClient), dispatcher)
        store.loadDirectory("Projects").join()
        store.toggleSelection("f-1")
        assertEquals("Projects", store.state.value.currentPath)
        assertTrue(store.state.value.isSelectionMode)

        val queuedJob = store.loadDirectory("Documents")
        store.resetForScope(ServerIdentityScope(serverId = "srv-2", userSub = "user-2"))
        testScheduler.runCurrent()

        assertTrue(queuedJob.isCancelled)
        val cleared = store.state.value
        assertEquals("", cleared.currentPath)
        assertEquals(listOf("~"), cleared.breadcrumbs)
        assertTrue(cleared.entries.isEmpty())
        assertFalse(cleared.isSelectionMode)
        assertNull(cleared.pendingDeleteTarget)
    }

    @Test
    fun directorySnapshots_cacheParentEntriesAndClearEntriesOnNewPathFailure() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "Docs",
                  "total": 1,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "d-1", "name": "Nested", "path": "Docs/Nested", "is_dir": true }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(
            jsonResponse(
                body = """{"error":"forbidden"}""",
                code = 403,
            ),
        )

        val store = CloudSpaceStore(CloudSpaceClient(httpClient), StandardTestDispatcher(testScheduler))
        store.loadDirectory("Docs").join()

        val parentSnap = store.snapshotForPath("Docs")
        assertNotNull(parentSnap)
        assertEquals(listOf("Nested"), parentSnap!!.entries.map { it.name })
        assertNull(parentSnap.errorMessage)

        store.loadDirectory("Docs/Nested").join()
        val failedState = store.state.value
        assertEquals("Docs/Nested", failedState.currentPath)
        assertTrue("Failed load must never leave prior folder entries under new path", failedState.entries.isEmpty())
        assertEquals(0, failedState.totalEntries)
        assertNotNull(failedState.errorMessage)

        val failedSnap = store.snapshotForPath("Docs/Nested")
        assertNotNull(failedSnap)
        assertTrue(failedSnap!!.entries.isEmpty())
        assertNotNull(failedSnap.errorMessage)

        // Parent snapshot remains intact for predictive back previews
        assertEquals(listOf("Nested"), store.snapshotForPath("Docs")?.entries?.map { it.name })
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse()
            .setResponseCode(code)
            .setHeader("Content-Type", "application/json")
            .setBody(body)
}
