import MochyCore
import SwiftUI

/// Step 1 (install command + manual `ABCD-EFGH` code form) and Step 2 (preview + custom naming)
/// views for `PairDeviceModalView`.
struct PairDeviceCodeStepView: View {
    @Binding var code: String
    @Binding var windowsInstall: Bool
    let downloadURL: String
    let downloadError: String
    let installCommand: String
    let commandCopied: Bool
    let pairBusy: Bool
    let hasError: Bool
    var codeFocused: FocusState<Bool>.Binding
    let onCopyCommand: () -> Void
    let onSubmitCode: () -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            VStack(alignment: .leading, spacing: 8) {
                Text("在要添加的电脑上打开\(windowsInstall ? " PowerShell" : "终端")运行：")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                if !downloadError.isEmpty {
                    Text(downloadError)
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.dangerInk)
                } else if downloadURL.isEmpty {
                    HStack(spacing: 8) {
                        ProgressView()
                            .controlSize(.small)
                            .tint(tokens.ink3)
                        Text("读取安装命令…")
                            .font(MochyFont.caption)
                            .foregroundStyle(tokens.ink2)
                    }
                    .padding(.vertical, 8)
                } else {
                    HStack(spacing: 6) {
                        ScrollView(.horizontal, showsIndicators: false) {
                            Text(installCommand)
                                .font(MochyFont.codeSmall)
                                .foregroundStyle(tokens.ink)
                                .textSelection(.enabled)
                                .padding(.vertical, 10)
                        }
                        .padding(.leading, 12)

                        Button(action: onCopyCommand) {
                            Group {
                                if commandCopied {
                                    MochyHugeicon(.check, size: 15)
                                        .foregroundStyle(tokens.okInk)
                                } else {
                                    MochyHugeicon(.copy, size: 15)
                                        .foregroundStyle(tokens.ink2)
                                }
                            }
                            .frame(width: 44, height: 44)
                            .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                        }
                        .buttonStyle(.plain)
                        .accessibilityLabel(commandCopied ? "已复制" : "复制命令")
                    }
                    .background(
                        RoundedRectangle(cornerRadius: 8, style: .continuous)
                            .fill(tokens.fill1)
                    )
                }

                HStack(alignment: .top, spacing: 8) {
                    Text("运行后自动打开浏览器确认页，已安装则直接运行 mochy。")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                        .frame(maxWidth: .infinity, alignment: .leading)

                    Button {
                        tactile.branchSwitchTick()
                        windowsInstall.toggle()
                    } label: {
                        Text(windowsInstall ? "macOS / Linux" : "Windows")
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(tokens.accentInk)
                    }
                    .buttonStyle(.plain)
                }
            }

            VStack(alignment: .leading, spacing: 8) {
                Text("浏览器没有打开？在下方输入终端显示的配对码：")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                HStack(spacing: 8) {
                    MochySurfaceInputWell(isFocused: codeFocused.wrappedValue, isInvalid: hasError) {
                        TextField("XXXX-XXXX", text: $code)
                            .font(MochyFont.code)
                            .tracking(1.5)
                            .textInputAutocapitalization(.characters)
                            .autocorrectionDisabled(true)
                            .focused(codeFocused)
                            .submitLabel(.next)
                            .onChange(of: code) { _, newValue in
                                let formatted = Self.formatTypingPairCode(newValue)
                                if formatted != newValue { code = formatted }
                            }
                            .onSubmit(onSubmitCode)
                    }

                    Button(action: onSubmitCode) {
                        HStack(spacing: 6) {
                            if pairBusy {
                                ProgressView()
                                    .controlSize(.small)
                                    .tint(tokens.primaryButtonFg)
                            }
                            Text("下一步")
                        }
                    }
                    .buttonStyle(MochyButtonStyle(.primary, size: .md))
                    .disabled(code.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || pairBusy)
                }
            }
            .padding(.top, 4)
        }
    }

    private static func formatTypingPairCode(_ raw: String) -> String {
        let filtered = raw.uppercased().filter { ch in
            guard let ascii = ch.asciiValue else { return false }
            return (0x41...0x5A).contains(ascii) || (0x30...0x39).contains(ascii)
        }
        let clipped = String(filtered.prefix(8))
        guard clipped.count > 4 else { return clipped }
        let splitIdx = clipped.index(clipped.startIndex, offsetBy: 4)
        return "\(clipped[..<splitIdx])-\(clipped[splitIdx...])"
    }
}

struct PairDevicePreviewStepView: View {
    let info: PairPreview
    let pairViaLink: Bool
    let showNoSandboxNotice: Bool
    @Binding var pairName: String
    let pairBusy: Bool
    var nameFocused: FocusState<Bool>.Binding
    let onBack: () -> Void
    let onConfirm: () -> Void

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        VStack(alignment: .leading, spacing: 14) {
            Text("核对与终端一致后确认添加。")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)

            if pairViaLink {
                Text("仅在你刚刚于该电脑运行了 mochy 时确认。确认后，挂载该设备的会话可在此电脑执行命令。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
            }

            if showNoSandboxNotice {
                Text("当前服务端无沙箱，Agent 将默认在这台电脑上执行命令。")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink)
            }

            Grid(alignment: .leading, horizontalSpacing: 16, verticalSpacing: 8) {
                GridRow {
                    Text("主机名")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                    Text(info.hostname)
                        .font(MochyFont.codeSmall)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                }
                GridRow {
                    Text("系统架构")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                    Text(Self.platformLabel(os: info.os, arch: info.arch))
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink)
                }
                GridRow {
                    Text("设备指纹")
                        .font(MochyFont.caption)
                        .foregroundStyle(tokens.ink2)
                    Text(info.fingerprint)
                        .font(MochyFont.codeSmall)
                        .foregroundStyle(tokens.ink)
                        .textSelection(.enabled)
                }
            }
            .padding(12)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(tokens.fill1)
            )

            VStack(alignment: .leading, spacing: 6) {
                Text("设备名称（可选）")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)

                MochySurfaceInputWell(isFocused: nameFocused.wrappedValue) {
                    TextField(info.hostname, text: $pairName)
                        .focused(nameFocused)
                        .submitLabel(.done)
                        .onChange(of: pairName) { _, newValue in
                            if newValue.count > 64 { pairName = String(newValue.prefix(64)) }
                        }
                        .onSubmit(onConfirm)
                }
            }

            HStack(spacing: 10) {
                Button("上一步", action: onBack)
                    .buttonStyle(MochyButtonStyle(.quiet, size: .md, fullWidth: true))

                Button(action: onConfirm) {
                    HStack(spacing: 6) {
                        if pairBusy {
                            ProgressView()
                                .controlSize(.small)
                                .tint(tokens.primaryButtonFg)
                        }
                        Text("确认添加")
                    }
                }
                .buttonStyle(MochyButtonStyle(.primary, size: .md, fullWidth: true))
                .disabled(pairBusy)
            }
        }
    }

    private static func platformLabel(os: String, arch: String) -> String {
        let osName: String = switch os.lowercased() {
        case "darwin": "macOS"
        case "linux": "Linux"
        case "windows": "Windows"
        default: os
        }
        let cleanArch = arch.trimmingCharacters(in: .whitespacesAndNewlines)
        if osName.isEmpty { return cleanArch }
        return cleanArch.isEmpty ? osName : "\(osName) (\(cleanArch))"
    }
}
