import Foundation
@testable import MochyCore
import XCTest

@MainActor
final class MultiMountFocusTests: XCTestCase {
    private func makeDefaults() -> UserDefaults {
        UserDefaults(suiteName: "mochy.test.multimount.\(UUID().uuidString)")!
    }

    private func makeSignedInSession(host: String) async throws -> AppSessionStore {
        let store = AppSessionStore(
            credentialStore: InMemoryCredentialStore(),
            userDefaults: makeDefaults(),
            apiSession: APISession(urlSession: MockURLProtocol.makeSession()),
            storageKeyPrefix: "test.\(UUID().uuidString.prefix(6))"
        )
        try await store.signInWithToken(origin: URL(string: "https://\(host)")!, token: "tok_test_123")
        return store
    }

    nonisolated private static func readBody(_ req: URLRequest) -> Data? {
        if let body = req.httpBody { return body }
        guard let stream = req.httpBodyStream else { return nil }
        stream.open()
        defer { stream.close() }
        var out = Data()
        var buf = [UInt8](repeating: 0, count: 4096)
        while stream.hasBytesAvailable {
            let n = stream.read(&buf, maxLength: buf.count)
            if n <= 0 { break }
            out.append(buf, count: n)
        }
        return out
    }

    func testStreamEnvironmentFocusParsesEnvironmentAndUseEnvironmentToolResults() {
        let machineJSON = #"{"environment_id":"m2","info":{"id":"m2","type":"user_machine","meta":{"name":"Studio"}}}"#
        XCTAssertEqual(
            StreamEnvironmentFocus.parseToolResult(toolName: "Environment", resultText: machineJSON),
            .machine("m2")
        )
        XCTAssertEqual(
            StreamEnvironmentFocus.parseToolResult(toolName: "use_environment", resultText: machineJSON),
            .machine("m2")
        )

        let worldJSON = #"{"environment_id":"w_dev","info":{"id":"w_dev","type":"workspace","meta":{"name":"DevBox"}}}"#
        XCTAssertEqual(
            StreamEnvironmentFocus.parseToolResult(toolName: "Environment", resultText: worldJSON),
            .sandbox(worldId: "w_dev", name: "DevBox")
        )

        let errJSON = #"{"error":"not_mounted","environment_id":"m3","info":{"id":"m3","type":"user_machine"}}"#
        XCTAssertNil(StreamEnvironmentFocus.parseToolResult(toolName: "Environment", resultText: errJSON))
        XCTAssertNil(StreamEnvironmentFocus.parseToolResult(toolName: "Bash", resultText: machineJSON))
    }

    func testReducerTracksLiveEnvironmentFocusAcrossToolHopsAndCustomMachineMount() {
        var reducer = AGUIStreamReducer()
        reducer.apply(event: .toolCallStart(toolCallId: "tc1", toolCallName: "Environment", parentMessageId: "a1"))
        reducer.apply(event: .toolCallResult(
            messageId: "tm1",
            toolCallId: "tc1",
            text: #"{"environment_id":"m2","info":{"id":"m2","type":"user_machine"}}"#,
            images: [],
            display: nil
        ))
        XCTAssertEqual(reducer.latestEnvironmentFocus, .machine("m2"))
        XCTAssertEqual(reducer.environmentFocusSeq, 1)

        // Error tool result must not override focus.
        reducer.apply(event: .toolCallStart(toolCallId: "tc2", toolCallName: "Environment", parentMessageId: "a1"))
        reducer.apply(event: .toolCallResult(
            messageId: "tm2",
            toolCallId: "tc2",
            text: #"{"environment_id":"m3","info":{"id":"m3","type":"user_machine"}}"#,
            images: [],
            display: ["is_error": .bool(true)]
        ))
        XCTAssertEqual(reducer.latestEnvironmentFocus, .machine("m2"))
        XCTAssertEqual(reducer.environmentFocusSeq, 1)

        // Switching to a workspace updates focus to sandbox world.
        reducer.apply(event: .toolCallStart(toolCallId: "tc3", toolCallName: "use_environment", parentMessageId: "a1"))
        reducer.apply(event: .toolCallResult(
            messageId: "tm3",
            toolCallId: "tc3",
            text: #"{"environment_id":"w9","info":{"id":"w9","type":"workspace","meta":{"name":"Cloud Dev"}}}"#,
            images: [],
            display: nil
        ))
        XCTAssertEqual(reducer.latestEnvironmentFocus, .sandbox(worldId: "w9", name: "Cloud Dev"))
        XCTAssertEqual(reducer.environmentFocusSeq, 2)

        // Approval-triggered custom machine_mount also updates focus.
        reducer.apply(event: .custom(name: "machine_mount", value: .object(["machine_id": .string("m1")])))
        XCTAssertEqual(reducer.latestEnvironmentFocus, .machine("m1"))
        XCTAssertEqual(reducer.environmentFocusSeq, 3)
    }

    func testHasActiveFocusSemantics() {
        XCTAssertTrue(
            BranchEnvironmentFocus.hasActiveFocus(
                mountedMachineIds: ["m1", "m2"],
                mountedWorlds: [],
                focusMachineId: "m1",
                focusWorldId: nil,
                hasSandbox: false
            )
        )
        XCTAssertFalse(
            BranchEnvironmentFocus.hasActiveFocus(
                mountedMachineIds: ["m1"],
                mountedWorlds: [],
                focusMachineId: nil,
                focusWorldId: nil,
                hasSandbox: false
            )
        )
        XCTAssertTrue(
            BranchEnvironmentFocus.hasActiveFocus(
                mountedMachineIds: [],
                mountedWorlds: [],
                focusMachineId: nil,
                focusWorldId: nil,
                hasSandbox: true
            )
        )
        XCTAssertTrue(
            BranchEnvironmentFocus.hasActiveFocus(
                mountedMachineIds: [],
                mountedWorlds: [BranchWorldMount(worldId: "w1", name: "Dev")],
                focusMachineId: nil,
                focusWorldId: "w1",
                hasSandbox: true
            )
        )
    }

    func testAdmitNewTreeEncodesInitialMultiMountEnvironment() async throws {
        let host = "ios-multimount-\(UUID().uuidString.lowercased()).test"
        let capturedBody = LockedBox<Data?>(nil)
        MockURLProtocol.register(host: host) { req in
            let path = req.url?.path ?? ""
            if req.httpMethod == "GET" && path == "/api/auth/me" {
                return (makeHTTPResponse(url: req.url!, statusCode: 200), Data(#"{"sub":"u1","email":"u@test.dev"}"#.utf8))
            }
            if req.httpMethod == "POST" && path == "/api/trees" {
                capturedBody.set(Self.readBody(req))
                let resp = #"{"tree":"t1","branch":"b1","run":"r1","queued":false}"#
                return (makeHTTPResponse(url: req.url!, statusCode: 202), Data(resp.utf8))
            }
            if req.httpMethod == "GET" && path.contains("/events") {
                return (makeHTTPResponse(url: req.url!, statusCode: 200), Data())
            }
            return (makeHTTPResponse(url: req.url!, statusCode: 200), Data("{}".utf8))
        }
        defer { MockURLProtocol.unregister(host: host) }

        let session = try await makeSignedInSession(host: host)
        let store = ChatSessionStore(session: session, userDefaults: makeDefaults())
        let initEnv = InitialBranchEnvironmentRequest(
            machineIds: ["m1", "m2"],
            worldIds: ["w1"],
            unmountedMachineIds: ["m_default"],
            focus: InitialBranchFocusRequest(kind: "machine", machineId: "m1")
        )
        let result = await store.sendMessageDetailed(
            text: "check both machines",
            initialEnvironment: initEnv,
            lockEnv: true
        )
        XCTAssertTrue(result.admitted)
        store.openNewDraft()

        let raw = try XCTUnwrap(capturedBody.get())
        let obj = try XCTUnwrap(try JSONSerialization.jsonObject(with: raw) as? [String: Any])
        XCTAssertEqual(obj["lock_env"] as? Bool, true)
        let envObj = try XCTUnwrap(obj["environment"] as? [String: Any])
        XCTAssertEqual(envObj["machine_ids"] as? [String], ["m1", "m2"])
        XCTAssertEqual(envObj["world_ids"] as? [String], ["w1"])
        XCTAssertEqual(envObj["unmounted_machine_ids"] as? [String], ["m_default"])
        let focusObj = try XCTUnwrap(envObj["focus"] as? [String: Any])
        XCTAssertEqual(focusObj["kind"] as? String, "machine")
        XCTAssertEqual(focusObj["machine_id"] as? String, "m1")
    }
}
