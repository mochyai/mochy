import SwiftUI

/// Animated Canvas spark trail streaming behind the thinking slider thumb
/// (`ThinkingSparks.vue` + `sparkField.ts`). Automatically disabled under Reduce Motion.
struct ThinkingSparksView: View {
    let place: Double
    let active: Bool

    @Environment(\.accessibilityReduceMotion) private var reduceMotion
    @State private var simulation = SparkSimulation()

    var body: some View {
        if !reduceMotion {
            TimelineView(.animation(paused: !active && !simulation.hasLiveSparks)) { timeline in
                Canvas { context, size in
                    simulation.stepAndDraw(
                        at: timeline.date.timeIntervalSinceReferenceDate,
                        in: &context,
                        size: size,
                        place: place,
                        active: active
                    )
                }
            }
            .allowsHitTesting(false)
            .accessibilityHidden(true)
        }
    }
}

@MainActor
private final class SparkSimulation {
    private struct Spark {
        var live = false
        var age: Double = 0
        var x: CGFloat = 0
        var y: CGFloat = 0
        var pace: Double = 0.8
        var size: CGFloat = 2
        var alpha: Double = 0.7
    }

    private static let maxSparks = 24
    private static let fadeIn: Double = 0.15

    private var sparks: [Spark] = Array(repeating: Spark(), count: SparkSimulation.maxSparks)
    private var lastTime: TimeInterval?

    var hasLiveSparks: Bool {
        sparks.contains(where: \.live)
    }

    func stepAndDraw(
        at now: TimeInterval,
        in context: inout GraphicsContext,
        size: CGSize,
        place: Double,
        active: Bool
    ) {
        let dt: Double
        if let lastTime {
            dt = max(0, min(0.05, now - lastTime))
        } else {
            dt = 0.016
        }
        lastTime = now

        let clampedPlace = min(1, max(0, place))
        let origin = 14 + CGFloat(clampedPlace) * max(0, size.width - 28)
        let targetCount = active ? Int((6.0 + clampedPlace * Double(Self.maxSparks - 6)).rounded()) : 0
        let speed = active ? (60.0 + clampedPlace * 120.0) : 60.0

        for idx in sparks.indices {
            let wasLive = sparks[idx].live
            if wasLive {
                sparks[idx].age += dt
                sparks[idx].x -= CGFloat(speed * sparks[idx].pace * dt)
                if sparks[idx].x + sparks[idx].size * 0.5 < 0 {
                    sparks[idx].live = false
                }
            }
            if !sparks[idx].live && idx < targetCount {
                launch(&sparks[idx], origin: origin, height: size.height, joining: !wasLive)
            }
        }

        for spark in sparks where spark.live {
            let opacity = spark.alpha * min(1.0, spark.age / Self.fadeIn)
            guard opacity > 0.01 else { continue }
            let radius = spark.size * 1.5
            let center = CGPoint(x: spark.x, y: spark.y)
            let rect = CGRect(x: center.x - radius, y: center.y - radius, width: radius * 2, height: radius * 2)
            let gradient = Gradient(stops: [
                .init(color: .white.opacity(opacity), location: 0.0),
                .init(color: .white.opacity(opacity * 0.9), location: 0.30),
                .init(color: .white.opacity(opacity * 0.25), location: 0.45),
                .init(color: .white.opacity(0), location: 1.0),
            ])
            context.fill(
                Path(ellipseIn: rect),
                with: .radialGradient(gradient, center: center, startRadius: 0, endRadius: radius)
            )
        }
    }

    private func launch(_ spark: inout Spark, origin: CGFloat, height: CGFloat, joining: Bool) {
        spark.live = true
        spark.age = 0
        spark.x = joining ? CGFloat.random(in: 0...max(1, origin)) : origin
        spark.y = 5 + CGFloat.random(in: 0...max(1, height - 10))
        spark.pace = Double.random(in: 0.6...1.4)
        spark.size = CGFloat.random(in: 1.4...3.0)
        spark.alpha = Double.random(in: 0.55...1.0)
    }
}
