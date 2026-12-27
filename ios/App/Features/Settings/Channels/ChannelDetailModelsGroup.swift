import MochyCore
import SwiftUI

/// Balance / probe toolbar and linked/unlinked models section for `SettingsChannelDetailPage`.
struct ChannelDetailModelsGroupView: View {
    let channel: AdminChannel
    let balance: ChannelBalance?
    let isProbing: Bool
    let isRefreshingBalance: Bool
    let probeBanner: (text: String, ok: Bool)?
    let onProbe: () -> Void
    let onRefreshBalance: () -> Void
    let onManageModels: () -> Void
    let onEditBinding: (ProviderModelBinding) -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 18) {
            HStack(spacing: 10) {
                Button(action: onProbe) {
                    HStack(spacing: 6) {
                        if isProbing { ProgressView().controlSize(.small) }
                        else { MochyHugeicon(.zap, size: 14) }
                        Text(isProbing ? "探测中…" : "探测连接")
                    }
                }
                .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                .disabled(isProbing)

                if channel.balanceAdapter != nil || balance != nil {
                    Button(action: onRefreshBalance) {
                        HStack(spacing: 6) {
                            if isRefreshingBalance { ProgressView().controlSize(.small) }
                            else { MochyHugeicon(.refreshCw, size: 14) }
                            if let bal = balance, !bal.amount.isEmpty {
                                Text("余额 \(bal.currency)\(bal.amount)")
                            } else {
                                Text("查询余额")
                            }
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    .disabled(isRefreshingBalance)
                }

                Spacer(minLength: 0)
            }
            .padding(.horizontal, 8)

            if let probeBanner {
                SettingsBannerView(text: probeBanner.text, tone: probeBanner.ok ? .ok : .warn)
            }

            VStack(alignment: .leading, spacing: 6) {
                HStack {
                    Text("已配置模型（\(channel.bindings.count)）")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink3)
                    Spacer(minLength: 8)
                    Button("选择模型", action: onManageModels)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.accentInk)
                        .buttonStyle(.plain)
                }
                .padding(.horizontal, 8)

                if channel.bindings.isEmpty {
                    Button(action: onManageModels) {
                        HStack(spacing: 8) {
                            MochyHugeicon(.plus, size: 15).foregroundStyle(tokens.accentInk)
                            Text("选择此渠道提供的模型").font(MochyFont.body).foregroundStyle(tokens.accentInk)
                            Spacer(minLength: 0)
                        }
                        .padding(.horizontal, 10)
                        .frame(minHeight: 46)
                    }
                    .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                } else {
                    VStack(spacing: 2) {
                        ForEach(channel.bindings, id: \.self) { binding in
                            let upstream = binding.overrideApiId ?? binding.modelId
                            let isUnlinked = binding.modelId.isEmpty
                            Button {
                                onEditBinding(binding)
                            } label: {
                                HStack(spacing: 10) {
                                    ModelAvatarView(
                                        entries: [AvatarEntry(
                                            kind: .model,
                                            modelId: isUnlinked ? upstream : binding.modelId,
                                            displayName: upstream
                                        )],
                                        size: .compact
                                    )
                                    VStack(alignment: .leading, spacing: 2) {
                                        Text(upstream).font(MochyFont.codeSmall).foregroundStyle(tokens.ink).lineLimit(1)
                                        Text(isUnlinked ? "未关联模型（点击关联）" : "关联：\(binding.modelId)")
                                            .font(MochyFont.caption)
                                            .foregroundStyle(isUnlinked ? tokens.warnInk : tokens.ink2)
                                            .lineLimit(1)
                                    }
                                    Spacer(minLength: 6)
                                    MochyHugeicon(.chevronRight, size: 15).foregroundStyle(tokens.ink3)
                                }
                                .padding(.horizontal, 10)
                                .padding(.vertical, 8)
                                .frame(minHeight: 48)
                            }
                            .buttonStyle(MochyFlatRowButtonStyle(cornerRadius: 8))
                        }
                    }
                }
            }
        }
    }
}
