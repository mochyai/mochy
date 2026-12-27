import Foundation
import Synchronization
import XCTest

enum FixtureLoader {
    /// Resolves a path relative to the repository root (4 levels above `ios/Packages/MochyCore`).
    static func repoURL(_ relativePath: String, filePath: StaticString = #filePath) -> URL {
        // filePath = <repo>/ios/Packages/MochyCore/Tests/MochyCoreTests/FixtureLoader.swift
        let fileURL = URL(fileURLWithPath: "\(filePath)")
        let repoRoot = fileURL
            .deletingLastPathComponent() // MochyCoreTests
            .deletingLastPathComponent() // Tests
            .deletingLastPathComponent() // MochyCore
            .deletingLastPathComponent() // Packages
            .deletingLastPathComponent() // ios
            .deletingLastPathComponent() // <repo>
        return repoRoot.appendingPathComponent(relativePath)
    }

    static func loadData(_ relativePath: String, filePath: StaticString = #filePath) throws -> Data {
        let url = repoURL(relativePath, filePath: filePath)
        return try Data(contentsOf: url)
    }
}

/// Thread-safe URLProtocol stub scoped by request host for Swift 6 unit tests.
final class MockURLProtocol: URLProtocol {
    typealias Handler = @Sendable (URLRequest) throws -> (HTTPURLResponse, Data)

    private static let handlersByHost = Mutex<[String: Handler]>([:])

    static func register(host: String, handler: @escaping Handler) {
        let key = host.lowercased()
        handlersByHost.withLock { $0[key] = handler }
    }

    static func unregister(host: String) {
        let key = host.lowercased()
        handlersByHost.withLock { _ = $0.removeValue(forKey: key) }
    }

    static func makeSession() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [MockURLProtocol.self]
        return URLSession(configuration: config)
    }

    override class func canInit(with request: URLRequest) -> Bool {
        true
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest {
        request
    }

    override func startLoading() {
        let host = (request.url?.host ?? "").lowercased()
        let handler = Self.handlersByHost.withLock { $0[host] }

        guard let handler else {
            client?.urlProtocol(
                self,
                didFailWithError: NSError(
                    domain: "MockURLProtocol",
                    code: -1,
                    userInfo: [NSLocalizedDescriptionKey: "No mock handler for host \(host)"]
                )
            )
            return
        }

        // Materialize httpBodyStream into httpBody if URLSession moved it into a stream.
        var normalizedRequest = request
        if normalizedRequest.httpBody == nil, let stream = normalizedRequest.httpBodyStream {
            stream.open()
            var data = Data()
            var buffer = [UInt8](repeating: 0, count: 4096)
            while stream.hasBytesAvailable {
                let read = stream.read(&buffer, maxLength: buffer.count)
                if read <= 0 { break }
                data.append(buffer, count: read)
            }
            stream.close()
            normalizedRequest.httpBody = data
        }

        do {
            let (response, data) = try handler(normalizedRequest)
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishLoading(self)
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

/// Concurrent URLProtocol stub that executes handlers off CFNetwork's loader queue so gated
/// in-flight requests do not block subsequent requests to the same or different hosts.
final class AsyncMockURLProtocol: URLProtocol {
    typealias Handler = @Sendable (URLRequest) throws -> (HTTPURLResponse, Data)

    private static let handlersByHost = Mutex<[String: Handler]>([:])
    private static let queue = DispatchQueue(label: "mochy.test.async-mock", attributes: .concurrent)

    static func register(host: String, handler: @escaping Handler) {
        let key = host.lowercased()
        handlersByHost.withLock { $0[key] = handler }
    }

    static func unregister(host: String) {
        let key = host.lowercased()
        handlersByHost.withLock { _ = $0.removeValue(forKey: key) }
    }

    static func makeSession() -> URLSession {
        let config = URLSessionConfiguration.ephemeral
        config.protocolClasses = [AsyncMockURLProtocol.self]
        return URLSession(configuration: config)
    }

    override class func canInit(with request: URLRequest) -> Bool {
        true
    }

    override class func canonicalRequest(for request: URLRequest) -> URLRequest {
        request
    }

    override func startLoading() {
        let host = (request.url?.host ?? "").lowercased()
        let handler = Self.handlersByHost.withLock { $0[host] }
        let capturedRequest = materializeBody(for: request)
        guard let handler else {
            client?.urlProtocol(
                self,
                didFailWithError: NSError(
                    domain: "AsyncMockURLProtocol",
                    code: -1,
                    userInfo: [NSLocalizedDescriptionKey: "No async mock handler for host \(host)"]
                )
            )
            return
        }
        let capturedClient = client
        let proto = self
        Self.queue.async {
            do {
                let (response, data) = try handler(capturedRequest)
                capturedClient?.urlProtocol(proto, didReceive: response, cacheStoragePolicy: .notAllowed)
                capturedClient?.urlProtocol(proto, didLoad: data)
                capturedClient?.urlProtocolDidFinishLoading(proto)
            } catch {
                capturedClient?.urlProtocol(proto, didFailWithError: error)
            }
        }
    }

    override func stopLoading() {}

    private func materializeBody(for raw: URLRequest) -> URLRequest {
        var copy = raw
        if copy.httpBody == nil, let stream = copy.httpBodyStream {
            stream.open()
            var data = Data()
            var buffer = [UInt8](repeating: 0, count: 4096)
            while stream.hasBytesAvailable {
                let read = stream.read(&buffer, maxLength: buffer.count)
                if read <= 0 { break }
                data.append(buffer, count: read)
            }
            stream.close()
            copy.httpBody = data
        }
        return copy
    }
}

func makeHTTPResponse(
    url: URL,
    statusCode: Int = 200,
    headers: [String: String] = ["Content-Type": "application/json"]
) -> HTTPURLResponse {
    HTTPURLResponse(url: url, statusCode: statusCode, httpVersion: "HTTP/1.1", headerFields: headers)!
}
