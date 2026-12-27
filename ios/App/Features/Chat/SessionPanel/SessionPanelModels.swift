import Foundation
import MochyCore

/// Drill-in section identifiers matching `SessionPanelSections.vue`.
enum SessionPanelSection: String, Equatable, Hashable, Sendable {
    case machine
    case tools
    case imageModel
    case skills
    case running
    case files
    case monitor
    case usage

    var title: String {
        switch self {
        case .machine: "环境与电脑"
        case .tools: "能力"
        case .imageModel: "默认画图模型"
        case .skills: "Skills"
        case .running: "运行中"
        case .files: "文件"
        case .monitor: "Monitor"
        case .usage: "用量"
        }
    }

    var depth: Int {
        self == .imageModel ? 2 : 1
    }
}

/// Tool capability group option shown in the `能力` section.
struct SessionToolOption: Identifiable, Equatable, Sendable {
    let id: String
    let name: String
    let description: String

    static func catalog(from ids: [String]) -> [SessionToolOption] {
        let ordered = ids.isEmpty ? defaultOrder : ids
        var seen = Set<String>()
        return ordered.compactMap { raw in
            let id = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            guard !id.isEmpty, seen.insert(id).inserted else { return nil }
            let meta = knownMetadata[id]
            return SessionToolOption(
                id: id,
                name: meta?.name ?? id,
                description: meta?.description ?? ""
            )
        }
    }

    private static let defaultOrder = ["exec", "web", "s3", "image", "agent"]

    private static let knownMetadata: [String: (name: String, description: String)] = [
        "exec": ("代码与终端", "在已挂载的云端工作区、沙箱或个人电脑中执行命令与读写文件。"),
        "files": ("文件读写", "读取、搜索与编辑工作环境中的文件。"),
        "web": ("联网搜索与浏览", "搜索互联网信息并抓取网页正文。"),
        "s3": ("文件空间", "读取和交付云端文件空间中的持久化文件。"),
        "image": ("生成图片", "调用默认画图模型根据提示生成或编辑图片。"),
        "agent": ("子 Agent 委派", "将复杂子任务分派给独立的子 Agent 并行完成。"),
        "monitor": ("定时巡检", "创建间隔、定时或流式巡检任务，条件满足时唤醒会话。"),
    ]
}

/// Mounted execution environment row in `环境与电脑`.
struct SessionMountedEnvRow: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable {
        case machine
        case world
        case baseSandbox
    }

    let key: String
    let kind: Kind
    let targetId: String
    let name: String
    let subtitle: String
    let online: Bool?
    let focused: Bool
    let removable: Bool

    var id: String { key }
}

/// Unmounted environment available to attach to the current conversation.
struct SessionAddableEnvRow: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable {
        case machine
        case world
    }

    let key: String
    let kind: Kind
    let targetId: String
    let name: String
    let subtitle: String
    let online: Bool

    var id: String { key }
}

/// Unified running/ended background task or subagent row (`PNL-07`).
struct SessionResourceItem: Identifiable, Equatable, Sendable {
    enum Kind: Equatable, Sendable {
        case task
        case agent
    }

    let key: String
    let kind: Kind
    let title: String
    let detail: String
    let taskId: String?
    let sessionId: String?
    let activeId: String?
    let stopping: Bool
    let stopFailed: Bool
    let isRunning: Bool
    let sortTimestamp: TimeInterval

    var id: String { key }
}

/// Formatted Monitor row (`PNL-09`).
struct SessionMonitorRow: Identifiable, Equatable, Sendable {
    let id: String
    let title: String
    let schedule: String
    let detail: String
    let error: String?
    let stopping: Bool
    let cancelFailed: Bool
    let isActive: Bool
}

/// Aggregated token & context usage matching `web/src/features/chat/usage.ts`.
struct SessionUsageSummary: Equatable, Sendable {
    let context: Int64?
    let input: Int64
    let output: Int64
    let cached: Int64
    let rounds: Int
    let window: Int64?
    let threshold: Int64?
    let limit: Int64?
    let share: Double?
    let warn: Bool
    let cacheRate: Double?
}

enum SessionUsageCalculator {
    private static let warnAt: Double = 0.8

    static func summarize(
        messages: [ChatMessageItem],
        window: Int? = nil,
        compactionThreshold: Int? = nil
    ) -> SessionUsageSummary? {
        let withUsage = messages.filter { $0.role == .assistant && $0.usage != nil }
        guard !withUsage.isEmpty else { return nil }

        var input: Int64 = 0
        var output: Int64 = 0
        var cached: Int64 = 0
        var generatedImages = 0
        var calls = 0

        for msg in withUsage {
            guard let u = msg.usage else { continue }
            calls += 1
            input += max(0, u.inputTokens)
            output += max(0, u.outputTokens)
            cached += max(0, u.cacheReadTokens)
            generatedImages += max(0, u.generatedImages)
        }

        if input == 0 && output == 0 && cached == 0 && generatedImages > 0 {
            return nil
        }

        let latestUsage = withUsage.reversed().first {
            guard let u = $0.usage else { return false }
            return u.inputTokens + u.outputTokens > 0
        }?.usage
        let context = latestUsage.map { max(0, $0.inputTokens) + max(0, $0.outputTokens) }

        let realWindow: Int64? = (window ?? 0) > 0 ? Int64(window!) : nil
        let threshold: Int64? = {
            guard let t = compactionThreshold, t > 0 else { return nil }
            let t64 = Int64(t)
            return realWindow.map { min($0, t64) } ?? t64
        }()
        let limit = threshold ?? realWindow
        let share: Double? = {
            guard let context, let limit, limit > 0 else { return nil }
            return min(1.0, Double(context) / Double(limit))
        }()
        let cacheRate: Double? = input > 0 ? Double(cached) / Double(input) : nil

        return SessionUsageSummary(
            context: context,
            input: input,
            output: output,
            cached: cached,
            rounds: calls,
            window: realWindow,
            threshold: threshold,
            limit: limit,
            share: share,
            warn: (share ?? 0) >= warnAt,
            cacheRate: cacheRate
        )
    }

    static func formatTokens(_ n: Int64) -> String {
        if n < 1_000 { return "\(n)" }
        if n < 1_000_000 {
            let k = Double(n) / 1_000.0
            if k < 100 {
                let s = String(format: "%.1f", k)
                return s.hasSuffix(".0") ? "\(s.dropLast(2))k" : "\(s)k"
            }
            return "\(Int(k.rounded()))k"
        }
        let m = Double(n) / 1_000_000.0
        let s = String(format: "%.1f", m)
        return s.hasSuffix(".0") ? "\(s.dropLast(2))M" : "\(s)M"
    }

    static func formatPercent(_ ratio: Double) -> String {
        "\(Int((ratio * 100.0).rounded()))%"
    }
}

/// Presentation and preview-mapping helpers for `BranchFileItem` (`PNL-08`).
enum SessionFilePresentation {
    static func icon(for file: BranchFileItem) -> MochyIconName {
        if file.deleted { return .fileQuestion }
        let kind = FilePreviewRules.inferPreviewKind(
            name: file.name,
            contentType: file.contentType ?? file.mime ?? ""
        )
        switch kind {
        case .image: return .image
        case .markdown: return .fileText
        case .text: return .code2
        case .pdf, .audio, .video, .unsupported: return .file
        }
    }

    static func sourceLabel(_ source: String) -> String {
        switch source {
        case "uploaded": "上传"
        case "delivered": "交付"
        case "referenced": "引用"
        default: "文件"
        }
    }

    static func locationLabel(for file: BranchFileItem) -> String {
        if let path = file.path, !path.isEmpty {
            if path.hasPrefix("/Uploads/") || path.hasPrefix("Uploads/") {
                return "Uploads"
            }
            return "文件空间"
        }
        return "会话附件"
    }

    static func subtitle(for file: BranchFileItem) -> String {
        let src = sourceLabel(file.source)
        if file.deleted {
            return "\(src) · 已删除"
        }
        var parts = [src, locationLabel(for: file)]
        if file.size > 0 {
            parts.append(formatByteSize(file.size))
        }
        return parts.joined(separator: " · ")
    }

    static func formatByteSize(_ bytes: Int64) -> String {
        if bytes < 1024 { return "\(bytes) B" }
        let kb = Double(bytes) / 1024.0
        if kb < 1024 { return String(format: "%.1f KB", kb) }
        let mb = kb / 1024.0
        if mb < 1024 { return String(format: "%.1f MB", mb) }
        return String(format: "%.1f GB", mb / 1024.0)
    }

    static func makePreviewFile(
        from file: BranchFileItem,
        branchId: String,
        cloudSpaceEnabled: Bool
    ) -> PreviewFile {
        let mime = file.contentType ?? file.mime ?? "application/octet-stream"
        let hasCloudIdentity = !(file.fileId ?? "").isEmpty || !(file.path ?? "").isEmpty
        if cloudSpaceEnabled && hasCloudIdentity {
            return PreviewFile(
                source: .cloudSpace,
                id: file.fileId ?? file.id,
                branchId: branchId,
                ref: file.ref,
                name: file.name,
                path: file.path ?? file.name,
                size: file.size,
                contentType: mime
            )
        }
        return PreviewFile(
            source: .attachment,
            id: file.id,
            branchId: branchId,
            ref: file.ref ?? file.id,
            name: file.name,
            path: file.path ?? file.name,
            size: file.size,
            contentType: mime
        )
    }
}
