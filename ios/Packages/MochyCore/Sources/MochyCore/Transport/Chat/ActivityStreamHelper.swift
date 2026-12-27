import Foundation
import os

/// Request and SSE parser helpers for `POST /api/activity/stream`.
public enum ActivityStreamHelper {
    public static let defaultPageLimit = 50
    private static let branchSelectionPrefix = "agent.branch_selection:"
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ActivityStreamHelper")

    private struct StreamRequestBody: Encodable {
        let limit: Int
        let known: [String: Int64]?
    }

    private struct TreesPayload: Decodable {
        let trees: [String: ActivityTreeDelta]?
        let nextCursor: String?

        private enum CodingKeys: String, CodingKey {
            case trees
            case nextCursor = "next_cursor"
        }
    }

    private struct PrefChangedPayload: Decodable {
        let topic: String?
    }

    @MainActor
    public static func makeStreamRequest(
        session: APISession,
        limit: Int = defaultPageLimit,
        known: [String: Int64] = [:]
    ) throws -> URLRequest {
        let payload = StreamRequestBody(limit: limit, known: known.isEmpty ? nil : known)
        let body = try JSONEncoder().encode(payload)
        var request = try session.authorizedRequest(path: "/api/activity/stream", method: "POST", body: body)
        request.setValue("text/event-stream", forHTTPHeaderField: "Accept")
        return request
    }

    /// Parses one SSE event emitted by `POST /api/activity/stream`.
    /// A `pref-changed` with topic `"*"` returns `.prefChanged(.all)` (callers should also
    /// refresh presets and branch selections, matching `activityApi.ts`).
    public static func parseEvent(_ sseEvent: SSEEvent) -> ActivityStreamEvent? {
        guard let data = sseEvent.data.data(using: .utf8) else { return nil }
        do {
            switch sseEvent.event {
            case "snapshot":
                let payload = try MochyJSON.makeDecoder().decode(TreesPayload.self, from: data)
                return .snapshot(trees: payload.trees ?? [:], nextCursor: payload.nextCursor)
            case "trees":
                let payload = try MochyJSON.makeDecoder().decode(TreesPayload.self, from: data)
                return .trees(payload.trees ?? [:])
            case "pref-changed":
                let payload = try JSONDecoder().decode(PrefChangedPayload.self, from: data)
                guard let topic = payload.topic else { return nil }
                if topic == "agent.presets" {
                    return .presetsChanged
                }
                if topic.hasPrefix(branchSelectionPrefix) {
                    let branchId = String(topic.dropFirst(branchSelectionPrefix.count))
                    return branchId.isEmpty ? nil : .branchSelectionChanged(branchId: branchId)
                }
                if let prefTopic = PreferenceTopic(rawValue: topic) {
                    return .prefChanged(prefTopic)
                }
                return nil
            default:
                return nil
            }
        } catch {
            logger.debug("Ignoring malformed activity SSE event '\(sseEvent.event ?? "")': \(error.localizedDescription)")
            return nil
        }
    }
}
