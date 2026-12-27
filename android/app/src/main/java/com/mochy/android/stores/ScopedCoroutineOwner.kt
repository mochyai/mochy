package com.mochy.android.stores

import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch

/**
 * Shared L2 coroutine lifecycle and generation fence ensuring every scope switch (`reset`)
 * deterministically cancels in-flight jobs and drops stale completions, while `close` tears
 * down the scope permanently on container shutdown.
 */
internal class ScopedCoroutineOwner(
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val lock = Any()
    private val generation = AtomicLong(0L)
    private var coroutineScope: CoroutineScope = CoroutineScope(SupervisorJob() + dispatcher)

    val currentGeneration: Long
        get() = generation.get()

    fun isCurrent(expectedGeneration: Long): Boolean = generation.get() == expectedGeneration

    fun launch(block: suspend CoroutineScope.() -> Unit): Job =
        synchronized(lock) { coroutineScope }.launch(block = block)

    fun launchGuarded(block: suspend CoroutineScope.(isCurrent: () -> Boolean) -> Unit): Job {
        val expectedGen = generation.get()
        return synchronized(lock) { coroutineScope }.launch {
            block { generation.get() == expectedGen }
        }
    }

    /**
     * Runs [block] inside the owned scope so `reset()` / `close()` cancels in-flight work,
     * while caller cancellation also propagates back to cancel the child deferred.
     */
    suspend fun <T> runInScope(block: suspend CoroutineScope.(isCurrent: () -> Boolean) -> T): T {
        val expectedGen = generation.get()
        val deferred = synchronized(lock) { coroutineScope }.async {
            block { generation.get() == expectedGen }
        }
        return try {
            deferred.await()
        } finally {
            deferred.cancel()
        }
    }

    fun reset(): Long = synchronized(lock) {
        val next = generation.incrementAndGet()
        coroutineScope.cancel()
        coroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
        next
    }

    fun close() {
        synchronized(lock) {
            generation.incrementAndGet()
            coroutineScope.cancel()
        }
    }
}
