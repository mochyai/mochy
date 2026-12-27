import Foundation
import XCTest
@testable import MochyCore

final class CredentialStoreContractTests: XCTestCase {
    // MARK: - Shared CredentialStore Contract

    private func verifyContract(
        _ store: any CredentialStore,
        file: StaticString = #filePath,
        line: UInt = #line
    ) throws {
        let serverA = UUID()
        let serverB = UUID()

        // 1. Unknown server returns nil.
        XCTAssertNil(store.loadToken(for: serverA), file: file, line: line)

        // 2. Save and read back verbatim (including UTF-8 and punctuation).
        let initialToken = "tok_initial_αβγ+/=123"
        try store.saveToken(initialToken, for: serverA)
        XCTAssertEqual(store.loadToken(for: serverA), initialToken, file: file, line: line)
        XCTAssertNil(store.loadToken(for: serverB), file: file, line: line)

        // 3. Overwrite replaces existing token without affecting sibling server IDs.
        try store.saveToken("tok_b_secret", for: serverB)
        try store.saveToken("tok_a_rotated", for: serverA)
        XCTAssertEqual(store.loadToken(for: serverA), "tok_a_rotated", file: file, line: line)
        XCTAssertEqual(store.loadToken(for: serverB), "tok_b_secret", file: file, line: line)

        // 4. Delete removes only the targeted server's token and is idempotent on misses.
        try store.deleteToken(for: serverA)
        XCTAssertNil(store.loadToken(for: serverA), file: file, line: line)
        XCTAssertEqual(store.loadToken(for: serverB), "tok_b_secret", file: file, line: line)
        try store.deleteToken(for: serverA)
        try store.deleteToken(for: serverB)
        XCTAssertNil(store.loadToken(for: serverB), file: file, line: line)
    }

    func testInMemoryCredentialStoreContract() throws {
        try verifyContract(InMemoryCredentialStore())

        let seededID = UUID()
        let seeded = InMemoryCredentialStore(initialTokens: [seededID: "preloaded"])
        XCTAssertEqual(seeded.loadToken(for: seededID), "preloaded")
        try verifyContract(seeded)
    }

    func testInMemoryCredentialStoreConcurrentAccess() async throws {
        let store = InMemoryCredentialStore()
        let serverIDs = (0..<16).map { _ in UUID() }

        try await withThrowingTaskGroup(of: Void.self) { group in
            for (index, serverID) in serverIDs.enumerated() {
                group.addTask {
                    for round in 0..<25 {
                        let token = "tok-\(index)-\(round)"
                        try store.saveToken(token, for: serverID)
                        let loaded = store.loadToken(for: serverID)
                        XCTAssertEqual(loaded, token)
                    }
                    try store.deleteToken(for: serverID)
                    XCTAssertNil(store.loadToken(for: serverID))
                }
            }
            try await group.waitForAll()
        }
    }

    func testKeychainCredentialStoreConformanceAndServiceIsolation() {
        let primary: any CredentialStore = KeychainCredentialStore(service: "ai.mochy.ios.test.primary")
        let secondary = KeychainCredentialStore(service: "ai.mochy.ios.test.secondary")
        XCTAssertEqual((primary as? KeychainCredentialStore)?.service, "ai.mochy.ios.test.primary")
        XCTAssertEqual(secondary.service, "ai.mochy.ios.test.secondary")
        XCTAssertNotEqual((primary as? KeychainCredentialStore)?.service, secondary.service)
        XCTAssertNotNil(KeychainCredentialError.encodingFailed.errorDescription)
        XCTAssertTrue(KeychainCredentialError.osStatus(-25300).errorDescription?.contains("-25300") == true)
    }
}
