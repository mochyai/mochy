import Foundation

/// Canonical thinking levels ordered from lowest to highest intensity, matching backend & web.
public enum ThinkingRules {
    public static let canonicalLadder: [String] = [
        "off",
        "minimal",
        "low",
        "medium",
        "high",
        "xhigh",
        "max",
    ]

    public static let off = "off"
    public static let auto = "auto"
    public static let defaultLevel = "high"

    public static func readThinking(_ raw: String?) -> String {
        guard let raw else { return defaultLevel }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed == "on" { return defaultLevel }
        if isValidLevelWord(trimmed) { return trimmed }
        return defaultLevel
    }

    public static func isValidLevelWord(_ value: String) -> Bool {
        let bytes = Array(value.utf8)
        guard !bytes.isEmpty, bytes.count <= 20 else { return false }
        return bytes.allSatisfy { b in
            (0x61...0x7A).contains(b)
                || (0x30...0x39).contains(b)
                || b == 0x5F
                || b == 0x2D
        }
    }

    /// Maps `level` to the nearest level supported by `ladder`, matching `thinkingWithin` in web.
    public static func thinkingWithin(_ level: String, supported ladder: [String]) -> String {
        if level == auto || ladder.isEmpty || ladder.contains(level) {
            return level
        }
        guard let want = canonicalLadder.firstIndex(of: level) else {
            return thinkingWithin(defaultLevel, supported: ladder)
        }
        var best: String?
        var bestRank = -1
        var bestDistance = Int.max
        for candidate in ladder {
            guard let r = canonicalLadder.firstIndex(of: candidate) else { continue }
            if candidate == off && level != off { continue }
            let distance = abs(r - want)
            if distance < bestDistance || (distance == bestDistance && r > bestRank) {
                best = candidate
                bestRank = r
                bestDistance = distance
            }
        }
        return best ?? ladder.last ?? defaultLevel
    }
}

/// Sparse preset override whitelist matching `internal/agent/domain/testdata/run-overrides.json`.
/// `nil` omits the field from JSON (inherit base value); empty `""` or `[]` explicitly clears it.
public struct PresetOverrides: Codable, Equatable, Sendable {
    public static let wireKeys: [String] = ["model", "thinking", "tools", "skills", "image_model"]

    public var model: String?
    public var thinking: String?
    public var tools: [String]?
    public var skills: [String]?
    public var imageModel: String?

    public init(
        model: String? = nil,
        thinking: String? = nil,
        tools: [String]? = nil,
        skills: [String]? = nil,
        imageModel: String? = nil
    ) {
        self.model = model
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.imageModel = imageModel
    }

    public var isEmpty: Bool {
        model == nil && thinking == nil && tools == nil && skills == nil && imageModel == nil
    }

    private enum CodingKeys: String, CodingKey {
        case model
        case thinking
        case tools
        case skills
        case imageModel = "image_model"
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        if let model { try container.encode(model, forKey: .model) }
        if let thinking { try container.encode(thinking, forKey: .thinking) }
        if let tools { try container.encode(tools, forKey: .tools) }
        if let skills { try container.encode(skills, forKey: .skills) }
        if let imageModel { try container.encode(imageModel, forKey: .imageModel) }
    }
}

/// Run-level selection overrides sent in `POST /api/trees` and `POST /api/branches/{id}/messages`.
/// Matches `internal/agent/app.RunSelection` wire shape with sparse nil-vs-empty semantics.
public struct RunOverrides: Codable, Equatable, Sendable {
    public var presetID: String?
    public var model: String?
    public var thinking: String?
    public var tools: [String]?
    public var skills: [String]?
    public var imageModel: String?
    public var systemPrompt: String?
    public var chat: Bool?

    public init(
        presetID: String? = nil,
        model: String? = nil,
        thinking: String? = nil,
        tools: [String]? = nil,
        skills: [String]? = nil,
        imageModel: String? = nil,
        systemPrompt: String? = nil,
        chat: Bool? = nil
    ) {
        self.presetID = presetID
        self.model = model
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.imageModel = imageModel
        self.systemPrompt = systemPrompt
        self.chat = chat
    }

    public var isEmpty: Bool {
        presetID == nil && model == nil && thinking == nil && tools == nil
            && skills == nil && imageModel == nil && systemPrompt == nil && chat == nil
    }

    private enum CodingKeys: String, CodingKey {
        case presetID = "preset_id"
        case model
        case thinking
        case tools
        case skills
        case imageModel = "image_model"
        case systemPrompt = "system_prompt"
        case chat
    }

    public func encode(to encoder: Encoder) throws {
        var container = encoder.container(keyedBy: CodingKeys.self)
        if let presetID, !presetID.isEmpty { try container.encode(presetID, forKey: .presetID) }
        if let model, !model.isEmpty { try container.encode(model, forKey: .model) }
        if let thinking { try container.encode(thinking, forKey: .thinking) }
        if let tools { try container.encode(tools, forKey: .tools) }
        if let skills { try container.encode(skills, forKey: .skills) }
        if let imageModel { try container.encode(imageModel, forKey: .imageModel) }
        if let systemPrompt, !systemPrompt.isEmpty { try container.encode(systemPrompt, forKey: .systemPrompt) }
        if let chat, chat { try container.encode(chat, forKey: .chat) }
    }
}

public enum ResponderMode: String, Codable, Equatable, Sendable, CaseIterable {
    case agent
    case chat
}

public struct RememberedSelection: Codable, Equatable, Sendable {
    public var mode: ResponderMode
    public var agentId: String?
    public var modelId: String?
    public var modelName: String?
    public var lastAgentModelId: String?
    public var temporary: PresetOverrides?
    public var overrides: [String: PresetOverrides]

    public init(
        mode: ResponderMode = .agent,
        agentId: String? = nil,
        modelId: String? = nil,
        modelName: String? = nil,
        lastAgentModelId: String? = nil,
        temporary: PresetOverrides? = nil,
        overrides: [String: PresetOverrides] = [:]
    ) {
        self.mode = mode
        self.agentId = agentId
        self.modelId = modelId
        self.modelName = modelName
        self.lastAgentModelId = lastAgentModelId
        self.temporary = temporary
        self.overrides = overrides
    }
}
