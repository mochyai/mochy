import Foundation

struct APIAgentSpecIn: Decodable {
    let name: String
    let description: String?
    let instructions: String?
    let model: String?
    let modelKey: String?
    let imageModel: String?
    let imageModelKey: String?
    let thinking: String?
    let mode: String?
    let toolGroups: [String]?
    let skills: [String]?
    let memorySections: [String]?
    let envPolicy: String?
    let defaultLockEnv: Bool?

    private enum CodingKeys: String, CodingKey {
        case name, description, instructions, model, thinking, mode, skills
        case modelKey = "model_key"
        case imageModel = "image_model"
        case imageModelKey = "image_model_key"
        case toolGroups = "tool_groups"
        case memorySections = "memory_sections"
        case envPolicy = "env_policy"
        case defaultLockEnv = "default_lock_env"
    }
}

struct APIAgentItem: Decodable {
    let id: String
    let version: Int
    let readOnly: Bool?
    let spec: APIAgentSpecIn
    let createdAt: String?
    let updatedAt: String?

    private enum CodingKeys: String, CodingKey {
        case id, version, spec
        case readOnly = "read_only"
        case createdAt = "created_at"
        case updatedAt = "updated_at"
    }

    func toDomain() -> ManagedAgent {
        let modelId = (spec.modelKey?.isEmpty == false) ? spec.modelKey! : (spec.model ?? "")
        let img = (spec.imageModelKey?.isEmpty == false) ? spec.imageModelKey : spec.imageModel
        let resolvedImg = (img?.isEmpty == false) ? img : nil
        let thinking = (spec.thinking?.isEmpty == false) ? spec.thinking : nil
        let policy: AgentEnvPolicy = (spec.defaultLockEnv == true || spec.envPolicy == "isolated") ? .isolated : .default
        return ManagedAgent(
            id: id,
            version: version,
            mode: spec.mode == "chat" ? .chat : .agent,
            name: spec.name,
            description: spec.description ?? "",
            systemPrompt: spec.instructions ?? "",
            model: modelId,
            imageModel: resolvedImg,
            thinking: thinking,
            tools: spec.toolGroups ?? [],
            skills: spec.skills ?? [],
            memorySections: spec.memorySections ?? [],
            envPolicy: policy,
            createdAt: createdAt ?? "",
            updatedAt: updatedAt ?? ""
        )
    }
}

struct APIDefaultAgentConfig: Decodable {
    let model: String?
    let modelKey: String?
    let imageModel: String?
    let imageModelKey: String?
    let thinking: String?
    let instructions: String?
    let toolGroups: [String]?
    let skills: [String]?

    private enum CodingKeys: String, CodingKey {
        case model, thinking, instructions, skills
        case modelKey = "model_key"
        case imageModel = "image_model"
        case imageModelKey = "image_model_key"
        case toolGroups = "tool_groups"
    }

    func toDomain() -> ManagedAgentConfiguration {
        let img = (imageModelKey?.isEmpty == false) ? imageModelKey : imageModel
        return ManagedAgentConfiguration(
            model: (modelKey?.isEmpty == false) ? modelKey! : (model ?? ""),
            imageModel: (img?.isEmpty == false) ? img : nil,
            thinking: (thinking?.isEmpty == false) ? thinking : nil,
            systemPrompt: instructions ?? "",
            tools: toolGroups ?? [],
            skills: skills ?? []
        )
    }
}

struct APIAgentsResponse: Decodable {
    let agents: [APIAgentItem]?
    let defaultConfig: APIDefaultAgentConfig?
    private enum CodingKeys: String, CodingKey {
        case agents
        case defaultConfig = "default_config"
    }
}

struct APIAgentSpecOut: Encodable {
    let name: String
    let description: String
    let instructions: String
    let model: String
    let imageModel: String?
    let thinking: String
    let mode: String
    let toolGroups: [String]
    let skills: [String]
    let memorySections: [String]?
    let defaultLockEnv: Bool?

    private enum CodingKeys: String, CodingKey {
        case name, description, instructions, model, thinking, mode, skills
        case imageModel = "image_model"
        case toolGroups = "tool_groups"
        case memorySections = "memory_sections"
        case defaultLockEnv = "default_lock_env"
    }

    init(create r: CreateAgentRequest) {
        self.name = r.name
        self.description = r.description ?? ""
        self.instructions = r.systemPrompt
        self.model = r.model ?? ""
        self.imageModel = (r.imageModel?.isEmpty == false) ? r.imageModel : nil
        self.thinking = r.thinking ?? ""
        self.mode = r.mode.rawValue
        self.toolGroups = r.tools
        self.skills = r.skills
        self.memorySections = r.memorySections
        self.defaultLockEnv = r.envPolicy.map { $0 == .isolated }
    }

    init(update r: UpdateAgentRequest) {
        self.name = r.name
        self.description = r.description ?? ""
        self.instructions = r.systemPrompt
        self.model = r.model ?? ""
        self.imageModel = (r.imageModel?.isEmpty == false) ? r.imageModel : nil
        self.thinking = r.thinking ?? ""
        self.mode = r.mode.rawValue
        self.toolGroups = r.tools
        self.skills = r.skills
        self.memorySections = r.memorySections
        self.defaultLockEnv = r.envPolicy.map { $0 == .isolated }
    }
}
