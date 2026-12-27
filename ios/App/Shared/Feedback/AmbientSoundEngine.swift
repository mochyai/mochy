import AVFoundation
import Foundation
import Observation

/// Synthesizes tiny clean PCM acoustic micro-tones in memory (no binary audio files in git).
/// Uses `.ambient` + `.mixWithOthers` so it never interrupts/ducks user music or podcasts
/// and automatically respects the hardware Silent switch.
@Observable
@MainActor
public final class AmbientSoundEngine {
    @ObservationIgnored private let isEnabledProvider: @MainActor () -> Bool

    public var isEnabled: Bool { isEnabledProvider() }

    @ObservationIgnored private var sendPopData: Data?
    @ObservationIgnored private var completionChimeData: Data?
    @ObservationIgnored private var activePlayer: AVAudioPlayer?
    @ObservationIgnored private var sessionConfigured = false

    public init(isEnabled: @escaping @MainActor () -> Bool = { true }) {
        self.isEnabledProvider = isEnabled
        self.sendPopData = Self.synthesizeSendPopWAV()
        self.completionChimeData = Self.synthesizeCompletionChimeWAV()
    }

    public func playSendPop() {
        guard isEnabled, let data = sendPopData else { return }
        playWAV(data, volume: 0.22)
    }

    public func playCompletionChime() {
        guard isEnabled, let data = completionChimeData else { return }
        playWAV(data, volume: 0.26)
    }

    private func configureAudioSessionIfNeeded() {
        guard !sessionConfigured else { return }
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.ambient, mode: .default, options: [.mixWithOthers])
            sessionConfigured = true
        } catch {
            // Silently ignore if simulator or audio route rejects ambient configuration.
        }
    }

    private func playWAV(_ data: Data, volume: Float) {
        configureAudioSessionIfNeeded()
        do {
            let player = try AVAudioPlayer(data: data)
            player.volume = volume
            player.prepareToPlay()
            player.play()
            activePlayer = player
        } catch {
            // Best-effort micro-sound; never fail UI actions.
        }
    }

    // MARK: - In-Memory PCM Synthesis

    /// Soft 42ms rising wooden/glass pop (480Hz -> 760Hz, smooth Hann-exponential envelope).
    private static func synthesizeSendPopWAV() -> Data {
        let sampleRate = 44_100
        let duration = 0.042
        let count = Int(Double(sampleRate) * duration)
        var samples = [Int16](repeating: 0, count: count)
        var phase = 0.0
        for i in 0..<count {
            let t = Double(i) / Double(sampleRate)
            let progress = Double(i) / Double(max(1, count - 1))
            let freq = 480.0 + 280.0 * progress
            phase += 2.0 * .pi * freq / Double(sampleRate)
            let attack = min(1.0, t / 0.004)
            let decay = exp(-t * 68.0)
            let sample = (0.85 * sin(phase) + 0.15 * sin(phase * 2.0)) * attack * decay
            samples[i] = Int16(max(-1.0, min(1.0, sample)) * 22_000.0)
        }
        return encodeMono16BitWAV(samples: samples, sampleRate: sampleRate)
    }

    /// Subtle 210ms two-note warm fifth chime (A5 880Hz + E6 1318.5Hz staggered by 55ms).
    private static func synthesizeCompletionChimeWAV() -> Data {
        let sampleRate = 44_100
        let duration = 0.22
        let count = Int(Double(sampleRate) * duration)
        var samples = [Int16](repeating: 0, count: count)
        for i in 0..<count {
            let t = Double(i) / Double(sampleRate)
            let env1 = min(1.0, t / 0.006) * exp(-t * 18.0)
            let tone1 = sin(2.0 * .pi * 880.0 * t) * env1 * 0.55

            var tone2 = 0.0
            let t2 = t - 0.055
            if t2 >= 0 {
                let env2 = min(1.0, t2 / 0.006) * exp(-t2 * 16.0)
                tone2 = sin(2.0 * .pi * 1318.5 * t2) * env2 * 0.50
            }

            let mix = max(-1.0, min(1.0, tone1 + tone2))
            samples[i] = Int16(mix * 20_000.0)
        }
        return encodeMono16BitWAV(samples: samples, sampleRate: sampleRate)
    }

    private static func encodeMono16BitWAV(samples: [Int16], sampleRate: Int) -> Data {
        let dataSize = UInt32(samples.count * MemoryLayout<Int16>.size)
        let chunkSize = 36 + dataSize
        let byteRate = UInt32(sampleRate * 2)
        var data = Data(capacity: Int(44 + dataSize))

        data.append(contentsOf: [0x52, 0x49, 0x46, 0x46]) // "RIFF"
        data.append(littleEndian: chunkSize)
        data.append(contentsOf: [0x57, 0x41, 0x56, 0x45]) // "WAVE"
        data.append(contentsOf: [0x66, 0x6D, 0x74, 0x20]) // "fmt "
        data.append(littleEndian: UInt32(16))             // PCM subchunk size
        data.append(littleEndian: UInt16(1))              // PCM format
        data.append(littleEndian: UInt16(1))              // Mono
        data.append(littleEndian: UInt32(sampleRate))
        data.append(littleEndian: byteRate)
        data.append(littleEndian: UInt16(2))              // Block align
        data.append(littleEndian: UInt16(16))             // Bits per sample
        data.append(contentsOf: [0x64, 0x61, 0x74, 0x61]) // "data"
        data.append(littleEndian: dataSize)

        for sample in samples {
            data.append(littleEndian: sample)
        }
        return data
    }
}

private extension Data {
    mutating func append<T: FixedWidthInteger>(littleEndian value: T) {
        var le = value.littleEndian
        Swift.withUnsafeBytes(of: &le) { append(contentsOf: $0) }
    }
}
