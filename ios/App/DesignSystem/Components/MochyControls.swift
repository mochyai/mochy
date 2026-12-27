import SwiftUI

// MARK: - Buttons (.ms-btn from button.css)

public enum MochyButtonVariant: Sendable {
    case primary
    case quiet
    case ghost
    case ghostDanger
    case danger
    case dangerSolid
}

public enum MochyButtonSize: Sendable {
    case sm
    case md
    case lg

    fileprivate var minHeight: CGFloat {
        // Coarse-pointer touch heights from button.css: sm/md 40pt, lg 44pt.
        switch self {
        case .sm, .md: 40
        case .lg: 44
        }
    }

    fileprivate var horizontalPadding: CGFloat {
        switch self {
        case .sm, .md: 12
        case .lg: 16
        }
    }
}

public struct MochyButtonStyle: ButtonStyle {
    public let variant: MochyButtonVariant
    public let size: MochyButtonSize
    public let fullWidth: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.isEnabled) private var isEnabled

    public init(
        variant: MochyButtonVariant = .quiet,
        size: MochyButtonSize = .md,
        fullWidth: Bool = false
    ) {
        self.variant = variant
        self.size = size
        self.fullWidth = fullWidth
    }

    public init(
        _ variant: MochyButtonVariant,
        size: MochyButtonSize = .md,
        fullWidth: Bool = false
    ) {
        self.variant = variant
        self.size = size
        self.fullWidth = fullWidth
    }

    public func makeBody(configuration: Configuration) -> some View {
        let pressed = isEnabled && configuration.isPressed
        configuration.label
            .font(MochyFont.bodyMedium)
            .foregroundStyle(foregroundColor(pressed: pressed))
            .padding(.horizontal, size.horizontalPadding)
            .frame(maxWidth: fullWidth ? .infinity : nil, minHeight: size.minHeight)
            .background(
                RoundedRectangle(cornerRadius: 8, style: .continuous)
                    .fill(backgroundColor(pressed: pressed))
            )
            .opacity(controlOpacity)
            .contentShape(RoundedRectangle(cornerRadius: 8, style: .continuous))
            .animation(MochyMotion.fade, value: pressed)
    }

    private var controlOpacity: Double {
        if isEnabled { return 1.0 }
        // Disabled primary becomes a quiet fill2/ink3 slab instead of fading.
        return variant == .primary ? 1.0 : 0.4
    }

    private func backgroundColor(pressed: Bool) -> Color {
        switch variant {
        case .primary:
            if !isEnabled { return tokens.fill2 }
            return pressed ? tokens.primaryButtonHover : tokens.primaryButtonBg
        case .quiet:
            return pressed ? tokens.quietButtonHover : tokens.quietButtonBg
        case .ghost, .ghostDanger:
            return pressed ? tokens.fill1 : .clear
        case .danger:
            return pressed ? tokens.danger.opacity(0.18) : tokens.dangerSoft
        case .dangerSolid:
            return pressed ? tokens.dangerHover : tokens.danger
        }
    }

    private func foregroundColor(pressed: Bool) -> Color {
        switch variant {
        case .primary:
            return isEnabled ? tokens.primaryButtonFg : tokens.ink3
        case .quiet:
            return tokens.ink
        case .ghost:
            return pressed ? tokens.ink : tokens.ink2
        case .ghostDanger, .danger:
            return tokens.dangerInk
        case .dangerSolid:
            return tokens.onDanger
        }
    }
}

// MARK: - Badge (.ms-badge / .ms-chip from badge.css)

public struct MochyBadgeView: View {
    public enum Tone: Sendable {
        case accent
        case neutral
        case ok
        case warn
        case danger
    }

    public let text: String
    public let tone: Tone

    @Environment(\.mochyTokens) private var tokens

    public init(_ text: String, tone: Tone = .accent) {
        self.text = text
        self.tone = tone
    }

    public init(text: String, tone: Tone = .accent) {
        self.text = text
        self.tone = tone
    }

    public var body: some View {
        Text(text)
            .font(MochyFont.meta)
            .foregroundStyle(foregroundColor)
            .padding(.horizontal, 6)
            .frame(minHeight: 18)
            .background(
                RoundedRectangle(cornerRadius: 4, style: .continuous)
                    .fill(backgroundColor)
            )
            .fixedSize()
    }

    private var backgroundColor: Color {
        switch tone {
        case .accent: tokens.accentFill1
        case .neutral: tokens.fill1
        case .ok: tokens.okSoft
        case .warn: tokens.warnSoft
        case .danger: tokens.dangerSoft
        }
    }

    private var foregroundColor: Color {
        switch tone {
        case .accent: tokens.accentInk
        case .neutral: tokens.ink2
        case .ok: tokens.okInk
        case .warn: tokens.warnInk
        case .danger: tokens.dangerInk
        }
    }
}

// MARK: - Switch (.ui-switch & .ui-switch--sm from switch.css)

public struct MochySwitchView: View {
    public enum Size: Sendable, Equatable {
        /// Standalone switch control: 36x20pt track, 16pt knob, expanded 44x44pt touch target.
        case regular
        /// Compact indicator inside a whole-row switch button: 28x16pt track, 12pt knob, no separate hit target.
        case small

        fileprivate var trackWidth: CGFloat { self == .small ? 28 : 36 }
        fileprivate var trackHeight: CGFloat { self == .small ? 16 : 20 }
        fileprivate var knobDiameter: CGFloat { self == .small ? 12 : 16 }
    }

    @Binding public var isOn: Bool
    public let isDisabled: Bool
    public let size: Size
    public let isInteractive: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    public init(
        isOn: Binding<Bool>,
        isDisabled: Bool = false,
        size: Size = .regular,
        isInteractive: Bool? = nil
    ) {
        self._isOn = isOn
        self.isDisabled = isDisabled
        self.size = size
        self.isInteractive = isInteractive ?? (size == .regular)
    }

    public var body: some View {
        if isInteractive {
            Button {
                guard !isDisabled else { return }
                if reduceMotion {
                    isOn.toggle()
                } else {
                    withAnimation(MochyMotion.pop) {
                        isOn.toggle()
                    }
                }
            } label: {
                switchTrack
                    .frame(
                        minWidth: size == .regular ? 44 : nil,
                        minHeight: size == .regular ? 44 : nil
                    )
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .disabled(isDisabled)
            .opacity(isDisabled ? 0.45 : 1.0)
            .accessibilityElement(children: .ignore)
            .accessibilityAddTraits(.isButton)
            .accessibilityValue(isOn ? "开" : "关")
        } else {
            switchTrack
                .opacity(isDisabled ? 0.45 : 1.0)
                .accessibilityHidden(true)
        }
    }

    private var switchTrack: some View {
        ZStack(alignment: isOn ? .trailing : .leading) {
            Capsule()
                .fill(isOn ? tokens.accent : tokens.fill2)
                .frame(width: size.trackWidth, height: size.trackHeight)

            Circle()
                .fill(isOn ? tokens.switchThumbOn : tokens.switchThumbOff)
                .frame(width: size.knobDiameter, height: size.knobDiameter)
                .mochyElevation(.contact)
                .padding(2)
        }
        .animation(reduceMotion ? nil : MochyMotion.pop, value: isOn)
    }
}

/// Non-interactive compact switch mark for whole-row toggle buttons (`.ui-switch.ui-switch--sm`).
public struct MochySwitchIndicatorView: View {
    public let isOn: Bool
    public let size: MochySwitchView.Size
    public let isDisabled: Bool

    public init(isOn: Bool, size: MochySwitchView.Size = .small, isDisabled: Bool = false) {
        self.isOn = isOn
        self.size = size
        self.isDisabled = isDisabled
    }

    public var body: some View {
        MochySwitchView(isOn: .constant(isOn), isDisabled: isDisabled, size: size, isInteractive: false)
    }
}

// MARK: - PillToggle (PillToggle.vue)

public struct PillToggleOption<Value: Hashable>: Identifiable {
    public let value: Value
    public let label: String
    public let isDisabled: Bool

    public var id: Value { value }

    public init(value: Value, label: String, isDisabled: Bool = false) {
        self.value = value
        self.label = label
        self.isDisabled = isDisabled
    }
}

extension PillToggleOption: Sendable where Value: Sendable {}

public struct PillToggleView<Value: Hashable>: View {
    @Binding public var selection: Value
    public let options: [PillToggleOption<Value>]
    public let isDisabled: Bool

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Namespace private var thumbNamespace

    public init(
        selection: Binding<Value>,
        options: [PillToggleOption<Value>],
        isDisabled: Bool = false
    ) {
        self._selection = selection
        self.options = options
        self.isDisabled = isDisabled
    }

    public var body: some View {
        HStack(spacing: 0) {
            ForEach(options) { option in
                let isSelected = selection == option.value
                let optionDisabled = isDisabled || option.isDisabled
                Button {
                    guard !optionDisabled, selection != option.value else { return }
                    if reduceMotion {
                        selection = option.value
                    } else {
                        withAnimation(MochyMotion.layout) {
                            selection = option.value
                        }
                    }
                } label: {
                    Text(option.label)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(isSelected ? tokens.ink : tokens.ink2)
                        .lineLimit(1)
                        .padding(.horizontal, 10)
                        .padding(.vertical, 6)
                        .frame(maxWidth: .infinity)
                        .background {
                            if isSelected {
                                RoundedRectangle(cornerRadius: 6, style: .continuous)
                                    .fill(tokens.raisedSolid)
                                    .mochyElevation(.elev0)
                                    .matchedGeometryEffect(id: "pill-thumb", in: thumbNamespace)
                            }
                        }
                        .contentShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
                }
                .buttonStyle(.plain)
                .disabled(optionDisabled)
                .opacity(!isDisabled && option.isDisabled ? 0.5 : 1.0)
                .accessibilityAddTraits(isSelected ? [.isButton, .isSelected] : .isButton)
            }
        }
        .padding(2)
        .background(
            RoundedRectangle(cornerRadius: 8, style: .continuous)
                .fill(tokens.fill1)
        )
        .opacity(isDisabled ? 0.5 : 1.0)
    }
}
