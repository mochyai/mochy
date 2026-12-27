import Foundation
import os

/// Persistence store for `AskUserDraftRecord` backed by an injected `UserDefaults`.
@MainActor
public final class AskUserDraftStore: Sendable {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "AskUserDraftStore")

    private let userDefaults: UserDefaults

    public init(userDefaults: UserDefaults = .standard) {
        self.userDefaults = userDefaults
    }

    public static func storageKey(questionId: String) -> String {
        "mochy.askUser.draft.\(questionId)"
    }

    public func load(key: String) -> AskUserDraftRecord? {
        guard let data = userDefaults.data(forKey: key) else { return nil }
        do {
            return try JSONDecoder().decode(AskUserDraftRecord.self, from: data)
        } catch {
            Self.logger.debug("Ignoring corrupted AskUser draft for key \(key): \(error.localizedDescription)")
            return nil
        }
    }

    public func save(_ record: AskUserDraftRecord, key: String) {
        do {
            let data = try JSONEncoder().encode(record)
            userDefaults.set(data, forKey: key)
        } catch {
            Self.logger.error("Failed to encode AskUser draft for key \(key): \(error.localizedDescription)")
        }
    }

    public func clear(key: String) {
        userDefaults.removeObject(forKey: key)
    }
}
