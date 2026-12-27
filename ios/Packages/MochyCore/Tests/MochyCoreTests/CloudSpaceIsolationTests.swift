import Foundation
import Synchronization
import XCTest
@testable import MochyCore

final class CloudSpaceIsolationTests: XCTestCase {
    @MainActor
    func testCloudSpaceLateResponseFromPreviousAccountRejected() async throws {
        let host = "cs-iso-\(UUID().uuidString.prefix(8).lowercased()).test"
        let started = Mutex(GateState())
        let gateA = DispatchSemaphore(value: 0)
        let shouldFailLateA = Mutex(false)

        AsyncMockURLProtocol.register(host: host) { req in
            let auth = req.value(forHTTPHeaderField: "Authorization") ?? ""
            if auth == "Bearer tok_A" {
                let cont = started.withLock { state -> CheckedContinuation<Void, Never>? in
                    state.didStart = true
                    let pending = state.continuation
                    state.continuation = nil
                    return pending
                }
                cont?.resume()
                gateA.wait()
                if shouldFailLateA.withLock({ $0 }) {
                    return (makeHTTPResponse(url: req.url!, statusCode: 500), Data(#"{"error":"late failure"}"#.utf8))
                }
                let body = #"{"files":[{"id":"fa","name":"secret_a.txt","path":"shared/secret_a.txt","is_dir":false,"size":10,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":"shared"}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            }
            let body = #"{"files":[{"id":"fb","name":"item_b.txt","path":"shared/item_b.txt","is_dir":false,"size":20,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}],"total":1,"limit":100,"offset":0,"current_path":"shared"}"#
            return (makeHTTPResponse(url: req.url!), Data(body.utf8))
        }
        defer {
            gateA.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let origin = URL(string: "https://\(host)")!
        var activeToken = "tok_A"
        let api = APISession(urlSession: AsyncMockURLProtocol.makeSession(), activeOrigin: origin) { activeToken }
        let store = CloudSpaceStore(client: CloudSpaceClient(session: api))

        store.navigateTo("shared")
        let taskA = Task { await store.loadDirectory(path: "shared") }
        await waitForGate(started)

        activeToken = "tok_B"
        api.updateScope(origin: origin, authEpoch: 1) { activeToken }
        store.resetForScopeChange()
        store.navigateTo("shared")
        await store.loadDirectory(path: "shared")
        XCTAssertEqual(store.files.map(\.name), ["item_b.txt"])
        XCTAssertFalse(store.isLoading)

        gateA.signal()
        await taskA.value
        XCTAssertEqual(store.files.map(\.name), ["item_b.txt"])
        XCTAssertNil(store.loadError)
        XCTAssertFalse(store.isLoading)

        // Repeat with late Account A failure response.
        started.withLock { $0 = GateState() }
        shouldFailLateA.withLock { $0 = true }
        activeToken = "tok_A"
        api.updateScope(origin: origin, authEpoch: 2) { activeToken }
        store.resetForScopeChange()
        store.navigateTo("shared")
        let taskAFail = Task { await store.loadDirectory(path: "shared") }
        await waitForGate(started)

        activeToken = "tok_B"
        api.updateScope(origin: origin, authEpoch: 3) { activeToken }
        store.resetForScopeChange()
        store.navigateTo("shared")
        await store.loadDirectory(path: "shared")
        XCTAssertEqual(store.files.map(\.name), ["item_b.txt"])

        gateA.signal()
        await taskAFail.value
        XCTAssertEqual(store.files.map(\.name), ["item_b.txt"])
        XCTAssertNil(store.loadError)
        XCTAssertFalse(store.isLoading)
    }

    @MainActor
    func testCloudSpaceBatchUploadCancelsAndRejectsNextItemOnScopeSwitch() async throws {
        let host = "cs-up-\(UUID().uuidString.prefix(8).lowercased()).test"
        let started = Mutex(GateState())
        let gate = DispatchSemaphore(value: 0)
        let uploadCount = Mutex(0)

        AsyncMockURLProtocol.register(host: host) { req in
            if (req.httpMethod ?? "GET") == "POST", req.url?.path == "/api/cloud-space/files" {
                let count = uploadCount.withLock { value -> Int in
                    value += 1
                    return value
                }
                if count == 1 {
                    let cont = started.withLock { state -> CheckedContinuation<Void, Never>? in
                        state.didStart = true
                        let pending = state.continuation
                        state.continuation = nil
                        return pending
                    }
                    cont?.resume()
                    gate.wait()
                }
                let body = #"{"id":"f\#(count)","name":"file\#(count).txt","path":"dir/file\#(count).txt","is_dir":false,"size":3,"content_type":"text/plain","created_at":"2026-11-01T00:00:00Z"}"#
                return (makeHTTPResponse(url: req.url!), Data(body.utf8))
            }
            return (makeHTTPResponse(url: req.url!), Data(#"{"files":[],"total":0,"limit":100,"offset":0,"current_path":""}"#.utf8))
        }
        defer {
            gate.signal()
            AsyncMockURLProtocol.unregister(host: host)
        }

        let origin = URL(string: "https://\(host)")!
        var activeToken = "tok_A"
        let api = APISession(urlSession: AsyncMockURLProtocol.makeSession(), activeOrigin: origin) { activeToken }
        let store = CloudSpaceStore(client: CloudSpaceClient(session: api))

        let items: [(data: Data, filename: String, mimeType: String)] = [
            (Data("one".utf8), "file1.txt", "text/plain"),
            (Data("two".utf8), "file2.txt", "text/plain")
        ]
        let uploadTask = Task {
            try await store.uploadFiles(items, path: "dir")
        }
        await waitForGate(started)

        activeToken = "tok_B"
        api.updateScope(origin: origin, authEpoch: 1) { activeToken }
        store.resetForScopeChange()
        gate.signal()

        do {
            _ = try await uploadTask.value
            XCTFail("Expected CancellationError when scope switches during batch upload")
        } catch is CancellationError {
            // Expected cancellation path.
        }
        XCTAssertEqual(uploadCount.withLock { $0 }, 1)
        XCTAssertFalse(store.isUploading)
        XCTAssertNil(store.actionError)
    }

    @MainActor
    func testMediaAndPreviewAttachAuthContextOnlyForFirstPartyRequests() async throws {
        let host = "fp-auth-\(UUID().uuidString.prefix(8).lowercased()).test"
        let cdnHost = "cdn-fp-\(UUID().uuidString.prefix(8).lowercased()).test"
        let unauthorizedEpochs = Mutex<[UInt64]>([])

        MockURLProtocol.register(host: host) { req in
            switch req.url?.path ?? "" {
            case "/api/user/u1/avatar":
                return (makeHTTPResponse(url: req.url!, statusCode: 401), Data(#"{"error":"expired"}"#.utf8))
            case "/api/cloud-space/files/f1/download-url":
                let json = #"{"url":"https://\#(cdnHost)/signed","expires_in":300,"mode":"direct","size":4,"content_type":"text/plain"}"#
                return (makeHTTPResponse(url: req.url!), Data(json.utf8))
            case "/api/cloud-space/files/f1/content":
                return (makeHTTPResponse(url: req.url!, statusCode: 401), Data(#"{"error":"expired"}"#.utf8))
            default:
                return (makeHTTPResponse(url: req.url!, statusCode: 404), Data())
            }
        }
        MockURLProtocol.register(host: cdnHost) { req in
            XCTAssertNil(req.value(forHTTPHeaderField: "Authorization"))
            return (makeHTTPResponse(url: req.url!, statusCode: 401), Data())
        }
        defer {
            MockURLProtocol.unregister(host: host)
            MockURLProtocol.unregister(host: cdnHost)
        }

        let origin = URL(string: "https://\(host)")!
        let api = APISession(urlSession: MockURLProtocol.makeSession(), activeOrigin: origin) { "tok_fp" }
        api.updateScope(origin: origin, authEpoch: 7) { "tok_fp" }
        api.setUnauthorizedHandler { epoch, _ in
            unauthorizedEpochs.withLock { $0.append(epoch) }
        }

        let media = MediaDataClient(session: api)
        _ = try await media.fetchData(from: URL(string: "https://\(cdnHost)/signed")!, requiresAuth: false)
        await Task.yield()
        XCTAssertEqual(unauthorizedEpochs.withLock { $0 }, [])

        _ = try await media.fetchData(from: URL(string: "https://\(host)/api/user/u1/avatar")!, requiresAuth: true)
        await Task.yield()
        XCTAssertEqual(unauthorizedEpochs.withLock { $0 }, [7])

        unauthorizedEpochs.withLock { $0.removeAll() }
        let preview = FilePreviewClient(session: api)
        let file = PreviewFile(
            source: .cloudSpace,
            id: "f1",
            name: "a.txt",
            path: "a.txt",
            size: 4,
            contentType: "text/plain",
            previewKind: .text,
            previewable: true
        )
        do {
            _ = try await preview.fetchBlob(for: file, download: false)
            XCTFail("Expected proxy fallback to surface 401 after direct signed URL failure")
        } catch let error as MochyAPIError {
            XCTAssertTrue(error.isUnauthorized)
        }
        await Task.yield()
        XCTAssertEqual(unauthorizedEpochs.withLock { $0 }, [7])
    }

    private struct GateState: Sendable {
        var didStart = false
        var continuation: CheckedContinuation<Void, Never>?
    }

    @MainActor
    private func waitForGate(_ state: borrowing Mutex<GateState>) async {
        await withCheckedContinuation { (cont: CheckedContinuation<Void, Never>) in
            let alreadyStarted = state.withLock { current -> Bool in
                if current.didStart { return true }
                current.continuation = cont
                return false
            }
            if alreadyStarted {
                cont.resume()
            }
        }
    }
}
