import MochyCore
import UIKit

/// One line of work: its head row and nested sibling branches, newest first.
struct ConversationLine: Identifiable, Sendable {
    let key: String
    var head: ConversationSummary
    var branches: [ConversationSummary]
    var updatedAt: Date

    var id: String { key }
}

/// Metadata controlling how a row renders in the sidebar (indentation, backing plate, branch chip).
struct SidebarRowPlace: Equatable, Sendable {
    struct LineInfo: Equatable, Sendable {
        let key: String
        let branchCount: Int
        let expanded: Bool
    }

    let nested: Bool
    let underPin: Bool
    let time: Date
    let line: LineInfo?
    let matchedPreviousTitle: String?
    let subagentStarter: String?
}

/// Unified renderable entry inside the sidebar list (day divider, conversation row, or ephemeral draft).
enum SidebarListItem: Identifiable {
    case rule(key: String, label: String)
    case row(key: String, conversation: ConversationSummary, place: SidebarRowPlace)
    case draft(SidebarDraftEntry)

    var id: String {
        switch self {
        case .rule(let key, _): key
        case .row(let key, _, _): key
        case .draft(let entry): "draft:\(entry.key)"
        }
    }

    var underPin: Bool {
        if case .row(_, _, let place) = self {
            return place.underPin
        }
        return false
    }
}

/// Pure display-list builder matching `web/src/components/chat/conversationListDisplay.ts`.
enum SidebarDisplayBuilder {
    /// Day dividers below the pinned run: today and yesterday have NO heading because their
    /// timestamps already identify them; older items divide into `本周`, `本月`, and `更早`.
    static func conversationDayGroup(
        for date: Date,
        now: Date = Date(),
        calendar: Calendar = .current
    ) -> String? {
        let startOfToday = calendar.startOfDay(for: now)
        if let startOfYesterday = calendar.date(byAdding: .day, value: -1, to: startOfToday),
           date >= startOfYesterday {
            return nil
        }

        let weekday = calendar.component(.weekday, from: startOfToday)
        let daysSinceMonday = (weekday + 5) % 7
        if let startOfWeek = calendar.date(byAdding: .day, value: -daysSinceMonday, to: startOfToday),
           date >= startOfWeek {
            return "本周"
        }

        let dateComps = calendar.dateComponents([.year, .month], from: date)
        let nowComps = calendar.dateComponents([.year, .month], from: startOfToday)
        if dateComps.year == nowComps.year && dateComps.month == nowComps.month {
            return "本月"
        }
        return "更早"
    }

    /// Resolves who started a subagent conversation: parent branch title if listed, else agent name.
    static func subagentStarter(
        for conversation: ConversationSummary,
        allEntries: [ConversationSummary]
    ) -> String? {
        guard let origin = conversation.branch.origin else { return nil }
        if let parentId = origin.parentBranchId,
           let parent = allEntries.first(where: { $0.branchId == parentId }),
           !parent.title.isEmpty {
            return parent.title
        }
        let spawned = origin.spawnedByAgentName?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        return spawned.isEmpty ? nil : spawned
    }

    /// Groups list-ordered entries into work lines matching `conversationLines()`.
    static func groupIntoLines(_ entries: [ConversationSummary]) -> [ConversationLine] {
        var order: [String] = []
        var map: [String: ConversationLine] = [:]

        for entry in entries {
            let group = entry.branch.group?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            let alone = group.isEmpty || (entry.pinned && !entry.branch.isPrimary)
            let key = alone ? entry.branchId : "\(entry.treeId):\(group)"

            if var existing = map[key] {
                if entry.updatedAt > existing.updatedAt {
                    existing.updatedAt = entry.updatedAt
                }
                if entry.branch.isPrimary && !existing.head.branch.isPrimary {
                    existing.branches.insert(existing.head, at: 0)
                    existing.head = entry
                } else {
                    existing.branches.append(entry)
                }
                map[key] = existing
            } else {
                order.append(key)
                map[key] = ConversationLine(
                    key: key,
                    head: entry,
                    branches: [],
                    updatedAt: entry.updatedAt
                )
            }
        }

        return order.compactMap { map[$0] }.sorted { lhs, rhs in
            if lhs.head.pinned != rhs.head.pinned {
                return lhs.head.pinned && !rhs.head.pinned
            }
            if lhs.updatedAt != rhs.updatedAt {
                return lhs.updatedAt > rhs.updatedAt
            }
            return lhs.head.branchId > rhs.head.branchId
        }
    }

    /// Builds the ordered list items (pinned + unpinned + day dividers + ephemeral draft).
    static func buildItems(
        allConversations: [ConversationSummary],
        searchItems: [ActivitySearchResultItem],
        searchQuery: String,
        isSearching: Bool,
        hideSubagents: Bool,
        activeBranchId: String?,
        expandedLines: Set<String>,
        draft: SidebarDraftEntry?,
        now: Date = Date()
    ) -> [SidebarListItem] {
        if isSearching {
            let filtered = searchItems.filter {
                !hideSubagents || !$0.branch.isSubagent || $0.branch.branchId == activeBranchId
            }
            return filtered.map { result in
                let summary = ConversationSummary(branch: result.branch)
                let place = SidebarRowPlace(
                    nested: false,
                    underPin: summary.pinned,
                    time: summary.updatedAt,
                    line: nil,
                    matchedPreviousTitle: result.matchedPreviousTitle(for: searchQuery),
                    subagentStarter: summary.isSubagent
                        ? subagentStarter(for: summary, allEntries: allConversations)
                        : nil
                )
                return .row(key: summary.branchId, conversation: summary, place: place)
            }
        }

        let visible = allConversations.filter {
            !hideSubagents || !$0.isSubagent || $0.branchId == activeBranchId
        }
        let lines = groupIntoLines(visible)

        enum FeedEntry {
            case line(ConversationLine)
            case draft(SidebarDraftEntry)

            var isPinned: Bool {
                if case .line(let l) = self { return l.head.pinned }
                return false
            }

            var sortDate: Date {
                switch self {
                case .line(let l): l.updatedAt
                case .draft(let d): d.listedAt
                }
            }
        }

        var combined: [FeedEntry] = lines.map { .line($0) }
        if let draft {
            combined.append(.draft(draft))
        }
        combined.sort { lhs, rhs in
            if lhs.isPinned != rhs.isPinned { return lhs.isPinned && !rhs.isPinned }
            return lhs.sortDate > rhs.sortDate
        }

        var items: [SidebarListItem] = []
        var shownRules = Set<String>()

        for entry in combined {
            switch entry {
            case .draft(let draftEntry):
                items.append(.draft(draftEntry))

            case .line(let line):
                let underPin = line.head.pinned
                if !underPin, let label = conversationDayGroup(for: line.updatedAt, now: now),
                   shownRules.insert(label).inserted {
                    items.append(.rule(key: "rule:\(label)", label: label))
                }

                let isExpanded = expandedLines.contains(line.key)
                let lineInfo: SidebarRowPlace.LineInfo? = line.branches.isEmpty
                    ? nil
                    : SidebarRowPlace.LineInfo(
                        key: line.key,
                        branchCount: line.branches.count,
                        expanded: isExpanded
                    )
                let headPlace = SidebarRowPlace(
                    nested: false,
                    underPin: underPin,
                    time: line.updatedAt,
                    line: lineInfo,
                    matchedPreviousTitle: nil,
                    subagentStarter: line.head.isSubagent
                        ? subagentStarter(for: line.head, allEntries: allConversations)
                        : nil
                )
                items.append(.row(key: line.head.branchId, conversation: line.head, place: headPlace))

                let sortedBranches = line.branches.sorted { $0.updatedAt > $1.updatedAt }
                for branch in sortedBranches {
                    let staysVisible = branch.branchId == activeBranchId || branch.isRunning || branch.hasUnread
                    guard isExpanded || staysVisible else { continue }
                    let nestedPlace = SidebarRowPlace(
                        nested: true,
                        underPin: underPin,
                        time: branch.updatedAt,
                        line: nil,
                        matchedPreviousTitle: nil,
                        subagentStarter: nil
                    )
                    items.append(.row(key: "nested:\(branch.branchId)", conversation: branch, place: nestedPlace))
                }
            }
        }

        return items
    }

    /// Computes uniform time-label width for pinned rows so all pin icons align vertically.
    static func pinnedTimeWidth(for items: [SidebarListItem], now: Date = Date()) -> CGFloat {
        let font = UIFont.monospacedSystemFont(ofSize: 11, weight: .regular)
        let attrs: [NSAttributedString.Key: Any] = [.font: font]
        var maxWidth: CGFloat = 0
        for item in items {
            guard case .row(_, let conv, let place) = item, conv.pinned else { continue }
            let label = ConversationTimestampFormatter.string(for: place.time, now: now)
            let width = ceil((label as NSString).size(withAttributes: attrs).width)
            if width > maxWidth { maxWidth = width }
        }
        return maxWidth
    }

    /// Builds a display `ConversationSummary` + `SidebarRowPlace` pair for an ephemeral draft row.
    static func draftRowModel(for draft: SidebarDraftEntry) -> (ConversationSummary, SidebarRowPlace) {
        let branch = BranchBrief(
            branchId: draft.key,
            treeId: "",
            title: "新对话",
            lastMessage: draft.text,
            createdAt: draft.listedAt,
            updatedAt: draft.listedAt
        )
        let place = SidebarRowPlace(
            nested: false,
            underPin: false,
            time: draft.listedAt,
            line: nil,
            matchedPreviousTitle: nil,
            subagentStarter: nil
        )
        return (ConversationSummary(branch: branch), place)
    }
}

/// Concise sidebar timestamp formatter (`刚刚` / `HH:mm` / `昨天` / `M/d`).
enum ConversationTimestampFormatter {
    static func string(for date: Date, now: Date = Date(), calendar: Calendar = .current) -> String {
        let elapsed = now.timeIntervalSince(date)
        if elapsed >= -60 && elapsed < 60 {
            return "刚刚"
        }
        if calendar.isDate(date, inSameDayAs: now) {
            let comps = calendar.dateComponents([.hour, .minute], from: date)
            return String(format: "%02d:%02d", comps.hour ?? 0, comps.minute ?? 0)
        }
        let startOfToday = calendar.startOfDay(for: now)
        if let startOfYesterday = calendar.date(byAdding: .day, value: -1, to: startOfToday),
           date >= startOfYesterday && date < startOfToday {
            return "昨天"
        }
        let comps = calendar.dateComponents([.month, .day], from: date)
        return "\(comps.month ?? 1)/\(comps.day ?? 1)"
    }
}
