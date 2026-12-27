import Foundation

struct APICatalogModel: Decodable {
    struct PriorityEntry: Decodable {
        let channel: String
        let key: String?
        let upstream: String
    }
    struct Priority: Decodable {
        let enabled: Bool
        let order: [PriorityEntry]?
    }

    let id: String
    let key: String?
    let name: String
    let description: String?
    let contextWindow: Int?
    let maxOutput: Int?
    let compactionMode: CompactionMode?
    let compactionThreshold: Int?
    let effectiveCompactionThreshold: Int?
    let sweetCompactionThreshold: Int?
    let fullCompactionThreshold: Int?
    let referenceModel: String?
    let instructions: String?
    let officialInstructionsTemplate: String?
    let thinkingLevels: [String]?
    let officialThinkingLevels: [String]?
    let modalities: ModelModalities?
    let supportsTools: Bool?
    let officialImageCapabilities: ImageCapabilities?
    let priority: Priority?
    let position: Int?
    let version: Int?
    let available: Bool?
    let officialOnly: Bool?

    private enum CodingKeys: String, CodingKey {
        case id, key, name, description, instructions, modalities, priority, position, version, available
        case contextWindow = "context_window"
        case maxOutput = "max_output"
        case compactionMode = "compaction_mode"
        case compactionThreshold = "compaction_threshold"
        case effectiveCompactionThreshold = "effective_compaction_threshold"
        case sweetCompactionThreshold = "sweet_compaction_threshold"
        case fullCompactionThreshold = "full_compaction_threshold"
        case referenceModel = "reference_model"
        case officialInstructionsTemplate = "official_instructions_template"
        case thinkingLevels = "thinking_levels"
        case officialThinkingLevels = "official_thinking_levels"
        case supportsTools = "supports_tools"
        case officialImageCapabilities = "official_image_capabilities"
        case officialOnly = "official_only"
    }

    func toDomain() -> CatalogModel {
        let order = priority?.order?.map {
            ProviderPriorityEntry(
                providerId: ($0.key?.isEmpty == false) ? $0.key! : $0.channel,
                apiModelId: $0.upstream
            )
        }
        return CatalogModel(
            id: (key?.isEmpty == false) ? key! : id,
            catalogId: id,
            version: version ?? 1,
            name: name,
            description: description ?? "",
            providerPriorityEnabled: priority?.enabled ?? false,
            providerPriority: order,
            contextWindow: (contextWindow ?? 0) > 0 ? contextWindow : nil,
            maxOutput: (maxOutput ?? 0) > 0 ? maxOutput : nil,
            compactionMode: compactionMode,
            compactionThreshold: (compactionThreshold ?? 0) > 0 ? compactionThreshold : nil,
            effectiveCompactionThreshold: effectiveCompactionThreshold,
            sweetCompactionThreshold: sweetCompactionThreshold,
            fullCompactionThreshold: fullCompactionThreshold,
            referenceModel: (referenceModel?.isEmpty == false) ? referenceModel : nil,
            instructions: (instructions?.isEmpty == false) ? instructions : nil,
            officialInstructionsTemplate: (officialInstructionsTemplate?.isEmpty == false) ? officialInstructionsTemplate : nil,
            thinkingLevels: thinkingLevels,
            officialThinkingLevels: officialThinkingLevels,
            modalities: modalities,
            supportsTools: supportsTools,
            officialImageCapabilities: officialImageCapabilities,
            position: position ?? 0,
            available: available ?? true
        )
    }
}

struct APIModelPreset: Decodable {
    let id: String
    let name: String
    let description: String
    let contextWindow: Int?
    let sweetSpot: Int?
    let officialInstructionsTemplate: String?
    let officialInstructionsTemplateDefault: Bool?
    let officialThinkingLevels: [String]?
    let modalities: ModelModalities?
    let supportsTools: Bool?
    let officialImageCapabilities: ImageCapabilities?

    private enum CodingKeys: String, CodingKey {
        case id, name, description, modalities
        case contextWindow = "context_window"
        case sweetSpot = "sweet_spot"
        case officialInstructionsTemplate = "official_instructions_template"
        case officialInstructionsTemplateDefault = "official_instructions_template_default"
        case officialThinkingLevels = "official_thinking_levels"
        case supportsTools = "supports_tools"
        case officialImageCapabilities = "official_image_capabilities"
    }

    func toDomain() -> ModelPreset {
        ModelPreset(
            id: id,
            name: name,
            description: description,
            contextWindow: (contextWindow ?? 0) > 0 ? contextWindow : nil,
            sweetSpot: (sweetSpot ?? 0) > 0 ? sweetSpot : nil,
            officialInstructionsTemplate: (officialInstructionsTemplate?.isEmpty == false) ? officialInstructionsTemplate : nil,
            officialInstructionsTemplateDefault: officialInstructionsTemplateDefault ?? false,
            officialThinkingLevels: officialThinkingLevels,
            modalities: modalities,
            supportsTools: supportsTools,
            officialImageCapabilities: officialImageCapabilities
        )
    }
}
