import MochyCore
import SwiftUI

/// Sunk-track compaction threshold slider with ±3% sweet-spot magnetic detent (`ModelCompactionSection.vue`).
struct CompactionSweetSliderView: View {
    let contextWindow: Int
    let sweetSpot: Int
    @Binding var threshold: Int
    let onMagnetSnap: () -> Void

    @Environment(\.mochyTokens) private var tokens
    @State private var isEditingExact = false
    @State private var exactInput = ""
    @State private var snappedSweet = false

    private var minTokens: Int { max(16_000, Int(Double(contextWindow) * 0.15)) }
    private var maxTokens: Int { max(minTokens + 1_000, Int(Double(contextWindow) * 0.95)) }

    private var ratio: CGFloat {
        let span = max(1, maxTokens - minTokens)
        return CGFloat(min(max(threshold - minTokens, 0), span)) / CGFloat(span)
    }

    private var sweetRatio: CGFloat {
        let span = max(1, maxTokens - minTokens)
        return CGFloat(min(max(sweetSpot - minTokens, 0), span)) / CGFloat(span)
    }

    private var isAtSweetSpot: Bool {
        abs(threshold - sweetSpot) <= max(1_000, Int(Double(maxTokens - minTokens) * 0.015))
    }

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(spacing: 8) {
                if isEditingExact {
                    HStack(spacing: 6) {
                        MochySurfaceInputWell(isFocused: true) {
                            TextField("tokens", text: $exactInput)
                                .keyboardType(.numberPad)
                                .font(MochyFont.codeSmall)
                                .frame(width: 90)
                        }
                        Button("确定") {
                            if let val = Int(exactInput.trimmingCharacters(in: .whitespaces)) {
                                threshold = min(max(val, minTokens), maxTokens)
                            }
                            isEditingExact = false
                        }
                        .buttonStyle(MochyButtonStyle(.quiet, size: .sm))
                    }
                } else {
                    Button {
                        exactInput = String(threshold)
                        isEditingExact = true
                    } label: {
                        HStack(spacing: 4) {
                            Text(SettingsModelsPage.formatContextWindow(threshold))
                                .font(MochyFont.bodyMedium.monospacedDigit())
                                .foregroundStyle(tokens.ink)
                            MochyHugeicon(.pencil, size: 12)
                                .foregroundStyle(tokens.ink3)
                        }
                    }
                    .buttonStyle(.plain)
                }

                Spacer(minLength: 4)

                if isAtSweetSpot {
                    MochyBadgeView("推荐甜点", tone: .accent)
                }

                let pct = contextWindow > 0 ? Int(round(Double(threshold) / Double(contextWindow) * 100)) : 0
                Text("\(pct)% / \(SettingsModelsPage.formatContextWindow(contextWindow))")
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink2)
            }

            GeometryReader { geo in
                let width = max(geo.size.width, 40)
                let thumbDiameter: CGFloat = 24
                let usable = max(1, width - thumbDiameter)
                let thumbX = ratio * usable
                let sweetX = sweetRatio * usable + thumbDiameter * 0.5

                ZStack(alignment: .leading) {
                    Capsule()
                        .fill(.clear)
                        .frame(height: 28)
                        .mochySunkTrack(cornerRadius: 999)

                    Capsule()
                        .fill(tokens.accentFill2)
                        .frame(width: max(thumbDiameter, thumbX + thumbDiameter * 0.5), height: 22)
                        .padding(.leading, 3)

                    Circle()
                        .fill(isAtSweetSpot ? tokens.mark : tokens.ink3.opacity(0.6))
                        .frame(width: isAtSweetSpot ? 6 : 4, height: isAtSweetSpot ? 6 : 4)
                        .offset(x: sweetX - (isAtSweetSpot ? 3 : 2))

                    Circle()
                        .fill(.clear)
                        .frame(width: thumbDiameter, height: thumbDiameter)
                        .mochyGlassThumb(cornerRadius: 999)
                        .offset(x: thumbX)
                }
                .contentShape(Rectangle())
                .gesture(
                    DragGesture(minimumDistance: 0)
                        .onChanged { value in
                            let rawFraction = min(max((value.location.x - thumbDiameter * 0.5) / usable, 0), 1)
                            if abs(rawFraction - sweetRatio) <= 0.03 {
                                if !snappedSweet {
                                    snappedSweet = true
                                    onMagnetSnap()
                                }
                                threshold = sweetSpot
                            } else {
                                snappedSweet = false
                                let span = Double(maxTokens - minTokens)
                                let rawTokens = minTokens + Int(round(Double(rawFraction) * span))
                                threshold = (rawTokens / 1_000) * 1_000
                            }
                        }
                        .onEnded { _ in snappedSweet = false }
                )
            }
            .frame(height: 28)

            HStack {
                Text(SettingsModelsPage.formatContextWindow(minTokens))
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)
                Spacer(minLength: 4)
                Button("甜点 \(SettingsModelsPage.formatContextWindow(sweetSpot))") {
                    threshold = sweetSpot
                    onMagnetSnap()
                }
                .font(MochyFont.captionMedium)
                .foregroundStyle(tokens.accentInk)
                .buttonStyle(.plain)
                Spacer(minLength: 4)
                Text(SettingsModelsPage.formatContextWindow(maxTokens))
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)
            }
        }
        .padding(12)
        .background(RoundedRectangle(cornerRadius: 12, style: .continuous).fill(tokens.fill1))
    }
}
