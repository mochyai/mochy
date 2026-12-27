import Foundation
import os

private let bindingsLogger = Logger(subsystem: "ai.mochy.ios", category: "SettingsAdminBindings")

extension SettingsAdminClient {
    private struct VersionEnvelope: Decodable {
        let version: Int?
    }

    private static func decodeOptionalVersion(from data: Data) -> Int? {
        guard !data.isEmpty else { return nil }
        do {
            return try HTTPHelper.decode(VersionEnvelope.self, from: data).version
        } catch {
            bindingsLogger.debug("Binding mutation response carried no version envelope: \(error.localizedDescription)")
            return nil
        }
    }

    // MARK: - Channel Bindings

    @discardableResult
    public func addBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String? = nil,
        supportedFormats: [String]? = nil,
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        let channelId = target.channelId ?? providerId
        if modelId.isEmpty {
            struct Payload: Encodable {
                let version: Int
                let upstream: String
                let formats: [String]?
            }
            let body = try JSONEncoder().encode(
                Payload(
                    version: target.channelVersion ?? 1,
                    upstream: overrideApiId ?? "",
                    formats: supportedFormats
                )
            )
            let req = try session.authorizedRequest(
                path: "/api/channels/\(HTTPHelper.encodePathSegment(channelId))/unlinked",
                method: "POST",
                body: body
            )
            let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
            try HTTPHelper.validate(data: data, response: resp)
            return Self.decodeOptionalVersion(from: data)
        }
        struct BindPayload: Encodable {
            let version: Int
            let channel: String
            let upstream: String
            let formats: [String]?
        }
        let catalogId = target.catalogId ?? modelId
        let body = try JSONEncoder().encode(
            BindPayload(
                version: target.modelVersion ?? 1,
                channel: channelId,
                upstream: (overrideApiId?.isEmpty == false) ? overrideApiId! : modelId,
                formats: supportedFormats
            )
        )
        let req = try session.authorizedRequest(
            path: "/api/catalog/\(HTTPHelper.encodePathSegment(catalogId))/bind",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return Self.decodeOptionalVersion(from: data)
    }

    @discardableResult
    public func updateBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String,
        supportedFormats: [String],
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        let channelId = target.channelId ?? providerId
        if modelId.isEmpty {
            struct Payload: Encodable {
                let version: Int
                let upstream: String
                let formats: [String]
            }
            let body = try JSONEncoder().encode(
                Payload(version: target.channelVersion ?? 1, upstream: overrideApiId, formats: supportedFormats)
            )
            let req = try session.authorizedRequest(
                path: "/api/channels/\(HTTPHelper.encodePathSegment(channelId))/unlinked",
                method: "PUT",
                body: body
            )
            let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
            try HTTPHelper.validate(data: data, response: resp)
            return Self.decodeOptionalVersion(from: data)
        }
        struct Payload: Encodable {
            let version: Int
            let channel: String
            let upstream: String
            let formats: [String]
        }
        let catalogId = target.catalogId ?? modelId
        let body = try JSONEncoder().encode(
            Payload(
                version: target.modelVersion ?? 1,
                channel: channelId,
                upstream: overrideApiId.isEmpty ? modelId : overrideApiId,
                formats: supportedFormats
            )
        )
        let req = try session.authorizedRequest(
            path: "/api/catalog/\(HTTPHelper.encodePathSegment(catalogId))/bindings",
            method: "PUT",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return Self.decodeOptionalVersion(from: data)
    }

    @discardableResult
    public func deleteBinding(
        providerId: String,
        modelId: String,
        overrideApiId: String? = nil,
        target: BindingTarget = BindingTarget()
    ) async throws -> Int? {
        let channelId = target.channelId ?? providerId
        if modelId.isEmpty {
            let req = try session.authorizedRequest(
                path: "/api/channels/\(HTTPHelper.encodePathSegment(channelId))/unlinked",
                method: "DELETE",
                queryItems: [
                    URLQueryItem(name: "version", value: String(target.channelVersion ?? 1)),
                    URLQueryItem(name: "upstream", value: overrideApiId ?? ""),
                ]
            )
            let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
            try HTTPHelper.validate(data: data, response: resp)
            return Self.decodeOptionalVersion(from: data)
        }
        struct Payload: Encodable {
            let version: Int
            let channel: String
            let upstream: String
        }
        let catalogId = target.catalogId ?? modelId
        let body = try JSONEncoder().encode(
            Payload(
                version: target.modelVersion ?? 1,
                channel: channelId,
                upstream: (overrideApiId?.isEmpty == false) ? overrideApiId! : modelId
            )
        )
        let req = try session.authorizedRequest(
            path: "/api/catalog/\(HTTPHelper.encodePathSegment(catalogId))/unbind",
            method: "POST",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return Self.decodeOptionalVersion(from: data)
    }

    public func replaceBinding(
        channel: String,
        request: ReplaceBindingRequest
    ) async throws -> ReplaceBindingResponse {
        let body = try JSONEncoder().encode(request)
        let req = try session.authorizedRequest(
            path: "/api/channels/\(HTTPHelper.encodePathSegment(channel))/binding",
            method: "PUT",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(ReplaceBindingResponse.self, from: data)
    }

    // MARK: - Routing Policy

    public func fetchRoutingPolicy() async throws -> RoutingPolicy {
        let req = try session.authorizedRequest(path: "/api/routing-policy", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(RoutingPolicy.self, from: data)
    }

    public func updateRoutingPolicy(_ patch: RoutingPolicyOverride) async throws -> RoutingPolicy {
        let body = try JSONEncoder().encode(patch)
        let req = try session.authorizedRequest(path: "/api/routing-policy", method: "PUT", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(RoutingPolicy.self, from: data)
    }
}
