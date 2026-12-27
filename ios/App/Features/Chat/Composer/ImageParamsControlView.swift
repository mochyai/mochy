import MochyCore
import SwiftUI

/// Image generation parameter control for image-capable models (`T-37`, `ImageParamsControl.vue`):
/// - Responsive 3-tier trigger pill (full summary / compact `N 项` / `28×28` icon + accent dot).
/// - `.workspace-popover` card with `比例`, `分辨率`, `数量`, `画质`, `背景` radio chip groups,
///   leading `自动` option, and header `RotateCcw` reset button.
struct ImageParamsControlView: View {
    let capabilities: ImageCapabilities
    let modelName: String?
    @Binding var params: ChatImageParams
    var availableWidth: CGFloat = 390

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyAdaptiveMetrics) private var adaptiveMetrics
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    @State private var isPopoverPresented = false

    private var activeCount: Int { params.activeCount }
    private var summaryText: String { params.summaryText }
    private var compactSummary: String { params.compactSummary }

    private var isUltraNarrow: Bool { availableWidth < 360 }
    private var isCompactPhone: Bool { availableWidth < 608 }

    private var triggerLabel: String? {
        if isUltraNarrow { return nil }
        if isCompactPhone {
            return compactSummary.isEmpty ? nil : compactSummary
        }
        return summaryText.isEmpty ? "画图参数" : summaryText
    }

    var body: some View {
        Button {
            tactile.modeToggle()
            isPopoverPresented.toggle()
        } label: {
            triggerBody
        }
        .buttonStyle(.plain)
        .accessibilityLabel(summaryText.isEmpty ? "画图参数：自动" : "画图参数：\(summaryText)")
        .accessibilityIdentifier("composer.imageParamsButton")
        .popover(isPresented: $isPopoverPresented, attachmentAnchor: .rect(.bounds), arrowEdge: .bottom) {
            popoverContent
                .presentationCompactAdaptation(.popover)
        }
    }

    // MARK: - Trigger Pill

    private var triggerBody: some View {
        let isActive = activeCount > 0
        return ZStack(alignment: .topTrailing) {
            HStack(spacing: 4) {
                MochyHugeicon(.slidersHorizontal, size: 14)

                if let label = triggerLabel {
                    Text(label)
                        .font(MochyFont.captionMedium)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }
            .foregroundStyle(isActive ? tokens.accentInk : tokens.ink2)
            .padding(.horizontal, triggerLabel == nil ? 0 : 8)
            .frame(minWidth: 28, maxWidth: isCompactPhone ? 96 : 168, minHeight: 28, maxHeight: 28)
            .background(isActive ? tokens.accentFill1 : tokens.fill1, in: Capsule())
            .animation(reduceMotion ? nil : MochyMotion.fade, value: isActive)

            if isUltraNarrow && isActive {
                Circle()
                    .fill(tokens.accent)
                    .frame(width: 6, height: 6)
                    .offset(x: -3, y: 3)
            }
        }
        .contentShape(Capsule().inset(by: -6))
    }

    // MARK: - Popover Card (`280pt` wide)

    private var popoverContent: some View {
        VStack(alignment: .leading, spacing: 12) {
            headerRow

            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if let ratios = capabilities.aspectRatios, !ratios.isEmpty {
                        chipGroup(title: "比例", selected: params.aspectRatio, options: ratios) { value in
                            update { $0.aspectRatio = value }
                        }
                    }
                    if let resolutions = capabilities.resolutions, !resolutions.isEmpty {
                        chipGroup(title: "分辨率", selected: params.resolution, options: resolutions) { value in
                            update { $0.resolution = value }
                        }
                    }
                    let maxN = ChatImageParams.maxOutputs(for: capabilities)
                    if maxN > 1 {
                        let counts = (1...maxN).map { String($0) }
                        chipGroup(
                            title: "数量",
                            selected: params.n.map(String.init),
                            options: counts,
                            labelForOption: { "\($0) 张" }
                        ) { value in
                            update { $0.n = value.flatMap(Int.init) }
                        }
                    }
                    if let qualities = capabilities.qualities, !qualities.isEmpty {
                        chipGroup(title: "画质", selected: params.quality, options: qualities) { value in
                            update { $0.quality = value }
                        }
                    }
                    if let backgrounds = capabilities.backgrounds, !backgrounds.isEmpty {
                        chipGroup(
                            title: "背景",
                            selected: params.background,
                            options: backgrounds,
                            labelForOption: ChatImageParams.backgroundLabel
                        ) { value in
                            update { $0.background = value }
                        }
                    }
                }
            }
            .frame(maxHeight: 340)
        }
        .padding(12)
        .frame(width: adaptiveMetrics.isRegularShell ? 360 : 280)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(reduceTransparency ? tokens.raisedSolid : tokens.popoverGlass)
        )
        .accessibilityIdentifier("composer.imageParamsPopover")
    }

    private var headerRow: some View {
        HStack(alignment: .center, spacing: 8) {
            VStack(alignment: .leading, spacing: 1) {
                Text("画图参数")
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(tokens.ink)
                if let modelName, !modelName.isEmpty {
                    Text(modelName)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                        .truncationMode(.tail)
                }
            }
            .frame(maxWidth: .infinity, alignment: .leading)

            Button {
                tactile.branchSwitchTick()
                params = ChatImageParams()
            } label: {
                MochyHugeicon(.rotateCcw, size: 14)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 28, height: 28)
                    .opacity(activeCount == 0 ? 0.35 : 1.0)
                    .contentShape(Circle().inset(by: -6))
            }
            .buttonStyle(.plain)
            .disabled(activeCount == 0)
            .accessibilityLabel("重置为自动")
            .accessibilityIdentifier("composer.imageParamsReset")
        }
    }

    private func chipGroup(
        title: String,
        selected: String?,
        options: [String],
        labelForOption: @escaping (String) -> String = { $0 },
        onSelect: @escaping (String?) -> Void
    ) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(title)
                .font(MochyFont.meta)
                .foregroundStyle(tokens.ink3)

            ImageParamFlowLayout(spacing: 4) {
                optionChip(label: "自动", isSelected: selected == nil) {
                    onSelect(nil)
                }
                ForEach(options, id: \.self) { option in
                    optionChip(label: labelForOption(option), isSelected: selected == option) {
                        onSelect(option)
                    }
                }
            }
        }
    }

    private func optionChip(label: String, isSelected: Bool, action: @escaping () -> Void) -> some View {
        Button {
            tactile.branchSwitchTick()
            action()
        } label: {
            Text(label)
                .font(isSelected ? MochyFont.captionMedium : MochyFont.caption)
                .foregroundStyle(isSelected ? tokens.accentInk : tokens.inkSoft)
                .padding(.horizontal, 8)
                .padding(.vertical, 5)
                .background(
                    isSelected ? tokens.accentFill1 : tokens.fill1,
                    in: RoundedRectangle(cornerRadius: 8, style: .continuous)
                )
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
    }

    private func update(_ mutate: (inout ChatImageParams) -> Void) {
        var next = params
        mutate(&next)
        params = next
    }
}

/// Resolves `ImageCapabilities` for the active `ModelEntry` using `SettingsAdminStore.models`
/// (with sensible defaults when a model declares image output modalities before admin catalog loads).
@MainActor
enum ImageCapabilitiesResolver {
    static func resolve(for model: ModelEntry?, adminModels: [CatalogModel]) -> ImageCapabilities? {
        guard let model, model.modalities.output.contains("image") else { return nil }
        if let catalog = adminModels.first(where: {
            $0.id == model.id || $0.catalogId == model.id || $0.name == model.name
        }), let caps = catalog.officialImageCapabilities, ChatImageParams.hasOptions(for: caps) {
            return caps
        }
        // Standard capability fallback for image-output models when catalog details aren't loaded yet.
        return ImageCapabilities(
            aspectRatios: ["1:1", "16:9", "9:16", "4:3", "3:4"],
            resolutions: ["1K", "2K"],
            qualities: nil,
            backgrounds: nil,
            maxN: 4,
            maxInputImages: 4
        )
    }
}

/// Compact wrapping flow layout for image parameter radio chips.
private struct ImageParamFlowLayout: Layout {
    let spacing: CGFloat

    func sizeThatFits(proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) -> CGSize {
        let maxW = proposal.width ?? 256
        var x: CGFloat = 0
        var y: CGFloat = 0
        var rowHeight: CGFloat = 0
        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > 0 && x + size.width > maxW {
                x = 0
                y += rowHeight + spacing
                rowHeight = 0
            }
            x += size.width + spacing
            rowHeight = max(rowHeight, size.height)
        }
        return CGSize(width: maxW, height: y + rowHeight)
    }

    func placeSubviews(in bounds: CGRect, proposal: ProposedViewSize, subviews: Subviews, cache: inout ()) {
        var x = bounds.minX
        var y = bounds.minY
        var rowHeight: CGFloat = 0
        for subview in subviews {
            let size = subview.sizeThatFits(.unspecified)
            if x > bounds.minX && x + size.width > bounds.maxX {
                x = bounds.minX
                y += rowHeight + spacing
                rowHeight = 0
            }
            subview.place(at: CGPoint(x: x, y: y), proposal: ProposedViewSize(size))
            x += size.width + spacing
            rowHeight = max(rowHeight, size.height)
        }
    }
}
