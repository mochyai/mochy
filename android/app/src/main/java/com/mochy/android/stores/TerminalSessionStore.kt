package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.AnsiVtBuffer
import com.mochy.android.domain.workspace.TerminalCell
import com.mochy.android.domain.workspace.TerminalProtocolCodec
import com.mochy.android.transport.api.TerminalInboundEvent
import com.mochy.android.transport.api.TerminalSessionClient
import com.mochy.android.transport.api.completeUtf8PrefixLength
import com.mochy.android.transport.api.trimLeadingUtf8ContinuationBytes
import java.nio.charset.StandardCharsets
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.atomic.AtomicLong
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

/**
 * Persisted line selection anchored by monotonic [absoluteLineId] and [resetGeneration].
 */
data class TerminalLineSelectionSnapshot(
    val lineIndex: Int, val absoluteLineId: Long, val lineTextSnapshot: String,
    val isAlternateScreen: Boolean, val resetGeneration: Long = 0L,
)

/** Combined scrollback history and active terminal grid lines exposed for [AnsiTerminalCanvas]. */
data class TerminalViewportSnapshot(
    val scrollbackLines: List<List<TerminalCell>> = emptyList(),
    val screenLines: List<List<TerminalCell>> = emptyList(),
    val isAlternateScreen: Boolean = false,
    val totalEvictedLines: Long = 0L,
    val resetGeneration: Long = 0L,
) {
    val totalLines: Int get() = scrollbackLines.size + screenLines.size
    fun lineAt(index: Int): List<TerminalCell> =
        if (index < scrollbackLines.size) scrollbackLines[index] else screenLines[index - scrollbackLines.size]
}

/** Persisted scrollback position keyed by `(environmentId, sessionGeneration)`. */
data class TerminalScrollState(
    val scrollbackOffsetLines: Float = 0f, val isPinnedToBottom: Boolean = true,
    val lastObservedEvictedLines: Long = 0L, val lastObservedResetGeneration: Long = 0L,
)

data class TerminalSessionUiState(
    val environmentId: String? = null, val sessionGeneration: Long = 0L, val isConnected: Boolean = false,
    val cols: Int = 80, val rows: Int = 24, val revision: Long = 0L, val frameSequence: Long = 0L,
    val ctrlLatched: Boolean = false, val altLatched: Boolean = false,
    val exitCode: Int? = null, val errorMessage: String? = null,
    val screenSnapshot: List<List<TerminalCell>> = emptyList(),
    val viewportSnapshot: TerminalViewportSnapshot = TerminalViewportSnapshot(),
    val cursorRow: Int = 0, val cursorCol: Int = 0, val cursorVisible: Boolean = true,
    val applicationCursorKeys: Boolean = false, val bracketedPasteMode: Boolean = false,
    val selectedLine: TerminalLineSelectionSnapshot? = null,
)

/**
 * Domain store owning a live `terminal.v1` WebSocket stream, incremental [AnsiVtBuffer] state,
 * viewport resizing, and sticky Ctrl/Alt modifier latching for mobile keyboard input.
 */
class TerminalSessionStore(
    private val terminalClient: TerminalSessionClient,
    private val dispatcher: CoroutineDispatcher = Dispatchers.Default,
) {
    private val scopeLock = Any()
    private val bufferLock = Any()
    private val generation = AtomicLong(0L)
    private val sessionGenerationCounter = AtomicLong(0L)
    @Volatile private var activeSessionGeneration: Long = 0L
    private val scrollStates = ConcurrentHashMap<Pair<String, Long>, TerminalScrollState>()
    private var activeScope: ServerIdentityScope? = null
    private var coroutineScope: CoroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
    private var streamJob: Job? = null
    private val buffer = AnsiVtBuffer(initialCols = 80, initialRows = 24)
    private var bufferFrameSequence: Long = 0L
    private var pendingUtf8 = ByteArray(0)

    private val _state = MutableStateFlow(TerminalSessionUiState())
    val state: StateFlow<TerminalSessionUiState> = _state.asStateFlow()

    fun scrollStateFor(envId: String, sessionGeneration: Long): TerminalScrollState {
        val saved = scrollStates[envId to sessionGeneration] ?: TerminalScrollState()
        val cur = _state.value
        if (cur.environmentId != envId || cur.sessionGeneration != sessionGeneration) return saved
        return reconcileTerminalScrollStateForViewport(saved, cur.viewportSnapshot)
    }

    fun updateScrollState(
        envId: String, sessionGeneration: Long, scrollbackOffsetLines: Float, isPinnedToBottom: Boolean,
        observedEvictedLines: Long = _state.value.viewportSnapshot.totalEvictedLines,
        observedResetGeneration: Long = _state.value.viewportSnapshot.resetGeneration,
    ) {
        val cur = _state.value
        if (cur.environmentId != envId || cur.sessionGeneration != sessionGeneration) return
        val safeOffset = if (scrollbackOffsetLines.isFinite() && scrollbackOffsetLines > 0f) scrollbackOffsetLines else 0f
        scrollStates[envId to sessionGeneration] = TerminalScrollState(
            safeOffset, isPinnedToBottom, observedEvictedLines, observedResetGeneration,
        )
    }

    fun updateLineSelection(envId: String, sessionGeneration: Long, selection: TerminalLineSelectionSnapshot?) {
        _state.update { cur ->
            if (cur.environmentId != envId || cur.sessionGeneration != sessionGeneration) return@update cur
            val valid = selection?.let { reconcileTerminalSelectionSnapshot(it, cur.viewportSnapshot) }
            if (cur.selectedLine == valid) cur else cur.copy(selectedLine = valid)
        }
    }

    fun connect(envId: String, cols: Int = _state.value.cols, rows: Int = _state.value.rows): Job {
        val clampedCols = cols.coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        val clampedRows = rows.coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        val gen = generation.get()
        val nextSessionGen = sessionGenerationCounter.incrementAndGet()
        streamJob?.cancel(); terminalClient.close(); scrollStates.clear()
        val initialSnapshot = synchronized(bufferLock) {
            activeSessionGeneration = nextSessionGen; bufferFrameSequence = 0L
            pendingUtf8 = ByteArray(0); buffer.reset(); buffer.resize(clampedCols, clampedRows); captureScreenLocked()
        }
        _state.update { cur ->
            applySnapshot(TerminalSessionUiState(envId, nextSessionGen, cols = clampedCols, rows = clampedRows, revision = cur.revision), initialSnapshot)
        }
        val job = currentScope().launch {
            if (!isCurrentSession(gen, nextSessionGen)) return@launch
            try {
                terminalClient.connect(envId, clampedCols, clampedRows).collect { event ->
                    if (!isCurrentSession(gen, nextSessionGen)) return@collect
                    handleInboundEvent(event, expectedGen = gen, expectedSessionGen = nextSessionGen)
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                updateIfCurrentSession(gen, nextSessionGen) { it.copy(isConnected = false, errorMessage = e.message ?: "Terminal stream failed") }
            }
        }
        streamJob = job
        return job
    }

    /**
     * Connects to [envId] only when no live/in-flight session already exists for that environment;
     * when already active for [envId] (for example across a 600dp compact/regular layout switch),
     * keeps the existing WebSocket and screen buffer intact and sends a resize if needed.
     */
    fun ensureConnected(envId: String, cols: Int = _state.value.cols, rows: Int = _state.value.rows): Job {
        val current = _state.value
        val activeJob = streamJob
        if (current.environmentId == envId && (current.isConnected || activeJob?.isActive == true)) {
            if (current.cols != cols || current.rows != rows) resize(cols, rows)
            if (activeJob != null) return activeJob
        }
        return connect(envId = envId, cols = cols, rows = rows)
    }

    fun disconnectTerminalOnUserLeave(envId: String? = null) {
        if (envId == null || _state.value.environmentId == envId) disconnect()
    }

    fun disconnect() {
        streamJob?.cancel(); streamJob = null; terminalClient.close(); scrollStates.clear()
        synchronized(bufferLock) { activeSessionGeneration = 0L; bufferFrameSequence = 0L; pendingUtf8 = ByteArray(0) }
        _state.update { it.copy(isConnected = false, selectedLine = null) }
    }

    fun resize(cols: Int, rows: Int) { captureResizeSnapshot(cols, rows)?.let(::publishResizeSnapshot) }

    internal fun captureResizeSnapshot(cols: Int, rows: Int): PendingResizeCapture? {
        val c = cols.coerceIn(TerminalProtocolCodec.MIN_COLS, TerminalProtocolCodec.MAX_COLS)
        val r = rows.coerceIn(TerminalProtocolCodec.MIN_ROWS, TerminalProtocolCodec.MAX_ROWS)
        val expectedGen = generation.get(); val expectedSessionGen = _state.value.sessionGeneration
        val snap = synchronized(bufferLock) {
            if (!isCurrentSession(expectedGen, expectedSessionGen)) return null
            buffer.resize(c, r); captureScreenLocked()
        }
        return PendingResizeCapture(expectedGen, expectedSessionGen, snap)
    }

    internal fun publishResizeSnapshot(capture: PendingResizeCapture) {
        var shouldSendResize = false
        updateIfCurrentSession(capture.expectedGen, capture.expectedSessionGen) { cur ->
            val next = applySnapshot(cur, capture.snapshot)
            shouldSendResize = next.isConnected && next.cols == capture.snapshot.cols && next.rows == capture.snapshot.rows
            next
        }
        if (shouldSendResize) terminalClient.sendResize(capture.snapshot.cols, capture.snapshot.rows)
    }

    fun sendText(text: String): Boolean {
        if (text.isEmpty()) return true
        val cur = _state.value
        if (!cur.isConnected) { _state.update { it.copy(errorMessage = "终端未连接，输入未发送") }; return false }
        val sent = sendRawBytes(encodeModifiedText(text, cur.ctrlLatched, cur.altLatched))
        if (sent && (cur.ctrlLatched || cur.altLatched)) _state.update { it.copy(ctrlLatched = false, altLatched = false) }
        return sent
    }

    fun sendRawBytes(bytes: ByteArray): Boolean {
        if (bytes.isEmpty()) return true
        if (!_state.value.isConnected) { _state.update { it.copy(errorMessage = "终端未连接，输入未发送") }; return false }
        var offset = 0
        while (offset < bytes.size) {
            val end = (offset + MAX_FRAME_CHUNK_BYTES).coerceAtMost(bytes.size)
            val chunk = if (offset == 0 && end == bytes.size) bytes else bytes.copyOfRange(offset, end)
            if (!terminalClient.sendInput(chunk)) {
                val msg = if (offset == 0 && end == bytes.size) "终端连接已断开，输入发送失败" else "终端连接已断开，输入未完整发送"
                _state.update { it.copy(isConnected = false, errorMessage = msg) }
                return false
            }
            offset = end
        }
        return true
    }

    fun clearError() = _state.update { it.copy(errorMessage = null) }
    fun toggleCtrl() = _state.update { it.copy(ctrlLatched = !it.ctrlLatched) }
    fun toggleAlt() = _state.update { it.copy(altLatched = !it.altLatched) }
    fun resetForScope(scope: ServerIdentityScope?) = tearDown(nextScope = scope, recreateScope = true)
    fun close() = tearDown(nextScope = null, recreateScope = false)

    private fun tearDown(nextScope: ServerIdentityScope?, recreateScope: Boolean) {
        synchronized(scopeLock) {
            generation.incrementAndGet(); activeScope = nextScope; streamJob = null; coroutineScope.cancel()
            if (recreateScope) coroutineScope = CoroutineScope(SupervisorJob() + dispatcher)
        }
        terminalClient.close(); scrollStates.clear()
        synchronized(bufferLock) { activeSessionGeneration = 0L; bufferFrameSequence = 0L; pendingUtf8 = ByteArray(0); buffer.reset() }
        _state.value = TerminalSessionUiState()
    }

    internal fun handleInboundEvent(
        event: TerminalInboundEvent,
        expectedGen: Long = generation.get(),
        expectedSessionGen: Long = activeSessionGeneration,
    ) {
        if (!isCurrentSession(expectedGen, expectedSessionGen)) return
        when (event) {
            is TerminalInboundEvent.Connected -> {
                var resizeTarget: Pair<Int, Int>? = null
                updateIfCurrentSession(expectedGen, expectedSessionGen) { cur ->
                    resizeTarget = cur.cols to cur.rows
                    cur.copy(isConnected = true, errorMessage = null)
                }
                resizeTarget?.let { (c, r) ->
                    if (isCurrentSession(expectedGen, expectedSessionGen)) terminalClient.sendResize(c, r)
                }
            }
            is TerminalInboundEvent.OutputBytes -> {
                val snapshot = synchronized(bufferLock) {
                    if (!isCurrentSession(expectedGen, expectedSessionGen)) return
                    feedUtf8SafeLocked(event.bytes, resetResidual = event.resyncAfterDrop)
                    captureScreenLocked()
                }
                updateIfCurrentSession(expectedGen, expectedSessionGen) { applySnapshot(it, snapshot) }
            }
            is TerminalInboundEvent.Exit -> {
                val snapshot = synchronized(bufferLock) {
                    if (!isCurrentSession(expectedGen, expectedSessionGen)) return
                    pendingUtf8 = ByteArray(0)
                    buffer.feedText("\r\n[Process exited with code ${event.code ?: 0}]")
                    captureScreenLocked()
                }
                updateIfCurrentSession(expectedGen, expectedSessionGen) {
                    applySnapshot(it.copy(isConnected = false, exitCode = event.code), snapshot)
                }
            }
            is TerminalInboundEvent.Error -> updateIfCurrentSession(expectedGen, expectedSessionGen) {
                it.copy(isConnected = false, errorMessage = event.message)
            }
            is TerminalInboundEvent.Closed -> updateIfCurrentSession(expectedGen, expectedSessionGen) {
                it.copy(isConnected = false)
            }
        }
    }

    private inline fun updateIfCurrentSession(
        expectedGen: Long,
        expectedSessionGen: Long,
        crossinline transform: (TerminalSessionUiState) -> TerminalSessionUiState,
    ) {
        _state.update { cur ->
            if (!isCurrentSession(expectedGen, expectedSessionGen) || cur.sessionGeneration != expectedSessionGen) cur
            else transform(cur)
        }
    }

    private fun feedUtf8SafeLocked(bytes: ByteArray, resetResidual: Boolean) {
        val incoming = if (resetResidual) { pendingUtf8 = ByteArray(0); trimLeadingUtf8ContinuationBytes(bytes) } else bytes
        if (incoming.isEmpty()) return
        val combined = if (pendingUtf8.isEmpty()) incoming else pendingUtf8 + incoming
        val completeLen = completeUtf8PrefixLength(combined)
        pendingUtf8 = if (completeLen < combined.size) combined.copyOfRange(completeLen, combined.size) else ByteArray(0)
        if (completeLen > 0) buffer.feedBytes(combined, 0, completeLen)
    }

    private fun applySnapshot(base: TerminalSessionUiState, snapshot: ScreenCapture): TerminalSessionUiState {
        if (snapshot.frameSequence <= base.frameSequence) return base
        val nextSel = base.selectedLine?.let { reconcileTerminalSelectionSnapshot(it, snapshot.viewport) }
        val nextVp = snapshot.viewport
        return base.copy(
            cols = snapshot.cols, rows = snapshot.rows,
            revision = base.revision + 1L, frameSequence = snapshot.frameSequence,
            screenSnapshot = nextVp.screenLines, viewportSnapshot = nextVp,
            cursorRow = snapshot.cursorRow, cursorCol = snapshot.cursorCol, cursorVisible = snapshot.cursorVisible,
            applicationCursorKeys = snapshot.applicationCursorKeys, bracketedPasteMode = snapshot.bracketedPasteMode,
            selectedLine = nextSel,
        )
    }

    private fun encodeModifiedText(text: String, ctrl: Boolean, alt: Boolean): ByteArray {
        val raw = text.toByteArray(StandardCharsets.UTF_8)
        if (!ctrl && !alt) return raw
        val ctrlByte: Byte? = if (ctrl) mapCtrlByte(text[0]) else null
        val tailBytes = if (ctrlByte != null) text.substring(1).toByteArray(StandardCharsets.UTF_8) else raw
        val body = if (ctrlByte != null) byteArrayOf(ctrlByte) + tailBytes else tailBytes
        return if (alt) byteArrayOf(ESC_BYTE) + body else body
    }

    private fun mapCtrlByte(ch: Char): Byte? = when (ch) {
        in 'a'..'z' -> (ch.code - 'a'.code + 1).toByte()
        in 'A'..'Z' -> (ch.code - 'A'.code + 1).toByte()
        '@', ' ' -> 0x00.toByte()
        '[' -> 0x1B.toByte(); '\\' -> 0x1C.toByte(); ']' -> 0x1D.toByte()
        '^' -> 0x1E.toByte(); '_' -> 0x1F.toByte(); '?' -> 0x7F.toByte()
        else -> null
    }

    private fun captureScreenLocked(): ScreenCapture {
        bufferFrameSequence += 1L
        val screenLines = List(buffer.rows) { r -> List(buffer.cols) { c -> buffer.cellAt(r, c) } }
        val scrollbackLines = if (buffer.isAlternateScreen) emptyList() else List(buffer.scrollbackLineCount) { buffer.scrollbackLine(it) }
        return ScreenCapture(
            frameSequence = bufferFrameSequence, cols = buffer.cols, rows = buffer.rows,
            viewport = TerminalViewportSnapshot(
                scrollbackLines, screenLines, buffer.isAlternateScreen, buffer.totalEvictedLines, buffer.resetGeneration,
            ),
            cursorRow = buffer.cursorRow, cursorCol = buffer.cursorCol, cursorVisible = buffer.cursorVisible,
            applicationCursorKeys = buffer.applicationCursorKeys, bracketedPasteMode = buffer.bracketedPasteMode,
        )
    }

    private fun currentScope(): CoroutineScope = synchronized(scopeLock) { coroutineScope }
    private fun isCurrentSession(expectedGen: Long, expectedSessionGen: Long): Boolean =
        generation.get() == expectedGen && activeSessionGeneration == expectedSessionGen

    internal data class ScreenCapture(
        val frameSequence: Long, val cols: Int, val rows: Int,
        val viewport: TerminalViewportSnapshot, val cursorRow: Int, val cursorCol: Int,
        val cursorVisible: Boolean, val applicationCursorKeys: Boolean, val bracketedPasteMode: Boolean,
    )

    internal data class PendingResizeCapture(
        val expectedGen: Long, val expectedSessionGen: Long, val snapshot: ScreenCapture,
    )

    private companion object {
        const val ESC_BYTE: Byte = 0x1B
        const val MAX_FRAME_CHUNK_BYTES: Int = 65_536
    }
}

internal fun reconcileTerminalSelectionSnapshot(
    selection: TerminalLineSelectionSnapshot, viewport: TerminalViewportSnapshot,
): TerminalLineSelectionSnapshot? {
    if (viewport.isAlternateScreen != selection.isAlternateScreen || viewport.totalLines <= 0) return null
    if (viewport.resetGeneration != selection.resetGeneration || selection.absoluteLineId < viewport.totalEvictedLines) return null
    val nextOffset = selection.absoluteLineId - viewport.totalEvictedLines
    if (nextOffset >= viewport.totalLines.toLong()) return null
    val nextIndex = nextOffset.toInt()
    val lineText = buildString { for (c in viewport.lineAt(nextIndex)) if (!c.isWideContinuation) append(c.text) }.trimEnd(' ')
    if (lineText != selection.lineTextSnapshot) return null
    return if (nextIndex == selection.lineIndex) selection else selection.copy(lineIndex = nextIndex)
}

internal fun reconcileTerminalScrollStateForViewport(
    saved: TerminalScrollState, viewport: TerminalViewportSnapshot,
): TerminalScrollState {
    if (viewport.resetGeneration != saved.lastObservedResetGeneration) {
        return TerminalScrollState(0f, true, viewport.totalEvictedLines, viewport.resetGeneration)
    }
    val nextOffset = if (!saved.isPinnedToBottom && !viewport.isAlternateScreen && viewport.totalEvictedLines > saved.lastObservedEvictedLines) {
        (saved.scrollbackOffsetLines - (viewport.totalEvictedLines - saved.lastObservedEvictedLines).toFloat()).coerceAtLeast(0f)
    } else saved.scrollbackOffsetLines
    return saved.copy(
        scrollbackOffsetLines = nextOffset,
        lastObservedEvictedLines = viewport.totalEvictedLines,
    )
}
