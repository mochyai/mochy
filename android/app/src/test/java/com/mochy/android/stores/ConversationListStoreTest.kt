package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.domain.chat.SidebarDayBucket
import com.mochy.android.transport.api.ActivityStreamClient
import com.mochy.android.transport.http.HTTPClient
import com.mochy.android.transport.http.SSEClient
import com.mochy.android.transport.local.FakeSharedPreferences
import com.mochy.android.transport.local.LastConversationCache
import java.time.Instant
import java.time.ZoneOffset
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class ConversationListStoreTest {
    private lateinit var server: MockWebServer
    private lateinit var cache: LastConversationCache

    private val fixedNowMs: Long = Instant.parse("2026-12-25T15:00:00Z").toEpochMilli()

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
        cache = LastConversationCache(FakeSharedPreferences())
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    private fun TestScope.buildStore(): ConversationListStore {
        val baseUrl = server.url("/").toString().trimEnd('/')
        val httpClient = HTTPClient(
            baseUrlProvider = { baseUrl },
            bearerTokenProvider = { "tok-list" },
        )
        val sseClient = SSEClient(httpClient)
        return ConversationListStore(
            activityClient = ActivityStreamClient(httpClient, sseClient),
            lastCache = cache,
            dispatcher = StandardTestDispatcher(testScheduler),
            clockMs = { fixedNowMs },
            zoneIdProvider = { ZoneOffset.UTC },
        )
    }

    @Test
    fun restoreFromCacheBucketsConversationsPinsAndFoldsBranches() = runTest {
        val scope = ServerIdentityScope("srv-1", "u-1")
        val todayMs = Instant.parse("2026-12-25T10:00:00Z").toEpochMilli()
        val yesterdayMs = Instant.parse("2026-12-24T12:00:00Z").toEpochMilli()
        val earlierMs = Instant.parse("2026-10-01T08:00:00Z").toEpochMilli()

        val pinnedTree = ConversationSummary(
            treeId = "t-pin",
            version = 2L,
            branches = listOf(
                BranchSummary(id = "b-pin", treeId = "t-pin", title = "Pinned Thread", pinned = true, hasUnread = true, updatedAtMs = earlierMs),
            ),
        )
        val multiBranchTree = ConversationSummary(
            treeId = "t-multi",
            version = 3L,
            branches = listOf(
                BranchSummary(id = "b-main", treeId = "t-multi", title = "Main", group = "g1", isPrimary = true, updatedAtMs = todayMs),
                BranchSummary(id = "b-fork", treeId = "t-multi", title = "Fork", group = "g1", isPrimary = false, updatedAtMs = todayMs - 1000L),
            ),
        )
        val yesterdayTree = ConversationSummary(
            treeId = "t-yest",
            version = 1L,
            branches = listOf(
                BranchSummary(id = "b-yest", treeId = "t-yest", title = "Yesterday", hasUnread = true, updatedAtMs = yesterdayMs),
            ),
        )
        cache.saveConversations(scope, listOf(pinnedTree, multiBranchTree, yesterdayTree), updatedAtEpochMs = fixedNowMs)

        val store = buildStore()
        try {
            store.restoreFromCache(scope)
            val ui = store.state.value
            assertEquals(3, ui.conversations.size)
            assertEquals(1, ui.pinnedItems.size)
            assertEquals("b-pin", ui.pinnedItems.first().head.id)
            assertEquals(2, ui.unreadCount)

            val todayLines = ui.bucketedItems[SidebarDayBucket.TODAY].orEmpty()
            assertEquals(1, todayLines.size)
            assertEquals("2枝", todayLines.first().branchCountBadge)
            assertTrue(todayLines.first().visibleNestedBranches.isEmpty())

            val yesterdayLines = ui.bucketedItems[SidebarDayBucket.YESTERDAY].orEmpty()
            assertEquals(1, yesterdayLines.size)
            assertEquals("b-yest", yesterdayLines.first().head.id)

            // Toggling tree expansion exposes folded sibling branches.
            store.toggleTreeExpanded("t-multi")
            val expandedLine = store.state.value.bucketedItems[SidebarDayBucket.TODAY]!!.first()
            assertEquals(1, expandedLine.visibleNestedBranches.size)
            assertEquals("b-fork", expandedLine.visibleNestedBranches.first().id)
        } finally {
            store.close()
        }
    }

    @Test
    fun setSearchQueryDebounces200msAndCancelsSupersededRequests() = runTest {
        server.enqueue(
            MockResponse()
                .setResponseCode(200)
                .setBody("""{"branches":[{"branch_id":"b-hit","tree_id":"t-hit","title":"Alpha Spec","primary":true}]}"""),
        )
        val store = buildStore()
        try {
            val firstJob = store.setSearchQuery("alp")
            testScheduler.advanceTimeBy(100L)
            testScheduler.runCurrent()
            assertEquals(0, server.requestCount)

            val secondJob = store.setSearchQuery("alpha")
            assertTrue(firstJob!!.isCancelled)

            testScheduler.advanceTimeBy(199L)
            testScheduler.runCurrent()
            assertEquals(0, server.requestCount)

            testScheduler.advanceTimeBy(1L)
            testScheduler.runCurrent()
            secondJob!!.join()

            assertEquals(1, server.requestCount)
            val recorded = server.takeRequest()
            assertTrue(recorded.path.orEmpty().startsWith("/api/activity/search"))
            assertTrue(recorded.path.orEmpty().contains("q=alpha"))
            assertEquals(1, store.state.value.searchResults.size)
            assertEquals("Alpha Spec", store.state.value.searchResults.first().title)
            assertFalse(store.state.value.isSearching)
        } finally {
            store.close()
        }
    }

    @Test
    fun resetForScopeCancelsPendingSearchAndClearsStateDeterministically() = runTest {
        val scopeA = ServerIdentityScope("srv-a", "user-a")
        cache.saveConversations(
            scopeA,
            listOf(
                ConversationSummary(
                    treeId = "t-a",
                    branches = listOf(BranchSummary(id = "b-a", treeId = "t-a", title = "Scoped A", updatedAtMs = fixedNowMs)),
                ),
            ),
            updatedAtEpochMs = fixedNowMs,
        )
        val store = buildStore()
        try {
            store.restoreFromCache(scopeA)
            assertEquals(1, store.state.value.conversations.size)

            val pendingSearch = store.setSearchQuery("deferred-query")!!
            testScheduler.advanceTimeBy(100L)
            testScheduler.runCurrent()
            assertFalse(pendingSearch.isCancelled)

            store.resetForScope(null)
            testScheduler.runCurrent()

            assertTrue(pendingSearch.isCancelled)
            assertTrue(store.state.value.conversations.isEmpty())
            assertTrue(store.state.value.searchQuery.isEmpty())
            assertTrue(store.state.value.searchResults.isEmpty())

            // Advancing virtual time past the debounce window fires zero stale network calls.
            testScheduler.advanceTimeBy(500L)
            testScheduler.runCurrent()
            assertEquals(0, server.requestCount)
        } finally {
            store.close()
        }
    }
}
