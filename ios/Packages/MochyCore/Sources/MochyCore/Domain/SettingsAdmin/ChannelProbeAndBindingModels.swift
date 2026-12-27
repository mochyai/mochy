import Foundation

public enum ChannelPresetGroup: String, Codable, Equatable, Hashable, Sendable {
    case relay
    case cn
    case intl
}

public struct KeyHintRule: Codable, Equatable, Hashable, Sendable {
    public var prefix: String
    public var level: String
    public var text: String
}

public struct ChannelPresetLinks: Codable, Equatable, Hashable, Sendable {
    public var apiKey: String?
    public var console: String?
    public var docs: String?
    public var models: String?
    public var billing: String?

    public init(
        apiKey: String? = nil,
        console: String? = nil,
        docs: String? = nil,
        models: String? = nil,
        billing: String? = nil
    ) {
        self.apiKey = apiKey
        self.console = console
        self.docs = docs
        self.models = models
        self.billing = billing
    }

    private enum CodingKeys: String, CodingKey {
        case apiKey = "api_key"
        case console, docs, models, billing
    }
}

public struct ChannelPreset: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var group: ChannelPresetGroup
    public var match: [String]
    public var baseUrl: String
    public var formats: [String]
    public var endpoints: [String: ProviderEndpoint]
    public var modelList: String
    public var balance: String?
    public var keyPrefixes: [String]
    public var keyHints: [KeyHintRule]
    public var links: ChannelPresetLinks
}

public struct ProbeError: Codable, Equatable, Hashable, Sendable {
    public var kind: String
    public var status: Int?
}

public struct ChannelProbedModel: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var match: String?
    public var name: String?
    public var contextWindow: Int?
    public var maxOutput: Int?
    public var priceIn: Double?
    public var priceOut: Double?
    public var priceCurrency: String?
    public var free: Bool?
}

public struct ChannelBalance: Equatable, Hashable, Sendable {
    public var kind: String
    public var amount: String
    public var currency: String
    public var limit: Double?
    public var usedMonth: Double?
    public var usedTotal: Double?
    public var freeRequestsLeft: Int?
    public var low: Bool?
    public var balanceAdapter: String?
}

public struct ChannelProbeResult: Equatable, Sendable {
    public var auth: String
    public var error: ProbeError?
    public var models: [ChannelProbedModel]
    public var modelsError: ProbeError?
    public var balance: ChannelBalance?
    public var balanceAdapter: String?
}

public enum ChannelProbeTarget: Equatable, Sendable {
    case saved(providerId: String, channelId: String? = nil, apiKey: String? = nil)
    case draft(
        baseUrl: String,
        formats: [String],
        endpoints: [String: ProviderEndpoint] = [:],
        apiKey: String? = nil,
        executionMode: ProviderExecutionMode = .server,
        machineId: String? = nil
    )
}

public struct BindingTarget: Equatable, Sendable {
    public var channelId: String?
    public var channelVersion: Int?
    public var catalogId: String?
    public var modelVersion: Int?

    public init(
        channelId: String? = nil,
        channelVersion: Int? = nil,
        catalogId: String? = nil,
        modelVersion: Int? = nil
    ) {
        self.channelId = channelId
        self.channelVersion = channelVersion
        self.catalogId = catalogId
        self.modelVersion = modelVersion
    }
}

public struct BindingSide: Codable, Equatable, Sendable {
    public var model: String
    public var upstream: String
    public var version: Int

    public init(model: String, upstream: String, version: Int) {
        self.model = model
        self.upstream = upstream
        self.version = version
    }
}

public struct ReplaceBindingRequest: Codable, Equatable, Sendable {
    public var from: BindingSide
    public var to: BindingSide
    public var formats: [String]

    public init(from: BindingSide, to: BindingSide, formats: [String]) {
        self.from = from
        self.to = to
        self.formats = formats
    }
}

public struct ReplaceBindingResponse: Codable, Equatable, Sendable {
    public var fromVersion: Int
    public var toVersion: Int

    private enum CodingKeys: String, CodingKey {
        case fromVersion = "from_version"
        case toVersion = "to_version"
    }
}
