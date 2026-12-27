import MochyCore
import SwiftUI

/// Reusable flat modal model picker over `MochyWindowCanvas()` used by Features & Agent settings.
struct SettingsModelPickerSheet: View {
    let title: String
    let models: [CatalogModel]
    let selectedID: String
    let emptyOptionTitle: String?
    let emptyOptionSubtitle: String?
    let onSelect: (String) -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.dismiss) private var dismiss
    @State private var searchText = ""
    @FocusState private var isSearchFocused: Bool

    private var filteredModels: [CatalogModel] {
        let q = searchText.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
        guard !q.isEmpty else { return models }
        return models.filter {
            $0.name.lowercased().contains(q)
                || $0.id.lowercased().contains(q)
                || $0.description.lowercased().contains(q)
        }
    }

    var body: some View {
        ZStack {
            MochyWindowCanvas()
                .ignoresSafeArea()

            VStack(spacing: 0) {
                MochyPageHeader(title) {
                    Button("关闭") { dismiss() }
                        .buttonStyle(MochyButtonStyle(.ghost, size: .sm))
                }

                if models.count > 6 {
                    MochySurfaceInputWell(isFocused: isSearchFocused) {
                        HStack(spacing: 8) {
                            MochyHugeicon(.search, size: 15)
                                .foregroundStyle(tokens.ink3)
                            TextField(
                                "",
                                text: $searchText,
                                prompt: Text("搜索模型").foregroundStyle(tokens.ink3)
                            )
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .focused($isSearchFocused)
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.bottom, 10)
                }

                ScrollView {
                    VStack(alignment: .leading, spacing: 4) {
                        if let emptyOptionTitle, searchText.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                            pickerRow(
                                id: "",
                                title: emptyOptionTitle,
                                subtitle: emptyOptionSubtitle,
                                modelID: nil
                            )
                        }

                        ForEach(filteredModels) { model in
                            pickerRow(
                                id: model.id,
                                title: model.name.isEmpty ? model.id : model.name,
                                subtitle: model.available ? model.id : "\(model.id) · 暂无可用渠道",
                                modelID: model.id,
                                isUnavailable: !model.available
                            )
                        }

                        if filteredModels.isEmpty && emptyOptionTitle == nil {
                            Text("没有匹配的模型")
                                .font(MochyFont.caption)
                                .foregroundStyle(tokens.ink3)
                                .frame(maxWidth: .infinity)
                                .padding(.vertical, 32)
                        }
                    }
                    .padding(.horizontal, 16)
                    .padding(.bottom, 32)
                }
                .scrollDismissesKeyboard(.interactively)
            }
        }
    }

    private func pickerRow(
        id: String,
        title: String,
        subtitle: String?,
        modelID: String?,
        isUnavailable: Bool = false
    ) -> some View {
        let isSelected = selectedID == id
        return Button {
            onSelect(id)
            dismiss()
        } label: {
            HStack(spacing: 12) {
                if let modelID {
                    ModelAvatarView(
                        entries: [AvatarEntry(kind: .model, modelId: modelID, displayName: title)],
                        size: .compact
                    )
                } else {
                    Circle()
                        .fill(tokens.fill1)
                        .frame(width: 24, height: 24)
                        .overlay {
                            MochyHugeicon(.boxes, size: 13)
                                .foregroundStyle(tokens.ink3)
                        }
                }

                VStack(alignment: .leading, spacing: 2) {
                    Text(title)
                        .font(MochyFont.body)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)

                    if let subtitle, !subtitle.isEmpty {
                        Text(subtitle)
                            .font(MochyFont.caption)
                            .foregroundStyle(isUnavailable ? tokens.warnInk : tokens.ink3)
                            .lineLimit(1)
                    }
                }

                Spacer(minLength: 8)

                if isSelected {
                    MochyHugeicon(.check, size: 16)
                        .foregroundStyle(tokens.accent)
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 10)
            .frame(minHeight: 48, alignment: .leading)
        }
        .buttonStyle(MochyFlatRowButtonStyle(isSelected: isSelected, cornerRadius: 8))
    }
}
