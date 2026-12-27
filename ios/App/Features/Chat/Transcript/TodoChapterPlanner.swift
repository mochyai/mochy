import Foundation
import MochyCore
import os

// MARK: - Todo Chapter Projection Model (`todoChapters.ts`)

enum TodoChapterStatus: String, Equatable, Sendable {
    case inProgress = "in_progress"
    case completed
    case blocked
    case failed
    case aborted
    case cancelled
}

struct TodoChapterStep: Identifiable, Equatable, Sendable {
    let id: String
    let content: String
    let status: String // "completed" | "in_progress" | "pending" | "cancelled"
}

struct TodoChapterSummary: Identifiable, Equatable, Sendable {
    let id: String
    let anchorMessageId: String
    let title: String
    let status: TodoChapterStatus
    let startedAt: Date?
    let finishedAt: Date?
    let stepCount: Int
    let steps: [TodoChapterStep]
    let forceExpanded: Bool
    let memberMessageIds: Set<String>
}

enum TodoChapterPlanner {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "TodoChapterPlanner")

    /// Extracts Plan HUD chapters from `TodoWrite` / `update_plan` calls in the transcript.
    static func project(
        messages: [ChatMessageItem],
        pendingQuestions: [PendingQuestionItem],
        isStreaming: Bool
    ) -> [String: TodoChapterSummary] {
        var chaptersByAnchor: [String: TodoChapterSummary] = [:]
        let pendingCallIds = Set(pendingQuestions.filter(\.isPending).map(\.toolCallId))

        for (index, message) in messages.enumerated() where message.role == .assistant && !message.isSuperseded {
            guard let todoCall = message.toolCalls.last(where: { isTodoTool($0.name) }),
                  let parsedSteps = parseTodos(from: todoCall.argumentsJSON),
                  !parsedSteps.isEmpty else {
                continue
            }

            let activeStep = parsedSteps.first(where: { $0.status == "in_progress" })
                ?? parsedSteps.last(where: { $0.status == "completed" })
                ?? parsedSteps.first!

            var memberIds: Set<String> = []
            var stepCount = 0
            var hasPending = message.toolCalls.contains(where: { pendingCallIds.contains($0.id) })
            var hasFailed = message.errorText != nil || message.trouble?.kind == .error
            var lastDate = message.createdAt

            var cursor = index + 1
            while cursor < messages.count {
                let candidate = messages[cursor]
                if candidate.role == .user { break }
                if candidate.toolCalls.contains(where: { isTodoTool($0.name) }) { break }
                if !candidate.isSuperseded {
                    memberIds.insert(candidate.id)
                    stepCount += max(1, candidate.toolCalls.count)
                    if candidate.toolCalls.contains(where: { pendingCallIds.contains($0.id) }) {
                        hasPending = true
                    }
                    if candidate.errorText != nil || candidate.trouble?.kind == .error {
                        hasFailed = true
                    }
                    lastDate = candidate.createdAt
                }
                cursor += 1
            }

            let isLastChapter = cursor >= messages.count
            let status: TodoChapterStatus = {
                if hasPending { return .blocked }
                if hasFailed { return .failed }
                if activeStep.status == "cancelled" { return .cancelled }
                if activeStep.status == "completed" && parsedSteps.allSatisfy({ $0.status == "completed" || $0.status == "cancelled" }) {
                    return .completed
                }
                if isStreaming && isLastChapter { return .inProgress }
                if message.isIncomplete { return .aborted }
                return activeStep.status == "in_progress" ? (isLastChapter && isStreaming ? .inProgress : .completed) : .completed
            }()

            chaptersByAnchor[message.id] = TodoChapterSummary(
                id: "chapter-\(message.id)-\(todoCall.id)",
                anchorMessageId: message.id,
                title: activeStep.content,
                status: status,
                startedAt: message.createdAt,
                finishedAt: status == .inProgress ? nil : lastDate,
                stepCount: stepCount,
                steps: parsedSteps,
                forceExpanded: status == .blocked,
                memberMessageIds: memberIds
            )
        }
        return chaptersByAnchor
    }

    static func isTodoTool(_ name: String) -> Bool {
        let key = name.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: " ", with: "")
            .replacingOccurrences(of: "-", with: "_")
            .lowercased()
        return key == "todowrite" || key == "todo_write" || key == "update_plan" || key == "write_todos"
    }

    private static func parseTodos(from raw: String) -> [TodoChapterStep]? {
        guard let data = raw.data(using: .utf8) else { return nil }
        let obj: [String: Any]
        do {
            guard let parsed = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                return nil
            }
            obj = parsed
        } catch {
            logger.debug("Ignoring malformed TodoWrite JSON: \(error.localizedDescription)")
            return nil
        }
        let rawList = (obj["todos"] as? [[String: Any]]) ?? (obj["plan"] as? [[String: Any]]) ?? []
        var steps: [TodoChapterStep] = []
        for (idx, item) in rawList.enumerated() {
            let content = (item["content"] as? String) ?? (item["step"] as? String) ?? (item["title"] as? String) ?? ""
            guard !content.isEmpty else { continue }
            let status = (item["status"] as? String)?.lowercased() ?? "pending"
            steps.append(TodoChapterStep(id: "\(idx)-\(content)", content: content, status: status))
        }
        return steps
    }
}
