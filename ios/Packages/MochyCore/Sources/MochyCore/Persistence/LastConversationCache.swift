import Foundation
import os

/// Per-account cache storing the last opened branch's messages (capped at 1,000,000 chars per `navigation.md` §3).
public struct LastConversationCache: Sendable {
    public static let maxCharacters = 1_000_000
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "LastConversationCache")

    private struct Envelope: Codable {
        let accountKey: String
        let branchId: String
        let messages: [ChatMessageItem]
    }

    private let storageKey: String

    public init(storageKey: String = "mochy.ios.lastConversationCache.v1") {
        self.storageKey = storageKey
    }

    public func read(
        accountKey: String,
        branchId: String,
        from defaults: UserDefaults = .standard
    ) -> [ChatMessageItem]? {
        guard let data = defaults.data(forKey: storageKey) else { return nil }
        do {
            let envelope = try MochyJSON.makeDecoder().decode(Envelope.self, from: data)
            guard envelope.accountKey == accountKey, envelope.branchId == branchId else {
                return nil
            }
            return envelope.messages
        } catch {
            Self.logger.debug("Ignoring unreadable last-conversation cache: \(error.localizedDescription)")
            return nil
        }
    }

    public func write(
        accountKey: String,
        branchId: String,
        messages: [ChatMessageItem],
        to defaults: UserDefaults = .standard
    ) {
        let totalChars = messages.reduce(0) { acc, msg in
            acc + msg.content.count + msg.reasoning.count + msg.toolCalls.reduce(0) { tAcc, tool in
                tAcc + tool.argumentsJSON.count + (tool.resultText?.count ?? 0)
            }
        }
        guard totalChars <= Self.maxCharacters else {
            defaults.removeObject(forKey: storageKey)
            return
        }
        let envelope = Envelope(accountKey: accountKey, branchId: branchId, messages: messages)
        do {
            let data = try MochyJSON.makeEncoder().encode(envelope)
            defaults.set(data, forKey: storageKey)
        } catch {
            Self.logger.error("Failed to persist last-conversation cache: \(error.localizedDescription)")
        }
    }

    public func clear(in defaults: UserDefaults = .standard) {
        defaults.removeObject(forKey: storageKey)
    }
}
