import Foundation

/// Shared Live Activity content state used by both the iOS app and ActivityKit widget extension.
/// Encodes and decodes `startedAt` and `updatedAt` as Unix epoch seconds to match APNs `aps.content-state` JSON.
public struct MochyRunActivityState: Codable, Hashable, Sendable {
    public enum Phase: String, Codable, Hashable, Sendable {
        case thinking
        case runningTool
        case responding
        case waitingQuestion
        case succeeded
        case failed
        case cancelled
    }

    public var branchId: String
    public var title: String
    public var phase: Phase
    public var statusText: String
    public var activeToolName: String?
    public var startedAt: Date
    public var updatedAt: Date
    public var hasPendingQuestion: Bool

    public init(
        branchId: String,
        title: String,
        phase: Phase,
        statusText: String,
        activeToolName: String? = nil,
        startedAt: Date = Date(),
        updatedAt: Date = Date(),
        hasPendingQuestion: Bool = false
    ) {
        self.branchId = branchId
        self.title = title
        self.phase = phase
        self.statusText = statusText
        self.activeToolName = activeToolName
        self.startedAt = startedAt
        self.updatedAt = updatedAt
        self.hasPendingQuestion = hasPendingQuestion
    }

    private enum CodingKeys: String, CodingKey {
        case branchId
        case title
        case phase
        case statusText
        case activeToolName
        case startedAt
        case updatedAt
        case hasPendingQuestion
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.branchId = try c.decode(String.self, forKey: .branchId)
        self.title = try c.decodeIfPresent(String.self, forKey: .title) ?? ""
        self.phase = try c.decode(Phase.self, forKey: .phase)
        self.statusText = try c.decodeIfPresent(String.self, forKey: .statusText) ?? ""
        self.activeToolName = try c.decodeIfPresent(String.self, forKey: .activeToolName)
        let startedEpoch = try Self.decodeUnixSeconds(from: c, forKey: .startedAt)
        let updatedEpoch = try Self.decodeUnixSeconds(from: c, forKey: .updatedAt)
        self.startedAt = Date(timeIntervalSince1970: startedEpoch)
        self.updatedAt = Date(timeIntervalSince1970: updatedEpoch)
        self.hasPendingQuestion = try c.decodeIfPresent(Bool.self, forKey: .hasPendingQuestion) ?? false
    }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(branchId, forKey: .branchId)
        try c.encode(title, forKey: .title)
        try c.encode(phase, forKey: .phase)
        try c.encode(statusText, forKey: .statusText)
        try c.encodeIfPresent(activeToolName, forKey: .activeToolName)
        try c.encode(startedAt.timeIntervalSince1970, forKey: .startedAt)
        try c.encode(updatedAt.timeIntervalSince1970, forKey: .updatedAt)
        try c.encode(hasPendingQuestion, forKey: .hasPendingQuestion)
    }

    private static func decodeUnixSeconds(
        from container: KeyedDecodingContainer<CodingKeys>,
        forKey key: CodingKeys
    ) throws -> TimeInterval {
        do {
            return try container.decode(TimeInterval.self, forKey: key)
        } catch {
            // Try integer epoch or ISO8601 string wire representations.
        }
        do {
            return TimeInterval(try container.decode(Int64.self, forKey: key))
        } catch {
            // Fall through to ISO8601 string parsing.
        }
        do {
            let raw = try container.decode(String.self, forKey: key)
            if let date = MochyJSON.parseISO8601(raw) {
                return date.timeIntervalSince1970
            }
        } catch {
            // Missing or unrecognized timestamp defaults to Unix epoch 0.
        }
        return 0
    }
}
