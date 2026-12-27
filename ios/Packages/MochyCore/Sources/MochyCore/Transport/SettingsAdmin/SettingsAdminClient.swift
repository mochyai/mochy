import Foundation

@MainActor
public final class SettingsAdminClient {
    let session: APISession

    public init(session: APISession) {
        self.session = session
    }

    // MARK: - Channels

    public func fetchChannels() async throws -> [AdminChannel] {
        let req = try session.authorizedRequest(path: "/api/channels", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APIChannel].self, from: data).map { $0.toDomain() }
    }

    public func createChannel(_ request: CreateChannelRequest) async throws -> AdminChannel {
        struct KeyBox: Encodable { let plain: String }
        struct Payload: Encodable {
            let clientKey: String
            let name: String
            let baseUrl: String
            let formats: [String]
            let location: APIChannelLocation
            let inlineImages: Bool
            let enabled: Bool?
            let endpoints: [String: ProviderEndpoint]?
            let routingPolicy: RoutingPolicyOverride?
            let balanceAdapter: String?
            let key: KeyBox?
            let noKey: Bool?

            private enum CodingKeys: String, CodingKey {
                case name, formats, location, enabled, endpoints, key
                case clientKey = "client_key"
                case baseUrl = "base_url"
                case inlineImages = "inline_images"
                case routingPolicy = "routing_policy"
                case balanceAdapter = "balance_adapter"
                case noKey = "no_key"
            }
        }
        let hasKey = request.apiKey.map { !$0.isEmpty } ?? false
        let payload = Payload(
            clientKey: request.id,
            name: request.name,
            baseUrl: request.baseUrl,
            formats: request.supportedFormats,
            location: APIChannelLocation.from(mode: request.executionMode, machineId: request.machineId),
            inlineImages: request.inlineImages,
            enabled: request.enabled,
            endpoints: request.endpoints,
            routingPolicy: request.routingPolicy,
            balanceAdapter: request.balanceAdapter,
            key: hasKey ? KeyBox(plain: request.apiKey ?? "") : nil,
            noKey: hasKey ? nil : true
        )
        let body = try JSONEncoder().encode(payload)
        let req = try session.authorizedRequest(path: "/api/channels", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIChannel.self, from: data).toDomain()
    }

    public func updateChannel(id: String, _ request: UpdateChannelRequest) async throws -> AdminChannel {
        struct KeyBox: Encodable { let plain: String }
        struct EndpointBox: Encodable {
            let baseUrl: String
            private enum CodingKeys: String, CodingKey { case baseUrl = "base_url" }
        }
        struct Payload: Encodable {
            let version: Int
            let name: String?
            let enabled: Bool?
            let location: APIChannelLocation?
            let inlineImages: Bool?
            let endpoint: EndpointBox?
            let formats: [String]?
            let endpoints: [String: ProviderEndpoint]?
            let routingPolicy: RoutingPolicyOverride?
            let key: KeyBox?
            let clearKey: Bool?

            private enum CodingKeys: String, CodingKey {
                case version, name, enabled, location, endpoint, formats, endpoints, key
                case inlineImages = "inline_images"
                case routingPolicy = "routing_policy"
                case clearKey = "clear_key"
            }
        }
        var location: APIChannelLocation?
        if request.executionMode != nil || request.machineId != nil {
            let mode = request.executionMode ?? (request.machineId != nil ? .machine : .server)
            location = APIChannelLocation.from(mode: mode, machineId: request.machineId)
        }
        var keyBox: KeyBox?
        var clearKey: Bool?
        if let apiKey = request.apiKey {
            if apiKey.isEmpty { clearKey = true } else { keyBox = KeyBox(plain: apiKey) }
        }
        let payload = Payload(
            version: request.version,
            name: request.name,
            enabled: request.enabled,
            location: location,
            inlineImages: request.inlineImages,
            endpoint: request.baseUrl.map { EndpointBox(baseUrl: $0) },
            formats: request.supportedFormats,
            endpoints: request.endpoints,
            routingPolicy: request.routingPolicy,
            key: keyBox,
            clearKey: clearKey
        )
        let body = try JSONEncoder().encode(payload)
        let req = try session.authorizedRequest(
            path: "/api/channels/\(HTTPHelper.encodePathSegment(id))",
            method: "PATCH",
            body: body
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIChannel.self, from: data).toDomain()
    }

    public func deleteChannel(id: String, version: Int = 1) async throws {
        let req = try session.authorizedRequest(
            path: "/api/channels/\(HTTPHelper.encodePathSegment(id))",
            method: "DELETE",
            queryItems: [URLQueryItem(name: "version", value: String(version))]
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func reorderChannels(ids: [String]) async throws {
        struct Payload: Encodable { let ids: [String] }
        let body = try JSONEncoder().encode(Payload(ids: ids))
        let req = try session.authorizedRequest(path: "/api/channels/reorder", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
    }

    public func resetChannels() async throws -> [AdminChannel] {
        let req = try session.authorizedRequest(path: "/api/channels/reset", method: "POST")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APIChannel].self, from: data).map { $0.toDomain() }
    }

    public func fetchOfficialChannels() async throws -> [OfficialChannel] {
        struct Envelope: Decodable { let channels: [OfficialChannel] }
        let req = try session.authorizedRequest(path: "/api/channels/official", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Envelope.self, from: data).channels
    }

    public func fetchChannelPresets() async throws -> [ChannelPreset] {
        struct APIPreset: Decodable {
            let id: String
            let name: String
            let group: ChannelPresetGroup
            let match: [String]
            let baseUrl: String
            let formats: [String]
            let endpoints: [String: ProviderEndpoint]?
            let modelList: String
            let balance: String?
            let keyPrefixes: [String]?
            let keyHints: [KeyHintRule]?
            let links: ChannelPresetLinks?

            private enum CodingKeys: String, CodingKey {
                case id, name, group, match, formats, endpoints, balance, links
                case baseUrl = "base_url"
                case modelList = "model_list"
                case keyPrefixes = "key_prefixes"
                case keyHints = "key_hints"
            }
        }
        let req = try session.authorizedRequest(path: "/api/channels/presets", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode([APIPreset].self, from: data).map { p in
            ChannelPreset(
                id: p.id,
                name: p.name,
                group: p.group,
                match: p.match,
                baseUrl: p.baseUrl,
                formats: p.formats,
                endpoints: p.endpoints ?? [:],
                modelList: p.modelList,
                balance: p.balance,
                keyPrefixes: p.keyPrefixes ?? [],
                keyHints: p.keyHints ?? [],
                links: p.links ?? ChannelPresetLinks()
            )
        }
    }

    public func probeChannel(_ target: ChannelProbeTarget) async throws -> ChannelProbeResult {
        struct SavedBody: Encodable {
            let channel: String?
            let key: String?
            let apiKey: String?
            private enum CodingKeys: String, CodingKey {
                case channel, key
                case apiKey = "api_key"
            }
        }
        struct DraftBody: Encodable {
            let baseUrl: String
            let formats: [String]
            let endpoints: [String: ProviderEndpoint]
            let apiKey: String?
            let location: APIChannelLocation
            private enum CodingKeys: String, CodingKey {
                case formats, endpoints, location
                case baseUrl = "base_url"
                case apiKey = "api_key"
            }
        }
        let body: Data
        switch target {
        case .saved(let providerId, let channelId, let apiKey):
            let keyOrNil = (apiKey?.isEmpty == false) ? apiKey : nil
            body = try JSONEncoder().encode(
                SavedBody(
                    channel: channelId,
                    key: channelId == nil ? providerId : nil,
                    apiKey: keyOrNil
                )
            )
        case .draft(let baseUrl, let formats, let endpoints, let apiKey, let mode, let machineId):
            let keyOrNil = (apiKey?.isEmpty == false) ? apiKey : nil
            body = try JSONEncoder().encode(
                DraftBody(
                    baseUrl: baseUrl,
                    formats: formats,
                    endpoints: endpoints,
                    apiKey: keyOrNil,
                    location: APIChannelLocation.from(mode: mode, machineId: machineId)
                )
            )
        }
        let req = try session.authorizedRequest(path: "/api/channels/probe", method: "POST", body: body)
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIProbeResponse.self, from: data).toDomain()
    }

    public func fetchBalance(channelId: String) async throws -> ChannelBalance {
        let req = try session.authorizedRequest(
            path: "/api/channels/\(HTTPHelper.encodePathSegment(channelId))/balance",
            method: "GET"
        )
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(APIBalance.self, from: data).toDomain()
    }

    public func fetchRequestFormats() async throws -> [String] {
        struct Envelope: Decodable { let formats: [String] }
        let req = try session.authorizedRequest(path: "/api/request-formats", method: "GET")
        let (data, resp) = try await HTTPHelper.perform(session: session.urlSession, request: req)
        try HTTPHelper.validate(data: data, response: resp)
        return try HTTPHelper.decode(Envelope.self, from: data).formats
    }
}
