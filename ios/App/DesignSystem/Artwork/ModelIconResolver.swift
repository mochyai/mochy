import Foundation

/// Stable vendor & channel brand identifiers matching `web/src/shared/utils/modelIcons.ts`,
/// `web/src/components/settings/ui/ChannelAvatar.vue`, and `brand-tokens.css`.
public enum ModelVendor: String, CaseIterable, Sendable, Hashable {
    case mochy
    case gpt
    case claude
    case gemini
    case meta
    case grok
    case deepseek
    case doubao
    case kimi
    case xiaomi
    case minimax
    case qwen
    case zhipu
    case openrouter
    case aihubmix
    case bailian
    case siliconflow
    case xai

    /// Name of the matching SVG image set inside `Assets.xcassets/Brands`.
    public var assetName: String {
        "brand_\(rawValue)"
    }

    /// Display label for the vendor or channel platform.
    public var displayName: String {
        switch self {
        case .mochy: "Mochy"
        case .gpt: "GPT"
        case .claude: "Claude"
        case .gemini: "Gemini"
        case .meta: "Meta"
        case .grok: "Grok"
        case .deepseek: "DeepSeek"
        case .doubao: "豆包"
        case .kimi: "Kimi"
        case .xiaomi: "MiMo"
        case .minimax: "MiniMax"
        case .qwen: "Qwen"
        case .zhipu: "GLM"
        case .openrouter: "OpenRouter"
        case .aihubmix: "AIHubMix"
        case .bailian: "百炼"
        case .siliconflow: "SiliconFlow"
        case .xai: "xAI"
        }
    }

    /// Whether the asset catalog image is single-color template artwork tinted by `BrandMarkView`.
    public var isTemplateAsset: Bool {
        switch self {
        case .gemini, .meta, .doubao, .minimax, .bailian:
            false
        default:
            true
        }
    }

    /// Exact concentric scale ratio (`avatarViewBoxWidth / tileViewBoxWidth`) so `BrandMarkView`
    /// renders the tight `viewBox` framing on channel tiles (`isTile: true`) and the looser
    /// `data-avatar-viewbox` framing inside circular avatars (`isTile: false`).
    public var tileScale: CGFloat {
        switch self {
        case .mochy: 104.40 / 98.43
        case .gpt: 52.22 / 49.31
        case .claude: 52.29 / 49.37
        case .gemini: 47.46 / 45.26
        case .meta: 371.67 / 350.82
        case .grok: 57.99 / 47.57
        case .deepseek: 56.93 / 50.68
        case .doubao: 50.42 / 47.58
        case .kimi: 33.43 / 27.68
        case .xiaomi: 13.18 / 11.91
        case .minimax: 46.53 / 43.92
        case .qwen: 32.88 / 31.05
        case .zhipu: 56.10 / 52.98
        case .openrouter: 1426.74 / 1274.13
        case .aihubmix: 28.36 / 26.78
        case .bailian: 33.82 / 32.44
        case .siliconflow: 66.80 / 63.14
        case .xai: 34.65 / 28.56
        }
    }
}

/// Port of `web/src/shared/utils/modelIcons.ts`.
/// Splits on non-alphanumeric boundaries, strips version suffixes from each token's leading
/// ASCII letter family (`qwen3 -> qwen`, `gpt4o -> gpt`, `o3 -> o`), then falls back to CJK
/// substring matching.
public enum ModelIconResolver {
    private static let vendorByFamily: [String: ModelVendor] = [
        "gpt": .gpt,
        "openai": .gpt,
        "chatgpt": .gpt,
        "davinci": .gpt,
        "o": .gpt,
        "claude": .claude,
        "anthropic": .claude,
        "opus": .claude,
        "sonnet": .claude,
        "haiku": .claude,
        "gemini": .gemini,
        "bard": .gemini,
        "palm": .gemini,
        "llama": .meta,
        "meta": .meta,
        "facebook": .meta,
        "codellama": .meta,
        "muse": .meta,
        "grok": .grok,
        "xai": .grok,
        "deepseek": .deepseek,
        "doubao": .doubao,
        "bytedance": .doubao,
        "skylark": .doubao,
        "kimi": .kimi,
        "moonshot": .kimi,
        "mooncake": .kimi,
        "mimo": .xiaomi,
        "xiaomi": .xiaomi,
        "minimax": .minimax,
        "abab": .minimax,
        "qwen": .qwen,
        "alibaba": .qwen,
        "tongyi": .qwen,
        "zhipu": .zhipu,
        "glm": .zhipu,
        "chatglm": .zhipu,
        "cogview": .zhipu,
        "codegeex": .zhipu,
    ]

    private static let cjkSubstrings: [(keyword: String, vendor: ModelVendor)] = [
        ("豆包", .doubao),
        ("字节", .doubao),
        ("云雀", .doubao),
        ("月之暗面", .kimi),
        ("小米", .xiaomi),
        ("千问", .qwen),
        ("通义", .qwen),
        ("阿里", .qwen),
        ("智谱", .zhipu),
    ]

    public static func vendor(for modelNameOrId: String) -> ModelVendor? {
        let lower = modelNameOrId.lowercased()
        guard !lower.isEmpty else { return nil }

        // Split on any character outside ASCII [a-z0-9]
        var tokenStart: String.Index?
        for index in lower.indices {
            let scalar = lower[index].unicodeScalars.first
            let isAsciiAlnum = scalar.map {
                ($0.value >= 97 && $0.value <= 122) || ($0.value >= 48 && $0.value <= 57)
            } ?? false

            if isAsciiAlnum {
                if tokenStart == nil { tokenStart = index }
            } else if let start = tokenStart {
                if let matched = matchToken(lower[start..<index]) {
                    return matched
                }
                tokenStart = nil
            }
        }
        if let start = tokenStart, let matched = matchToken(lower[start..<lower.endIndex]) {
            return matched
        }

        // CJK substring fallback (no word delimiters)
        for entry in cjkSubstrings where lower.contains(entry.keyword) {
            return entry.vendor
        }

        return nil
    }

    private static func matchToken(_ token: Substring) -> ModelVendor? {
        // Leading ASCII letter prefix: qwen3 -> qwen, gpt4o -> gpt, o3 -> o
        let familyEnd = token.firstIndex { char in
            guard let v = char.unicodeScalars.first?.value else { return true }
            return v < 97 || v > 122
        } ?? token.endIndex
        guard familyEnd > token.startIndex else { return nil }
        let family = String(token[token.startIndex..<familyEnd])
        return vendorByFamily[family]
    }
}

/// Port of `web/src/components/settings/ui/ChannelAvatar.vue`.
/// Resolves channel preset IDs (keeping Bailian distinct from Qwen and xAI distinct from Grok),
/// official channels (`mochy`), and name/baseURL vendor heuristics.
public enum ChannelIconResolver {
    private static let presetVendors: [String: ModelVendor] = [
        "openrouter": .openrouter,
        "aihubmix": .aihubmix,
        "siliconflow-cn": .siliconflow,
        "deepseek": .deepseek,
        "moonshotai-cn": .kimi,
        "zhipuai": .zhipu,
        "alibaba-cn": .bailian,
        "minimax-cn": .minimax,
        "openai": .gpt,
        "anthropic": .claude,
        "google": .gemini,
        "xai": .xai,
    ]

    private static let fallbackKeywords: [(tokens: [String], vendor: ModelVendor)] = [
        (["deepseek"], .deepseek),
        (["anthropic", "claude"], .claude),
        (["openai", "chatgpt"], .gpt),
        (["gemini", "googleapis", "google"], .gemini),
        (["moonshot", "kimi"], .kimi),
        (["minimax"], .minimax),
        (["dashscope", "aliyun", "qwen", "通义", "百炼"], .qwen),
        (["bigmodel", "zhipu", "智谱"], .zhipu),
        (["x.ai", "grok"], .grok),
    ]

    public static func vendor(
        name: String,
        baseURL: String? = nil,
        presetId: String? = nil,
        isOfficial: Bool = false
    ) -> ModelVendor? {
        if isOfficial { return .mochy }
        if let presetId = presetId?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased(),
           let own = presetVendors[presetId] {
            return own
        }
        let haystack = "\(name) \(baseURL ?? "")".lowercased()
        for rule in fallbackKeywords {
            if rule.tokens.contains(where: { haystack.contains($0) }) {
                return rule.vendor
            }
        }
        return nil
    }
}
