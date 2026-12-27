import Foundation

public enum AgentWorkMode: String, Codable, Equatable, Hashable, Sendable {
    case agent
    case chat
}

public enum AgentEnvPolicy: String, Codable, Equatable, Hashable, Sendable {
    case `default`
    case isolated
}

public struct ManagedAgent: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var version: Int
    public var mode: AgentWorkMode
    public var name: String
    public var description: String
    public var systemPrompt: String
    public var model: String
    public var imageModel: String?
    public var thinking: String?
    public var tools: [String]
    public var skills: [String]
    public var memorySections: [String]
    public var envPolicy: AgentEnvPolicy
    public var createdAt: String
    public var updatedAt: String

    public init(
        id: String,
        version: Int = 1,
        mode: AgentWorkMode = .agent,
        name: String,
        description: String = "",
        systemPrompt: String = "",
        model: String = "",
        imageModel: String? = nil,
        thinking: String? = nil,
        tools: [String] = [],
        skills: [String] = [],
        memorySections: [String] = [],
        envPolicy: AgentEnvPolicy = .default,
        createdAt: String = "",
        updatedAt: String = ""
    ) {
        self.id = id
        self.version = version
        self.mode = mode
        self.name = name
        self.description = description
        self.systemPrompt = systemPrompt
        self.model = model
        self.imageModel = imageModel
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.memorySections = memorySections
        self.envPolicy = envPolicy
        self.createdAt = createdAt
        self.updatedAt = updatedAt
    }
}

public struct ManagedAgentConfiguration: Equatable, Hashable, Sendable {
    public var model: String
    public var imageModel: String?
    public var thinking: String?
    public var systemPrompt: String
    public var tools: [String]
    public var skills: [String]

    public init(
        model: String = "",
        imageModel: String? = nil,
        thinking: String? = nil,
        systemPrompt: String = "",
        tools: [String] = [],
        skills: [String] = []
    ) {
        self.model = model
        self.imageModel = imageModel
        self.thinking = thinking
        self.systemPrompt = systemPrompt
        self.tools = tools
        self.skills = skills
    }
}

public struct ManagedAgentListResult: Equatable, Sendable {
    public var agents: [ManagedAgent]
    public var defaultConfig: ManagedAgentConfiguration?

    public init(agents: [ManagedAgent], defaultConfig: ManagedAgentConfiguration? = nil) {
        self.agents = agents
        self.defaultConfig = defaultConfig
    }
}

public struct CreateAgentRequest: Equatable, Sendable {
    public var name: String
    public var description: String?
    public var mode: AgentWorkMode
    public var systemPrompt: String
    public var model: String?
    public var imageModel: String?
    public var thinking: String?
    public var tools: [String]
    public var skills: [String]
    public var memorySections: [String]?
    public var envPolicy: AgentEnvPolicy?

    public init(
        name: String,
        description: String? = nil,
        mode: AgentWorkMode = .agent,
        systemPrompt: String,
        model: String? = nil,
        imageModel: String? = nil,
        thinking: String? = nil,
        tools: [String] = [],
        skills: [String] = [],
        memorySections: [String]? = nil,
        envPolicy: AgentEnvPolicy? = nil
    ) {
        self.name = name
        self.description = description
        self.mode = mode
        self.systemPrompt = systemPrompt
        self.model = model
        self.imageModel = imageModel
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.memorySections = memorySections
        self.envPolicy = envPolicy
    }
}

public struct UpdateAgentRequest: Equatable, Sendable {
    public var version: Int
    public var name: String
    public var description: String?
    public var mode: AgentWorkMode
    public var systemPrompt: String
    public var model: String?
    public var imageModel: String?
    public var thinking: String?
    public var tools: [String]
    public var skills: [String]
    public var memorySections: [String]?
    public var envPolicy: AgentEnvPolicy?

    public init(
        version: Int,
        name: String,
        description: String? = nil,
        mode: AgentWorkMode = .agent,
        systemPrompt: String,
        model: String? = nil,
        imageModel: String? = nil,
        thinking: String? = nil,
        tools: [String] = [],
        skills: [String] = [],
        memorySections: [String]? = nil,
        envPolicy: AgentEnvPolicy? = nil
    ) {
        self.version = version
        self.name = name
        self.description = description
        self.mode = mode
        self.systemPrompt = systemPrompt
        self.model = model
        self.imageModel = imageModel
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
        self.memorySections = memorySections
        self.envPolicy = envPolicy
    }
}

public struct PatchAgentOverridesRequest: Codable, Equatable, Sendable {
    public var version: Int
    public var name: String?
    public var model: String?
    public var imageModel: String?
    public var thinking: String?
    public var tools: [String]?
    public var skills: [String]?

    public init(
        version: Int,
        name: String? = nil,
        model: String? = nil,
        imageModel: String? = nil,
        thinking: String? = nil,
        tools: [String]? = nil,
        skills: [String]? = nil
    ) {
        self.version = version
        self.name = name
        self.model = model
        self.imageModel = imageModel
        self.thinking = thinking
        self.tools = tools
        self.skills = skills
    }

    private enum CodingKeys: String, CodingKey {
        case version, name, model, thinking, tools, skills
        case imageModel = "image_model"
    }
}

public struct SkillCatalogEntry: Identifiable, Codable, Equatable, Hashable, Sendable {
    public var name: String
    public var description: String
    public var id: String { name }

    public init(name: String, description: String = "") {
        self.name = name
        self.description = description
    }
}

public struct MemorySection: Identifiable, Codable, Equatable, Hashable, Sendable {
    public var name: String
    public var description: String
    public var id: String { name }

    public init(name: String, description: String = "") {
        self.name = name
        self.description = description
    }
}

public func agentConflictMessage(for error: Error) -> String? {
    guard let apiError = error as? MochyAPIError, apiError.isConflict else { return nil }
    if apiError.errorCode == "conflict" {
        return "Agent 已被其他操作修改，请刷新后重试"
    }
    if apiError.errorCode == "name_taken" {
        return "已有同名 Agent"
    }
    return apiError.localizedDescription.isEmpty ? "保存冲突，请刷新后重试" : apiError.localizedDescription
}
