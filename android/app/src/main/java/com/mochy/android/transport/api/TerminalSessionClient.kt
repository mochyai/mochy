package com.mochy.android.transport.api

import com.mochy.android.domain.workspace.TerminalControlFrame
import com.mochy.android.domain.workspace.TerminalProtocolCodec
import com.mochy.android.transport.http.AuthSnapshot
import com.mochy.android.transport.http.HTTPClient
import java.net.URI
import java.net.URISyntaxException
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import okhttp3.Request
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okio.ByteString
import okio.ByteString.Companion.toByteString

/**
 * Inbound events produced by an interactive `terminal.v1` WebSocket session.
 */
sealed interface TerminalInboundEvent {
    data object Connected : TerminalInboundEvent

    data class OutputBytes(
        val bytes: ByteArray,
        val resyncAfterDrop: Boolean = false,
    ) : TerminalInboundEvent {
        override fun equals(other: Any?): Boolean {
            if (this === other) return true
            if (other !is OutputBytes) return false
            return resyncAfterDrop == other.resyncAfterDrop && bytes.contentEquals(other.bytes)
        }

        override fun hashCode(): Int = 31 * bytes.contentHashCode() + resyncAfterDrop.hashCode()
    }

    data class Exit(val code: Int?) : TerminalInboundEvent

    data class Error(val message: String) : TerminalInboundEvent

    data object Closed : TerminalInboundEvent
}

internal fun isUtf8ContinuationByte(byte: Byte): Boolean = (byte.toInt() and 0xC0) == 0x80

internal fun trimLeadingUtf8ContinuationBytes(bytes: ByteArray, startIndex: Int = 0): ByteArray {
    var idx = startIndex.coerceIn(0, bytes.size)
    while (idx < bytes.size && isUtf8ContinuationByte(bytes[idx])) {
        idx++
    }
    return if (idx == 0) bytes else bytes.copyOfRange(idx, bytes.size)
}

/**
 * Returns the byte length of the longest prefix ending on a complete UTF-8 character boundary so
 * callers can hold 0..3 trailing lead/continuation bytes and cleanly reset residual decoder state
 * across backpressure drops without emitting replacement characters.
 */
internal fun completeUtf8PrefixLength(bytes: ByteArray): Int {
    if (bytes.isEmpty()) return 0
    var i = bytes.lastIndex
    var continuations = 0
    while (i >= 0 && continuations < 3 && isUtf8ContinuationByte(bytes[i])) {
        continuations++
        i--
    }
    if (i < 0) return bytes.size
    val lead = bytes[i].toInt() and 0xFF
    val expected = when (lead) {
        in 0xC2..0xDF -> 2
        in 0xE0..0xEF -> 3
        in 0xF0..0xF4 -> 4
        else -> 1
    }
    return if (bytes.size - i < expected) i else bytes.size
}

/**
 * Byte-budgeted inbound terminal event queue capping buffered [TerminalInboundEvent.OutputBytes]
 * to [maxQueuedBytes] by evicting oldest output chunks on UTF-8 character boundaries while
 * guaranteeing ordered, lossless delivery of control events (`Connected`, `Exit`, `Error`, `Closed`).
 */
internal class BoundedTerminalEventQueue(
    private val maxQueuedBytes: Int = TerminalSessionClient.MAX_QUEUED_BYTES,
) {
    private val lock = Any()
    private val queue = ArrayDeque<TerminalInboundEvent>()
    private val signal = Channel<Unit>(capacity = Channel.CONFLATED)
    private var queuedBytes: Int = 0
    private var closed: Boolean = false
    private var droppedBeforeHead: Boolean = false

    val bufferedOutputBytes: Int
        get() = synchronized(lock) { queuedBytes }

    fun enqueue(event: TerminalInboundEvent): Boolean {
        synchronized(lock) {
            if (closed) return false
            if (event is TerminalInboundEvent.OutputBytes) {
                var truncatedSelf = event.resyncAfterDrop
                var incoming = event.bytes
                if (incoming.size > maxQueuedBytes) {
                    val start = (incoming.size - maxQueuedBytes).coerceAtLeast(0)
                    incoming = trimLeadingUtf8ContinuationBytes(incoming, start)
                    truncatedSelf = true
                }
                while (queuedBytes + incoming.size > maxQueuedBytes) {
                    if (!evictOldestOutputLocked()) break
                }
                val hasQueuedOutput = queue.any { it is TerminalInboundEvent.OutputBytes }
                if (droppedBeforeHead && !hasQueuedOutput) {
                    incoming = trimLeadingUtf8ContinuationBytes(incoming)
                }
                if (incoming.isNotEmpty()) {
                    queue.addLast(TerminalInboundEvent.OutputBytes(incoming, resyncAfterDrop = truncatedSelf))
                    queuedBytes += incoming.size
                }
            } else {
                queue.addLast(event)
            }
        }
        signal.trySend(Unit)
        return true
    }

    fun close() {
        synchronized(lock) {
            if (closed) return
            closed = true
        }
        signal.close()
    }

    suspend fun drainTo(emit: suspend (TerminalInboundEvent) -> Unit) {
        while (true) {
            val next = pollLocked()
            if (next != null) {
                emit(next)
                continue
            }
            if (isClosedAndEmpty()) return
            val recv = signal.receiveCatching()
            if (recv.isClosed && isClosedAndEmpty()) return
        }
    }

    private fun pollLocked(): TerminalInboundEvent? = synchronized(lock) {
        while (queue.isNotEmpty()) {
            val item = queue.removeFirst()
            if (item !is TerminalInboundEvent.OutputBytes) return@synchronized item
            queuedBytes = (queuedBytes - item.bytes.size).coerceAtLeast(0)
            if (!droppedBeforeHead) return@synchronized item
            val sanitized = trimLeadingUtf8ContinuationBytes(item.bytes)
            if (sanitized.isEmpty()) continue
            droppedBeforeHead = false
            return@synchronized TerminalInboundEvent.OutputBytes(sanitized, resyncAfterDrop = true)
        }
        null
    }

    private fun isClosedAndEmpty(): Boolean = synchronized(lock) { closed && queue.isEmpty() }

    private fun evictOldestOutputLocked(): Boolean {
        val idx = queue.indexOfFirst { it is TerminalInboundEvent.OutputBytes }
        if (idx < 0) return false
        val removed = queue.removeAt(idx) as TerminalInboundEvent.OutputBytes
        queuedBytes = (queuedBytes - removed.bytes.size).coerceAtLeast(0)
        droppedBeforeHead = true
        while (true) {
            val headIdx = queue.indexOfFirst { it is TerminalInboundEvent.OutputBytes }
            if (headIdx < 0) break
            val head = queue[headIdx] as TerminalInboundEvent.OutputBytes
            val trimmed = trimLeadingUtf8ContinuationBytes(head.bytes)
            if (trimmed.size == head.bytes.size) break
            queuedBytes = (queuedBytes - (head.bytes.size - trimmed.size)).coerceAtLeast(0)
            if (trimmed.isEmpty()) {
                queue.removeAt(headIdx)
            } else {
                queue[headIdx] = TerminalInboundEvent.OutputBytes(trimmed, resyncAfterDrop = true)
                break
            }
        }
        return true
    }
}

/**
 * OkHttp WebSocket client for interactive environment shells (`GET /api/environments/{id}/terminal`)
 * negotiating the `terminal.v1` subprotocol with Bearer auth and same-host Origin validation.
 */
class TerminalSessionClient(
    private val httpClient: HTTPClient,
    private val onUnauthorized: (() -> Unit)? = null,
    private val onUnauthorizedWithContext: ((failedBaseUrl: String, failedToken: String?) -> Unit)? = null,
    private val onUnauthorizedSnapshot: ((AuthSnapshot) -> Unit)? = null,
) {
    private val socketLock = Any()
    private val generationCounter = AtomicLong(0L)
    private var activeSocket: WebSocket? = null
    private var activeGeneration: Long = 0L

    /**
     * Opens a `terminal.v1` WebSocket session for [envId] with initial dimensions ([cols], [rows])
     * and emits decoded binary output chunks and JSON control frames until closed or cancelled.
     */
    fun connect(envId: String, cols: Int, rows: Int): Flow<TerminalInboundEvent> = flow {
        val clampedCols = cols.coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        val clampedRows = rows.coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        val authSnapshot = httpClient.readAuthSnapshot(includeToken = true)
        val baseUrl = authSnapshot.serverUrl
        val wsUrl = buildTerminalWebSocketUrl(baseUrl, envId, clampedCols, clampedRows)
        val requestBuilder = Request.Builder()
            .url(wsUrl)
            .header("Sec-WebSocket-Protocol", TerminalProtocolCodec.SUBPROTOCOL)
        deriveOriginHeader(baseUrl)?.let { requestBuilder.header("Origin", it) }
        authSnapshot.token?.let { requestBuilder.header("Authorization", "Bearer $it") }

        val events = BoundedTerminalEventQueue(MAX_QUEUED_BYTES)
        val myGeneration: Long
        val previous: WebSocket?
        synchronized(socketLock) {
            myGeneration = generationCounter.incrementAndGet()
            previous = activeSocket
            activeSocket = null
            activeGeneration = myGeneration
        }
        previous?.close(NORMAL_CLOSURE_CODE, "reconnecting")

        var socket: WebSocket? = null
        val terminalDelivered = AtomicBoolean(false)

        try {
            val listener = object : WebSocketListener() {
                private fun isCurrent(): Boolean = synchronized(socketLock) { activeGeneration == myGeneration }

                private fun releaseIfCurrent(webSocket: WebSocket): Boolean = synchronized(socketLock) {
                    if (activeGeneration == myGeneration && (activeSocket == null || activeSocket === webSocket)) {
                        activeGeneration = generationCounter.incrementAndGet()
                        activeSocket = null
                        true
                    } else {
                        false
                    }
                }

                override fun onOpen(webSocket: WebSocket, response: Response) {
                    if (isCurrent()) events.enqueue(TerminalInboundEvent.Connected)
                }

                override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                    if (isCurrent()) events.enqueue(TerminalInboundEvent.OutputBytes(bytes.toByteArray()))
                }

                override fun onMessage(webSocket: WebSocket, text: String) {
                    if (!isCurrent()) return
                    when (val frame = TerminalProtocolCodec.decodeControlFrame(text)) {
                        is TerminalControlFrame.Ready -> events.enqueue(TerminalInboundEvent.Connected)
                        is TerminalControlFrame.Exit -> events.enqueue(TerminalInboundEvent.Exit(frame.exitCode))
                        is TerminalControlFrame.Error -> events.enqueue(TerminalInboundEvent.Error(frame.message))
                        is TerminalControlFrame.Resize, null -> Unit
                    }
                }

                override fun onClosing(webSocket: WebSocket, code: Int, reason: String) {
                    webSocket.close(code, reason)
                }

                override fun onClosed(webSocket: WebSocket, code: Int, reason: String) {
                    if (releaseIfCurrent(webSocket)) {
                        terminalDelivered.set(true)
                        events.enqueue(TerminalInboundEvent.Closed)
                        events.close()
                    }
                }

                override fun onFailure(webSocket: WebSocket, t: Throwable, response: Response?) {
                    val wasCurrent = releaseIfCurrent(webSocket)
                    if (response?.code == 401) notifyUnauthorized(authSnapshot)
                    if (wasCurrent) {
                        terminalDelivered.set(true)
                        val detail = response?.let { "HTTP ${it.code}: ${t.message ?: it.message}" }
                            ?: (t.message ?: "Terminal connection failed")
                        events.enqueue(TerminalInboundEvent.Error(detail))
                        events.close()
                    }
                }
            }

            val openedSocket = httpClient.openWebSocket(requestBuilder.build(), listener)
            socket = openedSocket
            val superseded = synchronized(socketLock) {
                if (activeGeneration == myGeneration) {
                    activeSocket = openedSocket
                    false
                } else {
                    true
                }
            }
            if (superseded && !terminalDelivered.get()) {
                openedSocket.close(NORMAL_CLOSURE_CODE, "superseded")
                events.close()
                return@flow
            }
            events.drainTo { emit(it) }
        } finally {
            val socketToClose = synchronized(socketLock) {
                val currentSocket = socket
                if (activeGeneration == myGeneration) {
                    activeGeneration = generationCounter.incrementAndGet()
                    val toClose = activeSocket ?: currentSocket
                    activeSocket = null
                    toClose
                } else if (currentSocket != null && activeSocket === currentSocket) {
                    activeSocket = null
                    currentSocket
                } else {
                    null
                }
            }
            socketToClose?.close(NORMAL_CLOSURE_CODE, "collector closed")
            events.close()
        }
    }

    /**
     * Sends raw UTF-8/VT input bytes to the connected shell as a WebSocket binary frame.
     */
    fun sendInput(bytes: ByteArray): Boolean {
        val socket = synchronized(socketLock) { activeSocket } ?: return false
        if (bytes.isEmpty()) return true
        return socket.send(bytes.toByteString())
    }

    /**
     * Sends a `terminal.v1` JSON resize control frame for the new terminal viewport grid size.
     */
    fun sendResize(cols: Int, rows: Int): Boolean {
        val socket = synchronized(socketLock) { activeSocket } ?: return false
        val frame = TerminalProtocolCodec.encodeResizeFrame(cols = cols, rows = rows)
        return socket.send(frame)
    }

    /**
     * Gracefully closes the active WebSocket terminal session if open, invalidating any
     * in-flight connection attempt started prior to this call.
     */
    fun close(code: Int = NORMAL_CLOSURE_CODE, reason: String = "client closed") {
        val socketToClose = synchronized(socketLock) {
            activeGeneration = generationCounter.incrementAndGet()
            val current = activeSocket
            activeSocket = null
            current
        }
        socketToClose?.close(code, reason)
    }

    private fun notifyUnauthorized(snapshot: AuthSnapshot) {
        when {
            onUnauthorizedSnapshot != null -> onUnauthorizedSnapshot.invoke(snapshot)
            onUnauthorizedWithContext != null -> onUnauthorizedWithContext.invoke(snapshot.serverUrl, snapshot.token)
            onUnauthorized != null -> onUnauthorized.invoke()
            else -> httpClient.notifyUnauthorized(snapshot)
        }
    }

    internal companion object {
        const val NORMAL_CLOSURE_CODE: Int = 1000
        const val MAX_QUEUED_BYTES: Int = 2 * 1024 * 1024

        fun buildTerminalWebSocketUrl(baseUrl: String, envId: String, cols: Int, rows: Int): String {
            val trimmed = baseUrl.trim().trimEnd('/')
            val wsBase = when {
                trimmed.startsWith("https://", ignoreCase = true) -> "wss://" + trimmed.substring(8)
                trimmed.startsWith("http://", ignoreCase = true) -> "ws://" + trimmed.substring(7)
                trimmed.startsWith("wss://", ignoreCase = true) || trimmed.startsWith("ws://", ignoreCase = true) -> trimmed
                else -> "wss://$trimmed"
            }
            return "$wsBase/api/environments/${encodePathSegment(envId)}/terminal?cols=$cols&rows=$rows"
        }

        fun deriveOriginHeader(baseUrl: String): String? {
            val uri = try { URI(baseUrl) } catch (e: URISyntaxException) { return null }
            val httpScheme = when (val rawScheme = uri.scheme?.lowercase()) {
                "wss" -> "https"
                "ws" -> "http"
                "http", "https" -> rawScheme
                else -> return null
            }
            val host = uri.host ?: return null
            return "$httpScheme://$host${if (uri.port > 0) ":${uri.port}" else ""}"
        }
    }
}
