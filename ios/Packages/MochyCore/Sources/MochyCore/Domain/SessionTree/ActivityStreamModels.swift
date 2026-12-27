import Foundation

/// Search result carrying both the existing `BranchBrief` and `previous_titles` from
/// `GET /api/activity/search?q=...`, matching `web/src/features/chat/api/activityApi.ts`.
public struct ActivitySearchResultItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String { branch.branchId }
    public var branch: BranchBrief
    public var previousTitles: [String]

    public init(branch: BranchBrief, previousTitles: [String] = []) {
        self.branch = branch
        self.previousTitles = previousTitles
    }

    /// Returns the first historical title matching `query` (case-insensitive) when the current
    /// title itself does not already match, matching Web sidebar search subtitle rules.
    public func matchedPreviousTitle(for query: String) -> String? {
        let needle = query.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !needle.isEmpty else { return nil }
        if branch.title.lowercased().contains(needle) {
            return nil
        }
        return previousTitles.first { $0.lowercased().contains(needle) }
    }

    private enum ExtraKeys: String, CodingKey {
        case previousTitles = "previous_titles"
    }

    public init(from decoder: Decoder) throws {
        self.branch = try BranchBrief(from: decoder)
        let extra = try decoder.container(keyedBy: ExtraKeys.self)
        self.previousTitles = try extra.decodeIfPresent([String].self, forKey: .previousTitles) ?? []
    }

    public func encode(to encoder: Encoder) throws {
        try branch.encode(to: encoder)
        if !previousTitles.isEmpty {
            var extra = encoder.container(keyedBy: ExtraKeys.self)
            try extra.encode(previousTitles, forKey: .previousTitles)
        }
    }
}

/// Tree delta in `POST /api/activity/stream` (`snapshot` / `trees` events) including
/// incremental `deleted` and `unchanged` flags matching `activityApi.ts`.
public struct ActivityTreeDelta: Codable, Equatable, Sendable {
    public var version: Int64
    public var deleted: Bool
    public var unchanged: Bool
    public var branches: [BranchBrief]

    public init(
        version: Int64 = 0,
        deleted: Bool = false,
        unchanged: Bool = false,
        branches: [BranchBrief] = []
    ) {
        self.version = version
        self.deleted = deleted
        self.unchanged = unchanged
        self.branches = branches
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.version = try c.decodeIfPresent(Int64.self, forKey: .version) ?? 0
        self.deleted = try c.decodeIfPresent(Bool.self, forKey: .deleted) ?? false
        self.unchanged = try c.decodeIfPresent(Bool.self, forKey: .unchanged) ?? false
        self.branches = try c.decodeIfPresent([BranchBrief].self, forKey: .branches) ?? []
    }
}

/// Typed event decoded from `POST /api/activity/stream`.
public enum ActivityStreamEvent: Equatable, Sendable {
    case snapshot(trees: [String: ActivityTreeDelta], nextCursor: String?)
    case trees([String: ActivityTreeDelta])
    case prefChanged(PreferenceTopic)
    case presetsChanged
    case branchSelectionChanged(branchId: String)
}
