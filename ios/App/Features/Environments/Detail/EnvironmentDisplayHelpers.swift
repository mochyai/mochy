import MochyCore
import os
import SafariServices
import SwiftUI
import UIKit

enum EnvironmentConstants {
    static let virtualEmptyId = "virtual-empty"
    static let refreshIntervalNanoseconds: UInt64 = 15_000_000_000
    static let clockIntervalNanoseconds: UInt64 = 30_000_000_000
}

enum EnvironmentWorkTab: String, Hashable, CaseIterable, Sendable {
    case files
    case terminal
    case previews
}

enum EnvironmentRoute: Hashable {
    case detail(String)
}

struct EnvironmentRenameTarget: Identifiable, Equatable {
    enum Kind: Equatable {
        case workspace
        case machine
    }

    let id: String
    let name: String
    let kind: Kind
}

enum EnvironmentSpecMode: Equatable {
    case spec
    case startup
}

struct EnvStatusSummary: Equatable, Sendable {
    let lamp: StatusLampView.Kind
    let text: String
}

enum EnvironmentDisplay {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "EnvironmentDisplay")
    private static let msPerMinute: Double = 60_000

    static func parseTimestampMs(_ value: Int64?) -> Double? {
        guard let value, value > 0 else { return nil }
        let raw = Double(value)
        return raw < 1e12 ? raw * 1000 : raw
    }

    static func parseISOTimestampMs(_ iso: String?) -> Double? {
        guard let iso, !iso.isEmpty else { return nil }
        do {
            let date = try Date.ISO8601FormatStyle(includingFractionalSeconds: true).parse(iso)
            return date.timeIntervalSince1970 * 1000
        } catch {
            do {
                let date = try Date.ISO8601FormatStyle(includingFractionalSeconds: false).parse(iso)
                return date.timeIntervalSince1970 * 1000
            } catch {
                logger.debug("Unparseable ISO timestamp '\(iso, privacy: .public)': \(error.localizedDescription)")
                return nil
            }
        }
    }

    static func formatDurationShort(_ diffMs: Double) -> String {
        let safeMs = max(0, diffMs)
        let mins = max(1, Int(ceil(safeMs / msPerMinute)))
        if mins < 60 { return "\(mins)m" }
        let hours = mins / 60
        let remMins = mins % 60
        if hours < 24 { return remMins > 0 ? "\(hours)h\(remMins)m" : "\(hours)h" }
        let days = hours / 24
        let remHours = hours % 24
        return remHours > 0 ? "\(days)d\(remHours)h" : "\(days)d"
    }

    static func environmentSpecs(_ env: ContainerDetail) -> String {
        var parts: [String] = []
        if let cores = env.cpuCores, cores > 0 {
            let formatted = cores.truncatingRemainder(dividingBy: 1) == 0
                ? String(Int(cores))
                : String(format: "%.1f", cores)
            parts.append("\(formatted) 核 CPU")
        }
        if let mem = env.memoryBytes, mem > 0 {
            let mib = Double(mem) / Double(1 << 20)
            if mib >= 1024 {
                let gib = (mib / 1024 * 100).rounded() / 100
                let formatted = gib.truncatingRemainder(dividingBy: 1) == 0
                    ? String(Int(gib))
                    : String(format: "%g", gib)
                parts.append("\(formatted) GiB 内存")
            } else {
                parts.append("\(Int(mib.rounded())) MiB 内存")
            }
        }
        return parts.joined(separator: " · ")
    }

    static func environmentStatus(_ env: ContainerDetail, nowMs: Double) -> EnvStatusSummary {
        if env.isStopped {
            let at = env.isEphemeralSandbox ? resolveAutoDestroyAtMs(env) : nil
            var text = "已休眠"
            if let at {
                text += at > nowMs
                    ? " · \(formatDurationShort(at - nowMs)) 后清理"
                    : " · 即将清理"
            } else if env.isEphemeralSandbox, env.neverAutoDestroy != true,
                      let retention = env.stoppedRetentionSec, retention > 0 {
                text += " · 休眠满 \(formatDurationShort(Double(retention) * 1000)) 后清理"
            }
            return EnvStatusSummary(lamp: .warn, text: text)
        }
        if !env.isRunning {
            let fallback = !env.status.isEmpty ? env.status : (!env.state.isEmpty ? env.state : "准备中")
            return EnvStatusSummary(lamp: .idle, text: fallback)
        }
        if let holds = env.activeHolds, !holds.isEmpty {
            let reasons = EnvironmentHoldFormatter.formatReasons(holds)
            if !reasons.isEmpty {
                return EnvStatusSummary(lamp: .running, text: reasons)
            }
        }
        var text = "运行中"
        if let at = resolveIdleSleepAtMs(env) {
            text += at > nowMs
                ? " · \(formatDurationShort(at - nowMs)) 后休眠"
                : " · 即将休眠"
        } else if let timeout = env.idleTimeoutSec, timeout > 0 {
            text += " · 空闲 \(formatDurationShort(Double(timeout) * 1000)) 后休眠"
        }
        return EnvStatusSummary(lamp: .ok, text: text)
    }

    static func formatLastSeen(_ date: Date?) -> String {
        guard let date else { return "未知" }
        let minutes = Int(Date().timeIntervalSince(date) / 60)
        if minutes < 1 { return "刚刚" }
        if minutes < 60 { return "\(minutes) 分钟前" }
        let hours = minutes / 60
        if hours < 24 { return "\(hours) 小时前" }
        let days = hours / 24
        if days < 30 { return "\(days) 天前" }
        return date.formatted(date: .numeric, time: .omitted)
    }

    static func formatProfileLabel(_ profile: String) -> String {
        switch profile {
        case "default": "默认规格"
        case "heavy": "高性能规格"
        default: profile
        }
    }

    static func availableTiers(for env: ContainerDetail?, globalTiers: [String]) -> [String] {
        if let tiers = env?.availableTiers, !tiers.isEmpty {
            return tiers
        }
        return globalTiers
    }

    static func hasMultipleSpecTiers(
        for env: ContainerDetail?,
        globalTiers: [String],
        globalProfiles: [String]
    ) -> Bool {
        availableTiers(for: env, globalTiers: globalTiers).count > 1 || globalProfiles.count > 1
    }

    static func nextWorkspacePlaceholder(workspaces: [ContainerDetail]) -> String {
        let used = Set(
            workspaces.compactMap { $0.name?.trimmingCharacters(in: .whitespacesAndNewlines) }
                .filter { !$0.isEmpty }
        )
        if !used.contains("工作区") { return "工作区" }
        var n = 2
        while used.contains("工作区 \(n)") { n += 1 }
        return "工作区 \(n)"
    }

    static func resolveDefaultEnvSelection(
        host: MachineInfo?,
        machines: [MachineInfo],
        workspaces: [ContainerDetail],
        ephemerals: [ContainerDetail],
        sandboxesEnabled: Bool
    ) -> String? {
        if let firstWorkspace = workspaces.first { return firstWorkspace.targetId }
        if let host { return host.id }
        if let firstMachine = machines.first { return firstMachine.id }
        if sandboxesEnabled { return EnvironmentConstants.virtualEmptyId }
        if let firstEphemeral = ephemerals.first { return firstEphemeral.targetId }
        return nil
    }

    static func isEnvMatch(_ env: ContainerDetail, id: String) -> Bool {
        env.id == id || env.worldId == id
    }

    static func envRootPath(_ env: ContainerDetail) -> String {
        if env.isUserMachine {
            let dir = env.workDir.replacingOccurrences(of: "\\", with: "/")
            if dir.isEmpty { return "/" }
            return dir.hasPrefix("/") ? dir : "/\(dir)"
        }
        let trimmed = env.workDir.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty { return trimmed }
        return env.isEphemeralSandbox ? "/tmp/work" : "/workspace"
    }

    static func formatFileSize(_ bytes: Int64) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        let kb = Double(bytes) / 1024.0
        if kb < 1024 { return String(format: "%.1f KB", kb) }
        let mb = kb / 1024.0
        if mb < 1024 { return String(format: "%.1f MB", mb) }
        return String(format: "%.1f GB", mb / 1024.0)
    }

    static func formatFileDate(_ iso: String) -> String {
        guard let ms = parseISOTimestampMs(iso) else { return "" }
        let date = Date(timeIntervalSince1970: ms / 1000)
        return date.formatted(
            Date.FormatStyle()
                .locale(Locale(identifier: "zh_CN"))
                .month(.defaultDigits)
                .day(.defaultDigits)
        )
    }

    static func isPreviewExpired(_ iso: String, nowMs: Double) -> Bool {
        guard let ts = parseISOTimestampMs(iso) else { return false }
        return ts <= nowMs
    }

    static func formatPreviewRemaining(_ iso: String, nowMs: Double) -> String {
        guard let ts = parseISOTimestampMs(iso) else { return "" }
        let diffMs = ts - nowMs
        if diffMs <= 0 { return "已过期" }
        let diffMin = Int(ceil(diffMs / msPerMinute))
        if diffMin < 60 { return "剩余 \(diffMin) 分钟" }
        let hours = diffMin / 60
        let mins = diffMin % 60
        return mins > 0 ? "剩余 \(hours) 小时 \(mins) 分" : "剩余 \(hours) 小时"
    }

    private static func resolveIdleSleepAtMs(_ env: ContainerDetail) -> Double? {
        if let direct = parseTimestampMs(env.idleSleepAt) { return direct }
        if let lastActive = parseTimestampMs(env.lastActiveAt),
           let timeout = env.idleTimeoutSec, timeout > 0 {
            return lastActive + Double(timeout) * 1000
        }
        return nil
    }

    private static func resolveAutoDestroyAtMs(_ env: ContainerDetail) -> Double? {
        if env.neverAutoDestroy == true { return nil }
        if let direct = parseTimestampMs(env.autoDestroyAt) ?? parseTimestampMs(env.reclaimAt) {
            return direct
        }
        if let stopped = parseTimestampMs(env.stoppedAt),
           let retention = env.stoppedRetentionSec, retention > 0 {
            return stopped + Double(retention) * 1000
        }
        return nil
    }
}

// MARK: - Native UIKit Bridges & Shared Hairlines

struct IdentifiableURL: Identifiable {
    let id = UUID()
    let url: URL
}

struct SafariPreviewSheetView: UIViewControllerRepresentable {
    let url: URL

    func makeUIViewController(context: Context) -> SFSafariViewController {
        let config = SFSafariViewController.Configuration()
        config.entersReaderIfAvailable = false
        let controller = SFSafariViewController(url: url, configuration: config)
        controller.dismissButtonStyle = .close
        return controller
    }

    func updateUIViewController(_ uiViewController: SFSafariViewController, context: Context) {}
}

struct EnvironmentTaperedHairline: View {
    let color: Color
    var horizontalInset: CGFloat = 8

    var body: some View {
        LinearGradient(
            stops: [
                .init(color: color.opacity(0), location: 0.0),
                .init(color: color, location: 0.15),
                .init(color: color, location: 0.85),
                .init(color: color.opacity(0), location: 1.0),
            ],
            startPoint: .leading,
            endPoint: .trailing
        )
        .frame(height: 1)
        .padding(.horizontal, horizontalInset)
        .allowsHitTesting(false)
        .accessibilityHidden(true)
    }
}
