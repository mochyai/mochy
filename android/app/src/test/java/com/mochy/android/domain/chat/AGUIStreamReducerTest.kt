package com.mochy.android.domain.chat

import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AGUIStreamReducerTest {

    @Test
    fun streamingThinkingToolCallsAndTextFoldIntoAssistantMessage() {
        val events = listOf(
            """{"type":"RUN_STARTED","threadId":"br-1","runId":"run-1","timestamp":1000}""",
            """{"type":"REASONING_START","messageId":"r-1","timestamp":1010}""",
            """{"type":"REASONING_MESSAGE_CONTENT","messageId":"r-1","delta":"Checking ","timestamp":1020}""",
            """{"type":"REASONING_MESSAGE_CONTENT","messageId":"r-1","delta":"files...","timestamp":1030}""",
            """{"type":"REASONING_END","messageId":"r-1","durationMs":1400,"timestamp":1040}""",
            """{"type":"TOOL_CALL_START","toolCallId":"tc-1","toolCallName":"Read","parentMessageId":"msg-1","timestamp":1050}""",
            """{"type":"TOOL_CALL_ARGS","toolCallId":"tc-1","delta":"{\"file_path\":","timestamp":1060}""",
            """{"type":"TOOL_CALL_ARGS","toolCallId":"tc-1","delta":"\"README.md\"}","timestamp":1070}""",
            """{"type":"TOOL_CALL_END","toolCallId":"tc-1","timestamp":1080}""",
            """{"type":"TOOL_CALL_RESULT","messageId":"tm-1","toolCallId":"tc-1","content":"Hello Mochy","timestamp":1090}""",
            """{"type":"TEXT_MESSAGE_START","messageId":"msg-1","role":"assistant","timestamp":1100}""",
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"msg-1","delta":"Done reading ","timestamp":1110}""",
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"msg-1","delta":"README.md!","timestamp":1120}""",
            """{"type":"TEXT_MESSAGE_END","messageId":"msg-1","timestamp":1130}""",
            """{"type":"RUN_FINISHED","threadId":"br-1","runId":"run-1","outcome":{"type":"success"},"usage":[{"inputTokens":120,"outputTokens":45,"totalTokens":165,"cachedInputTokens":60}],"timestamp":1140}""",
        )

        var state = AGUIStreamState(branchId = "br-1")
        events.forEachIndexed { index, raw ->
            state = AGUIStreamReducer.reduceRawJson(state, raw, sseEventId = "chunk-a", eventSeq = (index + 1).toLong())
        }

        assertEquals(RunPhase.SUCCEEDED, state.phase)
        assertFalse(state.needsResync)
        assertEquals(AGUICursor(chunkId = "chunk-a", appliedInChunk = 15, lastSeq = 15L), state.cursor)

        val assistant = state.messages.first { it.id == "msg-1" }
        assertEquals("Done reading README.md!", assistant.plainText)
        val toolUse = assistant.toolCalls.single()
        assertEquals(ToolCallStatus.SUCCEEDED, toolUse.status)
        assertTrue(toolUse.argsComplete)
        assertEquals("""{"file_path":"README.md"}""", toolUse.argumentsJson)
        assertEquals(165L, state.usage?.totalTokens)
        assertEquals(60L, state.usage?.cachedInputTokens)
    }

    @Test
    fun chunkReplayDeduplicationAndRemnantRecoveryProduceIdenticalState() {
        var state = AGUIStreamState(branchId = "br-1")
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"RUN_STARTED","threadId":"br-1","runId":"run-2","liveOffset":5}""",
            sseEventId = "c-1",
            eventSeq = 1L,
        )
        assertTrue(state.replayHoldActive)

        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"remnant","value":{"run_id":"run-2","message_id":"m-rem","thinking":"Plan A","text":"Hello ","offset":2}}""",
            sseEventId = "c-2",
            eventSeq = 2L,
        )
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-rem","delta":"world"}""",
            sseEventId = "c-2",
            eventSeq = 3L,
        )

        // Simulate SSE disconnect mid-chunk c-2 after 2 applied events and reconnect replaying c-2 from top.
        val reconnecting = AGUIStreamReducer.prepareForReconnect(state)
        var resumed = AGUIStreamReducer.reduceRawJson(
            reconnecting,
            """{"type":"CUSTOM","name":"remnant","value":{"run_id":"run-2","message_id":"m-rem","thinking":"Plan A","text":"Hello ","offset":2}}""",
            sseEventId = "c-2",
            eventSeq = 2L,
        )
        resumed = AGUIStreamReducer.reduceRawJson(
            resumed,
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-rem","delta":"world"}""",
            sseEventId = "c-2",
            eventSeq = 3L,
        )
        resumed = AGUIStreamReducer.reduceRawJson(
            resumed,
            """{"type":"CUSTOM","name":"replay_end","value":{}}""",
            sseEventId = "c-3",
            eventSeq = 4L,
        )
        resumed = AGUIStreamReducer.reduceRawJson(
            resumed,
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-rem","delta":"!"}""",
            sseEventId = "c-3",
            eventSeq = 5L,
        )

        assertFalse(resumed.replayHoldActive)
        val msg = resumed.messages.single { it.id == "m-rem" }
        assertEquals("Plan A", msg.thinkingText)
        assertEquals("Hello world!", msg.plainText)
    }

    @Test
    fun gapDetectionFlagsNeedsResyncOnSequenceJumpOrMissingRoundAnchor() {
        var state = AGUIStreamState(branchId = "br-1")
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"RUN_STARTED","threadId":"br-1","runId":"run-1"}""",
            eventSeq = 1L,
        )
        assertFalse(state.needsResync)

        val gapped = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"TEXT_MESSAGE_CONTENT","messageId":"m-1","delta":"jump"}""",
            eventSeq = 4L,
        )
        assertTrue(gapped.needsResync)

        val missingAnchor = AGUIStreamReducer.reduce(
            AGUIStreamState(branchId = "br-1", requestedOffset = 2L),
            AGUIEvent.RunStarted(
                threadId = "br-1",
                runId = "run-9",
                resumeOffset = 10L,
                roundAfterMessageId = "missing-user-msg",
            ),
        )
        assertTrue(missingAnchor.needsResync)
    }

    @Test
    fun roundDiscardQuestionGateTodoCompactionAndStateDeltaFoldCleanly() {
        var state = AGUIStreamState(branchId = "br-1")
        state = AGUIStreamReducer.reduce(state, AGUIEvent.RunStarted(threadId = "br-1", runId = "run-a"))
        state = AGUIStreamReducer.reduce(state, AGUIEvent.TextMessageStart(messageId = "m-a"))
        state = AGUIStreamReducer.reduce(state, AGUIEvent.TextMessageContent(messageId = "m-a", delta = "Partial output"))
        state = AGUIStreamReducer.reduce(
            state,
            AGUIEvent.ToolCallStart(toolCallId = "tc-gate", toolCallName = "use_environment", parentMessageId = "m-a"),
        )

        // Pending gate + pending question put run into WAITING_QUESTION phase.
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"gate_pending","value":{"gate_id":"g-1","branch_id":"br-1","tool_call_id":"tc-gate","machine_name":"MacBook","tool_name":"use_environment","reason":"Mount MacBook?"}}""",
        )
        assertEquals(RunPhase.WAITING_QUESTION, state.phase)
        assertEquals(ToolCallStatus.WAITING_APPROVAL, state.messages.single().toolCalls.single().status)

        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"question_pending","value":{"question_id":"q-1","branch_id":"br-1","prompt":"Which target?"}}""",
        )
        assertEquals(1, state.pendingQuestions.size)
        assertEquals(1, state.pendingGates.size)

        // Preserved round_discard marks partial assistant output superseded and interrupts open tools/questions/gates.
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"round_discard","value":{"preserved":true,"run_id":"run-a"}}""",
        )
        val discardedMsg = state.messages.single()
        assertTrue(discardedMsg.superseded)
        assertEquals(ToolCallStatus.INTERRUPTED, discardedMsg.toolCalls.single().status)
        assertEquals(QuestionLifecycleStatus.SUPERSEDED, state.pendingQuestions.single().status)
        assertEquals(GateApprovalStatus.SUPERSEDED, state.pendingGates.single().status)

        // Todo, compaction, and state delta updates.
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"todo_update","value":{"todos":[{"id":"t1","content":"Write domain","status":"completed"}]}}""",
        )
        assertEquals(TodoStatus.COMPLETED, state.todos.single().status)

        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"CUSTOM","name":"compaction_finished","value":{"summary":"Compressed 12 turns"}}""",
        )
        assertFalse(state.compacting)
        assertEquals("Compressed 12 turns", state.compactionSummary)

        state = AGUIStreamReducer.reduce(
            state,
            AGUIEvent.StateSnapshot(snapshot = JsonObject(mapOf("step" to JsonPrimitive("init")))),
        )
        state = AGUIStreamReducer.reduceRawJson(
            state,
            """{"type":"STATE_DELTA","delta":[{"op":"replace","path":"/step","value":"ready"}]}""",
        )
        assertEquals("ready", (state.sharedState["step"] as? JsonPrimitive)?.content)
        assertNotNull(state.messages.firstOrNull { it.parts.any { p -> p is MessagePart.CompactionSummary } })
    }
}
