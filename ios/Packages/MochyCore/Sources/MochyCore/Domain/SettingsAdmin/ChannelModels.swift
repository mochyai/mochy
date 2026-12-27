import Foundation

public enum ProviderExecutionMode: String, Codable, Equatable, Hashable, Sendable {
    case server
    case client
    case machine

    public var label: String {
        switch self {
        case .server: return "服务端"
        case .client: return "当前浏览器"
        case .machine: return "我的电脑"
        }
    }
}

public struct ProviderEndpoint: Codable, Equatable, Hashable, Sendable {
    public var mode: String
    public var url: String

    public init(mode: String = "base", url: String) {
        self.mode = mode
        self.url = url
    }
}

public struct RoutingPolicy: Codable, Equatable, Hashable, Sendable {
    public static let defaultPolicy = RoutingPolicy(
        stickyTtlSec: 300,
        slowTtftSec: 20,
        slowTtftAuto: false,
        firstFrameTimeoutSec: 120
    )

    public var stickyTtlSec: Int
    public var slowTtftSec: Int
    public var slowTtftAuto: Bool
    public var firstFrameTimeoutSec: Int

    public init(
        stickyTtlSec: Int = 300,
        slowTtftSec: Int = 20,
        slowTtftAuto: Bool = false,
        firstFrameTimeoutSec: Int = 120
    ) {
        self.stickyTtlSec = stickyTtlSec
        self.slowTtftSec = slowTtftSec
        self.slowTtftAuto = slowTtftAuto
        self.firstFrameTimeoutSec = firstFrameTimeoutSec
    }

    private enum CodingKeys: String, CodingKey {
        case stickyTtlSec = "sticky_ttl_sec"
        case slowTtftSec = "slow_ttft_sec"
        case slowTtftAuto = "slow_ttft_auto"
        case firstFrameTimeoutSec = "first_frame_timeout_sec"
    }
}

public struct RoutingPolicyOverride: Codable, Equatable, Hashable, Sendable {
    public var stickyTtlSec: Int?
    public var slowTtftSec: Int?
    public var slowTtftAuto: Bool?
    public var firstFrameTimeoutSec: Int?

    public init(
        stickyTtlSec: Int? = nil,
        slowTtftSec: Int? = nil,
        slowTtftAuto: Bool? = nil,
        firstFrameTimeoutSec: Int? = nil
    ) {
        self.stickyTtlSec = stickyTtlSec
        self.slowTtftSec = slowTtftSec
        self.slowTtftAuto = slowTtftAuto
        self.firstFrameTimeoutSec = firstFrameTimeoutSec
    }

    public var isEmpty: Bool {
        stickyTtlSec == nil && slowTtftSec == nil && slowTtftAuto == nil && firstFrameTimeoutSec == nil
    }

    private enum CodingKeys: String, CodingKey {
        case stickyTtlSec = "sticky_ttl_sec"
        case slowTtftSec = "slow_ttft_sec"
        case slowTtftAuto = "slow_ttft_auto"
        case firstFrameTimeoutSec = "first_frame_timeout_sec"
    }
}

public struct ProviderModelBinding: Codable, Equatable, Hashable, Sendable {
    public var modelId: String
    public var overrideApiId: String?
    public var supportedFormats: [String]

    public init(modelId: String, overrideApiId: String? = nil, supportedFormats: [String] = []) {
        self.modelId = modelId
        self.overrideApiId = overrideApiId
        self.supportedFormats = supportedFormats
    }
}

public struct AdminChannel: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var channelId: String
    public var version: Int
    public var name: String
    public var enabled: Bool
    public var executionMode: ProviderExecutionMode
    public var machineId: String
    public var inlineImages: Bool
    public var baseUrl: String
    public var hasApiKey: Bool
    public var supportedFormats: [String]
    public var endpoints: [String: ProviderEndpoint]
    public var bindings: [ProviderModelBinding]
    public var position: Int
    public var presetId: String?
    public var balanceAdapter: String?
    public var routingPolicy: RoutingPolicyOverride?

    public init(
        id: String,
        channelId: String? = nil,
        version: Int = 1,
        name: String,
        enabled: Bool = true,
        executionMode: ProviderExecutionMode = .server,
        machineId: String = "",
        inlineImages: Bool = false,
        baseUrl: String,
        hasApiKey: Bool = false,
        supportedFormats: [String] = [],
        endpoints: [String: ProviderEndpoint] = [:],
        bindings: [ProviderModelBinding] = [],
        position: Int = 0,
        presetId: String? = nil,
        balanceAdapter: String? = nil,
        routingPolicy: RoutingPolicyOverride? = nil
    ) {
        self.id = id
        self.channelId = channelId ?? id
        self.version = version
        self.name = name
        self.enabled = enabled
        self.executionMode = executionMode
        self.machineId = machineId
        self.inlineImages = inlineImages
        self.baseUrl = baseUrl
        self.hasApiKey = hasApiKey
        self.supportedFormats = supportedFormats
        self.endpoints = endpoints
        self.bindings = bindings
        self.position = position
        self.presetId = presetId
        self.balanceAdapter = balanceAdapter
        self.routingPolicy = routingPolicy
    }
}

public struct OfficialChannel: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var label: String
    public var models: [String]
    public var balance: Double?
    public var position: Int?

    public var isExhausted: Bool {
        if let balance { return balance <= 0 }
        return false
    }

    public init(
        id: String,
        name: String,
        label: String = "",
        models: [String] = [],
        balance: Double? = nil,
        position: Int? = nil
    ) {
        self.id = id
        self.name = name
        self.label = label
        self.models = models
        self.balance = balance
        self.position = position
    }
}

public struct CreateChannelRequest: Equatable, Sendable {
    public var id: String
    public var name: String
    public var enabled: Bool?
    public var executionMode: ProviderExecutionMode
    public var machineId: String?
    public var inlineImages: Bool
    public var baseUrl: String
    public var apiKey: String?
    public var supportedFormats: [String]
    public var endpoints: [String: ProviderEndpoint]?
    public var routingPolicy: RoutingPolicyOverride?
    public var balanceAdapter: String?

    public init(
        id: String,
        name: String,
        enabled: Bool? = nil,
        executionMode: ProviderExecutionMode = .server,
        machineId: String? = nil,
        inlineImages: Bool = false,
        baseUrl: String,
        apiKey: String? = nil,
        supportedFormats: [String],
        endpoints: [String: ProviderEndpoint]? = nil,
        routingPolicy: RoutingPolicyOverride? = nil,
        balanceAdapter: String? = nil
    ) {
        self.id = id
        self.name = name
        self.enabled = enabled
        self.executionMode = executionMode
        self.machineId = machineId
        self.inlineImages = inlineImages
        self.baseUrl = baseUrl
        self.apiKey = apiKey
        self.supportedFormats = supportedFormats
        self.endpoints = endpoints
        self.routingPolicy = routingPolicy
        self.balanceAdapter = balanceAdapter
    }
}

public struct UpdateChannelRequest: Equatable, Sendable {
    public var version: Int
    public var name: String?
    public var enabled: Bool?
    public var executionMode: ProviderExecutionMode?
    public var machineId: String?
    public var inlineImages: Bool?
    public var baseUrl: String?
    public var apiKey: String?
    public var supportedFormats: [String]?
    public var endpoints: [String: ProviderEndpoint]?
    public var routingPolicy: RoutingPolicyOverride?

    public init(
        version: Int = 1,
        name: String? = nil,
        enabled: Bool? = nil,
        executionMode: ProviderExecutionMode? = nil,
        machineId: String? = nil,
        inlineImages: Bool? = nil,
        baseUrl: String? = nil,
        apiKey: String? = nil,
        supportedFormats: [String]? = nil,
        endpoints: [String: ProviderEndpoint]? = nil,
        routingPolicy: RoutingPolicyOverride? = nil
    ) {
        self.version = version
        self.name = name
        self.enabled = enabled
        self.executionMode = executionMode
        self.machineId = machineId
        self.inlineImages = inlineImages
        self.baseUrl = baseUrl
        self.apiKey = apiKey
        self.supportedFormats = supportedFormats
        self.endpoints = endpoints
        self.routingPolicy = routingPolicy
    }
}
