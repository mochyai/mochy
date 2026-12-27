import SwiftUI
import UIKit

/// Header status bar for `EnvironmentTerminalTabView`.
struct TerminalTopBarView: View {
    let lampKind: StatusLampView.Kind
    let promptPath: String
    let onReconnect: () -> Void

    var body: some View {
        VStack(spacing: 0) {
            HStack(spacing: 8) {
                HStack(spacing: 8) {
                    StatusLampView(kind: lampKind, size: 6)
                    Text("shell")
                        .font(MochyFont.metaMono)
                        .foregroundStyle(Color.white.opacity(0.44))
                    Text(promptPath)
                        .font(MochyFont.metaMono)
                        .foregroundStyle(Color.white.opacity(0.84))
                        .lineLimit(1)
                        .truncationMode(.middle)
                }
                .frame(maxWidth: .infinity, alignment: .leading)

                Button(action: onReconnect) {
                    MochyHugeicon(.refreshCw, size: 14)
                        .foregroundStyle(Color.white.opacity(0.60))
                        .frame(width: 44, height: 36)
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .accessibilityLabel("重新连接终端")
            }
            .padding(.leading, 16)
            .padding(.trailing, 8)
            .frame(height: 38)

            EnvironmentTaperedHairline(color: Color.white.opacity(0.08), horizontalInset: 16)
        }
    }
}

/// Native iOS terminal quick-key accessory strip and bottom prompt bar (`IOS-NATIVE-R2`).
struct TerminalAccessoryStripView: View {
    let isReady: Bool
    let onSendSequence: (String) -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                keyButton("Esc") { onSendSequence("\u{1B}") }
                keyButton("Tab") { onSendSequence("\t") }
                keyButton("Ctrl+C") { onSendSequence("\u{03}") }
                keyButton("Ctrl+D") { onSendSequence("\u{04}") }
                keyButton("↑") { onSendSequence("\u{1B}[A") }
                keyButton("↓") { onSendSequence("\u{1B}[B") }
                keyButton("←") { onSendSequence("\u{1B}[D") }
                keyButton("→") { onSendSequence("\u{1B}[C") }
                keyButton("粘贴") {
                    if let pasted = UIPasteboard.general.string, !pasted.isEmpty {
                        onSendSequence(pasted)
                    }
                }
            }
            .padding(.horizontal, 12)
            .padding(.vertical, 6)
        }
        .background(reduceTransparency ? tokens.plateSolid.opacity(0.18) : Color.white.opacity(0.03))
    }

    private func keyButton(_ label: String, action: @escaping () -> Void) -> some View {
        Button {
            tactile.branchSwitchTick()
            action()
        } label: {
            Text(label)
                .font(MochyFont.metaMono)
                .foregroundStyle(Color.white.opacity(0.86))
                .padding(.horizontal, 10)
                .frame(minHeight: 30)
                .background(
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(Color.white.opacity(0.10))
                )
        }
        .buttonStyle(.plain)
        .disabled(!isReady)
    }
}

struct TerminalKeyboardAccessoryBar: View {
    let isReady: Bool
    let onSendSequence: (String) -> Void
    let onDismissKeyboard: () -> Void

    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        HStack(spacing: 8) {
            ScrollView(.horizontal, showsIndicators: false) {
                HStack(spacing: 8) {
                    keyButton("Esc", "\u{1B}")
                    keyButton("Tab", "\t")
                    keyButton("Ctrl+C", "\u{03}")
                    keyButton("Ctrl+D", "\u{04}")
                    keyButton("↑", "\u{1B}[A")
                    keyButton("↓", "\u{1B}[B")
                    keyButton("←", "\u{1B}[D")
                    keyButton("→", "\u{1B}[C")
                }
            }

            Button("完成", action: onDismissKeyboard)
                .font(MochyFont.captionMedium)
        }
    }

    private func keyButton(_ label: String, _ sequence: String) -> some View {
        Button {
            tactile.branchSwitchTick()
            onSendSequence(sequence)
        } label: {
            Text(label)
                .font(MochyFont.metaMono)
                .foregroundStyle(tokens.ink)
                .padding(.horizontal, 8)
                .padding(.vertical, 5)
                .background(
                    RoundedRectangle(cornerRadius: 6, style: .continuous)
                        .fill(tokens.fill1)
                )
        }
        .buttonStyle(.plain)
        .disabled(!isReady)
    }
}

struct TerminalPromptInputBarView: View {
    @Binding var commandInput: String
    let isReady: Bool
    var isSending: Bool = false
    let statusMeta: String
    var inputFocused: FocusState<Bool>.Binding
    let onSubmit: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.mochyIsCoveredByOverlayMaster) private var isCoveredByOverlayMaster

    var body: some View {
        VStack(spacing: 0) {
            EnvironmentTaperedHairline(color: Color.white.opacity(0.08), horizontalInset: 16)

            HStack(spacing: 8) {
                Text("❯")
                    .font(MochyFont.code)
                    .foregroundStyle(isReady ? tokens.accent : Color.white.opacity(0.28))

                TextField(
                    "",
                    text: $commandInput,
                    prompt: Text(isReady ? "点击终端输入命令" : "等待终端连接…")
                        .font(MochyFont.caption)
                        .foregroundStyle(Color.white.opacity(0.34))
                )
                .font(MochyFont.code)
                .foregroundStyle(Color.white.opacity(0.92))
                .autocorrectionDisabled(true)
                .textInputAutocapitalization(.never)
                .disabled(isCoveredByOverlayMaster)
                .focused(inputFocused)
                .submitLabel(.send)
                .onSubmit {
                    guard isReady, !isSending, !isCoveredByOverlayMaster else { return }
                    onSubmit()
                }

                Text(statusMeta)
                    .font(MochyFont.metaMono)
                    .foregroundStyle(Color.white.opacity(0.36))
                    .lineLimit(1)
            }
            .padding(.horizontal, 14)
            .frame(minHeight: 40)
            .background(Color.white.opacity(0.015))
            .contentShape(Rectangle())
            .onTapGesture {
                guard !isCoveredByOverlayMaster else { return }
                inputFocused.wrappedValue = true
            }
        }
    }
}

struct TerminalScrollMetrics: Equatable, Sendable {
    let visibleMinY: CGFloat
    let visibleMaxY: CGFloat
    let contentHeight: CGFloat
    let containerHeight: CGFloat
}
