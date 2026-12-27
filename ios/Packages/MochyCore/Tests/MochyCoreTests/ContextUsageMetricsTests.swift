import Foundation
import Testing
@testable import MochyCore

@Suite("ContextUsageMetrics")
struct ContextUsageMetricsTests {
    @Test("uses compaction threshold as effective cap when smaller than model context window")
    func usesCompactionThresholdCapWhenSmallerThanWindow() {
        let usage = RoundUsage(inputTokens: 80_000, cacheReadTokens: 40_000, outputTokens: 5_000)
        let metrics = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 200_000,
            compactionThreshold: 100_000
        )

        #expect(metrics.contextTokens == 85_000)
        #expect(metrics.window == 200_000)
        #expect(metrics.threshold == 100_000)
        #expect(metrics.effectiveCap == 100_000)
        #expect(metrics.share == 0.85)
        #expect(metrics.isWarn == true)
        #expect(metrics.cacheRate == 0.5)
    }

    @Test("clamps compaction threshold to model context window when threshold exceeds window")
    func clampsThresholdToModelWindow() {
        let usage = RoundUsage(inputTokens: 50_000, outputTokens: 14_000)
        let metrics = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 128_000,
            compactionThreshold: 200_000
        )

        #expect(metrics.window == 128_000)
        #expect(metrics.threshold == 128_000)
        #expect(metrics.effectiveCap == 128_000)
        #expect(metrics.share == 0.5)
        #expect(metrics.isWarn == false)
    }

    @Test("falls back to context window when compaction threshold is unset or zero")
    func fallsBackToContextWindowWhenThresholdUnset() {
        let usage = RoundUsage(inputTokens: 80_000, outputTokens: 5_000)
        let nilMetrics = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 200_000,
            compactionThreshold: nil
        )
        let zeroMetrics = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 200_000,
            compactionThreshold: 0
        )

        #expect(nilMetrics == zeroMetrics)
        #expect(nilMetrics.threshold == nil)
        #expect(nilMetrics.effectiveCap == 200_000)
        #expect(nilMetrics.share == 0.425)
        #expect(nilMetrics.isWarn == false)
    }

    @Test("supports positive compaction threshold without known window and handles unknown cap")
    func handlesUnknownWindowAndNoCap() {
        let usage = RoundUsage(inputTokens: 72_000, outputTokens: 8_000)
        let thresholdOnly = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 0,
            compactionThreshold: 100_000
        )
        #expect(thresholdOnly.window == nil)
        #expect(thresholdOnly.threshold == 100_000)
        #expect(thresholdOnly.effectiveCap == 100_000)
        #expect(thresholdOnly.share == 0.8)
        #expect(thresholdOnly.isWarn == true)

        let unknownCap = ContextUsageMetrics.resolve(
            usage: usage,
            contextWindow: 0,
            compactionThreshold: nil
        )
        #expect(unknownCap.effectiveCap == nil)
        #expect(unknownCap.share == nil)
        #expect(unknownCap.isWarn == false)
    }

    @Test("ModelEntry decodes effective_compaction_threshold with legacy fallback and zero-disable handling")
    func decodesModelEntryCompactionThreshold() throws {
        let activeJSON = Data(#"{"id":"m1","name":"Model 1","context_window":200000,"compaction_threshold":0,"effective_compaction_threshold":108000}"#.utf8)
        let active = try JSONDecoder().decode(ModelEntry.self, from: activeJSON)
        #expect(active.effectiveCompactionThreshold == 108_000)

        let disabledJSON = Data(#"{"id":"m2","name":"Model 2","context_window":200000,"compaction_threshold":90000,"effective_compaction_threshold":0}"#.utf8)
        let disabled = try JSONDecoder().decode(ModelEntry.self, from: disabledJSON)
        #expect(disabled.effectiveCompactionThreshold == nil)

        let legacyJSON = Data(#"{"id":"m3","name":"Model 3","context_window":200000,"compaction_threshold":90000}"#.utf8)
        let legacy = try JSONDecoder().decode(ModelEntry.self, from: legacyJSON)
        #expect(legacy.effectiveCompactionThreshold == 90_000)
    }
}
