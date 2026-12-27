import Foundation

public struct ModelModalities: Codable, Equatable, Hashable, Sendable {
    public var input: [String]
    public var output: [String]

    public init(input: [String] = ["text"], output: [String] = ["text"]) {
        self.input = input
        self.output = output
    }

    private enum CodingKeys: String, CodingKey {
        case input = "in"
        case output = "out"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.input = try c.decodeIfPresent([String].self, forKey: .input) ?? []
        self.output = try c.decodeIfPresent([String].self, forKey: .output) ?? []
    }
}

public struct ModelCapabilities: Codable, Equatable, Hashable, Sendable {
    public var input: [String]
    public var output: [String]
    public var thinkingLevels: [String]
    public var thinkingDefault: String?
    public var contextWindow: Int
    public var maxOutput: Int

    public init(
        input: [String] = ["text"],
        output: [String] = ["text"],
        thinkingLevels: [String] = [],
        thinkingDefault: String? = nil,
        contextWindow: Int = 0,
        maxOutput: Int = 0
    ) {
        self.input = input
        self.output = output
        self.thinkingLevels = thinkingLevels
        self.thinkingDefault = thinkingDefault
        self.contextWindow = contextWindow
        self.maxOutput = maxOutput
    }

    private enum CodingKeys: String, CodingKey {
        case input = "in"
        case output = "out"
        case thinkingLevels = "thinking_levels"
        case thinkingDefault = "thinking_default"
        case contextWindow = "context_window"
        case maxOutput = "max_output"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.input = try c.decodeIfPresent([String].self, forKey: .input) ?? []
        self.output = try c.decodeIfPresent([String].self, forKey: .output) ?? []
        self.thinkingLevels = try c.decodeIfPresent([String].self, forKey: .thinkingLevels) ?? []
        self.thinkingDefault = try c.decodeIfPresent(String.self, forKey: .thinkingDefault)
        self.contextWindow = try c.decodeIfPresent(Int.self, forKey: .contextWindow) ?? 0
        self.maxOutput = try c.decodeIfPresent(Int.self, forKey: .maxOutput) ?? 0
    }
}

public struct ModelEntry: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var key: String
    public var name: String
    public var description: String
    public var capabilities: ModelCapabilities
    public var thinkingLevels: [String]
    public var officialThinkingLevels: [String]?
    public var modalities: ModelModalities
    public var supportsTools: Bool
    public var contextWindow: Int
    public var maxOutput: Int
    public var effectiveCompactionThreshold: Int?
    public var available: Bool

    public init(
        id: String,
        key: String = "",
        name: String,
        description: String = "",
        capabilities: ModelCapabilities = ModelCapabilities(),
        thinkingLevels: [String] = [],
        officialThinkingLevels: [String]? = nil,
        modalities: ModelModalities = ModelModalities(),
        supportsTools: Bool = true,
        contextWindow: Int = 0,
        maxOutput: Int = 0,
        effectiveCompactionThreshold: Int? = nil,
        available: Bool = true
    ) {
        self.id = id
        self.key = key.isEmpty ? name : key
        self.name = name
        self.description = description
        self.capabilities = capabilities
        self.thinkingLevels = thinkingLevels
        self.officialThinkingLevels = officialThinkingLevels
        self.modalities = modalities
        self.supportsTools = supportsTools
        self.contextWindow = contextWindow
        self.maxOutput = maxOutput
        self.effectiveCompactionThreshold = (effectiveCompactionThreshold ?? 0) > 0 ? effectiveCompactionThreshold : nil
        self.available = available
    }

    /// Official ladder rules matching `useModelThinking.ts`: custom thinking_levels take precedence, else official_thinking_levels.
    public var effectiveThinkingLadder: [String] {
        if !thinkingLevels.isEmpty {
            return thinkingLevels
        }
        if let official = officialThinkingLevels, !official.isEmpty {
            return official
        }
        return capabilities.thinkingLevels
    }

    public var isPureImage: Bool {
        modalities.output.contains("image") && !supportsTools
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case key
        case name
        case description
        case capabilities
        case thinkingLevels = "thinking_levels"
        case officialThinkingLevels = "official_thinking_levels"
        case modalities
        case supportsTools = "supports_tools"
        case contextWindow = "context_window"
        case maxOutput = "max_output"
        case effectiveCompactionThreshold = "effective_compaction_threshold"
        case available
    }

    private enum LegacyCodingKeys: String, CodingKey {
        case compactionThreshold = "compaction_threshold"
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? self.id
        self.key = try c.decodeIfPresent(String.self, forKey: .key) ?? self.name
        self.description = try c.decodeIfPresent(String.self, forKey: .description) ?? ""
        self.capabilities = try c.decodeIfPresent(ModelCapabilities.self, forKey: .capabilities) ?? ModelCapabilities()
        self.thinkingLevels = try c.decodeIfPresent([String].self, forKey: .thinkingLevels) ?? []
        self.officialThinkingLevels = try c.decodeIfPresent([String].self, forKey: .officialThinkingLevels)
        self.modalities = try c.decodeIfPresent(ModelModalities.self, forKey: .modalities) ?? ModelModalities()
        self.supportsTools = try c.decodeIfPresent(Bool.self, forKey: .supportsTools) ?? true
        self.contextWindow = try c.decodeIfPresent(Int.self, forKey: .contextWindow) ?? self.capabilities.contextWindow
        self.maxOutput = try c.decodeIfPresent(Int.self, forKey: .maxOutput) ?? self.capabilities.maxOutput
        if let effective = try c.decodeIfPresent(Int.self, forKey: .effectiveCompactionThreshold) {
            self.effectiveCompactionThreshold = effective > 0 ? effective : nil
        } else {
            let legacy = try decoder.container(keyedBy: LegacyCodingKeys.self)
            let configured = try legacy.decodeIfPresent(Int.self, forKey: .compactionThreshold)
            self.effectiveCompactionThreshold = (configured ?? 0) > 0 ? configured : nil
        }
        self.available = try c.decodeIfPresent(Bool.self, forKey: .available) ?? true
    }
}

public struct AgentSpec: Codable, Equatable, Hashable, Sendable {
    public var name: String
    public var description: String
    public var instructions: String
    public var model: String
    public var modelKey: String?
    public var imageModel: String?
    public var thinking: String
    public var mode: String
    public var toolGroups: [String]
    public var skills: [String]

    public init(
        name: String,
        description: String = "",
        instructions: String = "",
        model: String = "",
        modelKey: String? = nil,
        imageModel: String? = nil,
        thinking: String = ThinkingRules.defaultLevel,
        mode: String = "agent",
        toolGroups: [String] = [],
        skills: [String] = []
    ) {
        self.name = name
        self.description = description
        self.instructions = instructions
        self.model = model
        self.modelKey = modelKey
        self.imageModel = imageModel
        self.thinking = thinking
        self.mode = mode
        self.toolGroups = toolGroups
        self.skills = skills
    }

    private enum CodingKeys: String, CodingKey {
        case name
        case description
        case instructions
        case model
        case modelKey = "model_key"
        case imageModel = "image_model"
        case thinking
        case mode
        case toolGroups = "tool_groups"
        case skills
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? ""
        self.description = try c.decodeIfPresent(String.self, forKey: .description) ?? ""
        self.instructions = try c.decodeIfPresent(String.self, forKey: .instructions) ?? ""
        self.model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        self.modelKey = try c.decodeIfPresent(String.self, forKey: .modelKey)
        self.imageModel = try c.decodeIfPresent(String.self, forKey: .imageModel)
        self.thinking = try c.decodeIfPresent(String.self, forKey: .thinking) ?? ThinkingRules.defaultLevel
        self.mode = try c.decodeIfPresent(String.self, forKey: .mode) ?? "agent"
        self.toolGroups = try c.decodeIfPresent([String].self, forKey: .toolGroups) ?? []
        self.skills = try c.decodeIfPresent([String].self, forKey: .skills) ?? []
    }
}

public struct AgentPreset: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var kind: String
    public var version: Int64
    public var readOnly: Bool
    public var spec: AgentSpec

    public init(
        id: String,
        kind: String = "user",
        version: Int64 = 1,
        readOnly: Bool = false,
        spec: AgentSpec
    ) {
        self.id = id
        self.kind = kind
        self.version = version
        self.readOnly = readOnly
        self.spec = spec
    }

    public var name: String { spec.name }

    private enum CodingKeys: String, CodingKey {
        case id
        case kind
        case version
        case readOnly = "read_only"
        case spec
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decode(String.self, forKey: .id)
        self.kind = try c.decodeIfPresent(String.self, forKey: .kind) ?? "user"
        self.version = try c.decodeIfPresent(Int64.self, forKey: .version) ?? 1
        self.readOnly = try c.decodeIfPresent(Bool.self, forKey: .readOnly) ?? false
        self.spec = try c.decode(AgentSpec.self, forKey: .spec)
    }
}

public struct DefaultAgentConfig: Codable, Equatable, Hashable, Sendable {
    public var model: String
    public var modelKey: String?
    public var thinking: String
    public var instructions: String
    public var toolGroups: [String]
    public var skills: [String]

    public init(
        model: String = "",
        modelKey: String? = nil,
        thinking: String = ThinkingRules.defaultLevel,
        instructions: String = "",
        toolGroups: [String] = [],
        skills: [String] = []
    ) {
        self.model = model
        self.modelKey = modelKey
        self.thinking = thinking
        self.instructions = instructions
        self.toolGroups = toolGroups
        self.skills = skills
    }

    private enum CodingKeys: String, CodingKey {
        case model
        case modelKey = "model_key"
        case thinking
        case instructions
        case toolGroups = "tool_groups"
        case skills
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.model = try c.decodeIfPresent(String.self, forKey: .model) ?? ""
        self.modelKey = try c.decodeIfPresent(String.self, forKey: .modelKey)
        self.thinking = try c.decodeIfPresent(String.self, forKey: .thinking) ?? ThinkingRules.defaultLevel
        self.instructions = try c.decodeIfPresent(String.self, forKey: .instructions) ?? ""
        self.toolGroups = try c.decodeIfPresent([String].self, forKey: .toolGroups) ?? []
        self.skills = try c.decodeIfPresent([String].self, forKey: .skills) ?? []
    }
}

public struct AgentsListResponse: Codable, Equatable, Sendable {
    public var agents: [AgentPreset]
    public var defaultConfig: DefaultAgentConfig?

    private enum CodingKeys: String, CodingKey {
        case agents
        case defaultConfig = "default_config"
    }

    public init(agents: [AgentPreset] = [], defaultConfig: DefaultAgentConfig? = nil) {
        self.agents = agents
        self.defaultConfig = defaultConfig
    }
}

public struct RouteHop: Codable, Equatable, Hashable, Sendable {
    public var channel: String
    public var key: String
    public var name: String
    public var upstream: String
    public var available: Bool
    public var reason: String?
    public var sticky: Bool

    public init(
        channel: String,
        key: String = "",
        name: String,
        upstream: String = "",
        available: Bool = true,
        reason: String? = nil,
        sticky: Bool = false
    ) {
        self.channel = channel
        self.key = key
        self.name = name
        self.upstream = upstream
        self.available = available
        self.reason = reason
        self.sticky = sticky
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.channel = try c.decodeIfPresent(String.self, forKey: .channel) ?? ""
        self.key = try c.decodeIfPresent(String.self, forKey: .key) ?? ""
        self.name = try c.decodeIfPresent(String.self, forKey: .name) ?? self.channel
        self.upstream = try c.decodeIfPresent(String.self, forKey: .upstream) ?? ""
        self.available = try c.decodeIfPresent(Bool.self, forKey: .available) ?? false
        self.reason = try c.decodeIfPresent(String.self, forKey: .reason)
        self.sticky = try c.decodeIfPresent(Bool.self, forKey: .sticky) ?? false
    }
}

public struct DraftRoutePreview: Codable, Equatable, Sendable {
    public var hops: [RouteHop]
    public var thinking: String?

    public init(hops: [RouteHop] = [], thinking: String? = nil) {
        self.hops = hops
        self.thinking = thinking
    }

    /// Formats the composer draft route hint matching `composer.md` §5.
    public var hintText: String? {
        guard !hops.isEmpty else { return nil }
        let first = hops[0]
        if first.available {
            return "将使用 \(first.name)"
        }
        if let fallback = hops.first(where: { $0.available }) {
            return "将从 \(first.name) 切换到 \(fallback.name)"
        }
        return "\(first.name) 不可用，当前模型没有可用渠道"
    }
}
