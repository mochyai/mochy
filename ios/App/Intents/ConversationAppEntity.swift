import AppIntents
import Foundation
import MochyCore

/// System Shortcuts / Action Button entity representing a recent Mochy conversation branch
/// synced into the shared App Group container.
struct ConversationAppEntity: AppEntity, Identifiable, Sendable {
    let id: String
    let title: String

    static let typeDisplayRepresentation: TypeDisplayRepresentation = "会话"
    static let defaultQuery = ConversationEntityQuery()

    var displayRepresentation: DisplayRepresentation {
        DisplayRepresentation(title: "\(title)")
    }
}

/// Entity query backed by the App Group recent conversation snapshot via L2 `InboundShareStore`.
struct ConversationEntityQuery: EntityStringQuery {
    func entities(for identifiers: [String]) async throws -> [ConversationAppEntity] {
        let snapshots = await MainActor.run {
            InboundShareStore.makeDefault().recentSnapshot?.conversations ?? []
        }
        let byID = Dictionary(uniqueKeysWithValues: snapshots.map { ($0.branchId, $0) })
        return identifiers.compactMap { id in
            guard let summary = byID[id] else { return nil }
            return ConversationAppEntity(id: summary.branchId, title: Self.displayTitle(for: summary))
        }
    }

    func entities(matching string: String) async throws -> [ConversationAppEntity] {
        let trimmed = string.trimmingCharacters(in: .whitespacesAndNewlines)
        let snapshots = await MainActor.run {
            InboundShareStore.makeDefault().recentSnapshot?.conversations ?? []
        }
        let filtered: [SharedConversationSummary]
        if trimmed.isEmpty {
            filtered = snapshots
        } else {
            filtered = snapshots.filter {
                $0.title.localizedCaseInsensitiveContains(trimmed)
                    || $0.branchId.localizedCaseInsensitiveContains(trimmed)
            }
        }
        return filtered.map {
            ConversationAppEntity(id: $0.branchId, title: Self.displayTitle(for: $0))
        }
    }

    func suggestedEntities() async throws -> [ConversationAppEntity] {
        let snapshots = await MainActor.run {
            InboundShareStore.makeDefault().recentSnapshot?.conversations ?? []
        }
        return snapshots.map {
            ConversationAppEntity(id: $0.branchId, title: Self.displayTitle(for: $0))
        }
    }

    private static func displayTitle(for summary: SharedConversationSummary) -> String {
        let trimmed = summary.title.trimmingCharacters(in: .whitespacesAndNewlines)
        return trimmed.isEmpty ? "未命名对话" : trimmed
    }
}
