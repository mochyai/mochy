import Foundation
import XCTest
@testable import MochyCore

final class SSEAndAGUIReducerTests: XCTestCase {
    func testSSEParserHandlesBOMCommentsMultilineDataAndIDs() {
        var parser = SSEParser()
        XCTAssertNil(parser.feedLine("\u{FEFF}: keepalive"))
        XCTAssertNil(parser.feedLine("id: 1.42"))
        XCTAssertNil(parser.feedLine("event: trees"))
        XCTAssertNil(parser.feedLine("data: {\"a\":1,"))
        XCTAssertNil(parser.feedLine("data: \"b\":2}"))
        let ev = parser.feedLine("")

        XCTAssertEqual(ev?.id, "1.42")
        XCTAssertEqual(ev?.event, "trees")
        XCTAssertEqual(ev?.data, "{\"a\":1,\n\"b\":2}")
    }

    func testAGUIReducerFullProfile3Lifecycle() throws {
        var reducer = AGUIStreamReducer()

        func feed(_ json: String, id: String? = nil) throws {
            try reducer.apply(sseEvent: SSEEvent(data: json, id: id))
        }

        // 1. RUN_STARTED with profile 3 metadata
        try feed("""
        {
          "type": "RUN_STARTED",
          "threadId": "t1",
          "runId": "r1",
          "protocolVersion": "1.0",
          "metadata": {
            "mochy.profile": 3,
            "mochy.sessionId": "b1",
            "mochy.agentId": "ag1",
            "mochy.agentName": "Planner",
            "mochy.mode": "agent",
            "mochy.model": "model-a"
          }
        }
        """, id: "1.1")
        XCTAssertTrue(reducer.isRunning)
        XCTAssertEqual(reducer.runInfo?.agentName, "Planner")
        XCTAssertEqual(reducer.lastEventID, "1.1")

        // 2. Reasoning stream
        try feed(#"{"type":"REASONING_START","messageId":"m1"}"#, id: "1.2")
        try feed(#"{"type":"REASONING_MESSAGE_START","messageId":"m1:reasoning"}"#, id: "1.3")
        try feed(#"{"type":"REASONING_MESSAGE_CONTENT","messageId":"m1:reasoning","delta":"Thinking..."}"#, id: "1.4")
        try feed(#"{"type":"REASONING_MESSAGE_END","messageId":"m1:reasoning"}"#, id: "1.5")
        try feed(#"{"type":"REASONING_END","messageId":"m1"}"#, id: "1.6")
        try feed(#"{"type":"CUSTOM","name":"mochy.reasoning_duration","value":{"message_id":"m1","duration_ms":1450}}"#, id: "1.7")

        XCTAssertEqual(reducer.messages.count, 1)
        XCTAssertEqual(reducer.messages[0].reasoning, "Thinking...")
        XCTAssertFalse(reducer.messages[0].isReasoningStreaming)
        XCTAssertEqual(reducer.messages[0].reasoningDurationMs, 1450)

        // 3. Tool call with merged mochy.display and mochy.images
        try feed(#"{"type":"TOOL_CALL_START","toolCallId":"tc1","toolCallName":"edit_file","parentMessageId":"m1"}"#, id: "1.8")
        try feed(#"{"type":"TOOL_CALL_ARGS","toolCallId":"tc1","delta":"{\"path\":\"a.swift\"}"}"#, id: "1.9")
        try feed(#"{"type":"TOOL_CALL_END","toolCallId":"tc1"}"#, id: "1.10")
        try feed("""
        {
          "type": "TOOL_CALL_RESULT",
          "messageId": "m_tool_1",
          "toolCallId": "tc1",
          "content": [
            {"type": "text", "text": "Edited cleanly"},
            {"type": "image", "source": {"type": "url", "value": "https://cdn.test/img.png", "mimeType": "image/png"}}
          ],
          "metadata": {
            "mochy.display": {"diff": {"added": 12, "removed": 3}},
            "mochy.images": [{"ref": "attachment:/m_tool_1/0", "url": "https://cdn.test/img.png", "mime_type": "image/png"}]
          }
        }
        """, id: "1.11")

        let tool = try XCTUnwrap(reducer.messages[0].toolCalls.first)
        XCTAssertEqual(tool.status, .completed)
        XCTAssertEqual(tool.resultText, "Edited cleanly")
        XCTAssertEqual(tool.diffAdded, 12)
        XCTAssertEqual(tool.diffRemoved, 3)
        XCTAssertEqual(tool.resultImages.count, 1)
        XCTAssertEqual(tool.resultImages[0].ref, "attachment:/m_tool_1/0")

        // 4. Retry & provider fallback & usage & question_pending
        try feed(#"{"type":"CUSTOM","name":"mochy.run_retry","value":{"attempt":1,"max_retries":3,"channel":"Primary","switchable":true,"error":"429"}}"#, id: "1.12")
        XCTAssertEqual(reducer.latestTrouble?.kind, .retrying)
        XCTAssertTrue(reducer.latestTrouble?.switchable ?? false)

        try feed(#"{"type":"CUSTOM","name":"mochy.provider_fallback","value":{"from_provider_name":"Primary","to_provider_name":"Backup","error":"429"}}"#, id: "1.13")
        XCTAssertEqual(reducer.latestTrouble?.kind, .fallback)
        XCTAssertEqual(reducer.latestTrouble?.title, "已从 Primary 切换到 Backup")

        try feed("""
        {
          "type": "CUSTOM",
          "name": "mochy.ask_user_question",
          "value": {
            "question_id": "q_1",
            "tool_call_id": "tc_ask",
            "status": "pending",
            "timeout_ms": 60000,
            "expires_in_ms": 59000,
            "prompt": {
              "questions": [
                {"text": "Continue deploy?", "options": [{"label": "Yes"}, {"label": "No"}]}
              ]
            }
          }
        }
        """, id: "1.14")
        XCTAssertEqual(reducer.pendingQuestions.count, 1)
        XCTAssertEqual(reducer.pendingQuestions[0].prompts.first?.text, "Continue deploy?")

        // Answering settles on TOOL_CALL_RESULT
        try feed(#"{"type":"TOOL_CALL_RESULT","messageId":"m_ask","toolCallId":"tc_ask","content":"Yes"}"#, id: "1.15")
        XCTAssertTrue(reducer.pendingQuestions.isEmpty)

        // 5. Text + usage + RUN_FINISHED
        try feed(#"{"type":"TEXT_MESSAGE_START","messageId":"m1","role":"assistant"}"#, id: "1.16")
        try feed(#"{"type":"TEXT_MESSAGE_CONTENT","messageId":"m1","delta":"All done!"}"#, id: "1.17")
        try feed(#"{"type":"TEXT_MESSAGE_END","messageId":"m1"}"#, id: "1.18")
        try feed(#"{"type":"CUSTOM","name":"mochy.message_usage","value":{"message_id":"m1","usage":{"input":1000,"output":250,"cache_read":400,"total":1250}}}"#, id: "1.19")
        try feed(#"{"type":"RUN_FINISHED","threadId":"t1","runId":"r1"}"#, id: "1.20")

        XCTAssertFalse(reducer.isRunning)
        XCTAssertEqual(reducer.terminalOutcome, .succeeded)
        XCTAssertEqual(reducer.messages[0].content, "All done!")
        XCTAssertEqual(reducer.messages[0].usage?.contextTokens, 1250)
    }

    func testAGUIReducerRoundRemnantAndCancelledOutcome() throws {
        var reducer = AGUIStreamReducer()
        try reducer.apply(sseEvent: SSEEvent(data: #"{"type":"RUN_STARTED","threadId":"t1","runId":"r1","metadata":{"mochy.profile":3}}"#))
        try reducer.apply(sseEvent: SSEEvent(data: """
        {
          "type": "CUSTOM",
          "name": "mochy.round_remnant",
          "value": {
            "keep_id": "m_keep",
            "remnant_id": "m_rem",
            "remnant_text": "partial cut",
            "remnant_calls": [{"id": "c_cut", "name": "bash", "args": "{\\"cmd\\":"}],
            "keep_text": "recovered output"
          }
        }
        """))

        XCTAssertEqual(reducer.messages.count, 2)
        XCTAssertEqual(reducer.messages[0].id, "m_rem")
        XCTAssertTrue(reducer.messages[0].isSuperseded)
        XCTAssertTrue(reducer.messages[0].isIncomplete)
        XCTAssertEqual(reducer.messages[0].toolCalls.first?.status, .notExecuted)
        XCTAssertEqual(reducer.messages[0].toolCalls.first?.isArgumentsIncomplete, true)
        XCTAssertEqual(reducer.messages[1].id, "m_keep")
        XCTAssertEqual(reducer.messages[1].content, "recovered output")

        // Open an empty assistant placeholder and cancel — must remove empty placeholder.
        try reducer.apply(sseEvent: SSEEvent(data: #"{"type":"TEXT_MESSAGE_START","messageId":"m_empty"}"#))
        XCTAssertEqual(reducer.messages.count, 3)
        try reducer.apply(sseEvent: SSEEvent(data: #"{"type":"RUN_FINISHED","threadId":"t1","runId":"r1","outcome":{"type":"cancelled"}}"#))
        XCTAssertEqual(reducer.terminalOutcome, .cancelled)
        XCTAssertEqual(reducer.messages.count, 2)
    }

    func testSSEClientStreamsEventsFromHTTPResponse() async throws {
        let host = "sse-\(UUID().uuidString.prefix(8).lowercased()).test"
        let wire = "\u{FEFF}: keepalive\n\nid: 1.0\ndata: {\"type\":\"RUN_STARTED\",\"threadId\":\"t1\",\"runId\":\"r1\",\"metadata\":{\"mochy.profile\":3}}\n\nid: 1.1\ndata: {\"type\":\"TEXT_MESSAGE_CONTENT\",\"messageId\":\"m1\",\"delta\":\"hi\"}\n\nid: 1.2\ndata: {\"type\":\"RUN_FINISHED\",\"threadId\":\"t1\",\"runId\":\"r1\"}\n\n"
        MockURLProtocol.register(host: host) { req in
            (makeHTTPResponse(url: req.url!, statusCode: 200, headers: ["Content-Type": "text/event-stream"]), Data(wire.utf8))
        }
        defer { MockURLProtocol.unregister(host: host) }

        let client = SSEClient(session: MockURLProtocol.makeSession(), keepaliveTimeout: .seconds(2))
        let req = URLRequest(url: URL(string: "https://\(host)/api/branches/b1/events?profile=3&remnant=1")!)
        var reducer = AGUIStreamReducer()
        for try await ev in client.stream(request: req) {
            try reducer.apply(sseEvent: ev)
        }
        XCTAssertEqual(reducer.messages.first?.content, "hi")
        XCTAssertEqual(reducer.terminalOutcome, .succeeded)
        XCTAssertEqual(reducer.lastEventID, "1.2")
    }
}
