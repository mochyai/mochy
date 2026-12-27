import Foundation

// MARK: - Web Search Settings

public enum SearchMethod: String, Codable, Equatable, Hashable, Sendable {
    case auto
    case model
    case provider
}

public enum FetchMethod: String, Codable, Equatable, Hashable, Sendable {
    case auto
    case direct
    case provider
}

public struct WebSearchSettings: Codable, Equatable, Sendable {
    public var method: SearchMethod
    public var model: String
    public var provider: String
    public var fetchMethod: FetchMethod
    public var fetchProvider: String
    public var keys: [String: Bool]
    public var deployment: String
    public var deploymentFetch: String
    public var providers: [String]
    public var fetchProviders: [String]

    public init(
        method: SearchMethod = .auto,
        model: String = "",
        provider: String = "",
        fetchMethod: FetchMethod = .auto,
        fetchProvider: String = "",
        keys: [String: Bool] = [:],
        deployment: String = "",
        deploymentFetch: String = "",
        providers: [String] = [],
        fetchProviders: [String] = []
    ) {
        self.method = method
        self.model = model
        self.provider = provider
        self.fetchMethod = fetchMethod
        self.fetchProvider = fetchProvider
        self.keys = keys
        self.deployment = deployment
        self.deploymentFetch = deploymentFetch
        self.providers = providers
        self.fetchProviders = fetchProviders
    }

    private enum CodingKeys: String, CodingKey {
        case method, model, provider, keys, deployment, providers
        case fetchMethod = "fetch_method"
        case fetchProvider = "fetch_provider"
        case deploymentFetch = "deployment_fetch"
        case fetchProviders = "fetch_providers"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.method = try c.decodeIfPresent(SearchMethod.self, forKey: .method) ?? .auto
        self.model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        self.provider = try c.decodeIfPresent(String.self, forKey: .provider) ?? ""
        self.fetchMethod = try c.decodeIfPresent(FetchMethod.self, forKey: .fetchMethod) ?? .auto
        self.fetchProvider = try c.decodeIfPresent(String.self, forKey: .fetchProvider) ?? ""
        self.keys = try c.decodeIfPresent([String: Bool].self, forKey: .keys) ?? [:]
        self.deployment = try c.decodeIfPresent(String.self, forKey: .deployment) ?? ""
        self.deploymentFetch = try c.decodeIfPresent(String.self, forKey: .deploymentFetch) ?? ""
        self.providers = try c.decodeIfPresent([String].self, forKey: .providers) ?? []
        self.fetchProviders = try c.decodeIfPresent([String].self, forKey: .fetchProviders) ?? []
    }
}

public struct WebSearchSettingsUpdate: Codable, Equatable, Sendable {
    public var method: SearchMethod
    public var model: String
    public var provider: String
    public var fetchMethod: FetchMethod
    public var fetchProvider: String
    public var keys: [String: String]?

    public init(
        method: SearchMethod,
        model: String,
        provider: String,
        fetchMethod: FetchMethod,
        fetchProvider: String,
        keys: [String: String]? = nil
    ) {
        self.method = method
        self.model = model
        self.provider = provider
        self.fetchMethod = fetchMethod
        self.fetchProvider = fetchProvider
        self.keys = keys
    }

    private enum CodingKeys: String, CodingKey {
        case method, model, provider, keys
        case fetchMethod = "fetch_method"
        case fetchProvider = "fetch_provider"
    }
}

// MARK: - Usage Stats & Rollup

public struct UsageCell: Codable, Equatable, Hashable, Sendable {
    public var userId: String
    public var userName: String
    public var model: String
    public var calls: Int
    public var promptTokens: Int64
    public var completionTokens: Int64
    public var cachedTokens: Int64
    public var totalTokens: Int64
    public var avgLatencyMs: Double
    public var failures: Int
    public var costUsd: Double

    public init(
        userId: String,
        userName: String = "",
        model: String,
        calls: Int = 0,
        promptTokens: Int64 = 0,
        completionTokens: Int64 = 0,
        cachedTokens: Int64 = 0,
        totalTokens: Int64 = 0,
        avgLatencyMs: Double = 0,
        failures: Int = 0,
        costUsd: Double = 0
    ) {
        self.userId = userId
        self.userName = userName
        self.model = model
        self.calls = calls
        self.promptTokens = promptTokens
        self.completionTokens = completionTokens
        self.cachedTokens = cachedTokens
        self.totalTokens = totalTokens
        self.avgLatencyMs = avgLatencyMs
        self.failures = failures
        self.costUsd = costUsd
    }

    private enum CodingKeys: String, CodingKey {
        case model, calls, failures
        case userId = "user_id"
        case userName = "user_name"
        case promptTokens = "prompt_tokens"
        case completionTokens = "completion_tokens"
        case cachedTokens = "cached_tokens"
        case totalTokens = "total_tokens"
        case avgLatencyMs = "avg_latency_ms"
        case costUsd = "cost_usd"
    }
}

public struct UsageAggregate: Identifiable, Equatable, Sendable {
    public var key: String
    public var calls: Int
    public var promptTokens: Int64
    public var completionTokens: Int64
    public var totalTokens: Int64
    public var costUsd: Double
    public var failures: Int

    public var id: String { key }

    public init(
        key: String,
        calls: Int = 0,
        promptTokens: Int64 = 0,
        completionTokens: Int64 = 0,
        totalTokens: Int64 = 0,
        costUsd: Double = 0,
        failures: Int = 0
    ) {
        self.key = key
        self.calls = calls
        self.promptTokens = promptTokens
        self.completionTokens = completionTokens
        self.totalTokens = totalTokens
        self.costUsd = costUsd
        self.failures = failures
    }

    mutating func add(_ cell: UsageCell) {
        calls += cell.calls
        promptTokens += cell.promptTokens
        completionTokens += cell.completionTokens
        totalTokens += cell.totalTokens
        costUsd += cell.costUsd
        failures += cell.failures
    }
}

public struct UsageUserGroup: Identifiable, Equatable, Sendable {
    public var key: String
    public var label: String
    public var calls: Int
    public var promptTokens: Int64
    public var completionTokens: Int64
    public var totalTokens: Int64
    public var costUsd: Double
    public var failures: Int
    public var models: [UsageCell]

    public var id: String { key }
}

public struct UsageRollup: Equatable, Sendable {
    public var byUser: [UsageUserGroup]
    public var byModel: [UsageAggregate]
    public var totals: UsageAggregate

    public static let empty = UsageRollup(byUser: [], byModel: [], totals: UsageAggregate(key: ""))
}

public enum UsageStatsCalculator {
    public static func rollup(_ cells: [UsageCell]) -> UsageRollup {
        var userMap: [String: (agg: UsageAggregate, label: String, models: [UsageCell])] = [:]
        var modelMap: [String: UsageAggregate] = [:]
        var totals = UsageAggregate(key: "")

        for cell in cells {
            var userEntry = userMap[cell.userId] ?? (UsageAggregate(key: cell.userId), cell.userId, [])
            if !cell.userName.isEmpty {
                userEntry.label = cell.userName
            }
            userEntry.models.append(cell)
            userEntry.agg.add(cell)
            userMap[cell.userId] = userEntry

            var modelAgg = modelMap[cell.model] ?? UsageAggregate(key: cell.model)
            modelAgg.add(cell)
            modelMap[cell.model] = modelAgg

            totals.add(cell)
        }

        let byUser = userMap.values
            .map { entry in
                UsageUserGroup(
                    key: entry.agg.key,
                    label: entry.label,
                    calls: entry.agg.calls,
                    promptTokens: entry.agg.promptTokens,
                    completionTokens: entry.agg.completionTokens,
                    totalTokens: entry.agg.totalTokens,
                    costUsd: entry.agg.costUsd,
                    failures: entry.agg.failures,
                    models: entry.models.sorted { $0.totalTokens > $1.totalTokens }
                )
            }
            .sorted { $0.totalTokens > $1.totalTokens }

        let byModel = modelMap.values.sorted { $0.totalTokens > $1.totalTokens }
        return UsageRollup(byUser: byUser, byModel: byModel, totals: totals)
    }
}
