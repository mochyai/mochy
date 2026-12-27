package com.mochy.android.stores

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.workspace.FilePreviewKind
import com.mochy.android.domain.workspace.MediaPathRules
import com.mochy.android.transport.local.DraftPersistence
import com.mochy.android.transport.local.FakeSharedPreferences
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class FilePreviewAndDraftStoreTest {

    @Test
    fun filePreviewStoreCapsTextAt512KbAndDropsRawBytesWhenTruncated() = runTest {
        val oversized = ByteArray(MediaPathRules.MAX_TEXT_PREVIEW_BYTES + 256) { 'a'.code.toByte() }
        val store = FilePreviewStore(
            cloudSpaceBytesLoader = { oversized },
            environmentBytesLoader = { _, _ -> null },
            mediaBytesLoader = { null },
            dispatcher = StandardTestDispatcher(testScheduler),
        )
        try {
            store.load(
                FilePreviewRequest(
                    entryId = "big-log",
                    fileName = "server.log",
                    path = "Logs/server.log",
                    origin = FilePreviewOrigin.CLOUD_SPACE,
                ),
            ).join()

            val ui = store.state.value
            assertFalse(ui.isLoading)
            assertEquals(FilePreviewKind.TEXT, ui.kind)
            assertTrue(ui.isTruncated)
            assertEquals("UTF-8", ui.encoding)
            assertEquals(MediaPathRules.MAX_TEXT_PREVIEW_BYTES, ui.textContent?.length)
            assertEquals(oversized.size.toLong(), ui.sizeBytes)
            assertNull(ui.binaryBytes)
            assertNull(ui.errorMessage)
        } finally {
            store.close()
        }
    }

    @Test
    fun filePreviewStoreRoutesOriginsAndCapsBinaryPreviews() = runTest {
        val smallPng = byteArrayOf(1, 2, 3, 4)
        val envText = "# Env".toByteArray()
        val store = FilePreviewStore(
            cloudSpaceBytesLoader = { null },
            environmentBytesLoader = { envId, path ->
                if (envId == "env-1" && path == "/README.md") envText else null
            },
            mediaBytesLoader = { smallPng },
            dispatcher = StandardTestDispatcher(testScheduler),
            maxBinaryBytes = 3,
        )
        try {
            store.load(
                FilePreviewRequest(
                    entryId = "env-md",
                    fileName = "README.md",
                    path = "/README.md",
                    origin = FilePreviewOrigin.ENVIRONMENT,
                    environmentId = "env-1",
                ),
            ).join()
            assertEquals(FilePreviewKind.MARKDOWN, store.state.value.kind)
            assertEquals("# Env", store.state.value.textContent)
            assertArrayEquals(envText, store.state.value.binaryBytes)

            store.load(
                FilePreviewRequest(
                    entryId = "att-img",
                    fileName = "photo.png",
                    path = "attachments/photo.png",
                    origin = FilePreviewOrigin.ATTACHMENT,
                ),
            ).join()
            assertEquals(FilePreviewKind.IMAGE, store.state.value.kind)
            assertTrue(store.state.value.isTruncated)
            assertNull(store.state.value.binaryBytes)
            assertNotNull(store.state.value.errorMessage)
        } finally {
            store.close()
        }
    }

    @Test
    fun draftStoreDebouncesPersistenceWritesAndPreservesMetadataAcrossLoads() = runTest {
        val prefs = FakeSharedPreferences()
        val persistence = DraftPersistence(prefs)
        val scope = ServerIdentityScope("srv-1", "u-1")
        val store = DraftStore(
            draftPersistence = persistence,
            clockMs = { 1_700_000_000_000L },
            dispatcher = StandardTestDispatcher(testScheduler),
            persistDebounceMs = 250L,
        )
        try {
            store.loadDraft(scope, "br-1")
            store.setResponder(modelId = "model-x", agentId = "agent-y")
            store.setThinkingLevel("high")
            store.setEnvironment("env-1")
            store.setQuote("quoted text")
            store.appendSpaceReference("space:/Documents/spec.md")

            store.updateText("h")
            store.updateText("he")
            store.updateText("hello")
            testScheduler.advanceTimeBy(200L)
            testScheduler.runCurrent()
            // Debounce window not elapsed yet.
            assertNull(persistence.loadDraft(scope, "br-1"))

            testScheduler.advanceTimeBy(50L)
            testScheduler.runCurrent()
            assertEquals("hello", persistence.loadDraft(scope, "br-1")?.text)

            // Switching branches and returning preserves in-memory metadata.
            store.loadDraft(scope, "br-2")
            assertNull(store.state.value.selectedModelId)
            assertTrue(store.state.value.quotedSpaceRefs.isEmpty())

            store.loadDraft(scope, "br-1")
            assertEquals("hello", store.state.value.text)
            assertEquals("model-x", store.state.value.selectedModelId)
            assertEquals("agent-y", store.state.value.selectedAgentId)
            assertEquals("high", store.state.value.thinkingLevel)
            assertEquals("env-1", store.state.value.selectedEnvironmentId)
            assertEquals("quoted text", store.state.value.quotedMessagePreview)
            assertEquals(listOf("space:/Documents/spec.md"), store.state.value.quotedSpaceRefs)

            // Explicit flush writes immediately without waiting for debounce.
            store.updateText("hello world")
            store.flush()
            assertEquals("hello world", persistence.loadDraft(scope, "br-1")?.text)

            store.clearActiveDraft(scope)
            assertNull(persistence.loadDraft(scope, "br-1"))
            assertNull(store.state.value.quotedMessagePreview)
            assertTrue(store.state.value.quotedSpaceRefs.isEmpty())
        } finally {
            store.close()
        }
    }
}
