import Foundation

public enum MonitorStatus: String, Codable, Equatable, Hashable, Sendable {
    case active
    case done
    case expired
    case cancelled
    case checkFailing = "check_failing"
    case environmentGone = "environment_gone"
    case exited
    case branchDeleted = "branch_deleted"
    case failed

    /// Chinese label for non-active end states matching `web/src/features/chat/composables/monitors.ts`.
    public var endLabel: String? {
        switch self {
        case .active: return nil
        case .done: return "已完成"
        case .expired: return "已过期"
        case .cancelled: return "已取消"
        case .checkFailing: return "检查连续失败"
        case .environmentGone: return "环境已不可用"
        case .exited: return "命令已退出"
        case .branchDeleted: return "对话已删除"
        case .failed: return "失败"
        }
    }
}

public struct MonitorItem: Codable, Identifiable, Equatable, Hashable, Sendable {
    public var id: String
    public var description: String
    public var prompt: String
    public var intervalMs: Int64?
    public var at: String?
    public var cron: String?
    public var timeZone: String?
    public var hasCommand: Bool
    public var command: String?
    public var stream: Bool
    public var recurring: Bool
    public var status: MonitorStatus
    public var fires: Int
    public var checkErrors: Int
    public var nextAt: String
    public var expiresAt: String
    public var lastError: String?
    public var lastFiredAt: String?
    public var createdAt: String
    public var endedAt: String?
    public var branch: String

    public init(
        id: String,
        description: String = "",
        prompt: String = "",
        intervalMs: Int64? = nil,
        at: String? = nil,
        cron: String? = nil,
        timeZone: String? = nil,
        hasCommand: Bool = false,
        command: String? = nil,
        stream: Bool = false,
        recurring: Bool = false,
        status: MonitorStatus = .active,
        fires: Int = 0,
        checkErrors: Int = 0,
        nextAt: String = "",
        expiresAt: String = "",
        lastError: String? = nil,
        lastFiredAt: String? = nil,
        createdAt: String = "",
        endedAt: String? = nil,
        branch: String = ""
    ) {
        self.id = id
        self.description = description
        self.prompt = prompt
        self.intervalMs = intervalMs
        self.at = at
        self.cron = cron
        self.timeZone = timeZone
        self.hasCommand = hasCommand
        self.command = command
        self.stream = stream
        self.recurring = recurring
        self.status = status
        self.fires = fires
        self.checkErrors = checkErrors
        self.nextAt = nextAt
        self.expiresAt = expiresAt
        self.lastError = lastError
        self.lastFiredAt = lastFiredAt
        self.createdAt = createdAt
        self.endedAt = endedAt
        self.branch = branch
    }

    private enum CodingKeys: String, CodingKey {
        case id
        case description
        case prompt
        case intervalMs = "interval_ms"
        case at
        case cron
        case timeZone = "time_zone"
        case hasCommand = "has_command"
        case command
        case stream
        case recurring
        case status
        case fires
        case checkErrors = "check_errors"
        case nextAt = "next_at"
        case expiresAt = "expires_at"
        case lastError = "last_error"
        case lastFiredAt = "last_fired_at"
        case createdAt = "created_at"
        case endedAt = "ended_at"
        case branch
    }

    public init(from decoder: Decoder) throws {
        let c = try decoder.container(keyedBy: CodingKeys.self)
        self.id = try c.decodeIfPresent(String.self, forKey: .id) ?? ""
        self.description = try c.decodeIfPresent(String.self, forKey: .description) ?? ""
        self.prompt = try c.decodeIfPresent(String.self, forKey: .prompt) ?? ""
        self.intervalMs = try c.decodeIfPresent(Int64.self, forKey: .intervalMs)
        self.at = try c.decodeIfPresent(String.self, forKey: .at)
        self.cron = try c.decodeIfPresent(String.self, forKey: .cron)
        self.timeZone = try c.decodeIfPresent(String.self, forKey: .timeZone)
        self.hasCommand = try c.decodeIfPresent(Bool.self, forKey: .hasCommand) ?? false
        self.command = try c.decodeIfPresent(String.self, forKey: .command)
        self.stream = try c.decodeIfPresent(Bool.self, forKey: .stream) ?? false
        self.recurring = try c.decodeIfPresent(Bool.self, forKey: .recurring) ?? false
        let rawStatus = try c.decodeIfPresent(String.self, forKey: .status) ?? "active"
        self.status = MonitorStatus(rawValue: rawStatus) ?? .failed
        self.fires = try c.decodeIfPresent(Int.self, forKey: .fires) ?? 0
        self.checkErrors = try c.decodeIfPresent(Int.self, forKey: .checkErrors) ?? 0
        self.nextAt = try c.decodeIfPresent(String.self, forKey: .nextAt) ?? ""
        self.expiresAt = try c.decodeIfPresent(String.self, forKey: .expiresAt) ?? ""
        self.lastError = try c.decodeIfPresent(String.self, forKey: .lastError)
        self.lastFiredAt = try c.decodeIfPresent(String.self, forKey: .lastFiredAt)
        self.createdAt = try c.decodeIfPresent(String.self, forKey: .createdAt) ?? ""
        self.endedAt = try c.decodeIfPresent(String.self, forKey: .endedAt)
        self.branch = try c.decodeIfPresent(String.self, forKey: .branch) ?? ""
    }
}

public enum MonitorNextFire: Equatable, Sendable {
    case at(Date)
    case checking
}

/// Pure schedule projection matching `web/src/features/chat/utils/monitorSchedule.ts`
/// and `cronRefreshDelay` in `web/src/features/chat/composables/monitors.ts`.
public enum MonitorSchedule {
    public static let clockIntervalMs: Int64 = 30_000
    public static let dueLagMs: Int64 = 2_000
    public static let maxWaitMs: Int64 = 86_400_000

    public static func nextFire(for monitor: MonitorItem, now: Date) -> MonitorNextFire {
        guard let nextDate = MochyJSON.parseISO8601(monitor.nextAt) else {
            return .checking
        }
        if nextDate > now {
            return .at(nextDate)
        }
        guard let intervalMs = monitor.intervalMs, intervalMs > 0 else {
            return .checking
        }
        let intervalSec = Double(intervalMs) / 1000.0
        let steps = floor(now.timeIntervalSince(nextDate) / intervalSec) + 1.0
        let beat = nextDate.addingTimeInterval(steps * intervalSec)
        let capped: Date
        if let expires = MochyJSON.parseISO8601(monitor.expiresAt) {
            capped = min(beat, expires)
        } else {
            capped = beat
        }
        return capped > now ? .at(capped) : .checking
    }

    public static func cronRefreshDelayMs(monitors: [MonitorItem], now: Date) -> Int64? {
        let dueDates = monitors
            .filter { $0.status == .active && !($0.cron ?? "").isEmpty }
            .compactMap { MochyJSON.parseISO8601($0.nextAt) }
        guard let earliest = dueDates.min() else { return nil }
        if earliest > now {
            let deltaMs = Int64((earliest.timeIntervalSince(now) * 1000.0).rounded())
            return min(deltaMs + dueLagMs, maxWaitMs)
        }
        return clockIntervalMs
    }

    public static func formatInterval(ms: Int64) -> String {
        let units: [(Int64, String)] = [
            (86_400_000, "天"),
            (3_600_000, "小时"),
            (60_000, "分钟"),
        ]
        if let match = units.first(where: { ms % $0.0 == 0 }) {
            return "\(ms / match.0) \(match.1)"
        }
        return "\(Int64((Double(ms) / 1000.0).rounded())) 秒"
    }

    public static func cadence(for monitor: MonitorItem, calendar: Calendar = .current) -> String {
        if monitor.stream { return "持续运行" }
        if let intervalMs = monitor.intervalMs, intervalMs > 0 {
            return "每 \(formatInterval(ms: intervalMs))"
        }
        if let cron = monitor.cron, !cron.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return formatCron(cron, timeZone: monitor.timeZone, localTimeZone: calendar.timeZone)
        }
        if let atRaw = monitor.at, let atDate = MochyJSON.parseISO8601(atRaw) {
            return "定时 \(formatDateTime(atDate, calendar: calendar))"
        }
        return ""
    }

    public static func scheduleText(
        for monitor: MonitorItem,
        now: Date,
        calendar: Calendar = .current
    ) -> String {
        let head = cadence(for: monitor, calendar: calendar)
        if monitor.stream { return head }
        let tail: String
        switch nextFire(for: monitor, now: now) {
        case .checking:
            tail = "检查中"
        case .at(let nextDate):
            let atDate = monitor.at.flatMap(MochyJSON.parseISO8601)
            if (monitor.intervalMs ?? 0) > 0 || atDate != nextDate {
                tail = "下次 \(formatTime(nextDate, relativeTo: now, calendar: calendar))"
            } else {
                tail = ""
            }
        }
        return [head, tail].filter { !$0.isEmpty }.joined(separator: " · ")
    }

    private static func formatCron(_ rule: String, timeZone: String?, localTimeZone: TimeZone) -> String {
        let parts = rule.trimmingCharacters(in: .whitespacesAndNewlines).split(whereSeparator: \.isWhitespace)
        let base: String
        if parts.count >= 5,
           let minute = Int(parts[0]), (0...59).contains(minute),
           let hour = Int(parts[1]), (0...23).contains(hour) {
            let days = parts.dropFirst(2).joined(separator: " ")
            if days == "* * *" {
                base = String(format: "每天 %02d:%02d", hour, minute)
            } else if days == "* * 1-5" {
                base = String(format: "工作日 %02d:%02d", hour, minute)
            } else {
                base = rule.trimmingCharacters(in: .whitespacesAndNewlines)
            }
        } else {
            base = rule.trimmingCharacters(in: .whitespacesAndNewlines)
        }
        if let tz = timeZone?.trimmingCharacters(in: .whitespacesAndNewlines),
           !tz.isEmpty,
           tz != localTimeZone.identifier {
            return "\(base)（\(tz)）"
        }
        return base
    }

    private static func formatDateTime(_ date: Date, calendar: Calendar) -> String {
        let c = calendar.dateComponents([.month, .day, .hour, .minute], from: date)
        return String(format: "%d月%d日 %02d:%02d", c.month ?? 1, c.day ?? 1, c.hour ?? 0, c.minute ?? 0)
    }

    private static func formatTime(_ date: Date, relativeTo now: Date, calendar: Calendar) -> String {
        if calendar.isDate(date, inSameDayAs: now) {
            let c = calendar.dateComponents([.hour, .minute], from: date)
            return String(format: "%02d:%02d", c.hour ?? 0, c.minute ?? 0)
        }
        return formatDateTime(date, calendar: calendar)
    }
}
