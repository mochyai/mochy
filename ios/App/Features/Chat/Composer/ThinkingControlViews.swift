import MochyCore
import SwiftUI

/// Stepped thinking slider card with Auto toggle, reset button, sunk groove track,
/// ultra gradient at strongest level, and live spark trail (`T-39`, `ThinkingControl.vue`).
struct ThinkingControlCardView: View {
    let isInline: Bool

    @Environment(ResponderStore.self) private var responder
    @Environment(TactileEngine.self) private var tactile
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    @State private var rememberedLevel: String = ThinkingRules.defaultLevel
    @State private var showingUltraNote = false
    @State private var ultraNoteTask: Task<Void, Never>?

    private var offered: [String] { responder.thinkingLadder }
    private var ladder: [String] { offered.isEmpty ? ThinkingRules.canonicalLadder : offered }
    private var isSupported: Bool { !offered.isEmpty }
    private var isAuto: Bool { responder.thinkingLevel == ThinkingRules.auto && isSupported }

    private var shownLevel: String {
        let base = isAuto ? rememberedLevel : responder.thinkingLevel
        return ThinkingRules.thinkingWithin(base, supported: ladder)
    }

    private var isOff: Bool { !isAuto && shownLevel == ThinkingRules.off }

    private var shownPlace: Double {
        guard ladder.count > 1 else { return 1.0 }
        let idx = ladder.firstIndex(of: shownLevel) ?? 0
        return Double(idx) / Double(ladder.count - 1)
    }

    private var isAtTop: Bool {
        isSupported && !isAuto && !isOff && shownPlace >= 1.0
    }

    private var isSparking: Bool {
        isSupported && !isAuto && !isOff
    }

    private var resetTarget: String {
        ThinkingRules.thinkingWithin(ThinkingRules.defaultLevel, supported: offered)
    }

    private var isAtDefault: Bool {
        !isAuto && shownLevel == resetTarget
    }

    private var titleText: String {
        isAuto ? ThinkingRules.auto : shownLevel
    }

    private var subtitleText: String {
        let modelName = responder.selectedModel?.name ?? ""
        if showingUltraNote {
            return "使用额度消耗更快"
        }
        if isAuto {
            return modelName.isEmpty ? "由模型自行决定" : "由 \(modelName) 自行决定"
        }
        return modelName.isEmpty ? "--" : modelName
    }

    var body: some View {
        VStack(spacing: 12) {
            headerGrid
            grooveSlider

            if isInline && !isSupported {
                Text("当前模型不支持调整思考")
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .frame(maxWidth: .infinity, alignment: .leading)
            }
        }
        .padding(12)
        .background {
            if isInline {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(tokens.fill1)
            } else {
                RoundedRectangle(cornerRadius: 12, style: .continuous)
                    .fill(reduceTransparency ? tokens.raisedSolid : tokens.popoverGlass)
            }
        }
        .onAppear {
            if responder.thinkingLevel != ThinkingRules.auto {
                rememberedLevel = responder.thinkingLevel
            }
        }
        .onChange(of: responder.thinkingLevel) { _, newValue in
            if newValue != ThinkingRules.auto {
                rememberedLevel = newValue
            }
        }
        .onDisappear {
            ultraNoteTask?.cancel()
        }
    }

    // MARK: - 3-Column Header

    private var headerGrid: some View {
        HStack(alignment: .center, spacing: 8) {
            Button {
                toggleAuto()
            } label: {
                MochyThinkingBulbIcon(
                    mode: isAuto ? .auto : (isOff || !isSupported ? .off : .normal),
                    size: 16
                )
                .foregroundStyle(bulbColor)
                .frame(width: 28, height: 28)
                .background(
                    Circle().fill(isAuto ? tokens.thinking.opacity(0.14) : Color.clear)
                )
                .contentShape(Circle().inset(by: -6))
            }
            .buttonStyle(.plain)
            .disabled(!isSupported)
            .accessibilityLabel(isAuto ? "自动思考，点击切换为 \(shownLevel)" : "\(shownLevel)，点击切换为自动思考")
            .accessibilityIdentifier("responderSheet.thinkingAutoToggle")

            VStack(spacing: 2) {
                titleLabel
                Text(subtitleText)
                    .font(MochyFont.meta)
                    .foregroundStyle(tokens.ink2)
                    .lineLimit(1)
                    .truncationMode(.tail)
            }
            .frame(maxWidth: .infinity)

            Button {
                resetToDefault()
            } label: {
                MochyHugeicon(.rotateCcw, size: 14)
                    .foregroundStyle(tokens.ink2)
                    .frame(width: 28, height: 28)
                    .opacity(isAtDefault || !isSupported ? 0.35 : 1.0)
                    .contentShape(Circle().inset(by: -6))
            }
            .buttonStyle(.plain)
            .disabled(isAtDefault || !isSupported)
            .accessibilityLabel("恢复默认档位（\(resetTarget)）")
        }
    }

    private var bulbColor: Color {
        if isOff || !isSupported { return tokens.ink2 }
        if isAtTop { return tokens.thinkingUltraInk }
        return tokens.thinkingInk
    }

    @ViewBuilder
    private var titleLabel: some View {
        let base = Text(titleText)
            .font(.system(.body, design: .monospaced, weight: .medium))
        if isAtTop {
            base.foregroundStyle(
                LinearGradient(
                    colors: [tokens.thinkingInk, tokens.thinkingUltraInk],
                    startPoint: .leading,
                    endPoint: .trailing
                )
            )
        } else if isOff || !isSupported {
            base.foregroundStyle(tokens.ink2)
        } else {
            base.foregroundStyle(tokens.thinkingInk)
        }
    }

    // MARK: - 28pt Sunk Groove Track (clean bottom, no redundant label row per T-39)

    private var grooveSlider: some View {
        GeometryReader { geo in
            let trackWidth = geo.size.width
            let usableWidth = max(0, trackWidth - 28)
            let fillWidth = 28 + CGFloat(shownPlace) * usableWidth
            let thumbX = 2 + CGFloat(shownPlace) * usableWidth

            ZStack(alignment: .leading) {
                ForEach(Array(ladder.enumerated()), id: \.offset) { idx, _ in
                    let notchFraction = ladder.count > 1 ? CGFloat(idx) / CGFloat(ladder.count - 1) : 1.0
                    Circle()
                        .fill(tokens.ink3.opacity(0.45))
                        .frame(width: 4, height: 4)
                        .offset(x: 12 + notchFraction * usableWidth)
                }

                ZStack(alignment: .leading) {
                    tokens.thinking

                    LinearGradient(
                        stops: [
                            .init(color: tokens.thinkingUltraFrom, location: 0.0),
                            .init(color: tokens.thinkingUltraMid, location: 0.7),
                            .init(color: tokens.thinkingUltraTo, location: 1.0),
                        ],
                        startPoint: .leading,
                        endPoint: .trailing
                    )
                    .frame(width: trackWidth)
                    .opacity(isAtTop ? 1 : 0)

                    ThinkingSparksView(
                        place: shownPlace,
                        active: isSparking
                    )
                    .frame(width: trackWidth, height: 28)
                }
                .frame(width: fillWidth, height: 28, alignment: .leading)
                .clipShape(Capsule())
                .opacity(isOff ? 0 : (isAuto ? 0.18 : 1.0))

                Circle()
                    .fill(Color.white)
                    .frame(width: 24, height: 24)
                    .overlay(Circle().strokeBorder(tokens.line, lineWidth: 0.5))
                    .mochyElevation(.contact)
                    .opacity(isAuto ? 0.55 : 1.0)
                    .offset(x: thumbX)
            }
            .frame(width: trackWidth, height: 28, alignment: .leading)
            .mochySunkTrack()
            .opacity(isSupported ? 1.0 : 0.45)
            .saturation(isSupported ? 1.0 : 0.2)
            .contentShape(Capsule())
            .animation(reduceMotion ? nil : MochyMotion.pop, value: shownPlace)
            .animation(reduceMotion ? nil : MochyMotion.fade, value: isAtTop)
            .animation(reduceMotion ? nil : MochyMotion.fade, value: isAuto)
            .animation(reduceMotion ? nil : MochyMotion.fade, value: isOff)
            .gesture(
                DragGesture(minimumDistance: 0)
                    .onChanged { value in
                        guard isSupported, ladder.count > 1 else { return }
                        let fraction = min(1, max(0, (value.location.x - 14) / max(1, usableWidth)))
                        let idx = Int((fraction * CGFloat(ladder.count - 1)).rounded())
                        let picked = ladder[idx]
                        if picked != shownLevel || isAuto {
                            chooseLevel(picked)
                        }
                    }
            )
        }
        .frame(height: 28)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("思考档位滑块")
        .accessibilityValue(titleText)
        .accessibilityAdjustableAction { direction in
            guard isSupported, !ladder.isEmpty else { return }
            let idx = ladder.firstIndex(of: shownLevel) ?? 0
            switch direction {
            case .increment:
                if idx + 1 < ladder.count { chooseLevel(ladder[idx + 1]) }
            case .decrement:
                if idx > 0 { chooseLevel(ladder[idx - 1]) }
            @unknown default:
                break
            }
        }
    }

    // MARK: - Actions

    private func chooseLevel(_ level: String) {
        tactile.thinkingDetent()
        if level == "max" && (shownLevel != "max" || isAuto) {
            ultraNoteTask?.cancel()
            showingUltraNote = true
            ultraNoteTask = Task { @MainActor in
                do {
                    try await Task.sleep(for: .milliseconds(2400))
                } catch {
                    return
                }
                guard !Task.isCancelled else { return }
                withAnimation(reduceMotion ? nil : MochyMotion.fade) {
                    showingUltraNote = false
                }
            }
        } else if level != "max" {
            ultraNoteTask?.cancel()
            showingUltraNote = false
        }
        rememberedLevel = level
        if reduceMotion {
            responder.setThinkingLevel(level)
        } else {
            withAnimation(MochyMotion.pop) {
                responder.setThinkingLevel(level)
            }
        }
    }

    private func toggleAuto() {
        guard isSupported else { return }
        if isAuto {
            chooseLevel(shownLevel)
        } else {
            tactile.thinkingDetent()
            ultraNoteTask?.cancel()
            showingUltraNote = false
            if reduceMotion {
                responder.setThinkingLevel(ThinkingRules.auto)
            } else {
                withAnimation(MochyMotion.fade) {
                    responder.setThinkingLevel(ThinkingRules.auto)
                }
            }
        }
    }

    private func resetToDefault() {
        guard isSupported else { return }
        ultraNoteTask?.cancel()
        showingUltraNote = false
        chooseLevel(resetTarget)
    }
}
