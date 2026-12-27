import Foundation

struct APIChannelLocation: Codable {
    let kind: String
    let machineId: String?

    private enum CodingKeys: String, CodingKey {
        case kind
        case machineId = "machine_id"
    }

    var executionMode: ProviderExecutionMode {
        switch kind {
        case "browser": return .client
        case "machine": return .machine
        default: return .server
        }
    }

    static func from(mode: ProviderExecutionMode, machineId: String?) -> APIChannelLocation {
        switch mode {
        case .client:
            return APIChannelLocation(kind: "browser", machineId: nil)
        case .machine:
            let id = (machineId?.isEmpty == false) ? machineId : nil
            return APIChannelLocation(kind: "machine", machineId: id)
        case .server:
            return APIChannelLocation(kind: "server", machineId: nil)
        }
    }
}

struct APIChannel: Decodable {
    struct Unlinked: Decodable {
        let upstream: String
        let formats: [String]?
    }
    struct Binding: Decodable {
        let model: String
        let modelKey: String?
        let upstream: String
        let formats: [String]?
        private enum CodingKeys: String, CodingKey {
            case model, upstream, formats
            case modelKey = "model_key"
        }
    }

    let id: String
    let key: String?
    let name: String
    let baseUrl: String
    let format: String?
    let formats: [String]?
    let location: APIChannelLocation?
    let state: String?
    let version: Int?
    let inlineImages: Bool?
    let hasApiKey: Bool?
    let endpoints: [String: ProviderEndpoint]?
    let unlinked: [Unlinked]?
    let bindings: [Binding]?
    let position: Int?
    let presetId: String?
    let balanceAdapter: String?
    let routingPolicy: RoutingPolicyOverride?

    private enum CodingKeys: String, CodingKey {
        case id, key, name, format, formats, location, state, version, endpoints, unlinked, bindings, position
        case baseUrl = "base_url"
        case inlineImages = "inline_images"
        case hasApiKey = "has_api_key"
        case presetId = "preset_id"
        case balanceAdapter = "balance_adapter"
        case routingPolicy = "routing_policy"
    }

    func toDomain() -> AdminChannel {
        let unlinkedList = (unlinked ?? []).map {
            ProviderModelBinding(modelId: "", overrideApiId: $0.upstream, supportedFormats: $0.formats ?? [])
        }
        let linkedList = (bindings ?? []).map { b -> ProviderModelBinding in
            let modelId = (b.modelKey?.isEmpty == false) ? b.modelKey! : b.model
            let overrideId = (!b.upstream.isEmpty && b.upstream != modelId) ? b.upstream : nil
            return ProviderModelBinding(modelId: modelId, overrideApiId: overrideId, supportedFormats: b.formats ?? [])
        }
        let resolvedFormats: [String]
        if let formats, !formats.isEmpty {
            resolvedFormats = formats
        } else if let format, !format.isEmpty {
            resolvedFormats = [format]
        } else {
            resolvedFormats = []
        }
        let policy = (routingPolicy?.isEmpty == false) ? routingPolicy : nil
        return AdminChannel(
            id: (key?.isEmpty == false) ? key! : id,
            channelId: id,
            version: version ?? 1,
            name: name,
            enabled: state != "disabled",
            executionMode: location?.executionMode ?? .server,
            machineId: location?.machineId ?? "",
            inlineImages: inlineImages ?? false,
            baseUrl: baseUrl,
            hasApiKey: hasApiKey ?? false,
            supportedFormats: resolvedFormats,
            endpoints: endpoints ?? [:],
            bindings: unlinkedList + linkedList,
            position: position ?? 0,
            presetId: presetId,
            balanceAdapter: balanceAdapter,
            routingPolicy: policy
        )
    }
}

struct APIBalance: Decodable {
    let kind: String
    let amount: String
    let currency: String
    let limit: Double?
    let usedMonth: Double?
    let usedTotal: Double?
    let freeRequestsLeft: Int?
    let low: Bool?
    let balanceAdapter: String?

    private enum CodingKeys: String, CodingKey {
        case kind, amount, currency, limit, low
        case usedMonth = "used_month"
        case usedTotal = "used_total"
        case freeRequestsLeft = "free_requests_left"
        case balanceAdapter = "balance_adapter"
    }

    func toDomain() -> ChannelBalance {
        ChannelBalance(
            kind: kind,
            amount: amount,
            currency: currency,
            limit: limit,
            usedMonth: usedMonth,
            usedTotal: usedTotal,
            freeRequestsLeft: freeRequestsLeft,
            low: low,
            balanceAdapter: balanceAdapter
        )
    }
}

struct APIProbeResponse: Decodable {
    struct ProbedModel: Decodable {
        let id: String
        let match: String?
        let name: String?
        let contextWindow: Int?
        let maxOutput: Int?
        let priceIn: Double?
        let priceOut: Double?
        let priceCurrency: String?
        let free: Bool?

        private enum CodingKeys: String, CodingKey {
            case id, match, name, free
            case contextWindow = "context_window"
            case maxOutput = "max_output"
            case priceIn = "price_in"
            case priceOut = "price_out"
            case priceCurrency = "price_currency"
        }
    }

    let auth: String
    let error: ProbeError?
    let models: [ProbedModel]?
    let modelsError: ProbeError?
    let balance: APIBalance?
    let balanceAdapter: String?

    private enum CodingKeys: String, CodingKey {
        case auth, error, models, balance
        case modelsError = "models_error"
        case balanceAdapter = "balance_adapter"
    }

    func toDomain() -> ChannelProbeResult {
        var seenModelIDs = Set<String>()
        var dedupedModels: [ChannelProbedModel] = []
        for item in models ?? [] where seenModelIDs.insert(item.id).inserted {
            dedupedModels.append(
                ChannelProbedModel(
                    id: item.id,
                    match: item.match,
                    name: item.name,
                    contextWindow: item.contextWindow,
                    maxOutput: item.maxOutput,
                    priceIn: item.priceIn,
                    priceOut: item.priceOut,
                    priceCurrency: item.priceCurrency,
                    free: item.free
                )
            )
        }
        return ChannelProbeResult(
            auth: auth,
            error: error,
            models: dedupedModels,
            modelsError: modelsError,
            balance: balance?.toDomain(),
            balanceAdapter: balanceAdapter
        )
    }
}
