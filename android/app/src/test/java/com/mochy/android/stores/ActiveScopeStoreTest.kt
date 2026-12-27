package com.mochy.android.stores

import com.mochy.android.transport.api.ConversationTreeClient
import com.mochy.android.transport.api.SessionResourcesClient
import com.mochy.android.transport.http.HTTPClient
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class ActiveScopeStoreTest {
    @Test
    fun resetAndCloseCancelInFlightCoroutinesAndAdvanceGenerationDeterministically() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val owner = ScopedCoroutineOwner(dispatcher)
        val gen0 = owner.currentGeneration

        var cancelled = false
        var wasCurrentAfterReset = true
        val inFlight = owner.launchGuarded { isCurrent ->
            try {
                awaitCancellation()
            } finally {
                cancelled = true
                wasCurrentAfterReset = isCurrent()
            }
        }
        testScheduler.runCurrent()
        assertFalse(cancelled)
        assertTrue(owner.isCurrent(gen0))

        val gen1 = owner.reset()
        testScheduler.runCurrent()

        assertTrue(inFlight.isCancelled)
        assertTrue(cancelled)
        assertFalse(wasCurrentAfterReset)
        assertFalse(owner.isCurrent(gen0))
        assertTrue(owner.isCurrent(gen1))

        var closedCancelled = false
        val postResetJob = owner.launch {
            try {
                awaitCancellation()
            } finally {
                closedCancelled = true
            }
        }
        testScheduler.runCurrent()
        assertFalse(closedCancelled)

        owner.close()
        testScheduler.runCurrent()
        assertTrue(postResetJob.isCancelled)
        assertTrue(closedCancelled)
        assertEquals(gen1 + 1L, owner.currentGeneration)
    }

    @Test
    fun sessionPanelDismissHidesPanelWhileCloseTearsDownScope() = runTest {
        val dispatcher = StandardTestDispatcher(testScheduler)
        val http = HTTPClient(baseUrlProvider = { "https://example.invalid" }, bearerTokenProvider = { null })
        val store = SessionPanelStore(
            resourcesClient = SessionResourcesClient(http),
            treeClient = ConversationTreeClient(http),
            dispatcher = dispatcher,
        )

        store.dismiss()
        assertFalse(store.state.value.isOpen)
        assertFalse(store.state.value.isLoading)

        store.close()
        assertFalse(store.state.value.isOpen)
    }
}
