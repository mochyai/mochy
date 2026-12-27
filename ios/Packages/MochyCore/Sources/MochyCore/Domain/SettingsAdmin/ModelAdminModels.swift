import Foundation

public enum CompactionMode: String, Codable, Equatable, Hashable, Sendable {
    case sweet
    case full
    case custom
}

public struct ProviderPriorityEntry: Codable, Equatable, Hashable, Sendable {
    public var providerId: String
    public var apiModelId: String

    public init(providerId: String, apiModelId: String) {
        self.providerId = providerId
        self.apiModelId = apiModelId
    }
}

public struct ImageCapabilities: Codable, Equatable, Hashable, Sendable {
    public var aspectRatios: [String]?
    public var resolutions: [String]?
    public var qualities: [String]?
    public var backgrounds: [String]?
    public var maxN: Int?
    public var maxInputImages: Int?

    public init(
        aspectRatios: [String]? = nil,
        resolutions: [String]? = nil,
        qualities: [String]? = nil,
        backgrounds: [String]? = nil,
        maxN: Int? = nil,
        maxInputImages: Int? = nil
    ) {
        self.aspectRatios = aspectRatios
        self.resolutions = resolutions
        self.qualities = qualities
        self.backgrounds = backgrounds
        self.maxN = maxN
        self.maxInputImages = maxInputImages
    }

    private enum CodingKeys: String, CodingKey {
        case aspectRatios = "aspect_ratios"
        case resolutions, qualities, backgrounds
        case maxN = "max_n"
        case maxInputImages = "max_input_images"
    }
}

public struct CatalogModel: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var catalogId: String
    public var version: Int
    public var name: String
    public var description: String
    public var providerPriorityEnabled: Bool
    public var providerPriority: [ProviderPriorityEntry]?
    public var contextWindow: Int?
    public var maxOutput: Int?
    public var compactionMode: CompactionMode?
    public var compactionThreshold: Int?
    public var effectiveCompactionThreshold: Int?
    public var sweetCompactionThreshold: Int?
    public var fullCompactionThreshold: Int?
    public var referenceModel: String?
    public var instructions: String?
    public var officialInstructionsTemplate: String?
    public var thinkingLevels: [String]?
    public var officialThinkingLevels: [String]?
    public var modalities: ModelModalities?
    public var supportsTools: Bool?
    public var officialImageCapabilities: ImageCapabilities?
    public var position: Int
    public var available: Bool

    public init(
        id: String,
        catalogId: String? = nil,
        version: Int = 1,
        name: String,
        description: String = "",
        providerPriorityEnabled: Bool = false,
        providerPriority: [ProviderPriorityEntry]? = nil,
        contextWindow: Int? = nil,
        maxOutput: Int? = nil,
        compactionMode: CompactionMode? = nil,
        compactionThreshold: Int? = nil,
        effectiveCompactionThreshold: Int? = nil,
        sweetCompactionThreshold: Int? = nil,
        fullCompactionThreshold: Int? = nil,
        referenceModel: String? = nil,
        instructions: String? = nil,
        officialInstructionsTemplate: String? = nil,
        thinkingLevels: [String]? = nil,
        officialThinkingLevels: [String]? = nil,
        modalities: ModelModalities? = nil,
        supportsTools: Bool? = nil,
        officialImageCapabilities: ImageCapabilities? = nil,
        position: Int = 0,
        available: Bool = true
    ) {
        self.id = id
        self.catalogId = catalogId ?? id
        self.version = version
        self.name = name
        self.description = description
        self.providerPriorityEnabled = providerPriorityEnabled
        self.providerPriority = providerPriority
        self.contextWindow = contextWindow
        self.maxOutput = maxOutput
        self.compactionMode = compactionMode
        self.compactionThreshold = compactionThreshold
        self.effectiveCompactionThreshold = effectiveCompactionThreshold
        self.sweetCompactionThreshold = sweetCompactionThreshold
        self.fullCompactionThreshold = fullCompactionThreshold
        self.referenceModel = referenceModel
        self.instructions = instructions
        self.officialInstructionsTemplate = officialInstructionsTemplate
        self.thinkingLevels = thinkingLevels
        self.officialThinkingLevels = officialThinkingLevels
        self.modalities = modalities
        self.supportsTools = supportsTools
        self.officialImageCapabilities = officialImageCapabilities
        self.position = position
        self.available = available
    }

    public var outputsImage: Bool {
        modalities?.output.contains("image") == true
    }

    public var outputsText: Bool {
        guard let out = modalities?.output, !out.isEmpty else { return true }
        return out.contains("text")
    }

    public var isPureImageModel: Bool {
        outputsImage && !outputsText
    }
}

public struct ModelPreset: Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var name: String
    public var description: String
    public var contextWindow: Int?
    public var sweetSpot: Int?
    public var officialInstructionsTemplate: String?
    public var officialInstructionsTemplateDefault: Bool
    public var officialThinkingLevels: [String]?
    public var modalities: ModelModalities?
    public var supportsTools: Bool?
    public var officialImageCapabilities: ImageCapabilities?
}

public struct ModelRouteHop: Equatable, Hashable, Sendable {
    public var providerId: String
    public var providerName: String
    public var executionMode: ProviderExecutionMode
    public var available: Bool
    public var reason: String?
    public var sticky: Bool
    public var stickyExpiresInMs: Int?

    public init(
        providerId: String,
        providerName: String,
        executionMode: ProviderExecutionMode = .server,
        available: Bool = true,
        reason: String? = nil,
        sticky: Bool = false,
        stickyExpiresInMs: Int? = nil
    ) {
        self.providerId = providerId
        self.providerName = providerName
        self.executionMode = executionMode
        self.available = available
        self.reason = reason
        self.sticky = sticky
        self.stickyExpiresInMs = stickyExpiresInMs
    }
}

public enum ThinkingLevelsPatch: Equatable, Sendable {
    case custom([String])
    case resetToOfficial
}

public struct CreateCatalogModelRequest: Equatable, Sendable {
    public var id: String
    public var name: String
    public var description: String?
    public var providerPriorityEnabled: Bool?
    public var providerPriority: [ProviderPriorityEntry]?
    public var contextWindow: Int?
    public var maxOutput: Int?
    public var compactionMode: CompactionMode?
    public var compactionThreshold: Int?
    public var referenceModel: String?
    public var instructions: String?
    public var thinkingLevels: [String]?

    public init(
        id: String,
        name: String,
        description: String? = nil,
        providerPriorityEnabled: Bool? = nil,
        providerPriority: [ProviderPriorityEntry]? = nil,
        contextWindow: Int? = nil,
        maxOutput: Int? = nil,
        compactionMode: CompactionMode? = nil,
        compactionThreshold: Int? = nil,
        referenceModel: String? = nil,
        instructions: String? = nil,
        thinkingLevels: [String]? = nil
    ) {
        self.id = id
        self.name = name
        self.description = description
        self.providerPriorityEnabled = providerPriorityEnabled
        self.providerPriority = providerPriority
        self.contextWindow = contextWindow
        self.maxOutput = maxOutput
        self.compactionMode = compactionMode
        self.compactionThreshold = compactionThreshold
        self.referenceModel = referenceModel
        self.instructions = instructions
        self.thinkingLevels = thinkingLevels
    }
}

public struct UpdateCatalogModelRequest: Equatable, Sendable {
    public var version: Int
    public var name: String?
    public var description: String?
    public var providerPriorityEnabled: Bool?
    public var providerPriority: [ProviderPriorityEntry]?
    public var contextWindow: Int?
    public var maxOutput: Int?
    public var compactionMode: CompactionMode?
    public var compactionThreshold: Int?
    public var referenceModel: String?
    public var instructions: String?
    public var thinkingLevels: ThinkingLevelsPatch?

    public init(
        version: Int = 1,
        name: String? = nil,
        description: String? = nil,
        providerPriorityEnabled: Bool? = nil,
        providerPriority: [ProviderPriorityEntry]? = nil,
        contextWindow: Int? = nil,
        maxOutput: Int? = nil,
        compactionMode: CompactionMode? = nil,
        compactionThreshold: Int? = nil,
        referenceModel: String? = nil,
        instructions: String? = nil,
        thinkingLevels: ThinkingLevelsPatch? = nil
    ) {
        self.version = version
        self.name = name
        self.description = description
        self.providerPriorityEnabled = providerPriorityEnabled
        self.providerPriority = providerPriority
        self.contextWindow = contextWindow
        self.maxOutput = maxOutput
        self.compactionMode = compactionMode
        self.compactionThreshold = compactionThreshold
        self.referenceModel = referenceModel
        self.instructions = instructions
        self.thinkingLevels = thinkingLevels
    }
}
