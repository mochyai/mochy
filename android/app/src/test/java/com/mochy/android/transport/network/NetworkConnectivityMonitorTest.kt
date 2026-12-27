package com.mochy.android.transport.network

import kotlinx.coroutines.flow.take
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class NetworkConnectivityMonitorTest {

    @Test
    fun inMemoryMonitorTracksStartStopAndStateTransitions() = runTest {
        val monitor = InMemoryNetworkConnectivityMonitor(initialOnline = true)
        assertTrue(monitor.isOnline.value)
        assertFalse(monitor.isStarted)

        monitor.start()
        assertTrue(monitor.isStarted)

        val emissions = mutableListOf<Boolean>()
        val collector = launch(UnconfinedTestDispatcher(testScheduler)) {
            monitor.isOnline.take(3).toList(emissions)
        }

        monitor.setOnline(false)
        monitor.setOnline(true)
        collector.join()

        assertEquals(listOf(true, false, true), emissions)

        monitor.stop()
        assertFalse(monitor.isStarted)
    }

    @Test
    fun inMemoryMonitorStartsOfflineWhenConfigured() {
        val monitor = InMemoryNetworkConnectivityMonitor(initialOnline = false)
        assertFalse(monitor.isOnline.value)
        monitor.start()
        monitor.start()
        assertTrue(monitor.isStarted)
        monitor.stop()
        monitor.stop()
        assertFalse(monitor.isStarted)
    }
}
