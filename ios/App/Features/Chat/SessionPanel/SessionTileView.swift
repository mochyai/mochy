import SwiftUI

/// Control-center tile matching `SessionTile.vue` (`PNL-02`):
/// - `padding: 10pt`, `cornerRadius: 12pt`, `fill1` -> pressed/selected `fill2`
/// - `28×28pt` circle icon (`16pt`), accent-tinted when `isOn`, full accent surface when `isToggleOn`
/// - Veiled disabled state (`note != nil`): card stays opaque 1.0, icon/value blur behind crisp `note`
/// - Chat-mode disabled state (`isDisabled && note == nil`): `opacity(0.45)`
struct SessionTileView: View {
    let icon: MochyIconName
    let label: String
    let value: String
    var note: String? = nil
    var isOn: Bool = false
    var isSelected: Bool = false
    var isToggleOn: Bool = false
    var isDisabled: Bool = false
    var lamp: StatusLampView.Kind? = nil
    let action: () -> Void

    @Environment(\.mochyTokens) private var tokens

    private var isVeiled: Bool { note != nil }
    private var effectivelyDisabled: Bool { isDisabled || isVeiled }

    var body: some View {
        Button(action: action) {
            HStack(spacing: 8) {
                iconCircle
                    .opacity(isVeiled ? 0.45 : 1.0)

                VStack(alignment: .leading, spacing: 2) {
                    Text(label)
                        .font(MochyFont.meta)
                        .foregroundStyle(tokens.ink2)
                        .lineLimit(1)

                    if let note {
                        Text(note)
                            .font(MochyFont.captionMedium)
                            .foregroundStyle(tokens.ink3)
                            .lineLimit(1)
                            .truncationMode(.tail)
                    } else {
                        HStack(spacing: 5) {
                            if let lamp {
                                StatusLampView(kind: lamp, size: 6)
                            }
                            Text(value)
                                .font(MochyFont.captionMedium.monospacedDigit())
                                .foregroundStyle(isToggleOn ? tokens.accentInk : tokens.ink)
                                .lineLimit(1)
                                .truncationMode(.tail)
                        }
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
        }
        .buttonStyle(
            SessionTileButtonStyle(
                isSelected: isSelected,
                isToggleOn: isToggleOn,
                isDisabled: isDisabled && !isVeiled
            )
        )
        .disabled(effectivelyDisabled)
        .accessibilityElement(children: .combine)
        .accessibilityLabel("\(label)，\(note ?? value)")
        .accessibilityAddTraits(isToggleOn || isSelected ? .isSelected : [])
    }

    private var iconCircle: some View {
        let bg: Color
        let fg: Color
        if isToggleOn {
            bg = tokens.accent
            fg = tokens.onAccent
        } else if isOn {
            bg = tokens.accentFill1
            fg = tokens.accentInk
        } else {
            bg = tokens.surface.opacity(0.6)
            fg = tokens.ink3
        }
        return Circle()
            .fill(bg)
            .frame(width: 28, height: 28)
            .overlay {
                MochyHugeicon(icon, size: 16)
                    .foregroundStyle(fg)
            }
    }
}

private struct SessionTileButtonStyle: ButtonStyle {
    let isSelected: Bool
    let isToggleOn: Bool
    let isDisabled: Bool

    @Environment(\.mochyTokens) private var tokens

    func makeBody(configuration: Configuration) -> some View {
        let pressed = configuration.isPressed && !isDisabled
        let bg: Color = {
            if isToggleOn {
                return pressed ? tokens.accentFill2 : tokens.accentFill1
            }
            if isSelected || pressed {
                return tokens.fill2
            }
            return tokens.fill1
        }()
        configuration.label
            .background(
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(bg)
            )
            .opacity(isDisabled ? 0.45 : 1.0)
            .contentShape(RoundedRectangle(cornerRadius: 12, style: .continuous))
            .animation(MochyMotion.fade, value: pressed)
    }
}
