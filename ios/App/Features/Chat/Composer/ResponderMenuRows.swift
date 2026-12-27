import MochyCore
import SwiftUI

/// Row components for `ResponderSheetView` (`T-36`): Agent preset rows, temporary Agent row,
/// model rows, and pinned bottom `使用模型` drill-in entry.
struct ResponderTemporaryAgentRow: View {
    let responder: ResponderStore
    let isSelected: Bool
    let onSelect: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Button(action: onSelect) {
            HStack(spacing: 10) {
                ModelAvatarView(
                    entries: [
                        AvatarEntry(
                            kind: .agent,
                            modelId: responder.selectedModel?.key ?? responder.selectedModel?.id,
                            displayName: "临时 Agent"
                        ),
                    ],
                    size: .message
                )

                VStack(alignment: .leading, spacing: 1) {
                    HStack {
                        Text("临时 Agent")
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(isSelected ? tokens.accentInk : tokens.ink)
                            .lineLimit(1)
                        Spacer(minLength: 4)
                        if isSelected {
                            MochyHugeicon(.check, size: 12)
                                .foregroundStyle(tokens.accentInk)
                        }
                    }
                    Text(responder.selectedModel?.name ?? "默认配置")
                        .font(MochyFont.labelSm)
                        .foregroundStyle(tokens.ink3)
                        .lineLimit(1)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(isSelected ? tokens.accentFill1 : Color.clear)
            )
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("responderSheet.preset.temporary")
    }
}

struct ResponderPresetRow: View {
    let preset: AgentPreset
    let models: [ModelEntry]
    let isSelected: Bool
    let onSelect: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var subtitle: String {
        preset.spec.description.isEmpty
            ? (preset.spec.modelKey ?? preset.spec.model)
            : preset.spec.description
    }

    private var avatarEntries: [AvatarEntry] {
        let ref = (preset.spec.modelKey?.isEmpty == false ? preset.spec.modelKey : nil)
            ?? (preset.spec.model.isEmpty ? nil : preset.spec.model)
        let matched = ref.flatMap { r in
            models.first(where: { $0.id == r || $0.key == r || $0.name == r })
        }
        let resolvedModelId = matched.map { $0.key.isEmpty ? $0.id : $0.key } ?? ref
        let resolvedName = matched?.name ?? preset.name
        return [AvatarEntry(kind: .agent, modelId: resolvedModelId, displayName: resolvedName)]
    }

    var body: some View {
        Button(action: onSelect) {
            HStack(spacing: 10) {
                ModelAvatarView(entries: avatarEntries, size: .message)

                VStack(alignment: .leading, spacing: 1) {
                    HStack {
                        Text(preset.name)
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(isSelected ? tokens.accentInk : tokens.ink)
                            .lineLimit(1)
                        Spacer(minLength: 4)
                        if isSelected {
                            MochyHugeicon(.check, size: 12)
                                .foregroundStyle(tokens.accentInk)
                        }
                    }
                    if !subtitle.isEmpty {
                        Text(subtitle)
                            .font(MochyFont.labelSm)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                    }
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(isSelected ? tokens.accentFill1 : Color.clear)
            )
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("responderSheet.preset.\(preset.id)")
    }
}

struct ResponderModelRow: View {
    let model: ModelEntry
    let isSelected: Bool
    let onSelect: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let modelRef = model.key.isEmpty ? model.id : model.key
        Button(action: onSelect) {
            HStack(spacing: 10) {
                ModelAvatarView(
                    entries: [AvatarEntry(kind: .model, modelId: modelRef, displayName: model.name)],
                    size: .message
                )

                Text(model.name)
                    .font(MochyFont.captionMedium)
                    .foregroundStyle(isSelected ? tokens.accentInk : tokens.ink)
                    .lineLimit(1)
                    .truncationMode(.tail)
                    .frame(maxWidth: .infinity, alignment: .leading)

                if isSelected {
                    MochyHugeicon(.check, size: 12)
                        .foregroundStyle(tokens.accentInk)
                }
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(isSelected ? tokens.accentFill1 : Color.clear)
            )
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
        .accessibilityIdentifier("responderSheet.model.\(model.id)")
    }
}

struct ResponderModelDrillInRow: View {
    let selectedModel: ModelEntry?
    let onTap: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        Button(action: onTap) {
            HStack(spacing: 8) {
                Text("使用模型")
                    .font(MochyFont.metaMedium)
                    .foregroundStyle(tokens.ink2)

                Spacer(minLength: 4)

                if let model = selectedModel {
                    ModelAvatarView(
                        entries: [
                            AvatarEntry(
                                kind: .model,
                                modelId: model.key.isEmpty ? model.id : model.key,
                                displayName: model.name
                            ),
                        ],
                        size: .message
                    )
                    Text(model.name)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                        .truncationMode(.tail)
                } else {
                    Text("--")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                }

                MochyHugeicon(.chevronRight, size: 14)
                    .foregroundStyle(tokens.ink3)
            }
            .padding(.horizontal, 10)
            .padding(.vertical, 7)
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
        .buttonStyle(.plain)
        .accessibilityIdentifier("responderMenu.agentModelEntry")
    }
}
