package com.mochy.android.shared.workspace

import com.mochy.android.domain.chat.ToolCallStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class WorkspaceOverlayStackTest {

    private val fileEntry = WorkspaceOverlayEntry.FilePreview(
        entryId = "file-1",
        fileName = "README.md",
        path = "Documents/README.md",
        source = FilePreviewSource.CLOUD_SPACE,
    )

    private val toolEntry = WorkspaceOverlayEntry.ToolSource(
        entryId = "tool-1",
        toolCallId = "call-1",
        toolName = "read_file",
        status = ToolCallStatus.SUCCEEDED,
        argumentsJson = """{"path":"README.md"}""",
        outputText = "ok",
    )

    private val attachmentEntry = WorkspaceOverlayEntry.FilePreview(
        entryId = "att-1",
        fileName = "diagram.png",
        path = "u/owner/diagram.png",
        source = FilePreviewSource.ATTACHMENT,
    )

    @Test
    fun emptyStackInvariantsAndPopNoOp() {
        val empty = WorkspaceOverlayStack()
        assertTrue(empty.isEmpty)
        assertFalse(empty.isNotEmpty)
        assertEquals(0, empty.size)
        assertNull(empty.top)
        assertEquals(empty, empty.pop())
        assertEquals(empty, empty.clear())
    }

    @Test
    fun pushAndPopFollowStrictLifoOrderAndPreserveImmutability() {
        val s0 = WorkspaceOverlayStack()
        val s1 = s0.push(toolEntry)
        val s2 = s1.push(fileEntry)
        val s3 = s2.push(attachmentEntry)

        assertEquals(0, s0.size)
        assertEquals(3, s3.size)
        assertTrue(s3.isNotEmpty)
        assertEquals(attachmentEntry, s3.top)

        val popped1 = s3.pop()
        assertEquals(2, popped1.size)
        assertEquals(fileEntry, popped1.top)

        val popped2 = popped1.pop()
        assertEquals(1, popped2.size)
        assertEquals(toolEntry, popped2.top)

        val popped3 = popped2.pop()
        assertTrue(popped3.isEmpty)
        assertNull(popped3.top)
    }

    @Test
    fun replaceTopReplacesOnlyTopOrInsertsWhenEmpty() {
        val onEmpty = WorkspaceOverlayStack().replaceTop(fileEntry)
        assertEquals(listOf(fileEntry), onEmpty.entries)

        val stacked = WorkspaceOverlayStack().push(toolEntry).push(fileEntry)
        val replaced = stacked.replaceTop(attachmentEntry)
        assertEquals(listOf(toolEntry, attachmentEntry), replaced.entries)
        assertEquals(attachmentEntry, replaced.top)
    }

    @Test
    fun clearEmptiesEntireStack() {
        val stacked = WorkspaceOverlayStack()
            .push(toolEntry)
            .push(fileEntry)
            .push(attachmentEntry)
        val cleared = stacked.clear()
        assertTrue(cleared.isEmpty)
        assertEquals(0, cleared.size)
        assertNull(cleared.top)
        assertEquals(3, stacked.size)
    }
}
