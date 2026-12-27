import Foundation
import Testing
@testable import MochyCore

@Suite("TranscriptDisplayProjector")
struct TranscriptDisplayProjectorTests {
    private let baseDate = Date(timeIntervalSince1970: 1_750_000_000)

    private func makeTool(id: String, name: String, status: ToolCallStatus = .completed) -> ToolCallItem {
        ToolCallItem(id: id, name: name, argumentsJSON: "{\"path\":\"a.swift\"}", status: status)
    }

    @Test("mixed reasoning, text, and heterogeneous tools split into 3 separate bubbles when mergeToolCalls is false")
    func splitsMixedMessageIntoSeparateBubbles() {
        let siblings = BranchSiblingInfo(current: 2, total: 3, options: [
            BranchSiblingOption(no: 1, branchId: "b1"),
            BranchSiblingOption(no: 2, branchId: "b2"),
            BranchSiblingOption(no: 3, branchId: "b3"),
        ])
        let trouble = RunTroubleState(kind: .error, title: "请求中断", detail: "timeout")
        let attachment = MessageAttachment(id: "att-1", kind: "image", mimeType: "image/png")

        let source = ChatMessageItem(
            id: "msg-1",
            nodeId: "node-1",
            rowNo: 42,
            role: .assistant,
            content: "Let me inspect the repository first.",
            reasoning: "Need to check files and run tests.",
            isReasoningStreaming: false,
            reasoningDurationMs: 1200,
            attachments: [attachment],
            toolCalls: [
                makeTool(id: "tc-read", name: "read_file"),
                makeTool(id: "tc-cmd", name: "run_command"),
            ],
            createdAt: baseDate,
            errorText: "command failed",
            senderName: "Mochy",
            senderModel: "claude-sonnet",
            siblings: siblings,
            trouble: trouble
        )

        let projected = TranscriptDisplayProjector.project([source], mergeToolCalls: false)
        #expect(projected.count == 3)

        // 1. Text-only display item carries reasoning and text, no tools or trailing metadata.
        let textItem = projected[0]
        #expect(textItem.id == "msg-1")
        #expect(textItem.displayMessage.content == "Let me inspect the repository first.")
        #expect(textItem.displayMessage.reasoning == "Need to check files and run tests.")
        #expect(textItem.displayMessage.reasoningDurationMs == 1200)
        #expect(textItem.displayMessage.toolCalls.isEmpty)
        #expect(textItem.displayMessage.attachments.isEmpty)
        #expect(textItem.displayMessage.siblings == nil)
        #expect(textItem.displayMessage.trouble == nil)
        #expect(textItem.displayMessage.errorText == nil)
        #expect(textItem.sourceMessage.nodeId == "node-1")

        // 2. First tool bubble: read_file, no reasoning (text already carried it), no trailing metadata.
        let readItem = projected[1]
        #expect(readItem.id == "msg-1#tool:tc-read")
        #expect(readItem.displayMessage.content.isEmpty)
        #expect(readItem.displayMessage.reasoning.isEmpty)
        #expect(readItem.displayMessage.toolCalls.map(\.id) == ["tc-read"])
        #expect(readItem.displayMessage.attachments.isEmpty)
        #expect(readItem.displayMessage.siblings == nil)
        #expect(readItem.displayMessage.trouble == nil)
        #expect(readItem.displayMessage.errorText == nil)
        #expect(readItem.sourceMessage.nodeId == "node-1")

        // 3. Final tool bubble: run_command, carries attachments, trouble, errorText, and siblings.
        let cmdItem = projected[2]
        #expect(cmdItem.id == "msg-1#tool:tc-cmd")
        #expect(cmdItem.displayMessage.content.isEmpty)
        #expect(cmdItem.displayMessage.reasoning.isEmpty)
        #expect(cmdItem.displayMessage.toolCalls.map(\.id) == ["tc-cmd"])
        #expect(cmdItem.displayMessage.attachments == [attachment])
        #expect(cmdItem.displayMessage.siblings == siblings)
        #expect(cmdItem.displayMessage.trouble == trouble)
        #expect(cmdItem.displayMessage.errorText == "command failed")
        #expect(cmdItem.sourceMessage.nodeId == "node-1")
        #expect(cmdItem.sourceMessage.rowNo == 42)
    }

    @Test("tool-only message without text attaches reasoning to the first tool item only")
    func attachesReasoningToFirstToolWhenNoText() {
        let source = ChatMessageItem(
            id: "msg-2",
            nodeId: "node-2",
            role: .assistant,
            content: "   ",
            reasoning: "Checking command output",
            reasoningDurationMs: 850,
            toolCalls: [
                makeTool(id: "tc-1", name: "read_file"),
                makeTool(id: "tc-2", name: "run_command"),
            ],
            createdAt: baseDate
        )

        let projected = TranscriptDisplayProjector.project([source], mergeToolCalls: false)
        #expect(projected.count == 2)
        #expect(projected[0].id == "msg-2#tool:tc-1")
        #expect(projected[0].displayMessage.reasoning == "Checking command output")
        #expect(projected[0].displayMessage.reasoningDurationMs == 850)
        #expect(projected[1].id == "msg-2#tool:tc-2")
        #expect(projected[1].displayMessage.reasoning.isEmpty)
        #expect(projected[1].displayMessage.reasoningDurationMs == nil)
    }

    @Test("consecutive same-family file tools coalesce when mergeToolCalls is false without absorbing following text")
    func coalescesConsecutiveFriendlyFileToolsOnly() {
        let msg1 = ChatMessageItem(
            id: "m-reads",
            nodeId: "n-reads",
            role: .assistant,
            content: "",
            reasoning: "Inspecting files",
            toolCalls: [
                makeTool(id: "r1", name: "read_file"),
                makeTool(id: "r2", name: "read-file"),
            ],
            createdAt: baseDate,
            senderName: "Mochy"
        )
        let msg2 = ChatMessageItem(
            id: "m-read-extra",
            nodeId: "n-read-extra",
            role: .assistant,
            content: "",
            toolCalls: [
                makeTool(id: "r3", name: "readfile"),
            ],
            createdAt: baseDate.addingTimeInterval(2),
            senderName: "Mochy"
        )
        let msg3 = ChatMessageItem(
            id: "m-reply",
            nodeId: "n-reply",
            role: .assistant,
            content: "Here is what I found in all three files.",
            createdAt: baseDate.addingTimeInterval(4),
            senderName: "Mochy"
        )

        let projected = TranscriptDisplayProjector.project([msg1, msg2, msg3], mergeToolCalls: false)
        #expect(projected.count == 2)

        let groupBubble = projected[0]
        #expect(groupBubble.id == "m-reads#tool:r1")
        #expect(groupBubble.displayMessage.content.isEmpty)
        #expect(groupBubble.displayMessage.reasoning == "Inspecting files")
        #expect(groupBubble.displayMessage.toolCalls.map(\.id) == ["r1", "r2", "r3"])

        let replyBubble = projected[1]
        #expect(replyBubble.id == "m-reply")
        #expect(replyBubble.displayMessage.content == "Here is what I found in all three files.")
        #expect(replyBubble.displayMessage.toolCalls.isEmpty)
        #expect(replyBubble.sourceMessage.nodeId == "n-reply")
    }

    @Test("different friendly file families stay separate when mergeToolCalls is false")
    func keepsDifferentFriendlyFamiliesSeparate() {
        let source = ChatMessageItem(
            id: "m-diff",
            nodeId: "n-diff",
            role: .assistant,
            content: "",
            toolCalls: [
                makeTool(id: "e1", name: "edit"),
                makeTool(id: "e2", name: "multi_edit"),
                makeTool(id: "w1", name: "write_file"),
                makeTool(id: "w2", name: "writefile"),
            ],
            createdAt: baseDate
        )

        let projected = TranscriptDisplayProjector.project([source], mergeToolCalls: false)
        #expect(projected.count == 2)
        #expect(projected[0].displayMessage.toolCalls.map(\.id) == ["e1", "e2"])
        #expect(projected[1].displayMessage.toolCalls.map(\.id) == ["w1", "w2"])
    }

    @Test("mergeToolCalls true merges consecutive tool rows and immediately following assistant text into 1 bubble")
    func mergesConsecutiveToolsAndFollowingTextWhenEnabled() {
        let siblings = BranchSiblingInfo(current: 1, total: 2, options: [
            BranchSiblingOption(no: 10, branchId: "b-a"),
            BranchSiblingOption(no: 11, branchId: "b-b"),
        ])
        let trouble = RunTroubleState(kind: .stopped, title: "已停止")

        let toolMsg = ChatMessageItem(
            id: "m-tools",
            nodeId: "n-tools",
            role: .assistant,
            content: "",
            reasoning: "Plan first",
            reasoningDurationMs: 600,
            toolCalls: [
                makeTool(id: "t1", name: "read_file"),
                makeTool(id: "t2", name: "run_command"),
            ],
            createdAt: baseDate,
            senderName: "Mochy"
        )
        let followText = ChatMessageItem(
            id: "m-text",
            nodeId: "n-text",
            rowNo: 99,
            role: .assistant,
            content: "All checks passed.",
            createdAt: baseDate.addingTimeInterval(5),
            senderName: "Mochy",
            siblings: siblings,
            trouble: trouble
        )
        let secondText = ChatMessageItem(
            id: "m-text-2",
            nodeId: "n-text-2",
            role: .assistant,
            content: "Follow-up note.",
            createdAt: baseDate.addingTimeInterval(8),
            senderName: "Mochy"
        )

        let projected = TranscriptDisplayProjector.project([toolMsg, followText, secondText], mergeToolCalls: true)
        #expect(projected.count == 2)

        let merged = projected[0]
        #expect(merged.id == "m-tools#tool:t1")
        #expect(merged.displayMessage.toolCalls.map(\.id) == ["t1", "t2"])
        #expect(merged.displayMessage.content == "All checks passed.")
        #expect(merged.displayMessage.reasoning == "Plan first")
        #expect(merged.displayMessage.reasoningDurationMs == 600)
        #expect(merged.displayMessage.siblings == siblings)
        #expect(merged.displayMessage.trouble == trouble)
        #expect(merged.sourceMessage.nodeId == "n-text")
        #expect(merged.sourceMessage.rowNo == 99)

        #expect(projected[1].id == "m-text-2")
        #expect(projected[1].displayMessage.content == "Follow-up note.")
    }

    @Test("user and notice messages pass through untouched without mutating input")
    func passesThroughUserAndNoticeMessages() {
        let user = ChatMessageItem(
            id: "u-1",
            nodeId: "node-u1",
            role: .user,
            content: "Hello",
            createdAt: baseDate
        )
        let notice = ChatMessageItem(
            id: "n-1",
            role: .system,
            content: "Context compacted",
            createdAt: baseDate.addingTimeInterval(1),
            isNotice: true
        )

        let projected = TranscriptDisplayProjector.project([user, notice], mergeToolCalls: false)
        #expect(projected.count == 2)
        #expect(projected[0].displayMessage == user)
        #expect(projected[0].sourceMessage == user)
        #expect(projected[1].displayMessage == notice)
        #expect(projected[1].sourceMessage == notice)
    }

    @Test("mergeToolCalls true breaks grouping at TodoWrite boundaries so consecutive plan snapshots stay separate")
    func breaksMergeToolCallsAtTodoWriteBoundaries() {
        let todo1 = ChatMessageItem(
            id: "m-todo-1",
            nodeId: "n-todo-1",
            role: .assistant,
            content: "",
            toolCalls: [
                ToolCallItem(
                    id: "tc-todo-1",
                    name: "TodoWrite",
                    argumentsJSON: #"{"todos":[{"content":"Step 1","status":"in_progress"}]}"#,
                    status: .completed
                ),
            ],
            createdAt: baseDate,
            senderName: "Mochy"
        )
        let todo2 = ChatMessageItem(
            id: "m-todo-2",
            nodeId: "n-todo-2",
            role: .assistant,
            content: "",
            toolCalls: [
                ToolCallItem(
                    id: "tc-todo-2",
                    name: "update_plan",
                    argumentsJSON: #"{"todos":[{"content":"Step 1","status":"completed"},{"content":"Step 2","status":"in_progress"}]}"#,
                    status: .completed
                ),
            ],
            createdAt: baseDate.addingTimeInterval(2),
            senderName: "Mochy"
        )

        let consecutive = TranscriptDisplayProjector.project([todo1, todo2], mergeToolCalls: true)
        #expect(consecutive.count == 2)
        #expect(consecutive[0].displayMessage.toolCalls.map(\.id) == ["tc-todo-1"])
        #expect(consecutive[1].displayMessage.toolCalls.map(\.id) == ["tc-todo-2"])

        let beforeTool = ChatMessageItem(
            id: "m-before",
            nodeId: "n-before",
            role: .assistant,
            content: "",
            toolCalls: [makeTool(id: "tc-before", name: "read_file")],
            createdAt: baseDate.addingTimeInterval(-2),
            senderName: "Mochy"
        )
        let afterTool = ChatMessageItem(
            id: "m-after",
            nodeId: "n-after",
            role: .assistant,
            content: "",
            toolCalls: [makeTool(id: "tc-after", name: "run_command")],
            createdAt: baseDate.addingTimeInterval(4),
            senderName: "Mochy"
        )
        let followText = ChatMessageItem(
            id: "m-reply",
            nodeId: "n-reply",
            role: .assistant,
            content: "Finished step 2.",
            createdAt: baseDate.addingTimeInterval(6),
            senderName: "Mochy"
        )

        let sandwiched = TranscriptDisplayProjector.project(
            [beforeTool, todo1, todo2, afterTool, followText],
            mergeToolCalls: true
        )
        #expect(sandwiched.count == 4)
        #expect(sandwiched[0].displayMessage.toolCalls.map(\.id) == ["tc-before"])
        #expect(sandwiched[1].displayMessage.toolCalls.map(\.id) == ["tc-todo-1"])
        #expect(sandwiched[2].displayMessage.toolCalls.map(\.id) == ["tc-todo-2"])
        #expect(sandwiched[3].displayMessage.toolCalls.map(\.id) == ["tc-after"])
        #expect(sandwiched[3].displayMessage.content == "Finished step 2.")
    }

    @Test("streaming mixed text and tool message preserves isStreaming on active text segment")
    func preservesStreamingOnTextSegmentDuringMixedTextAndToolTurn() {
        let streamingMsg = ChatMessageItem(
            id: "m-live",
            nodeId: "n-live",
            role: .assistant,
            content: "Checking the workspace now…",
            toolCalls: [makeTool(id: "tc-live", name: "read_file", status: .running)],
            createdAt: baseDate,
            isStreaming: true,
            senderName: "Mochy"
        )

        for merge in [false, true] {
            let projected = TranscriptDisplayProjector.project([streamingMsg], mergeToolCalls: merge)
            #expect(projected.count == 2)
            #expect(projected[0].displayMessage.content == "Checking the workspace now…")
            #expect(projected[0].displayMessage.toolCalls.isEmpty)
            #expect(projected[0].displayMessage.isStreaming == true)
            #expect(projected[1].displayMessage.content.isEmpty)
            #expect(projected[1].displayMessage.toolCalls.map(\.id) == ["tc-live"])
        }

        var completedMsg = streamingMsg
        completedMsg.isStreaming = false
        let completedProjected = TranscriptDisplayProjector.project([completedMsg], mergeToolCalls: false)
        #expect(completedProjected.count == 2)
        #expect(completedProjected[0].displayMessage.isStreaming == false)
        #expect(completedProjected[1].displayMessage.isStreaming == false)
    }
}
