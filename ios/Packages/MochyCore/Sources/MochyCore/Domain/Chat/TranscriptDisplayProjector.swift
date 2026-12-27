import Foundation

/// One display row projected from stored server messages (`ChatSessionStore.messages`)
/// without mutating the underlying source history.
public struct ProjectedTranscriptItem: Identifiable, Equatable, Hashable, Sendable {
    public let displayMessage: ChatMessageItem
    public let sourceMessage: ChatMessageItem

    public var id: String { displayMessage.id }

    public init(displayMessage: ChatMessageItem, sourceMessage: ChatMessageItem) {
        self.displayMessage = displayMessage
        self.sourceMessage = sourceMessage
    }
}

/// Pure presentational transcript projector aligned with Web's `sessionMappers.ts`
/// and `groupToolCallMessages.ts`:
/// - Splits mixed/multi-tool assistant messages into text-first + per-tool rows so
///   `mergeToolCalls == false` renders separated tool bubbles and coalesces only
///   consecutive same-family friendly file tools (`read`, `edit`, `write`).
/// - When `mergeToolCalls == true`, merges consecutive tool-only rows plus the
///   immediately following assistant text row into a single combined bubble.
public enum TranscriptDisplayProjector {
    private enum FriendlyFileFamily: Equatable {
        case read
        case edit
        case write
    }

    private static let readToolNames: Set<String> = [
        "read", "readfile", "read_file", "read-file",
    ]
    private static let editToolNames: Set<String> = [
        "edit", "multiedit", "multi_edit", "multi-edit",
    ]
    private static let writeToolNames: Set<String> = [
        "write", "writefile", "write_file", "write-file",
    ]

    public static func project(
        _ messages: [ChatMessageItem],
        mergeToolCalls: Bool
    ) -> [ProjectedTranscriptItem] {
        let split = splitMessages(messages)
        if mergeToolCalls {
            return groupToolCallMessages(split)
        }
        return groupFriendlyToolCallMessages(split)
    }

    // MARK: - Step 1: Split Mixed / Multi-Tool Assistant Messages

    private static func splitMessages(_ messages: [ChatMessageItem]) -> [ProjectedTranscriptItem] {
        var out: [ProjectedTranscriptItem] = []
        out.reserveCapacity(messages.count)

        for msg in messages {
            guard msg.role == .assistant,
                  !msg.isNotice,
                  !msg.isHidden,
                  !msg.toolCalls.isEmpty else {
                out.append(ProjectedTranscriptItem(displayMessage: msg, sourceMessage: msg))
                continue
            }

            let hasText = hasNonEmptyText(msg.content)
            if hasText {
                var textDisplay = msg
                textDisplay.toolCalls = []
                textDisplay.attachments = []
                textDisplay.trouble = nil
                textDisplay.errorText = nil
                textDisplay.siblings = nil
                textDisplay.usage = nil
                textDisplay.isIncomplete = false
                out.append(ProjectedTranscriptItem(displayMessage: textDisplay, sourceMessage: msg))
            }

            let lastIndex = msg.toolCalls.count - 1
            for (index, toolCall) in msg.toolCalls.enumerated() {
                let carriesReasoning = (index == 0) && !hasText
                let isFinal = (index == lastIndex)

                var toolDisplay = msg
                toolDisplay.id = "\(msg.id)#tool:\(toolCall.id)"
                toolDisplay.content = ""
                toolDisplay.toolCalls = [toolCall]

                if !carriesReasoning {
                    toolDisplay.reasoning = ""
                    toolDisplay.isReasoningStreaming = false
                    toolDisplay.reasoningDurationMs = nil
                }
                if !isFinal {
                    toolDisplay.attachments = []
                    toolDisplay.trouble = nil
                    toolDisplay.errorText = nil
                    toolDisplay.siblings = nil
                    toolDisplay.usage = nil
                    toolDisplay.isStreaming = false
                    toolDisplay.isIncomplete = false
                }

                out.append(ProjectedTranscriptItem(displayMessage: toolDisplay, sourceMessage: msg))
            }
        }

        return out
    }

    // MARK: - Step 2A: Friendly File Family Coalescing (mergeToolCalls == false)

    private static func groupFriendlyToolCallMessages(
        _ items: [ProjectedTranscriptItem]
    ) -> [ProjectedTranscriptItem] {
        var out: [ProjectedTranscriptItem] = []
        out.reserveCapacity(items.count)

        var index = 0
        while index < items.count {
            let current = items[index]
            guard let family = friendlyFamily(of: current.displayMessage) else {
                out.append(current)
                index += 1
                continue
            }

            var run: [ProjectedTranscriptItem] = [current]
            var toolCalls = current.displayMessage.toolCalls
            var cursor = index + 1

            while cursor < items.count {
                let candidate = items[cursor]
                let candidateMsg = candidate.displayMessage
                guard friendlyFamily(of: candidateMsg) == family,
                      sameSpeaker(current.displayMessage, candidateMsg),
                      candidateMsg.reasoning.isEmpty,
                      !candidateMsg.isReasoningStreaming else {
                    break
                }
                run.append(candidate)
                toolCalls.append(contentsOf: candidateMsg.toolCalls)
                cursor += 1
            }

            if run.count == 1 {
                out.append(current)
            } else {
                let first = run[0].displayMessage
                var merged = first
                merged.content = ""
                merged.toolCalls = toolCalls
                merged.isStreaming = run.contains { $0.displayMessage.isStreaming }
                merged.isIncomplete = run.contains { $0.displayMessage.isIncomplete }
                merged.attachments = run.flatMap { $0.displayMessage.attachments }
                merged.trouble = run.last(where: { $0.displayMessage.trouble != nil })?.displayMessage.trouble
                merged.errorText = run.last(where: { $0.displayMessage.errorText != nil })?.displayMessage.errorText
                merged.siblings = run.last(where: { $0.displayMessage.siblings != nil })?.displayMessage.siblings
                merged.usage = run.last(where: { $0.displayMessage.usage != nil })?.displayMessage.usage ?? first.usage

                let source = run.last?.sourceMessage ?? run[0].sourceMessage
                out.append(ProjectedTranscriptItem(displayMessage: merged, sourceMessage: source))
            }

            index = cursor
        }

        return out
    }

    // MARK: - Step 2B: Classic Merged Tool + Text Bubble (mergeToolCalls == true)

    private static func groupToolCallMessages(
        _ items: [ProjectedTranscriptItem]
    ) -> [ProjectedTranscriptItem] {
        var out: [ProjectedTranscriptItem] = []
        out.reserveCapacity(items.count)

        var index = 0
        while index < items.count {
            let current = items[index]
            guard isToolCallOnly(current.displayMessage),
                  !isTodoWriteMessage(current.displayMessage) else {
                out.append(current)
                index += 1
                continue
            }

            let first = current.displayMessage
            var toolCalls: [ToolCallItem] = []
            var reasoningOwner: ChatMessageItem?
            var cursor = index

            while cursor < items.count {
                let candidate = items[cursor].displayMessage
                guard isToolCallOnly(candidate),
                      !isTodoWriteMessage(candidate),
                      sameSpeaker(first, candidate) else {
                    break
                }
                toolCalls.append(contentsOf: candidate.toolCalls)
                if reasoningOwner == nil && (!candidate.reasoning.isEmpty || candidate.isReasoningStreaming) {
                    reasoningOwner = candidate
                }
                cursor += 1
            }

            var bodyItem: ProjectedTranscriptItem?
            if cursor < items.count {
                let next = items[cursor]
                let nextMsg = next.displayMessage
                if nextMsg.role == .assistant,
                   !nextMsg.isNotice,
                   !nextMsg.isHidden,
                   nextMsg.toolCalls.isEmpty,
                   !isTodoWriteMessage(nextMsg),
                   sameSpeaker(first, nextMsg) {
                    bodyItem = next
                    cursor += 1
                }
            }

            let members = Array(items[index..<cursor])
            let bodySource = bodyItem ?? current
            var merged = bodySource.displayMessage
            merged.id = first.id
            merged.createdAt = first.createdAt
            merged.role = .assistant
            merged.content = bodyItem?.displayMessage.content ?? ""
            merged.toolCalls = toolCalls
            if let reasoningOwner {
                merged.reasoning = reasoningOwner.reasoning
                merged.isReasoningStreaming = reasoningOwner.isReasoningStreaming
                merged.reasoningDurationMs = reasoningOwner.reasoningDurationMs
            }
            merged.attachments = members.flatMap { $0.displayMessage.attachments }
            merged.trouble = members.last(where: { $0.displayMessage.trouble != nil })?.displayMessage.trouble
            merged.errorText = members.last(where: { $0.displayMessage.errorText != nil })?.displayMessage.errorText
            merged.siblings = members.last(where: { $0.displayMessage.siblings != nil })?.displayMessage.siblings
            merged.usage = members.last(where: { $0.displayMessage.usage != nil })?.displayMessage.usage
                ?? bodySource.displayMessage.usage
            merged.isStreaming = members.contains { $0.displayMessage.isStreaming }
            merged.isIncomplete = members.contains { $0.displayMessage.isIncomplete }

            out.append(ProjectedTranscriptItem(displayMessage: merged, sourceMessage: bodySource.sourceMessage))
            index = cursor
        }

        return out
    }

    // MARK: - Helpers

    private static func hasNonEmptyText(_ text: String) -> Bool {
        !text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
    }

    private static func isToolCallOnly(_ msg: ChatMessageItem) -> Bool {
        msg.role == .assistant
            && !msg.isNotice
            && !msg.isHidden
            && !hasNonEmptyText(msg.content)
            && !msg.toolCalls.isEmpty
    }

    private static func normalizeToolName(_ raw: String) -> String {
        let collapsed = raw
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .components(separatedBy: .whitespacesAndNewlines)
            .joined()
            .lowercased()
        return collapsed.split(separator: ".").last.map(String.init) ?? collapsed
    }

    private static func isTodoWriteTool(_ name: String) -> Bool {
        let collapsed = name
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .components(separatedBy: .whitespacesAndNewlines)
            .joined()
            .lowercased()
        if collapsed == "todo.write" { return true }
        return MochyToolNameCatalog.classify(
            normalized: MochyToolNameCatalog.normalize(name)
        ) == .todoWrite
    }

    private static func isTodoWriteMessage(_ msg: ChatMessageItem) -> Bool {
        msg.role == .assistant
            && !msg.isNotice
            && !msg.isHidden
            && msg.toolCalls.contains(where: { isTodoWriteTool($0.name) })
    }

    private static func friendlyFamily(of msg: ChatMessageItem) -> FriendlyFileFamily? {
        guard isToolCallOnly(msg), !isTodoWriteMessage(msg) else { return nil }
        let names = msg.toolCalls.map { normalizeToolName($0.name) }
        if names.allSatisfy({ readToolNames.contains($0) }) { return .read }
        if names.allSatisfy({ editToolNames.contains($0) }) { return .edit }
        if names.allSatisfy({ writeToolNames.contains($0) }) { return .write }
        return nil
    }

    private static func sameSpeaker(_ a: ChatMessageItem, _ b: ChatMessageItem) -> Bool {
        a.senderAgentId == b.senderAgentId
            && a.senderName == b.senderName
            && a.senderModel == b.senderModel
            && a.senderMode == b.senderMode
            && a.isSuperseded == b.isSuperseded
    }
}
