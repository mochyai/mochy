import SwiftUI

/// Renders a vendor or channel brand mark on its design-system paper or brand ground.
/// Matches `web/src/shared/ui/BrandMark.vue` and `web/src/assets/styles/tokens/brand-tokens.css`.
/// Supports exact `tile` (`viewBox`) vs `avatar` (`data-avatar-viewbox`) framing via each
/// vendor's concentric `tileScale`, plus light-mode 0.5pt hairline edge on paper tiles.
public struct BrandMarkView: View {
    public let vendor: ModelVendor
    public let isTile: Bool

    @Environment(\.mochyTokens) private var tokens

    public init(vendor: ModelVendor, isTile: Bool = false) {
        self.vendor = vendor
        self.isTile = isTile
    }

    public var body: some View {
        ZStack {
            groundColor

            brandImage
                .resizable()
                .scaledToFit()
                .scaleEffect(isTile ? vendor.tileScale : 1.0)
                .foregroundStyle(foregroundColor)
        }
        .clipped()
        .overlay {
            // Only a light channel tile on shared paper keeps a 0.5pt hairline edge
            if isTile && !hasOwnGround && !tokens.isDark {
                ContainerRelativeShape()
                    .strokeBorder(tokens.line, lineWidth: 0.5)
            }
        }
        .accessibilityHidden(true)
    }

    private var brandImage: Image {
        if vendor.isTemplateAsset {
            return Image(vendor.assetName).renderingMode(.template)
        } else {
            return Image(vendor.assetName).renderingMode(.original)
        }
    }

    private var hasOwnGround: Bool {
        switch vendor {
        case .mochy, .kimi, .zhipu, .xiaomi, .openrouter, .aihubmix:
            true
        default:
            false
        }
    }

    private var groundColor: Color {
        switch vendor {
        case .mochy: tokens.brandMochyGround
        case .kimi: tokens.brandKimiGround
        case .zhipu: tokens.brandZhipuGround
        case .xiaomi: tokens.brandXiaomiGround
        case .openrouter: tokens.brandOpenRouterGround
        case .aihubmix: tokens.brandAiHubMixGround
        default: tokens.brandPaper
        }
    }

    private var foregroundColor: Color {
        switch vendor {
        case .mochy, .kimi, .xiaomi: tokens.brandMochyFg
        case .openrouter: tokens.brandOpenRouterFg
        case .aihubmix: tokens.brandAiHubMixFg
        case .claude: tokens.brandClaudeFg
        case .deepseek: tokens.brandDeepseekFg
        case .qwen: tokens.brandQwenFg
        case .zhipu: tokens.brandZhipuFg
        case .siliconflow: tokens.brandSiliconFlowFg
        default: tokens.brandMonoFg
        }
    }
}
