import MochyCore
import SwiftUI

/// Main floating `.workspace-material` glass card for `ServerConnectView`.
struct ServerConnectCard: View {
    let officialOrigin: URL?
    @Binding var serverInput: String
    @Binding var serverNameInput: String
    let probedOrigin: URL?
    let probedCapabilities: DeploymentCapabilities?
    let isProbing: Bool
    let isAuthenticating: Bool
    let isLocalModeBlocked: Bool
    let errorMessage: String?
    var isCompactHeight: Bool = false

    let onConnectOfficial: (URL) -> Void
    let onProbe: () -> Void
    let onSignIn: (URL) -> Void

    @Environment(\.mochyTokens) private var tokens
    @FocusState private var focusedField: InputField?

    private enum InputField {
        case url
        case name
    }

    private var isProbeDisabled: Bool {
        serverInput.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty
            || isProbing
            || isAuthenticating
    }

    var body: some View {
        MochyWorkspacePlate(cornerRadius: 20) {
            VStack(alignment: .leading, spacing: isCompactHeight ? 12 : 16) {
                if let officialOrigin {
                    officialQuickConnect(origin: officialOrigin)
                }

                addressFields

                if let caps = probedCapabilities, let origin = probedOrigin {
                    probedCapabilityBlock(caps: caps, origin: origin)
                }

                if isLocalModeBlocked {
                    localModeNotice
                }

                if let errorMessage, !isLocalModeBlocked {
                    inlineErrorNotice(errorMessage)
                }
            }
            .padding(isCompactHeight ? 16 : 20)
        }
    }

    private func officialQuickConnect(origin: URL) -> some View {
        VStack(spacing: 16) {
            Button {
                focusedField = nil
                onConnectOfficial(origin)
            } label: {
                HStack(spacing: 8) {
                    if isAuthenticating || isProbing {
                        ProgressView()
                            .tint(tokens.primaryButtonFg)
                    } else {
                        MochyHugeicon(.shieldCheck, size: 15)
                        Text("连接官方服务")
                    }
                }
            }
            .buttonStyle(MochyButtonStyle(.primary, size: .lg, fullWidth: true))
            .disabled(isProbing || isAuthenticating)
            .accessibilityIdentifier("serverConnect.officialButton")

            HStack(spacing: 10) {
                Rectangle()
                    .fill(tokens.line)
                    .frame(height: 0.5)

                Text("或连接自部署服务器")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .fixedSize()

                Rectangle()
                    .fill(tokens.line)
                    .frame(height: 0.5)
            }
        }
    }

    private var addressFields: some View {
        VStack(alignment: .leading, spacing: isCompactHeight ? 10 : 12) {
            VStack(alignment: .leading, spacing: 6) {
                Text("服务器地址")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                MochySurfaceInputWell(
                    isFocused: focusedField == .url,
                    isInvalid: errorMessage != nil && !isLocalModeBlocked
                ) {
                    TextField(
                        "",
                        text: $serverInput,
                        prompt: Text("https://mochy.example.com").foregroundStyle(tokens.ink3)
                    )
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .submitLabel(.go)
                    .focused($focusedField, equals: .url)
                    .onSubmit {
                        focusedField = nil
                        onProbe()
                    }
                    .accessibilityIdentifier("serverConnect.urlField")
                }
            }

            VStack(alignment: .leading, spacing: 6) {
                Text("备注名称（可选）")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                MochySurfaceInputWell(isFocused: focusedField == .name) {
                    TextField(
                        "",
                        text: $serverNameInput,
                        prompt: Text("备注名称（可选）").foregroundStyle(tokens.ink3)
                    )
                    .submitLabel(.done)
                    .focused($focusedField, equals: .name)
                    .accessibilityIdentifier("serverConnect.nameField")
                }
            }

            Button {
                focusedField = nil
                onProbe()
            } label: {
                HStack(spacing: 8) {
                    if isProbing {
                        ProgressView()
                            .controlSize(.small)
                            .tint(tokens.ink)
                        Text("正在探测服务…")
                    } else {
                        MochyHugeicon(.activity, size: 15)
                        Text("探测服务器")
                    }
                }
            }
            .buttonStyle(MochyButtonStyle(.quiet, size: .lg, fullWidth: true))
            .disabled(isProbeDisabled)
            .padding(.top, 2)
            .accessibilityIdentifier("serverConnect.probeButton")
        }
    }

    private func probedCapabilityBlock(caps: DeploymentCapabilities, origin: URL) -> some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack(spacing: 10) {
                StatusLampView(kind: .ok, size: 8)

                VStack(alignment: .leading, spacing: 2) {
                    Text(origin.host ?? origin.absoluteString)
                        .font(MochyFont.bodyMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                        .truncationMode(.middle)

                    Text("形态：\(formDisplayName(caps.form)) · 鉴权：\(identityDisplayName(caps.identity))")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                }

                Spacer(minLength: 6)

                if caps.push {
                    MochyBadgeView("推送", tone: .accent)
                }
            }
            .padding(12)
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(tokens.fill1)
            )
            .accessibilityElement(children: .combine)
            .accessibilityIdentifier("serverConnect.capabilityBadge")

            Button {
                focusedField = nil
                onSignIn(origin)
            } label: {
                HStack(spacing: 8) {
                    if isAuthenticating {
                        ProgressView()
                            .tint(tokens.primaryButtonFg)
                    } else {
                        MochyHugeicon(.lock, size: 15)
                        Text("使用浏览器安全登录")
                    }
                }
            }
            .buttonStyle(MochyButtonStyle(.primary, size: .lg, fullWidth: true))
            .disabled(isAuthenticating)
            .accessibilityIdentifier("serverConnect.signInButton")
        }
    }

    private var localModeNotice: some View {
        VStack(alignment: .leading, spacing: 6) {
            HStack(spacing: 6) {
                MochyHugeicon(.laptop, size: 15)
                Text("该服务运行在本地桌面模式（local）")
                    .font(MochyFont.bodyMedium)
            }
            .foregroundStyle(tokens.warnInk)

            Text("桌面版仅监听本机回环地址，未开启远程鉴权。请在单机或云端服务器启用内置密码（builtin）或 OIDC 登录后再从 iPhone 连接。")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .padding(14)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(tokens.warnSoft)
        )
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("serverConnect.localModeNotice")
    }

    private func inlineErrorNotice(_ message: String) -> some View {
        HStack(alignment: .top, spacing: 8) {
            MochyHugeicon(.alertCircle, size: 14)
                .foregroundStyle(tokens.dangerInk)
                .padding(.top, 1)

            Text(message)
                .font(MochyFont.caption)
                .foregroundStyle(tokens.dangerInk)
                .frame(maxWidth: .infinity, alignment: .leading)
        }
        .padding(12)
        .background(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .fill(tokens.dangerSoft)
        )
        .accessibilityElement(children: .combine)
        .accessibilityIdentifier("serverConnect.errorMessage")
    }

    private func formDisplayName(_ form: String) -> String {
        switch form {
        case "single": "单机服务"
        case "cloud": "云端多实例"
        case "desktop": "桌面端"
        default: form
        }
    }

    private func identityDisplayName(_ identity: String) -> String {
        switch identity {
        case "builtin": "单密码"
        case "oidc": "OIDC"
        case "local": "本地"
        default: identity
        }
    }
}
