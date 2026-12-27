package com.mochy.android.features.chat

import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import com.mochy.android.designsystem.materials.MochyElevationTier
import com.mochy.android.designsystem.materials.resolveMaskedOuterShadowLayers
import com.mochy.android.designsystem.materials.usesInteriorMaskedOuterShadow
import com.mochy.android.designsystem.tokens.AccentPreset
import com.mochy.android.designsystem.tokens.MochyPalette
import com.mochy.android.designsystem.tokens.MochyTypography
import com.mochy.android.domain.chat.ChatMessage
import com.mochy.android.domain.chat.MessagePart
import com.mochy.android.domain.chat.MessageRole
import com.mochy.android.domain.chat.SiblingForkIndex
import com.mochy.android.domain.chat.ToolCallStatus
import com.mochy.android.domain.session.ModelCatalogEntry
import com.mochy.android.domain.session.WorkMode
import com.mochy.android.features.chat.composer.applyGrooveDragDelta
import com.mochy.android.features.chat.composer.formatCompactTokenCount
import com.mochy.android.features.chat.composer.formatContextFootnoteAccessibilityLabel
import com.mochy.android.features.chat.composer.resolveContextUsageMeterState
import com.mochy.android.features.chat.composer.resolveGrooveDragTargetMode
import com.mochy.android.features.chat.transcript.MessageMenuAction
import com.mochy.android.features.chat.transcript.MessageMenuAnchor
import com.mochy.android.features.chat.transcript.TranscriptDisplayEntry
import com.mochy.android.features.chat.transcript.TranscriptOverlayController
import com.mochy.android.features.chat.transcript.projectTranscriptEntries
import com.mochy.android.features.chat.transcript.resolveEntrySiblingForkIndex
import com.mochy.android.features.chat.transcript.resolveProjectedMenuToolCallId
import com.mochy.android.shared.markdown.MarkdownInline
import com.mochy.android.shared.markdown.buildMarkdownInlineAnnotatedString
import com.mochy.android.shared.markdown.resolveMarkdownHeadingStyle
import com.mochy.android.shared.navigation.shouldShowMasterNavSelectedLabel
import com.mochy.android.stores.DraftUiState
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class TranscriptAndComposerParityTest {

    @Test
    fun `projectTranscriptEntries separates mixed tools and coalesces same-family file tools by default`() {
        val thinking = MessagePart.Thinking(id = "th1", text = "Inspecting workspace")
        val readA = MessagePart.ToolUse("c1", "read_file", """{"path":"a.kt"}""", ToolCallStatus.SUCCEEDED)
        val readB = MessagePart.ToolUse("c2", "read_file", """{"path":"b.kt"}""", ToolCallStatus.SUCCEEDED)
        val exec = MessagePart.ToolUse("c3", "run_command", """{"command":"ls"}""", ToolCallStatus.SUCCEEDED)
        val fileRef = MessagePart.FileReference(id = "f1", name = "out.md", path = "/out.md")
        val img = MessagePart.ImageAttachment(id = "i1", ref = "k1")

        val source = ChatMessage(
            id = "a1",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_000_000L,
            parts = listOf(
                thinking,
                MessagePart.Text("Let me inspect first."),
                readA,
                readB,
                exec,
                MessagePart.Text("All done."),
                fileRef,
                img,
            ),
        )

        val entries = projectTranscriptEntries(messages = listOf(source), hideTimestamp = true, mergeToolCalls = false)
        val rows = entries.filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(4, rows.size)

        // 1. Opening text bubble keeps thinking and sender header, tight gap before tool bubble.
        assertTrue(rows[0].showSenderHeader)
        assertFalse(rows[0].isToolOnlyBubble)
        assertTrue(rows[0].followedByToolBubble)
        assertFalse(rows[0].isFinalSourceSegment)
        assertEquals(source, rows[0].sourceMessage)
        assertEquals(listOf(thinking), rows[0].message.parts.filterIsInstance<MessagePart.Thinking>())
        assertEquals("Let me inspect first.", rows[0].message.plainText)
        assertTrue(rows[0].message.toolCalls.isEmpty())

        // 2. Consecutive read_file calls coalesce into one friendly file-group tool bubble.
        assertEquals("a1#tool:c1", rows[1].message.id)
        assertFalse(rows[1].showSenderHeader)
        assertTrue(rows[1].isToolOnlyBubble)
        assertTrue(rows[1].followedByToolBubble)
        assertFalse(rows[1].isFinalSourceSegment)
        assertEquals(listOf(readA, readB), rows[1].message.toolCalls)
        assertEquals(source, rows[1].sourceMessage)

        // 3. Mixed exec command stays a separate compact tool bubble.
        assertEquals("a1#tool:c3", rows[2].message.id)
        assertFalse(rows[2].showSenderHeader)
        assertTrue(rows[2].isToolOnlyBubble)
        assertFalse(rows[2].followedByToolBubble)
        assertFalse(rows[2].isFinalSourceSegment)
        assertEquals(listOf(exec), rows[2].message.toolCalls)
        assertEquals(source, rows[2].sourceMessage)

        // 4. Final text bubble carries trailing fileRef & image attachment and targets sourceMessage.
        assertFalse(rows[3].showSenderHeader)
        assertFalse(rows[3].isToolOnlyBubble)
        assertFalse(rows[3].followedByToolBubble)
        assertTrue(rows[3].isFinalSourceSegment)
        assertEquals("All done.", rows[3].message.plainText)
        assertEquals(listOf(fileRef), rows[3].message.parts.filterIsInstance<MessagePart.FileReference>())
        assertEquals(listOf(img), rows[3].message.parts.filterIsInstance<MessagePart.ImageAttachment>())
        assertEquals(source, rows[3].sourceMessage)
    }

    @Test
    fun `projectTranscriptEntries coalesces same-family file tools across server turns and merges when mergeToolCalls is true`() {
        val mRead1 = ChatMessage(
            id = "m1",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_000_000L,
            parts = listOf(MessagePart.ToolUse("t1", "read_file", """{"path":"a.kt"}""", ToolCallStatus.SUCCEEDED)),
        )
        val out1 = ChatMessage(
            id = "o1",
            role = MessageRole.TOOL,
            createdAtMs = 1_001_000L,
            parts = listOf(MessagePart.ToolOutput(toolCallId = "t1", content = "ok")),
        )
        val mRead2 = ChatMessage(
            id = "m2",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_002_000L,
            parts = listOf(MessagePart.ToolUse("t2", "read_file", """{"path":"b.kt"}""", ToolCallStatus.SUCCEEDED)),
        )
        val mExec = ChatMessage(
            id = "m3",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_003_000L,
            parts = listOf(MessagePart.ToolUse("t3", "exec_command", """{"command":"pwd"}""", ToolCallStatus.SUCCEEDED)),
        )
        val mFinal = ChatMessage(
            id = "m4",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_004_000L,
            parts = listOf(MessagePart.Text("Finished checks.")),
        )
        val input = listOf(mRead1, out1, mRead2, mExec, mFinal)

        // Separated mode (default): [read1+read2], [exec], [final text]
        val separated = projectTranscriptEntries(input, hideTimestamp = true, mergeToolCalls = false)
            .filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(3, separated.size)
        assertEquals(2, separated[0].message.toolCalls.size)
        assertTrue(separated[0].showSenderHeader)
        assertTrue(separated[0].followedByToolBubble)
        assertEquals(1, separated[1].message.toolCalls.size)
        assertFalse(separated[1].showSenderHeader)
        assertEquals("Finished checks.", separated[2].message.plainText)
        assertEquals(mFinal, separated[2].sourceMessage)
        assertTrue(separated[2].isFinalSourceSegment)

        // Merged mode: single combined outer bubble containing all 3 tool calls + final text.
        val merged = projectTranscriptEntries(input, hideTimestamp = true, mergeToolCalls = true)
            .filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(1, merged.size)
        assertTrue(merged[0].showSenderHeader)
        assertEquals(3, merged[0].message.toolCalls.size)
        assertEquals("Finished checks.", merged[0].message.plainText)
        assertEquals(mFinal, merged[0].sourceMessage)
        assertTrue(merged[0].isFinalSourceSegment)
    }

    @Test
    fun `projectTranscriptEntries breaks tool grouping across speaker change, time separator, and TodoWrite`() {
        val m1 = ChatMessage(
            id = "m1",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_000_000L,
            parts = listOf(MessagePart.ToolUse("t1", "edit_file", """{"path":"a.kt"}""", ToolCallStatus.SUCCEEDED)),
        )
        val mTodo = ChatMessage(
            id = "m2",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_005_000L,
            parts = listOf(MessagePart.ToolUse("t2", "TodoWrite", """{}""", ToolCallStatus.SUCCEEDED)),
        )
        val m3 = ChatMessage(
            id = "m3",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_010_000L,
            parts = listOf(MessagePart.Text("Plan updated.")),
        )
        val m4 = ChatMessage(
            id = "m4",
            role = MessageRole.ASSISTANT,
            agentId = "ag2",
            modelId = "m2",
            createdAtMs = 1_012_000L,
            parts = listOf(MessagePart.ToolUse("t4", "edit_file", """{"path":"b.kt"}""", ToolCallStatus.SUCCEEDED)),
        )

        val merged = projectTranscriptEntries(listOf(m1, mTodo, m3, m4), hideTimestamp = true, mergeToolCalls = true)
            .filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(4, merged.size)
        assertTrue(merged[0].showSenderHeader)
        assertFalse(merged[1].showSenderHeader)
        assertFalse(merged[2].showSenderHeader)
        assertTrue(merged[3].showSenderHeader)
    }

    @Test
    fun `formatCompactTokenCount and ContextFootnote accessibility label align with Web ContextFootnote`() {
        assertEquals("850", formatCompactTokenCount(850L))
        assertEquals("1.5k", formatCompactTokenCount(1_500L))
        assertEquals("10k", formatCompactTokenCount(10_000L))
        assertEquals("21.1k", formatCompactTokenCount(21_100L))
        assertEquals("200k", formatCompactTokenCount(200_000L))
        assertEquals("1.25M", formatCompactTokenCount(1_250_000L))

        assertEquals(
            "上下文已用 21.1k / 200k（11%），缓存命中 78%",
            formatContextFootnoteAccessibilityLabel(21_100L, 200_000L, 0.78f),
        )
        assertEquals(
            "上下文已用 21.1k / 200k（11%）",
            formatContextFootnoteAccessibilityLabel(21_100L, 200_000L, null),
        )
        assertEquals(
            "上下文已用 15k，缓存命中 50%",
            formatContextFootnoteAccessibilityLabel(15_000L, null, 0.50f),
        )
    }

    @Test
    fun `resolveGrooveDragTargetMode switches only when dragged past threshold toward exposed slot`() {
        assertEquals(WorkMode.CHAT, resolveGrooveDragTargetMode(WorkMode.AGENT, dragOffsetPx = 15f, thresholdPx = 12f))
        assertNull(resolveGrooveDragTargetMode(WorkMode.AGENT, dragOffsetPx = 10f, thresholdPx = 12f))
        assertNull(resolveGrooveDragTargetMode(WorkMode.AGENT, dragOffsetPx = -20f, thresholdPx = 12f))

        assertEquals(WorkMode.AGENT, resolveGrooveDragTargetMode(WorkMode.CHAT, dragOffsetPx = -15f, thresholdPx = 12f))
        assertNull(resolveGrooveDragTargetMode(WorkMode.CHAT, dragOffsetPx = -12f, thresholdPx = 12f))
        assertNull(resolveGrooveDragTargetMode(WorkMode.CHAT, dragOffsetPx = 20f, thresholdPx = 12f))
    }

    @Test
    fun `MochyElevation routes all translucent host tiers through interior-masked outer shadows`() {
        val maskedTiers = listOf(
            MochyElevationTier.Bubble,
            MochyElevationTier.Elev0,
            MochyElevationTier.Card,
            MochyElevationTier.Elev1,
            MochyElevationTier.Elev2,
            MochyElevationTier.Notice,
            MochyElevationTier.Contact,
            MochyElevationTier.Thumb,
        )
        val unmaskedTiers = listOf(
            MochyElevationTier.Peek,
            MochyElevationTier.Well,
        )

        maskedTiers.forEach { tier ->
            assertTrue("Expected masked outer shadow for $tier", usesInteriorMaskedOuterShadow(tier))
            val light = resolveMaskedOuterShadowLayers(tier, isDark = false)
            val dark = resolveMaskedOuterShadowLayers(tier, isDark = true)
            assertTrue("Expected 3..4 layers for $tier", light.size in 3..4)
            assertEquals(light.size, dark.size)
            light.zip(dark).forEach { (l, d) ->
                assertTrue(l.spreadDp > 0f && l.alpha > 0f)
                assertTrue(d.alpha >= l.alpha)
            }
        }
        unmaskedTiers.forEach { tier ->
            assertFalse("Unexpected masked outer shadow for $tier", usesInteriorMaskedOuterShadow(tier))
            assertTrue(resolveMaskedOuterShadowLayers(tier, isDark = false).isEmpty())
        }
    }

    @Test
    fun `projectTranscriptEntries preserves sourceMessageIds and resolves fork switcher for tool-only fork children`() {
        val forkChildTool = ChatMessage(
            id = "fork_child_tool",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_000_000L,
            parts = listOf(MessagePart.ToolUse("t1", "read_file", """{"path":"a.kt"}""", ToolCallStatus.SUCCEEDED)),
        )
        val secondReadTool = ChatMessage(
            id = "second_read",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_001_000L,
            parts = listOf(MessagePart.ToolUse("t2", "read_file", """{"path":"b.kt"}""", ToolCallStatus.SUCCEEDED)),
        )
        val finalText = ChatMessage(
            id = "final_text",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_002_000L,
            parts = listOf(MessagePart.Text("Summary ready.")),
        )
        val forkInfo = SiblingForkIndex(
            parentId = "user_root",
            currentOneBased = 1,
            totalSiblings = 2,
            siblingIds = listOf("b1", "b2"),
            prevSiblingId = null,
            nextSiblingId = "b2",
        )
        val switchers = mapOf("fork_child_tool" to forkInfo)

        // Default mode: coalesced friendly file-tool group preserves both IDs and resolves forkInfo.
        val defaultRows = projectTranscriptEntries(
            messages = listOf(forkChildTool, secondReadTool, finalText),
            hideTimestamp = true,
            mergeToolCalls = false,
        ).filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(2, defaultRows.size)
        assertEquals(listOf("fork_child_tool", "second_read"), defaultRows[0].sourceMessageIds)
        assertEquals(forkInfo, resolveEntrySiblingForkIndex(defaultRows[0], switchers))
        assertNull(resolveEntrySiblingForkIndex(defaultRows[1], switchers))

        // Merged mode: merged tool+text row preserves all 3 IDs and resolves forkInfo on the first constituent ID.
        val mergedRows = projectTranscriptEntries(
            messages = listOf(forkChildTool, secondReadTool, finalText),
            hideTimestamp = true,
            mergeToolCalls = true,
        ).filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(1, mergedRows.size)
        assertEquals(listOf("fork_child_tool", "second_read", "final_text"), mergedRows[0].sourceMessageIds)
        assertEquals(forkInfo, resolveEntrySiblingForkIndex(mergedRows[0], switchers))
    }

    @Test
    fun `long-pressing second separated tool bubble opens second tool source instead of first`() {
        val firstTool = MessagePart.ToolUse("c1", "read_file", """{"path":"a.kt"}""", ToolCallStatus.SUCCEEDED)
        val secondTool = MessagePart.ToolUse("c2", "run_command", """{"command":"ls"}""", ToolCallStatus.SUCCEEDED)
        val source = ChatMessage(
            id = "a1",
            role = MessageRole.ASSISTANT,
            agentId = "ag1",
            modelId = "m1",
            createdAtMs = 1_000_000L,
            parts = listOf(firstTool, secondTool, MessagePart.Text("Done.")),
        )

        val rows = projectTranscriptEntries(listOf(source), hideTimestamp = true, mergeToolCalls = false)
            .filterIsInstance<TranscriptDisplayEntry.MessageRow>()
        assertEquals(3, rows.size)
        assertEquals("c1", resolveProjectedMenuToolCallId(rows[0]))
        assertEquals("c2", resolveProjectedMenuToolCallId(rows[1]))
        assertNull(resolveProjectedMenuToolCallId(rows[2]))

        val controller = TranscriptOverlayController()
        var dispatchedToolId: String? = null
        controller.onMenuActionHandler = { msg, action, toolCallId ->
            assertEquals(source, msg)
            assertEquals(MessageMenuAction.OPEN_TOOL_SOURCE, action)
            dispatchedToolId = toolCallId
        }
        val secondBubbleToolId = resolveProjectedMenuToolCallId(rows[1])
        controller.showMenu(MessageMenuAnchor(source, Offset.Zero, toolCallId = secondBubbleToolId))
        controller.dispatchMenuAction(source, MessageMenuAction.OPEN_TOOL_SOURCE)

        assertEquals("c2", dispatchedToolId)
        assertEquals(secondTool, resolveToolSourceCallForMenuAction(source, dispatchedToolId))
        assertEquals(firstTool, resolveToolSourceCallForMenuAction(source, null))
    }

    @Test
    fun `resolveWorkModeToggle switches to compatible tool model or blocks Agent when none exists`() {
        val chatOnlyModel = ModelCatalogEntry(id = "chat-only", name = "Chat Only", enabled = true, supportsAgentTools = false)
        val imageModel = ModelCatalogEntry(id = "img-gen", name = "Image Gen", enabled = true, supportsAgentTools = false, outputsImage = true)
        val agentModel = ModelCatalogEntry(id = "coder", name = "Coder", enabled = true, supportsAgentTools = true)

        // Chat -> Agent with compatible model keeps current model.
        val alreadyCompatible = resolveWorkModeToggle(
            targetMode = WorkMode.AGENT,
            draft = DraftUiState(selectedModelId = agentModel.id),
            models = listOf(chatOnlyModel, agentModel),
            agentPresets = emptyList(),
        )
        assertEquals(WorkModeToggleResult.SwitchTo(WorkMode.AGENT, fallbackModel = null), alreadyCompatible)

        // Chat -> Agent with tool-incapable model auto-switches to first compatible catalog model.
        val switched = resolveWorkModeToggle(
            targetMode = WorkMode.AGENT,
            draft = DraftUiState(selectedModelId = chatOnlyModel.id),
            models = listOf(chatOnlyModel, imageModel, agentModel),
            agentPresets = emptyList(),
        )
        assertEquals(WorkModeToggleResult.SwitchTo(WorkMode.AGENT, fallbackModel = agentModel), switched)

        // Chat -> Agent when NO tool-capable model exists prevents switching to Agent.
        val blocked = resolveWorkModeToggle(
            targetMode = WorkMode.AGENT,
            draft = DraftUiState(selectedModelId = chatOnlyModel.id),
            models = listOf(chatOnlyModel, imageModel),
            agentPresets = emptyList(),
        )
        assertEquals(WorkModeToggleResult.NoCompatibleAgentModel, blocked)

        // Agent -> Chat always switches cleanly without changing model.
        val backToChat = resolveWorkModeToggle(
            targetMode = WorkMode.CHAT,
            draft = DraftUiState(selectedModelId = agentModel.id),
            models = listOf(chatOnlyModel, agentModel),
            agentPresets = emptyList(),
        )
        assertEquals(WorkModeToggleResult.SwitchTo(WorkMode.CHAT, fallbackModel = null), backToChat)
    }

    @Test
    fun `applyGrooveDragDelta inverts physical drag direction in RTL so dragging toward exposed slot switches mode`() {
        val slidePx = 22f
        val thresholdPx = 12f

        // LTR: Agent -> Chat requires dragging right (+15px), Chat -> Agent requires dragging left (-15px).
        val ltrAgentToChat = applyGrooveDragDelta(WorkMode.AGENT, 0f, +15f, slidePx, isRtl = false)
        assertEquals(WorkMode.CHAT, resolveGrooveDragTargetMode(WorkMode.AGENT, ltrAgentToChat, thresholdPx))
        val ltrChatToAgent = applyGrooveDragDelta(WorkMode.CHAT, 0f, -15f, slidePx, isRtl = false)
        assertEquals(WorkMode.AGENT, resolveGrooveDragTargetMode(WorkMode.CHAT, ltrChatToAgent, thresholdPx))

        // RTL: Agent sits on right, exposed Chat slot is on left -> dragging left (-15px) switches to Chat.
        val rtlAgentToChat = applyGrooveDragDelta(WorkMode.AGENT, 0f, -15f, slidePx, isRtl = true)
        assertEquals(15f, rtlAgentToChat, 0.001f)
        assertEquals(WorkMode.CHAT, resolveGrooveDragTargetMode(WorkMode.AGENT, rtlAgentToChat, thresholdPx))
        assertEquals(0f, applyGrooveDragDelta(WorkMode.AGENT, 0f, +15f, slidePx, isRtl = true), 0.001f)

        // RTL: Chat sits on left, exposed Agent slot is on right -> dragging right (+15px) switches to Agent.
        val rtlChatToAgent = applyGrooveDragDelta(WorkMode.CHAT, 0f, +15f, slidePx, isRtl = true)
        assertEquals(-15f, rtlChatToAgent, 0.001f)
        assertEquals(WorkMode.AGENT, resolveGrooveDragTargetMode(WorkMode.CHAT, rtlChatToAgent, thresholdPx))
        assertEquals(0f, applyGrooveDragDelta(WorkMode.CHAT, 0f, -15f, slidePx, isRtl = true), 0.001f)
    }

    @Test
    fun `resolveContextUsageMeterState computes fill share against effective compaction cap`() {
        // Effective cap is min(contextWindow=200k, compactionThreshold=100k) = 100k -> 80k is 80% (warn).
        val capped = resolveContextUsageMeterState(
            usedTokens = 80_000L,
            contextWindow = 200_000L,
            compactionThresholdTokens = 100_000L,
        )
        assertEquals(100_000L, capped.effectiveCapTokens)
        assertEquals(200_000L, capped.contextWindowTokens)
        assertNotNull(capped.share)
        assertEquals(0.80f, capped.share!!, 0.001f)
        assertTrue(capped.isHighUsage)

        assertEquals(
            "上下文已用 80k / 100k（80%），模型窗口 200k，缓存命中 65%",
            formatContextFootnoteAccessibilityLabel(80_000L, 200_000L, 0.65f, 100_000L),
        )

        // Threshold above contextWindow clamps to contextWindow.
        val clamped = resolveContextUsageMeterState(
            usedTokens = 50_000L,
            contextWindow = 100_000L,
            compactionThresholdTokens = 150_000L,
        )
        assertEquals(100_000L, clamped.effectiveCapTokens)
        assertEquals(0.50f, clamped.share!!, 0.001f)
        assertFalse(clamped.isHighUsage)

        // Zero or null compactionThreshold falls back to contextWindow.
        val windowOnly = resolveContextUsageMeterState(
            usedTokens = 50_000L,
            contextWindow = 200_000L,
            compactionThresholdTokens = 0L,
        )
        assertEquals(200_000L, windowOnly.effectiveCapTokens)
        assertEquals(0.25f, windowOnly.share!!, 0.001f)
        assertFalse(windowOnly.isHighUsage)
    }

    @Test
    fun `shouldShowMasterNavSelectedLabel hides label on narrow hinge-snapped master widths`() {
        assertFalse(shouldShowMasterNavSelectedLabel(220f))
        assertFalse(shouldShowMasterNavSelectedLabel(240f))
        assertTrue(shouldShowMasterNavSelectedLabel(241f))
        assertTrue(shouldShowMasterNavSelectedLabel(256f))
        assertTrue(shouldShowMasterNavSelectedLabel(308f))
    }

    @Test
    fun `buildMarkdownInlineAnnotatedString disables clickable LinkAnnotation in compact document style`() {
        val linkNodes = listOf(
            MarkdownInline.Text("See "),
            MarkdownInline.Link(label = listOf(MarkdownInline.Text("Mochy Docs")), url = "https://example.com"),
        )
        val tokens = MochyPalette.derive(AccentPreset.entries.first(), isDark = false)
        val typography = MochyTypography.Default

        val chatAnnotated = buildMarkdownInlineAnnotatedString(linkNodes, tokens, typography, onLinkClick = {}, clickableLinks = true)
        assertEquals("See Mochy Docs", chatAnnotated.text)
        assertEquals(1, chatAnnotated.getLinkAnnotations(0, chatAnnotated.length).size)

        val compactDocAnnotated = buildMarkdownInlineAnnotatedString(linkNodes, tokens, typography, onLinkClick = {}, clickableLinks = false)
        assertEquals("See Mochy Docs", compactDocAnnotated.text)
        assertTrue(compactDocAnnotated.getLinkAnnotations(0, compactDocAnnotated.length).isEmpty())
        assertTrue(compactDocAnnotated.spanStyles.isNotEmpty())
    }

    @Test
    fun `resolveMarkdownHeadingStyle scales compact document headings to prose-sm SemiBold`() {
        val typography = MochyTypography.Default

        val h1Compact = resolveMarkdownHeadingStyle(1, typography, compactDocumentStyle = true)
        val h2Compact = resolveMarkdownHeadingStyle(2, typography, compactDocumentStyle = true)
        val h3Compact = resolveMarkdownHeadingStyle(3, typography, compactDocumentStyle = true)
        val h4Compact = resolveMarkdownHeadingStyle(4, typography, compactDocumentStyle = true)

        assertEquals(18.sp, h1Compact.fontSize)
        assertEquals(16.sp, h2Compact.fontSize)
        assertEquals(14.sp, h3Compact.fontSize)
        assertEquals(13.sp, h4Compact.fontSize)
        assertEquals(FontWeight.SemiBold, h1Compact.fontWeight)
        assertEquals(FontWeight.SemiBold, h2Compact.fontWeight)
        assertEquals(FontWeight.SemiBold, h3Compact.fontWeight)
        assertEquals(FontWeight.SemiBold, h4Compact.fontWeight)

        // Default chat bubble markdown scale remains unchanged.
        assertEquals(24.sp, resolveMarkdownHeadingStyle(1, typography, compactDocumentStyle = false).fontSize)
        assertEquals(20.sp, resolveMarkdownHeadingStyle(2, typography, compactDocumentStyle = false).fontSize)
        assertEquals(16.sp, resolveMarkdownHeadingStyle(3, typography, compactDocumentStyle = false).fontSize)
        assertEquals(14.sp, resolveMarkdownHeadingStyle(4, typography, compactDocumentStyle = false).fontSize)
    }
}
