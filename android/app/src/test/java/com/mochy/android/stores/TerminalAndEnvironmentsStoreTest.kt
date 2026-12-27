package com.mochy.android.stores

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.unit.IntSize
import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.AnsiVtBuffer
import com.mochy.android.domain.workspace.CloudSpaceUploadInput
import com.mochy.android.domain.workspace.PushDeviceRegistration
import com.mochy.android.domain.workspace.SandboxRuntimeState
import com.mochy.android.domain.workspace.TerminalColor
import com.mochy.android.features.environments.adjustDetachedScrollbackOffsetForEviction
import com.mochy.android.shared.workspace.clampPdfPanOffsetOnResize
import com.mochy.android.stores.state.CloudSpaceModalDraft
import com.mochy.android.stores.state.CloudSpaceUploadDraftItem
import com.mochy.android.stores.state.MAX_CLOUD_SPACE_UPLOAD_BYTES
import com.mochy.android.stores.state.PairingStatusUiState
import com.mochy.android.transport.api.CloudSpaceClient
import com.mochy.android.transport.api.EnvironmentsClient
import com.mochy.android.transport.api.PushClient
import com.mochy.android.transport.api.SettingsAdminClient
import com.mochy.android.transport.api.TerminalInboundEvent
import com.mochy.android.transport.api.TerminalSessionClient
import com.mochy.android.transport.http.HTTPClient
import java.nio.charset.StandardCharsets
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import okhttp3.Response
import okhttp3.WebSocket
import okhttp3.WebSocketListener
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okio.ByteString
import okio.ByteString.Companion.toByteString
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

class TerminalAndEnvironmentsStoreTest {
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
    fun environmentsStore_handles409WorldBusyAndRemoteFilesAndPreviews() = runTest {
        server.enqueue(jsonResponse("""[{"id":"sb-1","world_id":"w-1","kind":"container","persistent":true,"name":"Workspace","state":"running"},{"id":"m-1","kind":"user_machine","name":"Mac Studio","hostname":"studio.local","os":"darwin","arch":"arm64","state":"running","work_dir":"/Users/dev"}]"""))
        server.enqueue(jsonResponse("""{"error":"world_busy","active_holds":["run","terminal"]}""", code = 409))
        server.enqueue(jsonResponse("""{"current_path":"/workspace","parent_path":"/","entries":[{"name":"main.go","path":"/workspace/main.go","is_dir":false,"size":128}]}"""))
        server.enqueue(jsonResponse("""{"id":"pv-1","target_kind":"sandbox","world_id":"w-1","port":8080,"initial_path":"/","title":"Web App"}"""))
        server.enqueue(jsonResponse("""{"url":"https://preview.example.com/t/abc","expires_at":"2026-12-26T00:00:00Z"}"""))
        server.enqueue(jsonResponse("""{"code":"ABCD-EFGH","hostname":"devbox.local","os":"linux","arch":"amd64","fingerprint":"SHA256:xyz","command":"mochy pair --code ABCD-EFGH"}"""))

        val store = EnvironmentsStore(EnvironmentsClient(httpClient), StandardTestDispatcher(testScheduler))
        store.refreshCatalog().join()
        assertEquals(1, store.state.value.sandboxes.size)
        assertEquals(1, store.state.value.pairedMachines.size)
        assertEquals(SandboxRuntimeState.RUNNING, store.state.value.sandboxes.first().state)

        store.sleep("w-1").join()
        val busy = store.state.value.worldBusyConflict
        assertNotNull(busy)
        assertEquals(listOf("run", "terminal"), busy!!.activeHolds)
        assertEquals("对话运行中、终端会话", busy.chineseSummary)
        assertEquals(SandboxRuntimeState.RUNNING, store.state.value.sandboxes.first().state)

        store.dismissWorldBusy()
        assertNull(store.state.value.worldBusyConflict)

        store.browseRemoteFiles("w-1", "/workspace").join()
        assertEquals("/workspace", store.state.value.remotePath)
        assertEquals(listOf("main.go"), store.state.value.remoteFiles.map { it.name })

        store.createPortPreview("w-1", 8080, "Web App").join()
        assertEquals(1, store.state.value.portPreviews.size)
        assertEquals("https://preview.example.com/t/abc", store.resolvePortOpenUrl("w-1", "pv-1"))

        store.verifyPairingCode("abcdefgh").join()
        assertEquals("ABCD-EFGH", store.state.value.pairingCode)
        assertTrue(store.state.value.pairingStatus is PairingStatusUiState.PreviewReady)

        store.resetForScope(ServerIdentityScope(serverId = "s2", userSub = "u2"))
        assertTrue(store.state.value.sandboxes.isEmpty())
        assertTrue(store.state.value.pairedMachines.isEmpty())
        assertNull(store.state.value.worldBusyConflict)
    }

    @Test
    fun terminalSessionStore_streamsAnsiVtBufferAndLatchesCtrlAltModifiers() = runTest {
        val serverSocketDeferred = CompletableDeferred<WebSocket>()
        val firstBinaryInput = CompletableDeferred<ByteArray>()
        val secondBinaryInput = CompletableDeferred<ByteArray>()
        val resizeFrameDeferred = CompletableDeferred<String>()
        var binaryCount = 0

        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        serverSocketDeferred.complete(webSocket)
                        webSocket.send("""{"type":"ready"}""")
                        val ansiBytes = "\u001B[32mHello\u001B[0m\r\nWorld".toByteArray(StandardCharsets.UTF_8)
                        webSocket.send(ansiBytes.toByteString())
                    }

                    override fun onMessage(webSocket: WebSocket, bytes: ByteString) {
                        binaryCount += 1
                        if (binaryCount == 1) {
                            firstBinaryInput.complete(bytes.toByteArray())
                        } else if (binaryCount == 2) {
                            secondBinaryInput.complete(bytes.toByteArray())
                        }
                    }

                    override fun onMessage(webSocket: WebSocket, text: String) {
                        if (text.contains("\"cols\":100")) {
                            resizeFrameDeferred.complete(text)
                        }
                    }
                },
            ),
        )

        val store = TerminalSessionStore(TerminalSessionClient(httpClient), StandardTestDispatcher(testScheduler))
        store.connect(envId = "w-1", cols = 40, rows = 12)

        val live = store.state.first { s ->
            s.isConnected && s.screenSnapshot.size >= 2 && s.screenSnapshot[1].firstOrNull()?.text == "W"
        }
        assertEquals("w-1", live.environmentId)
        assertEquals(40, live.cols)
        assertEquals(12, live.rows)
        val row0Text = live.screenSnapshot[0].take(5).joinToString("") { it.text }
        val row1Text = live.screenSnapshot[1].take(5).joinToString("") { it.text }
        assertEquals("Hello", row0Text)
        assertEquals("World", row1Text)
        assertEquals(TerminalColor.Ansi16(2), live.screenSnapshot[0][0].style.foreground)
        assertEquals(1, live.cursorRow)
        assertEquals(5, live.cursorCol)

        store.toggleCtrl()
        assertTrue(store.state.value.ctrlLatched)
        assertTrue(store.sendText("c"))
        assertFalse(store.state.value.ctrlLatched)
        assertArrayEquals(byteArrayOf(0x03), firstBinaryInput.await())

        store.toggleAlt()
        assertTrue(store.state.value.altLatched)
        assertTrue(store.sendText("x"))
        assertFalse(store.state.value.altLatched)
        assertArrayEquals(byteArrayOf(0x1B, 'x'.code.toByte()), secondBinaryInput.await())

        store.resize(100, 30)
        assertEquals(100, store.state.value.cols)
        assertEquals(30, store.state.value.rows)
        assertTrue(resizeFrameDeferred.await().contains("\"rows\":30"))

        val serverSocket = serverSocketDeferred.await()
        serverSocket.send("""{"type":"exit","exitCode":0}""")
        val exited = store.state.first { it.exitCode == 0 }
        assertFalse(exited.isConnected)

        store.resetForScope(ServerIdentityScope(serverId = "s2", userSub = "u2"))
        assertNull(store.state.value.environmentId)
        assertTrue(store.state.value.screenSnapshot.isEmpty())
        serverSocket.close(1000, "done")
    }

    @Test
    fun pushRegistrationStore_registersTokenAndSuppressesActiveForegroundBranch() = runTest {
        server.enqueue(MockResponse().setResponseCode(204))
        server.enqueue(MockResponse().setResponseCode(204))

        val store = PushRegistrationStore(PushClient(httpClient), StandardTestDispatcher(testScheduler))
        val token = "AaBbCcDdEeFfGgHhIiJjKkLlMmNnOoPpQqRrSsTt0123456789:FCM"

        store.registerToken(
            deviceId = "android-pixel-9",
            token = token,
            environment = PushDeviceRegistration.ENV_PRODUCTION,
        ).join()
        assertTrue(store.state.value.isRegistered)
        assertEquals(token, store.state.value.registeredToken)
        assertNull(store.state.value.lastError)

        store.setActiveForegroundBranch("br-active-1")
        assertTrue(store.shouldSuppressForegroundBanner("br-active-1"))
        assertFalse(store.shouldSuppressForegroundBanner("br-other-2"))
        assertFalse(store.shouldSuppressForegroundBanner(null))

        store.setActiveForegroundBranch(null)
        assertFalse(store.shouldSuppressForegroundBanner("br-active-1"))

        store.unregister("android-pixel-9").join()
        assertFalse(store.state.value.isRegistered)
        assertNull(store.state.value.registeredToken)

        store.resetForScope(ServerIdentityScope(serverId = "s2", userSub = "u2"))
        assertEquals("", store.state.value.deviceId)
        assertNull(store.state.value.activeForegroundBranchId)
    }

    @Test
    fun terminalEnsureConnectedPreservesSessionAcrossLayoutResizeAndWorkTabPersistsPerEnv() = runTest {
        val openCount = java.util.concurrent.atomic.AtomicInteger(0)
        val serverSocketDeferred = CompletableDeferred<WebSocket>()
        val resizeDeferred = CompletableDeferred<String>()

        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        openCount.incrementAndGet()
                        serverSocketDeferred.complete(webSocket)
                        webSocket.send("""{"type":"ready"}""")
                        webSocket.send("KEEP".toByteArray(StandardCharsets.UTF_8).toByteString())
                    }

                    override fun onMessage(webSocket: WebSocket, text: String) {
                        if (text.contains("\"cols\":110")) resizeDeferred.complete(text)
                    }
                },
            ),
        )

        val dispatcher = StandardTestDispatcher(testScheduler)
        val terminalStore = TerminalSessionStore(TerminalSessionClient(httpClient), dispatcher)
        val initialJob = terminalStore.ensureConnected(envId = "env-fold", cols = 80, rows = 24)
        terminalStore.state.first { state ->
            state.isConnected && state.screenSnapshot.firstOrNull()?.take(4)?.joinToString("") { it.text } == "KEEP"
        }

        // Calling ensureConnected again for the same environment with new dimensions reuses the socket and buffer.
        val reusedJob = terminalStore.ensureConnected(envId = "env-fold", cols = 110, rows = 32)
        assertEquals(initialJob, reusedJob)
        assertEquals(1, openCount.get())
        assertTrue(resizeDeferred.await().contains("\"rows\":32"))
        assertEquals(
            "KEEP",
            terminalStore.state.value.screenSnapshot.first().take(4).joinToString("") { it.text },
        )

        // Mismatched envId leave does not disconnect; matching user leave disconnects.
        terminalStore.disconnectTerminalOnUserLeave(envId = "env-other")
        assertTrue(terminalStore.state.value.isConnected)
        terminalStore.disconnectTerminalOnUserLeave(envId = "env-fold")
        assertFalse(terminalStore.state.value.isConnected)
        serverSocketDeferred.await().close(1000, "done")
        terminalStore.close()

        // EnvironmentsStore preserves per-environment work tabs across layout changes and clears on scope switch.
        val envStore = EnvironmentsStore(EnvironmentsClient(httpClient), dispatcher)
        envStore.setSelectedWorkTab("env-fold", "FILES")
        envStore.setSelectedWorkTab("env-2", "PORTS")
        assertEquals("FILES", envStore.state.value.selectedWorkTabByEnvId["env-fold"])
        assertEquals("PORTS", envStore.state.value.selectedWorkTabByEnvId["env-2"])
        envStore.resetForScope(ServerIdentityScope("s2", "u2"))
        assertTrue(envStore.state.value.selectedWorkTabByEnvId.isEmpty())
        envStore.close()
    }

    @Test
    fun deviceRevokedUpdatesEnvironmentsAndScrollStatePersistsAcrossLayoutSwitchAndClearsOnDisconnect() = runTest {
        val serverSocketDeferred = CompletableDeferred<WebSocket>()
        server.enqueue(
            jsonResponse(
                """
                [
                  { "id": "m-1", "kind": "user_machine", "name": "Laptop", "state": "running" },
                  { "id": "m-2", "kind": "user_machine", "name": "Desktop", "state": "running" }
                ]
                """.trimIndent(),
            ),
        )
        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        serverSocketDeferred.complete(webSocket)
                        webSocket.send("""{"type":"ready"}""")
                    }
                },
            ),
        )
        server.enqueue(MockResponse().setResponseCode(204))

        val dispatcher = StandardTestDispatcher(testScheduler)
        val envStore = EnvironmentsStore(EnvironmentsClient(httpClient), dispatcher)
        val termStore = TerminalSessionStore(TerminalSessionClient(httpClient), dispatcher)
        val settingsStore = SettingsStore(SettingsAdminClient(httpClient), dispatcher)
        settingsStore.setOnDeviceRevoked { id ->
            envStore.handleDeviceRevoked(id)
            termStore.disconnectTerminalOnUserLeave(id)
        }

        envStore.refreshCatalog().join()
        envStore.selectEnvironment("m-1")
        assertEquals("m-1", envStore.state.value.selectedEnvironmentId)

        termStore.ensureConnected(envId = "m-1", cols = 80, rows = 24)
        val connected = termStore.state.first { it.isConnected }
        val gen = connected.sessionGeneration
        assertTrue(gen > 0L)
        termStore.updateScrollState("m-1", gen, scrollbackOffsetLines = 42.5f, isPinnedToBottom = false)
        assertEquals(42.5f, termStore.scrollStateFor("m-1", gen).scrollbackOffsetLines, 0.01f)
        assertFalse(termStore.scrollStateFor("m-1", gen).isPinnedToBottom)

        // ensureConnected on same env preserves generation & scroll state (sub-tab / Compact <-> Regular).
        termStore.ensureConnected(envId = "m-1", cols = 100, rows = 30)
        assertEquals(gen, termStore.state.value.sessionGeneration)
        assertEquals(42.5f, termStore.scrollStateFor("m-1", gen).scrollbackOffsetLines, 0.01f)

        // Revoking m-1 via SettingsStore removes machine, clears matching selection, disconnects & clears scroll state.
        settingsStore.revokeDevice("m-1").join()
        assertEquals(listOf("m-2"), envStore.state.value.pairedMachines.map { it.id })
        assertNull(envStore.state.value.selectedEnvironmentId)
        assertFalse(termStore.state.value.isConnected)
        assertTrue(termStore.scrollStateFor("m-1", gen).isPinnedToBottom)
        assertEquals(0f, termStore.scrollStateFor("m-1", gen).scrollbackOffsetLines, 0.01f)

        serverSocketDeferred.await().close(1000, "done")
        envStore.close()
        termStore.close()
        settingsStore.close()
    }

    @Test
    fun cloudSpaceStoreShowHiddenPrunesHiddenSelectionsAndUploadDraftSurvivesUntilCancelOrSuccess() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "current_path": "docs",
                  "total": 2,
                  "limit": 100,
                  "offset": 0,
                  "files": [
                    { "id": "f-visible", "name": "notes.md", "path": "docs/notes.md", "is_dir": false },
                    { "id": "f-hidden", "name": ".env", "path": "docs/.env", "is_dir": false }
                  ]
                }
                """.trimIndent(),
            ),
        )
        server.enqueue(MockResponse().setResponseCode(500).setBody("""{"error":"upload_failed"}"""))
        server.enqueue(
            jsonResponse(
                """
                {
                  "files": [
                    { "rel": "report.txt", "status": "upload", "object_id": "obj-1", "upload_url": "${server.url("/put-upload")}" }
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
                    { "id": "f-new", "name": "report.txt", "path": "docs/report.txt", "is_dir": false }
                  ]
                }
                """.trimIndent(),
            ),
        )

        val dispatcher = StandardTestDispatcher(testScheduler)
        val cloudStore = CloudSpaceStore(CloudSpaceClient(httpClient), dispatcher)
        cloudStore.loadDirectory("docs").join()
        cloudStore.setShowHidden(true)
        assertTrue(cloudStore.state.value.showHidden)
        cloudStore.toggleSelection("f-visible")
        cloudStore.toggleSelection("f-hidden")
        assertEquals(setOf("f-visible", "f-hidden"), cloudStore.state.value.selectedEntryIds)

        // Turning showHidden off immediately prunes hidden entries from selectedEntryIds.
        cloudStore.setShowHidden(false)
        assertFalse(cloudStore.state.value.showHidden)
        assertEquals(setOf("f-visible"), cloudStore.state.value.selectedEntryIds)

        // Upload draft holds targetDirectory, files, and retains errorMessage on failure without dropping files.
        val draftItem = CloudSpaceUploadDraftItem("content://doc/1", "report.txt", "text/plain", 4L)
        cloudStore.setPendingModalDraft(CloudSpaceModalDraft.Upload(targetDirectory = "docs", files = listOf(draftItem)))
        cloudStore.uploadFiles(listOf(CloudSpaceUploadInput("report.txt", "data".toByteArray(), "text/plain"))).join()
        val failedDraft = cloudStore.state.value.pendingModalDraft as? CloudSpaceModalDraft.Upload
        assertNotNull(failedDraft)
        assertEquals(listOf(draftItem), failedDraft!!.files)
        assertNotNull(failedDraft.errorMessage)
        assertFalse(failedDraft.isSubmitting)

        // Retrying and succeeding clears Upload draft cleanly.
        cloudStore.uploadFiles(listOf(CloudSpaceUploadInput("report.txt", "data".toByteArray(), "text/plain"))).join()
        assertNull(cloudStore.state.value.pendingModalDraft)
        cloudStore.close()
    }

    @Test
    fun cloudSpaceSubmitUploadDraftPreservesOnlyFailedFilesInMixedBatchAndCompletesInStoreScope() = runTest {
        server.enqueue(
            jsonResponse(
                """
                {
                  "files": [
                    { "rel": "ok.txt", "status": "upload", "object_id": "obj-ok", "upload_url": "${server.url("/put-ok")}" },
                    { "rel": "blocked.bin", "status": "rejected" }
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
                    { "id": "f-ok", "name": "ok.txt", "path": "ok.txt", "is_dir": false }
                  ]
                }
                """.trimIndent(),
            ),
        )

        val dispatcher = StandardTestDispatcher(testScheduler)
        val cloudStore = CloudSpaceStore(CloudSpaceClient(httpClient), dispatcher)
        val oversized = CloudSpaceUploadDraftItem("content://doc/huge", "huge.iso", "application/octet-stream", MAX_CLOUD_SPACE_UPLOAD_BYTES + 1L)
        val valid = CloudSpaceUploadDraftItem("content://doc/ok", "ok.txt", "text/plain", 4L)
        val rejected = CloudSpaceUploadDraftItem("content://doc/rej", "blocked.bin", "application/octet-stream", 4L)
        cloudStore.setPendingModalDraft(
            CloudSpaceModalDraft.Upload(targetDirectory = "", files = listOf(oversized, valid, rejected)),
        )

        cloudStore.submitUploadDraft { uri ->
            when (uri) {
                "content://doc/ok" -> Result.success("good".toByteArray())
                "content://doc/rej" -> Result.success("bad!".toByteArray())
                else -> Result.failure(IllegalStateException("Oversized file must not be read"))
            }
        }.join()

        // Valid file uploaded and merged into entries; ONLY failed/rejected files stay in Upload draft with errorMessage!
        assertEquals(listOf("f-ok"), cloudStore.state.value.entries.map { it.id })
        val remaining = cloudStore.state.value.pendingModalDraft as? CloudSpaceModalDraft.Upload
        assertNotNull(remaining)
        assertEquals(listOf(oversized, rejected), remaining!!.files)
        assertFalse(remaining.isSubmitting)
        assertNotNull(remaining.errorMessage)
        assertFalse(cloudStore.state.value.isUploading)
        assertFalse(cloudStore.state.value.isReadingUploadBytes)
        cloudStore.close()
    }

    @Test
    fun terminalLineSelectionSnapshotTracksRingBufferEvictionAndClearsWhenEvicted() {
        val buf = AnsiVtBuffer(initialCols = 20, initialRows = 2, maxScrollbackLines = 5)
        for (i in 1..7) buf.feedText("LINE-$i\r\n")
        fun captureViewport() = TerminalViewportSnapshot(
            scrollbackLines = List(buf.scrollbackLineCount) { buf.scrollbackLine(it) },
            screenLines = List(buf.rows) { r -> List(buf.cols) { c -> buf.cellAt(r, c) } },
            isAlternateScreen = buf.isAlternateScreen,
            totalEvictedLines = buf.totalEvictedLines,
        )

        val snap1 = captureViewport()
        assertEquals(1L, snap1.totalEvictedLines)
        // Scrollback holds LINE-2..LINE-6 (5 lines at cap); select LINE-4 at index 2 (absoluteLineId = 3).
        val selection = TerminalLineSelectionSnapshot(
            lineIndex = 2,
            absoluteLineId = snap1.totalEvictedLines + 2L,
            lineTextSnapshot = "LINE-4",
            isAlternateScreen = false,
        )
        assertEquals(selection, reconcileTerminalSelectionSnapshot(selection, snap1))

        // Push 2 new lines -> ring buffer evicts LINE-2 and LINE-3; LINE-4 shifts from index 2 to index 0.
        buf.feedText("LINE-8\r\nLINE-9\r\n")
        val snap2 = captureViewport()
        assertEquals(3L, snap2.totalEvictedLines)
        val shifted = reconcileTerminalSelectionSnapshot(selection, snap2)
        assertNotNull(shifted)
        assertEquals(0, shifted!!.lineIndex)
        assertEquals(3L, shifted.absoluteLineId)
        assertEquals("LINE-4", shifted.lineTextSnapshot)

        // Push 1 more line -> LINE-4 is evicted (totalEvictedLines = 4 > absoluteLineId = 3) -> selection clears cleanly!
        buf.feedText("LINE-10\r\n")
        val snap3 = captureViewport()
        assertEquals(4L, snap3.totalEvictedLines)
        assertNull(reconcileTerminalSelectionSnapshot(shifted, snap3))
    }

    @Test
    fun monotonicEvictedLinesAnchorsDuplicateLinesAndLocksDetachedScrollbackPosition() {
        val buf = AnsiVtBuffer(initialCols = 16, initialRows = 2, maxScrollbackLines = 4)
        // Fill identical "OK" lines past the 4-line cap so every buffer slot has identical text.
        repeat(7) { buf.feedText("OK\r\n") }
        fun captureViewport() = TerminalViewportSnapshot(
            scrollbackLines = List(buf.scrollbackLineCount) { buf.scrollbackLine(it) },
            screenLines = List(buf.rows) { r -> List(buf.cols) { c -> buf.cellAt(r, c) } },
            isAlternateScreen = buf.isAlternateScreen,
            totalEvictedLines = buf.totalEvictedLines,
        )

        val snap1 = captureViewport()
        assertEquals(2L, snap1.totalEvictedLines)
        val okSel = TerminalLineSelectionSnapshot(
            lineIndex = 1,
            absoluteLineId = snap1.totalEvictedLines + 1L,
            lineTextSnapshot = "OK",
            isAlternateScreen = false,
        )

        // 1 eviction shifts selection from index 1 -> 0 without jumping to a newer duplicate "OK".
        buf.feedText("OK\r\n")
        val snap2 = captureViewport()
        assertEquals(3L, snap2.totalEvictedLines)
        val shifted = reconcileTerminalSelectionSnapshot(okSel, snap2)
        assertNotNull(shifted)
        assertEquals(0, shifted!!.lineIndex)

        // 1 more eviction drops the selected "OK" off the ring buffer -> clears immediately instead of jumping!
        buf.feedText("OK\r\n")
        val snap3 = captureViewport()
        assertEquals(4L, snap3.totalEvictedLines)
        assertNull(reconcileTerminalSelectionSnapshot(shifted, snap3))

        // Detached scrollback offset decreases by exact evicted delta to stay locked on the same historical line.
        assertEquals(
            85f,
            adjustDetachedScrollbackOffsetForEviction(
                scrollbackOffsetLines = 100f,
                isPinnedToBottom = false,
                previousEvictedLines = 50L,
                currentEvictedLines = 65L,
                maxScrollLines = 5000f,
            ),
            0.001f,
        )
        // Clamps to 0 when scrolled line itself is evicted; leaves pinned-to-bottom untouched.
        assertEquals(
            0f,
            adjustDetachedScrollbackOffsetForEviction(
                scrollbackOffsetLines = 5f,
                isPinnedToBottom = false,
                previousEvictedLines = 50L,
                currentEvictedLines = 65L,
                maxScrollLines = 5000f,
            ),
            0.001f,
        )
        assertEquals(
            100f,
            adjustDetachedScrollbackOffsetForEviction(
                scrollbackOffsetLines = 100f,
                isPinnedToBottom = true,
                previousEvictedLines = 50L,
                currentEvictedLines = 65L,
                maxScrollLines = 5000f,
            ),
            0.001f,
        )
    }

    @Test
    fun terminalInPlaceOverwriteEscResetAndOffScreenEvictionClearOrAnchorDeterministically() {
        val buf = AnsiVtBuffer(initialCols = 20, initialRows = 2, maxScrollbackLines = 4)
        buf.feedText("L1\r\nL2\r\nL3\r\nL4\r\nL5\r\nOLD")
        fun capture() = TerminalViewportSnapshot(
            scrollbackLines = List(buf.scrollbackLineCount) { buf.scrollbackLine(it) },
            screenLines = List(buf.rows) { r -> List(buf.cols) { c -> buf.cellAt(r, c) } },
            isAlternateScreen = buf.isAlternateScreen,
            totalEvictedLines = buf.totalEvictedLines,
            resetGeneration = buf.resetGeneration,
        )

        val snap1 = capture()
        val activeRowIdx = snap1.scrollbackLines.size + 1
        val sel = TerminalLineSelectionSnapshot(activeRowIdx, snap1.totalEvictedLines + activeRowIdx, "OLD", false, snap1.resetGeneration)
        assertNotNull(reconcileTerminalSelectionSnapshot(sel, snap1))

        // In-place \r overwrite mutates the selected line -> selection clears immediately.
        buf.feedText("\rNEW")
        val afterCr = capture()
        assertEquals(snap1.totalEvictedLines, afterCr.totalEvictedLines)
        assertEquals(snap1.resetGeneration, afterCr.resetGeneration)
        assertNull(reconcileTerminalSelectionSnapshot(sel, afterCr))

        // Saved scroll state reconciles off-screen eviction idempotently and resets cleanly on ESC c.
        val savedScroll = TerminalScrollState(scrollbackOffsetLines = 10f, isPinnedToBottom = false, lastObservedEvictedLines = afterCr.totalEvictedLines, lastObservedResetGeneration = afterCr.resetGeneration)
        buf.feedText("\r\nL6\r\nL7\r\n")
        val afterOffscreenEvict = capture()
        val delta = afterOffscreenEvict.totalEvictedLines - afterCr.totalEvictedLines
        assertTrue(delta > 0L)
        val restoredOffscreen = reconcileTerminalScrollStateForViewport(savedScroll, afterOffscreenEvict)
        assertEquals((10f - delta.toFloat()).coerceAtLeast(0f), restoredOffscreen.scrollbackOffsetLines, 0.01f)
        assertEquals(afterOffscreenEvict.totalEvictedLines, restoredOffscreen.lastObservedEvictedLines)
        assertEquals(restoredOffscreen, reconcileTerminalScrollStateForViewport(restoredOffscreen, afterOffscreenEvict))

        // ESC c full reset bumps monotonic resetGeneration, clears selection & resets detached scroll to pinned-bottom.
        val prevResetGen = buf.resetGeneration
        buf.feedText("\u001BcL2")
        val afterReset = capture()
        assertEquals(prevResetGen + 1L, afterReset.resetGeneration)
        assertEquals(0L, afterReset.totalEvictedLines)
        assertNull(reconcileTerminalSelectionSnapshot(TerminalLineSelectionSnapshot(0, 0L, "L2", false, prevResetGen), afterReset))
        val resetScroll = reconcileTerminalScrollStateForViewport(restoredOffscreen, afterReset)
        assertTrue(resetScroll.isPinnedToBottom)
        assertEquals(0f, resetScroll.scrollbackOffsetLines, 0.01f)
    }

    @Test
    fun terminalSessionStorePersistsLineSelectionInScrollStateAndClearsOnReconnect() = runTest {
        val sockets = ArrayList<WebSocket>()
        repeat(2) {
            server.enqueue(
                MockResponse().withWebSocketUpgrade(
                    object : WebSocketListener() {
                        override fun onOpen(webSocket: WebSocket, response: Response) {
                            sockets += webSocket
                            webSocket.send("""{"type":"ready"}""")
                            webSocket.send("HELLO\r\n".toByteArray(StandardCharsets.UTF_8).toByteString())
                        }
                    },
                ),
            )
        }
        val store = TerminalSessionStore(TerminalSessionClient(httpClient), StandardTestDispatcher(testScheduler))
        store.ensureConnected("env-1", 40, 12)
        val live = store.state.first { it.isConnected && it.screenSnapshot.firstOrNull()?.take(5)?.joinToString("") { c -> c.text } == "HELLO" }
        val sel = TerminalLineSelectionSnapshot(0, live.viewportSnapshot.totalEvictedLines, "HELLO", false, live.viewportSnapshot.resetGeneration)
        store.updateLineSelection("env-1", live.sessionGeneration, sel)
        assertEquals(sel, store.state.value.selectedLine)
        store.updateScrollState("env-1", live.sessionGeneration, 3f, false)
        assertEquals(sel, store.state.value.selectedLine)
        assertEquals(3f, store.scrollStateFor("env-1", live.sessionGeneration).scrollbackOffsetLines, 0.01f)
        store.connect("env-1", 40, 12)
        val reconnected = store.state.first { it.sessionGeneration > live.sessionGeneration && it.isConnected }
        assertNull(reconnected.selectedLine)
        assertEquals(0f, store.scrollStateFor("env-1", reconnected.sessionGeneration).scrollbackOffsetLines, 0.01f)
        sockets.forEach { it.close(1000, "done") }
        store.close()
    }

    @Test
    fun terminalSelectionDoesNotResurrectAcrossCrBbbToCrAaaAndStaleSessionGenerationOutputIsDropped() = runTest {
        val sockets = ArrayList<WebSocket>()
        repeat(2) { idx ->
            server.enqueue(
                MockResponse().withWebSocketUpgrade(
                    object : WebSocketListener() {
                        override fun onOpen(webSocket: WebSocket, response: Response) {
                            sockets += webSocket
                            webSocket.send("""{"type":"ready"}""")
                            val payload = if (idx == 0) "AAA" else "NEW-SESSION"
                            webSocket.send(payload.toByteArray(StandardCharsets.UTF_8).toByteString())
                        }
                    },
                ),
            )
        }
        val store = TerminalSessionStore(TerminalSessionClient(httpClient), StandardTestDispatcher(testScheduler))
        store.connect("env-1", 20, 4)
        val s1 = store.state.first { it.isConnected && it.screenSnapshot.firstOrNull()?.take(3)?.joinToString("") { c -> c.text } == "AAA" }
        val sel = TerminalLineSelectionSnapshot(0, s1.viewportSnapshot.totalEvictedLines, "AAA", false, s1.viewportSnapshot.resetGeneration)
        store.updateLineSelection("env-1", s1.sessionGeneration, sel)
        assertEquals(sel, store.state.value.selectedLine)

        // Rapid \rBBB -> \rAAA mutation must permanently clear store-driven selectedLine without resurrection.
        sockets[0].send("\rBBB".toByteArray(StandardCharsets.UTF_8).toByteString())
        val afterBbb = store.state.first { it.screenSnapshot.firstOrNull()?.take(3)?.joinToString("") { c -> c.text } == "BBB" }
        assertNull(afterBbb.selectedLine)
        sockets[0].send("\rAAA".toByteArray(StandardCharsets.UTF_8).toByteString())
        val afterAaa = store.state.first { it.revision > afterBbb.revision && it.screenSnapshot.firstOrNull()?.take(3)?.joinToString("") { c -> c.text } == "AAA" }
        assertNull(afterAaa.selectedLine)

        // Reconnect increments sessionGeneration; stale frames tagged with s1.sessionGeneration are dropped.
        store.connect("env-2", 20, 4)
        val s2 = store.state.first { it.sessionGeneration > s1.sessionGeneration && it.isConnected && it.screenSnapshot.firstOrNull()?.take(11)?.joinToString("") { c -> c.text } == "NEW-SESSION" }
        store.handleInboundEvent(TerminalInboundEvent.OutputBytes("STALE".toByteArray(StandardCharsets.UTF_8)), expectedSessionGen = s1.sessionGeneration)
        store.handleInboundEvent(TerminalInboundEvent.Exit(9), expectedSessionGen = s1.sessionGeneration)
        store.handleInboundEvent(TerminalInboundEvent.Error("stale-err"), expectedSessionGen = s1.sessionGeneration)
        assertEquals(s2.revision, store.state.value.revision)
        assertEquals("NEW-SESSION", store.state.value.screenSnapshot.first().take(11).joinToString("") { it.text })
        assertTrue(store.state.value.isConnected)
        assertNull(store.state.value.exitCode)
        assertNull(store.state.value.errorMessage)
        sockets.forEach { it.close(1000, "done") }
        store.close()
    }

    @Test
    fun filePreviewStorePersistsPdfViewportSizeAndRescalesPanOffsetAcrossRemounts() {
        val previewStore = FilePreviewStore(cloudSpaceBytesLoader = { null }, environmentBytesLoader = { _, _ -> null }, mediaBytesLoader = { null })
        previewStore.updateViewportState("doc-1", pdfScale = 2.5f, pdfOffsetXPx = 100f, pdfOffsetYPx = -80f, viewportWidthPx = 400f, viewportHeightPx = 700f)
        val docked = previewStore.viewportStateFor("doc-1")
        assertEquals(400f, docked.viewportWidthPx, 0.01f); assertEquals(700f, docked.viewportHeightPx, 0.01f)
        val fullOff = clampPdfPanOffsetOnResize(Offset(docked.pdfOffsetXPx, docked.pdfOffsetYPx), docked.pdfScale, IntSize(docked.viewportWidthPx.toInt(), docked.viewportHeightPx.toInt()), IntSize(1000, 800))
        assertEquals(250f, fullOff.x, 0.01f); assertEquals(-80f * (800f / 700f), fullOff.y, 0.05f)
        previewStore.updateViewportState("doc-1", pdfOffsetXPx = fullOff.x, pdfOffsetYPx = fullOff.y, viewportWidthPx = 1000f, viewportHeightPx = 800f)
        val fullState = previewStore.viewportStateFor("doc-1")
        val compactOff = clampPdfPanOffsetOnResize(Offset(fullState.pdfOffsetXPx, fullState.pdfOffsetYPx), fullState.pdfScale, IntSize(fullState.viewportWidthPx.toInt(), fullState.viewportHeightPx.toInt()), IntSize(300, 500))
        assertEquals(75f, compactOff.x, 0.01f); assertEquals(-80f * (500f / 700f), compactOff.y, 0.05f)
        previewStore.clearViewportState("doc-1")
        assertEquals(0f, previewStore.viewportStateFor("doc-1").viewportWidthPx, 0.01f)
        previewStore.close()
    }

    @Test
    fun terminalCombiningMarksAttachToPrecedingCellAndOrderedFramePublishPreventsStaleResizeOverwrite() = runTest {
        val vt = AnsiVtBuffer(initialCols = 16, initialRows = 3)
        // UTF-8 bytes for e + U+0301 + BS + X must yield "X" (not "eX").
        vt.feedBytes(byteArrayOf(0x65, 0xCC.toByte(), 0x81.toByte(), 0x08, 0x58))
        assertEquals("X", vt.lineText(0))
        assertEquals(1, vt.cursorCol)
        vt.reset()
        vt.feedText("e\u0301 \u2764\uFE0F\bZ\r\n中\u0301\r\n\u0301A")
        assertEquals("e\u0301 Z", vt.lineText(0))
        assertEquals("e\u0301", vt.cellAt(0, 0).text)
        assertEquals("\u0301", vt.cellAt(0, 0).combiningMarks)
        assertEquals("中\u0301", vt.cellAt(1, 0).text)
        assertTrue(vt.cellAt(1, 1).isWideContinuation)
        assertEquals("A", vt.lineText(2))
        assertEquals(1, vt.cursorCol)

        val resizeFrames = java.util.concurrent.CopyOnWriteArrayList<String>()
        val firstResizeSeen = CompletableDeferred<String>()
        val socketRef = CompletableDeferred<WebSocket>()
        server.enqueue(
            MockResponse().withWebSocketUpgrade(
                object : WebSocketListener() {
                    override fun onOpen(webSocket: WebSocket, response: Response) {
                        socketRef.complete(webSocket)
                        webSocket.send("""{"type":"ready"}""")
                    }
                    override fun onMessage(webSocket: WebSocket, text: String) {
                        resizeFrames.add(text)
                        if (text.contains("\"cols\":100")) firstResizeSeen.complete(text)
                    }
                },
            ),
        )
        val store = TerminalSessionStore(TerminalSessionClient(httpClient), StandardTestDispatcher(testScheduler))
        store.connect("env-race", 40, 12)
        store.state.first { it.isConnected }
        val staleResize = store.captureResizeSnapshot(100, 30)!!
        store.handleInboundEvent(TerminalInboundEvent.OutputBytes("prompt$ ".toByteArray(StandardCharsets.UTF_8)))
        val afterOutput = store.state.value
        assertEquals("prompt$ ", afterOutput.screenSnapshot[0].take(8).joinToString("") { it.text })
        assertEquals(100, afterOutput.cols); assertEquals(30, afterOutput.rows)
        store.publishResizeSnapshot(staleResize)
        assertEquals("prompt$ ", store.state.value.screenSnapshot[0].take(8).joinToString("") { it.text })
        assertEquals(afterOutput.frameSequence, store.state.value.frameSequence)
        assertTrue(firstResizeSeen.await().contains("\"rows\":30"))
        val olderResize = store.captureResizeSnapshot(90, 25)!!
        store.resize(120, 40)
        store.publishResizeSnapshot(olderResize)
        assertEquals(120, store.state.value.cols); assertEquals(40, store.state.value.rows)
        socketRef.await().close(1000, "done")
        store.close()
    }

    private fun jsonResponse(body: String, code: Int = 200): MockResponse =
        MockResponse().setResponseCode(code).setHeader("Content-Type", "application/json").setBody(body)
}
