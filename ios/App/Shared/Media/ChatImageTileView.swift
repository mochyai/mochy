import MochyCore
import SwiftUI
import UIKit

/// Single image tile inside `ChatImagesView` (`T-22`):
/// - `min(240pt, 80cqw)` square cap, `48×48pt` minimum frame, natural aspect decode sizing (no upscaling).
/// - Extreme ratio crop (`>2.5:1`: `长图` top-aligned / `全景` centered) with `--color-media-scrim` badge.
/// - Numbered order badge (`1, 2, …`), deleted `[附件已删除]`, expired `图片加载失败` + `刷新`.
struct ChatImageTileView: View {
    let item: ChatMediaItem
    let maxBox: CGFloat
    let orderNumber: Int?
    let pileCountBadge: Int?
    let branchId: String?
    let onTap: () -> Void

    @Environment(ImageSourceLoader.self) private var loader
    @Environment(\.mochyTokens) private var tokens
    @Environment(\.displayScale) private var displayScale
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @Environment(\.accessibilityReduceTransparency) private var reduceTransparency

    private var scrimFill: Color {
        Color.black.opacity(reduceTransparency ? 0.90 : 0.62)
    }

    var body: some View {
        Group {
            if item.deleted {
                deletedCard
            } else {
                switch loader.state(for: item) {
                case .loaded(let asset):
                    loadedImageTile(asset)
                case .failed:
                    failedCard(isRefreshing: false)
                case .refreshing:
                    failedCard(isRefreshing: true)
                case .idle, .loading:
                    loadingPlaceholder
                }
            }
        }
        .onAppear {
            loader.loadIfNeeded(item: item, branchId: branchId)
        }
        .onChange(of: item.cacheKey) { _, _ in
            loader.loadIfNeeded(item: item, branchId: branchId)
        }
    }

    // MARK: - Loaded Tile

    private func loadedImageTile(_ asset: LoadedImageAsset) -> some View {
        let metrics = ChatImageShape.layoutMetrics(
            naturalSize: asset.naturalSize,
            maxBox: maxBox,
            displayScale: displayScale
        )
        let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)

        return Button {
            onTap()
        } label: {
            ZStack {
                tokens.fill1

                if metrics.isSmallCentered {
                    Image(uiImage: asset.image)
                        .resizable()
                        .interpolation(.high)
                        .frame(width: metrics.nativeSize.width, height: metrics.nativeSize.height)
                } else if let crop = metrics.crop {
                    Image(uiImage: asset.image)
                        .resizable()
                        .scaledToFill()
                        .frame(
                            width: metrics.boxSize.width,
                            height: metrics.boxSize.height,
                            alignment: crop == .tall ? .top : .center
                        )
                        .clipped()
                } else {
                    Image(uiImage: asset.image)
                        .resizable()
                        .scaledToFit()
                        .frame(width: metrics.boxSize.width, height: metrics.boxSize.height)
                }
            }
            .frame(width: metrics.boxSize.width, height: metrics.boxSize.height)
            .clipShape(shape)
            .overlay(shape.strokeBorder(tokens.edge, lineWidth: 1))
            .overlay(alignment: .topLeading) {
                if let orderNumber {
                    orderBadge(orderNumber)
                        .padding(8)
                }
            }
            .overlay(alignment: .bottomTrailing) {
                if let pileCountBadge {
                    scrimPill("\(pileCountBadge) 张")
                        .padding(8)
                } else if let crop = metrics.crop {
                    scrimPill(crop.badgeText)
                        .padding(8)
                }
            }
        }
        .buttonStyle(.plain)
        .accessibilityLabel(item.filename ?? "查看图片")
    }

    // MARK: - Deleted / Failed / Loading States

    private var deletedCard: some View {
        HStack(spacing: 6) {
            MochyHugeicon(.fileQuestion, size: 16)
                .foregroundStyle(tokens.ink3)
            Text("[附件已删除]")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink3)
            if let filename = item.filename, !filename.isEmpty {
                Text(filename)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
                    .lineLimit(1)
                    .truncationMode(.middle)
            }
        }
        .padding(.horizontal, 12)
        .padding(.vertical, 8)
        .frame(minHeight: ChatImageShape.minFrame)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(tokens.edge, lineWidth: 1)
        )
        .accessibilityLabel("附件已删除")
    }

    private func failedCard(isRefreshing: Bool) -> some View {
        let side = min(maxBox, 168)
        return VStack(spacing: 8) {
            MochyHugeicon(.image, size: 20)
                .foregroundStyle(tokens.ink3)

            Text("图片加载失败")
                .font(MochyFont.caption)
                .foregroundStyle(tokens.ink2)

            Button {
                loader.refresh(item: item, branchId: branchId)
            } label: {
                HStack(spacing: 4) {
                    RotatingRefreshIcon(isSpinning: isRefreshing)
                    Text(isRefreshing ? "刷新中…" : "刷新")
                        .font(MochyFont.metaMedium)
                }
                .foregroundStyle(tokens.ink)
                .padding(.horizontal, 10)
                .padding(.vertical, 4)
                .background(tokens.fill2, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(isRefreshing)
            .accessibilityLabel("刷新图片")
        }
        .padding(14)
        .frame(minWidth: min(side, 132), minHeight: 96)
        .background(tokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
        .overlay(
            RoundedRectangle(cornerRadius: 12, style: .continuous)
                .strokeBorder(tokens.edge, lineWidth: 1)
        )
    }

    private var loadingPlaceholder: some View {
        let size = CGSize(width: min(maxBox, 120), height: min(maxBox, 120))
        return ChatImageSkeletonView(size: size)
    }

    // MARK: - Media Scrim Badges

    private func orderBadge(_ number: Int) -> some View {
        Text("\(number)")
            .font(MochyFont.custom(size: 10, weight: .semibold))
            .monospacedDigit()
            .foregroundStyle(Color.white)
            .frame(minWidth: 20)
            .padding(.horizontal, 4)
            .padding(.vertical, 2)
            .background(scrimFill, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
    }

    private func scrimPill(_ text: String) -> some View {
        Text(text)
            .font(MochyFont.meta)
            .foregroundStyle(Color.white)
            .padding(.horizontal, 8)
            .padding(.vertical, 2)
            .background(scrimFill, in: RoundedRectangle(cornerRadius: 4, style: .continuous))
    }
}

/// Aspect-matched generating skeleton tile (`chat-image-skeleton`).
struct ChatImageSkeletonView: View {
    let size: CGSize

    @Environment(\.mochyTokens) private var tokens
    @Environment(\.displayScale) private var displayScale
    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var pulse = false

    var body: some View {
        let shape = RoundedRectangle(cornerRadius: 12, style: .continuous)
        ZStack {
            tokens.fill1
            if !reduceMotion {
                tokens.fill2
                    .opacity(pulse ? 0.55 : 0.15)
            }
            MochyHugeicon(.image, size: 20)
                .foregroundStyle(tokens.ink3.opacity(0.6))
        }
        .frame(width: size.width, height: size.height)
        .clipShape(shape)
        .overlay(shape.strokeBorder(tokens.edge, lineWidth: 1))
        .onAppear {
            guard !reduceMotion else { return }
            withAnimation(.easeInOut(duration: 1.2).repeatForever(autoreverses: true)) {
                pulse = true
            }
        }
        .accessibilityLabel("正在生成图片")
    }
}

struct RotatingRefreshIcon: View {
    let isSpinning: Bool
    var size: CGFloat = 12

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var angle: Double = 0

    var body: some View {
        MochyHugeicon(.refreshCw, size: size)
            .rotationEffect(.degrees(angle))
            .onAppear { startIfNeeded() }
            .onChange(of: isSpinning) { _, _ in startIfNeeded() }
    }

    private func startIfNeeded() {
        guard isSpinning && !reduceMotion else {
            angle = 0
            return
        }
        angle = 0
        withAnimation(.linear(duration: 0.9).repeatForever(autoreverses: false)) {
            angle = 360
        }
    }
}
