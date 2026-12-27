import MochyCore
import SwiftUI

/// Reusable write-only provider selector & API key section (`ProviderKeyGroup.vue`).
struct WebSearchProviderKeyGroupView: View {
    let title: String
    let providers: [String]
    let chosen: String
    let savedKeys: [String: Bool]
    let isActive: Bool
    let isBusy: Bool
    let onChoose: (String) -> Void
    let onSaveKey: (String, String, String) async -> Bool

    @Environment(AppNavigationRouter.self) private var router
    @Environment(\.mochyTokens) private var tokens
    @FocusState private var isFocused: Bool

    private var hasKeyForChosen: Bool {
        !chosen.isEmpty && savedKeys[chosen] == true
    }

    private var currentKeyDraft: String {
        chosen.isEmpty ? "" : router.settingsDrafts.webSearchKey(for: chosen)
    }

    private var keyInputBinding: Binding<String> {
        let providerId = chosen
        return Binding(
            get: {
                guard !providerId.isEmpty else { return "" }
                return router.settingsDrafts.webSearchKey(for: providerId)
            },
            set: { next in
                guard !providerId.isEmpty else { return }
                router.settingsDrafts.setWebSearchKey(next, for: providerId)
            }
        )
    }

    var body: some View {
        MochySettingsGroup(title: title) {
            VStack(alignment: .leading, spacing: 8) {
                ForEach(providers, id: \.self) { provider in
                    let isSelected = chosen == provider
                    let hasSavedKey = savedKeys[provider] == true
                    Button {
                        isFocused = false
                        onChoose(provider)
                    } label: {
                        HStack(spacing: 10) {
                            Text(SettingsWebSearchPage.providerDisplayName(provider))
                                .font(MochyFont.body)
                                .foregroundStyle(tokens.ink)

                            if hasSavedKey {
                                MochyBadgeView("已保存", tone: .ok)
                            }

                            Spacer(minLength: 8)

                            MochyHugeicon(.check, size: 16)
                                .foregroundStyle(tokens.accent)
                                .opacity(isSelected ? 1 : 0)
                        }
                        .padding(.horizontal, 10)
                        .frame(minHeight: 44)
                    }
                    .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                    .disabled(!isActive || isBusy)
                }

                VStack(alignment: .leading, spacing: 6) {
                    HStack(spacing: 8) {
                        MochySurfaceInputWell(isFocused: isFocused) {
                            SecureField(
                                "",
                                text: keyInputBinding,
                                prompt: Text(hasKeyForChosen ? "输入新的 Key 以更换" : "粘贴 API Key")
                                    .foregroundStyle(tokens.ink3)
                            )
                            .id(chosen)
                            .textInputAutocapitalization(.never)
                            .autocorrectionDisabled()
                            .focused($isFocused)
                            .disabled(!isActive || isBusy || chosen.isEmpty)
                        }

                        Button("保存") {
                            let targetProvider = chosen
                            guard !targetProvider.isEmpty else { return }
                            let rawDraft = router.settingsDrafts.webSearchKey(for: targetProvider)
                            let trimmed = rawDraft.trimmingCharacters(in: .whitespacesAndNewlines)
                            guard !trimmed.isEmpty else { return }
                            Task {
                                if await onSaveKey(targetProvider, trimmed, rawDraft) {
                                    if chosen == targetProvider {
                                        isFocused = false
                                    }
                                }
                            }
                        }
                        .buttonStyle(MochyButtonStyle(.quiet, size: .md))
                        .disabled(!isActive || isBusy || chosen.isEmpty || currentKeyDraft.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
                    }

                    keyStatusLine
                }
                .padding(.horizontal, 10)
                .padding(.top, 4)
            }
            .opacity(isActive ? 1 : 0.5)
        }
    }

    @ViewBuilder
    private var keyStatusLine: some View {
        if chosen.isEmpty {
            Text("选择一家提供商后生效")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
        } else if hasKeyForChosen {
            HStack(spacing: 6) {
                MochyHugeicon(.shieldCheck, size: 13)
                    .foregroundStyle(tokens.okInk)
                Text("已保存 \(SettingsWebSearchPage.providerDisplayName(chosen)) 的 API Key")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                Spacer(minLength: 8)

                Button("清除") {
                    let targetProvider = chosen
                    guard !targetProvider.isEmpty else { return }
                    let rawDraft = router.settingsDrafts.webSearchKey(for: targetProvider)
                    Task {
                        if await onSaveKey(targetProvider, "", rawDraft) {
                            if chosen == targetProvider {
                                isFocused = false
                            }
                        }
                    }
                }
                .font(MochyFont.captionMedium)
                .foregroundStyle(tokens.dangerInk)
                .buttonStyle(.plain)
                .disabled(!isActive || isBusy)
            }
        } else {
            Text("尚未保存 \(SettingsWebSearchPage.providerDisplayName(chosen)) 的 API Key")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
        }
    }
}
