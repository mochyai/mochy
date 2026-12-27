import Foundation
import Security
import Synchronization

public protocol CredentialStore: Sendable {
    func loadToken(for serverID: UUID) -> String?
    func saveToken(_ token: String, for serverID: UUID) throws
    func deleteToken(for serverID: UUID) throws
}

public enum KeychainCredentialError: LocalizedError, Equatable, Sendable {
    case encodingFailed
    case osStatus(OSStatus)

    public var errorDescription: String? {
        switch self {
        case .encodingFailed:
            return "无法编码访问令牌"
        case .osStatus(let status):
            return "系统钥匙串操作失败（OSStatus \(status)）"
        }
    }
}

public final class KeychainCredentialStore: CredentialStore, Sendable {
    public let service: String

    public init(service: String = "ai.mochy.ios.credentials") {
        self.service = service
    }

    public func loadToken(for serverID: UUID) -> String? {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverID.uuidString,
            kSecReturnData as String: true,
            kSecMatchLimit as String: kSecMatchLimitOne,
        ]
        var result: AnyObject?
        let status = SecItemCopyMatching(query as CFDictionary, &result)
        guard status == errSecSuccess, let data = result as? Data else {
            return nil
        }
        return String(data: data, encoding: .utf8)
    }

    public func saveToken(_ token: String, for serverID: UUID) throws {
        guard let data = token.data(using: .utf8) else {
            throw KeychainCredentialError.encodingFailed
        }
        let baseQuery: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverID.uuidString,
        ]
        let attributes: [String: Any] = [
            kSecValueData as String: data,
            kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly,
        ]

        let updateStatus = SecItemUpdate(baseQuery as CFDictionary, attributes as CFDictionary)
        if updateStatus == errSecSuccess {
            return
        }
        if updateStatus != errSecItemNotFound {
            throw KeychainCredentialError.osStatus(updateStatus)
        }

        var addQuery = baseQuery
        for (k, v) in attributes {
            addQuery[k] = v
        }
        let addStatus = SecItemAdd(addQuery as CFDictionary, nil)
        guard addStatus == errSecSuccess else {
            throw KeychainCredentialError.osStatus(addStatus)
        }
    }

    public func deleteToken(for serverID: UUID) throws {
        let query: [String: Any] = [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: serverID.uuidString,
        ]
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else {
            throw KeychainCredentialError.osStatus(status)
        }
    }
}

public final class InMemoryCredentialStore: CredentialStore, Sendable {
    private let tokens: Mutex<[UUID: String]>

    public init(initialTokens: [UUID: String] = [:]) {
        self.tokens = Mutex(initialTokens)
    }

    public func loadToken(for serverID: UUID) -> String? {
        tokens.withLock { $0[serverID] }
    }

    public func saveToken(_ token: String, for serverID: UUID) throws {
        tokens.withLock { $0[serverID] = token }
    }

    public func deleteToken(for serverID: UUID) throws {
        tokens.withLock { $0[serverID] = nil }
    }
}
