import MochyCore
import SwiftUI
import UIKit

/// Zoomable, pannable, and pull-down-dismissable page inside `ImageLightboxView` (`T-24`).
struct LightboxPageContent: View {
    let item: ChatMediaItem
    let branchId: String?
    let darkTokens: MochyTokens
    @Binding var zoomScale: CGFloat
    @Binding var dismissDragY: CGFloat
    let onDismiss: () -> Void

    @Environment(ImageSourceLoader.self) private var loader
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    @State private var baseScale: CGFloat = 1.0
    @State private var panOffset: CGSize = .zero
    @State private var lastPanOffset: CGSize = .zero

    var body: some View {
        Group {
            if item.deleted {
                deletedPlaceholder
            } else {
                switch loader.state(for: item) {
                case .loaded(let asset):
                    zoomableImage(asset.image)
                case .failed:
                    failedPlaceholder(refreshing: false)
                case .refreshing:
                    failedPlaceholder(refreshing: true)
                case .idle, .loading:
                    ProgressView()
                        .tint(darkTokens.ink2)
                        .controlSize(.large)
                }
            }
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 8)
        .onAppear {
            loader.loadIfNeeded(item: item, branchId: branchId)
        }
    }

    private func zoomableImage(_ image: UIImage) -> some View {
        Image(uiImage: image)
            .resizable()
            .scaledToFit()
            .clipShape(RoundedRectangle(cornerRadius: 6, style: .continuous))
            .scaleEffect(zoomScale)
            .offset(
                x: zoomScale > 1.01 ? panOffset.width : 0,
                y: zoomScale > 1.01 ? panOffset.height : dismissDragY
            )
            .gesture(
                MagnifyGesture()
                    .onChanged { value in
                        zoomScale = max(1.0, min(5.0, baseScale * value.magnification))
                    }
                    .onEnded { _ in
                        if zoomScale < 1.05 {
                            resetZoom()
                        } else {
                            baseScale = zoomScale
                        }
                    }
            )
            .simultaneousGesture(
                DragGesture(minimumDistance: 12)
                    .onChanged { value in
                        if zoomScale > 1.01 {
                            panOffset = CGSize(
                                width: lastPanOffset.width + value.translation.width,
                                height: lastPanOffset.height + value.translation.height
                            )
                        } else if abs(value.translation.height) > abs(value.translation.width)
                                    && value.translation.height > 0 {
                            dismissDragY = value.translation.height
                        }
                    }
                    .onEnded { value in
                        if zoomScale > 1.01 {
                            lastPanOffset = panOffset
                        } else if value.translation.height > 110 {
                            onDismiss()
                        } else if reduceMotion {
                            dismissDragY = 0
                        } else {
                            withAnimation(MochyMotion.layout) {
                                dismissDragY = 0
                            }
                        }
                    }
            )
            .onTapGesture(count: 2) {
                if zoomScale > 1.05 {
                    resetZoom()
                } else {
                    let next: CGFloat = 2.5
                    if reduceMotion {
                        zoomScale = next
                        baseScale = next
                    } else {
                        withAnimation(MochyMotion.pop) {
                            zoomScale = next
                            baseScale = next
                        }
                    }
                }
            }
    }

    private func resetZoom() {
        let apply = {
            zoomScale = 1.0
            baseScale = 1.0
            panOffset = .zero
            lastPanOffset = .zero
        }
        if reduceMotion {
            apply()
        } else {
            withAnimation(MochyMotion.layout) { apply() }
        }
    }

    private var deletedPlaceholder: some View {
        VStack(spacing: 10) {
            MochyHugeicon(.fileQuestion, size: 28)
                .foregroundStyle(darkTokens.ink3)
            Text("[附件已删除]")
                .font(MochyFont.body)
                .foregroundStyle(darkTokens.ink2)
        }
        .padding(24)
        .background(darkTokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }

    private func failedPlaceholder(refreshing: Bool) -> some View {
        VStack(spacing: 12) {
            MochyHugeicon(.image, size: 28)
                .foregroundStyle(darkTokens.ink3)
            Text("图片加载失败")
                .font(MochyFont.body)
                .foregroundStyle(darkTokens.ink2)
            Button {
                loader.refresh(item: item, branchId: branchId)
            } label: {
                HStack(spacing: 6) {
                    RotatingRefreshIcon(isSpinning: refreshing, size: 14)
                    Text(refreshing ? "刷新中…" : "刷新图片")
                        .font(MochyFont.captionMedium)
                }
                .foregroundStyle(darkTokens.ink)
                .padding(.horizontal, 16)
                .frame(height: 36)
                .background(darkTokens.fill2, in: Capsule())
            }
            .buttonStyle(.plain)
            .disabled(refreshing)
        }
        .padding(24)
        .background(darkTokens.fill1, in: RoundedRectangle(cornerRadius: 12, style: .continuous))
    }
}
