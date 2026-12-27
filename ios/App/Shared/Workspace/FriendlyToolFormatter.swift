import Foundation
import MochyCore

/// Complete presentation metadata for a single tool call (`toolCallFriendly.ts`, `T-18`).
struct FriendlyToolPresentation: Sendable {
    let kind: FriendlyToolKind
    let displayName: String
    let icon: MochyIconName
    let useAgentSymbol: Bool
    let summary: String?
    let scopeBadge: String?
    let stepBadge: String?
    let subagentStatusText: String?
    let filterPills: [String]
}

enum FriendlyToolFormatter {
    static func present(_ call: ToolCallItem) -> FriendlyToolPresentation {
        let normalized = FriendlyToolCatalog.normalizeToolName(call.name)
        let args = parseLenientJSONObject(call.argumentsJSON)
        let display = parseStrictJSONObject(call.displayJSON)
        let resultObj = parseStrictJSONObject(call.resultText)

        let kind = FriendlyToolCatalog.classify(normalized: normalized, args: args)
        let id = FriendlyToolCatalog.identity(for: kind, normalized: normalized, fallback: call.name, args: args)
        let summary = resolveSummary(for: kind, call: call, args: args, display: display, resultObj: resultObj)
        let scopeBadge = resolveScopeBadge(for: kind, args: args, summary: summary)
        let (stepBadge, subagentStatus) = resolveAgentBadges(for: kind, display: display, resultObj: resultObj)
        let filterPills = resolveFilterPills(for: kind, args: args)

        return FriendlyToolPresentation(
            kind: kind,
            displayName: id.name,
            icon: id.icon,
            useAgentSymbol: id.useAgentSymbol,
            summary: summary,
            scopeBadge: scopeBadge,
            stepBadge: stepBadge,
            subagentStatusText: subagentStatus,
            filterPills: filterPills
        )
    }

    static func extractFailure(from call: ToolCallItem, backgroundTask: BackgroundTaskItem? = nil) -> String? {
        if let bgFail = backgroundTask?.failureReason?.trimmingCharacters(in: .whitespacesAndNewlines),
           !bgFail.isEmpty {
            return bgFail
        }
        guard call.status != .running else { return nil }
        if let obj = parseStrictJSONObject(call.resultText),
           let err = obj["error"] as? String,
           !err.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
            return err
        }
        if call.status == .failed {
            let trimmed = call.resultText?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
            return trimmed.isEmpty ? "工具调用失败" : trimmed
        }
        return nil
    }

    static func extractOutputNotice(from call: ToolCallItem) -> ToolOutputNoticeInfo? {
        guard let display = parseStrictJSONObject(call.displayJSON) else { return nil }
        let out = (display["toolOutput"] as? [String: Any])
            ?? (display["tool_output"] as? [String: Any])
            ?? (display["output"] as? [String: Any])
        guard let out else { return nil }
        let path = (out["path"] as? String) ?? (out["saved_path"] as? String)
        let env = out["environment_id"] as? String
        let err = out["error"] as? String
        let bytes = (out["bytes"] as? NSNumber)?.int64Value
        let hasPath = path.map { !$0.isEmpty } ?? false
        let hasErr = err.map { !$0.isEmpty } ?? false
        guard hasPath || hasErr else { return nil }
        return ToolOutputNoticeInfo(path: path, environmentId: env, error: err, savedBytes: bytes)
    }

    static func extractBackgroundTaskId(from call: ToolCallItem) -> String? {
        if let display = parseStrictJSONObject(call.displayJSON),
           let bg = display["background_task"] as? [String: Any],
           let id = bg["id"] as? String, !id.isEmpty {
            return id
        }
        if let res = parseStrictJSONObject(call.resultText) {
            if let id = res["task_id"] as? String, !id.isEmpty { return id }
            if let bg = res["background_task"] as? [String: Any],
               let id = bg["id"] as? String, !id.isEmpty {
                return id
            }
        }
        return nil
    }

    static func extractSubagentSessionId(from call: ToolCallItem) -> String? {
        if let display = parseStrictJSONObject(call.displayJSON),
           let sid = (display["session_id"] as? String) ?? (display["branch_id"] as? String), !sid.isEmpty {
            return sid
        }
        if let args = parseLenientJSONObject(call.argumentsJSON),
           let sid = args["session_id"] as? String, !sid.isEmpty {
            return sid
        }
        if let res = parseStrictJSONObject(call.resultText),
           let sid = (res["session_id"] as? String) ?? (res["branch_id"] as? String), !sid.isEmpty {
            return sid
        }
        return nil
    }

    static func parseStrictJSONObject(_ raw: String?) -> [String: Any]? {
        guard let raw else { return nil }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let data = trimmed.data(using: .utf8) else { return nil }
        do {
            return try JSONSerialization.jsonObject(with: data) as? [String: Any]
        } catch {
            return nil
        }
    }

    static func parseLenientJSONObject(_ raw: String) -> [String: Any]? {
        if let strict = parseStrictJSONObject(raw) { return strict }
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard trimmed.hasPrefix("{") else { return nil }
        for suffix in ["\"}", "}", "\"]}", "]}"] {
            guard let data = (trimmed + suffix).data(using: .utf8) else { continue }
            do {
                if let obj = try JSONSerialization.jsonObject(with: data) as? [String: Any] {
                    return obj
                }
            } catch {
                continue
            }
        }
        return nil
    }

    static func displayFilePath(_ raw: String) -> String {
        let cleaned = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        for prefix in ["space:/", "cloud:/", "attachment:/"] where cleaned.hasPrefix(prefix) {
            return String(cleaned.dropFirst(prefix.count))
        }
        return cleaned
    }

    static func prettyJSON(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty, let data = trimmed.data(using: .utf8) else { return raw }
        do {
            let obj = try JSONSerialization.jsonObject(with: data)
            guard JSONSerialization.isValidJSONObject(obj) else { return raw }
            let pretty = try JSONSerialization.data(
                withJSONObject: obj,
                options: [.prettyPrinted, .sortedKeys, .withoutEscapingSlashes]
            )
            return String(data: pretty, encoding: .utf8) ?? raw
        } catch {
            return raw
        }
    }

    // MARK: - Summary & Badges

    private static func resolveSummary(
        for kind: FriendlyToolKind,
        call: ToolCallItem,
        args: [String: Any]?,
        display: [String: Any]?,
        resultObj: [String: Any]?
    ) -> String? {
        if let explicit = call.summary?.trimmingCharacters(in: .whitespacesAndNewlines), !explicit.isEmpty {
            return compactSingleLine(explicit)
        }
        guard let args else { return nil }

        switch kind {
        case .command:
            return firstNonEmpty(args, keys: ["description", "command", "cmd", "script"])
        case .writeStdin:
            return firstNonEmpty(args, keys: ["session_id", "id"]).map { String($0.prefix(8)) }
        case .fileRead, .fileWrite, .fileEdit, .fileDelete, .downloadUrl, .fileInfo:
            return firstNonEmpty(args, keys: ["file_path", "path", "file", "target_file"]).map(displayFilePath)
        case .fileTransfer, .fileMove:
            let src = firstNonEmpty(args, keys: ["source", "from", "src", "path"])
            let dst = firstNonEmpty(args, keys: ["target", "destination", "to", "dst"])
            if let src, let dst { return "\(displayFilePath(src)) → \(displayFilePath(dst))" }
            return src.map(displayFilePath)
        case .grep: return firstNonEmpty(args, keys: ["pattern", "query", "regex", "text"])
        case .glob: return firstNonEmpty(args, keys: ["pattern", "glob", "path"])
        case .ls, .cloudTree: return firstNonEmpty(args, keys: ["path", "directory", "dir"]).map(displayFilePath)
        case .webFetch: return firstNonEmpty(args, keys: ["url", "uri"])
        case .webSearch: return firstNonEmpty(args, keys: ["query", "q", "search_term"])
        case .environmentSwitch: return (display?["name"] as? String) ?? firstNonEmpty(args, keys: ["name", "environment_id", "id"])
        case .queryEnvironments: return firstNonEmpty(args, keys: ["environment_id"]) ?? "全部会话"
        case .preview:
            if let title = firstNonEmpty(args, keys: ["title"]) { return title }
            if let port = args["port"] { return ":\(port)" }
            return firstNonEmpty(args, keys: ["url"])
        case .activateSkill: return firstNonEmpty(args, keys: ["name", "skill"])
        case .taskStop: return firstNonEmpty(args, keys: ["task_id", "monitor_id", "id"]).map { String($0.prefix(8)) }
        case .askUser:
            if let qs = args["questions"] as? [[String: Any]], qs.count == 1,
               let q = qs.first?["question"] as? String {
                return compactSingleLine(q)
            }
            return firstNonEmpty(args, keys: ["question", "header"])
        case .agent: return firstNonEmpty(args, keys: ["description", "title", "task", "prompt"])
        case .listSessions: return (resultObj?["sessions"] as? [Any]).map { "\($0.count) 个会话" }
        case .readSession: return firstNonEmpty(args, keys: ["title", "session_id"])
        case .sendMessage: return firstNonEmpty(args, keys: ["target", "to", "session_id"]).map { "@\($0)" }
        case .monitor:
            let desc = firstNonEmpty(args, keys: ["description", "name"])
            if let desc, let interval = (args["interval_seconds"] as? NSNumber)?.intValue, interval > 0 {
                let cadence = interval >= 60 ? "每 \(interval / 60) 分钟" : "每 \(interval) 秒"
                return "\(desc) · \(cadence)"
            }
            return desc
        case .monitorList: return (resultObj?["monitors"] as? [Any]).map { "\($0.count) 个" }
        case .monitorOutput:
            if let from = (args["offset"] as? NSNumber)?.intValue, let limit = (args["limit"] as? NSNumber)?.intValue {
                return "字节 \(from)–\(from + limit)"
            }
            return firstNonEmpty(args, keys: ["monitor_id"])
        case .generateImage: return firstNonEmpty(args, keys: ["model", "prompt"])
        default: return firstNonEmpty(args, keys: ["description", "file_path", "path", "command", "query", "pattern", "url", "title"])
        }
    }

    private static func resolveScopeBadge(for kind: FriendlyToolKind, args: [String: Any]?, summary: String?) -> String? {
        guard [.fileTransfer, .fileMove, .fileDelete, .downloadUrl, .fileInfo].contains(kind) else { return nil }
        let rawPath = (args?["path"] as? String) ?? (args?["source"] as? String) ?? summary ?? ""
        if rawPath.hasPrefix("space:/") || rawPath.hasPrefix("cloud:/") { return "文件空间" }
        if rawPath.hasPrefix("attachment:/") { return "会话附件" }
        return nil
    }

    private static func resolveAgentBadges(
        for kind: FriendlyToolKind,
        display: [String: Any]?,
        resultObj: [String: Any]?
    ) -> (String?, String?) {
        guard kind == .agent else { return (nil, nil) }
        let stepBadge = ((display?["rounds"] as? NSNumber)?.intValue ?? (display?["step"] as? NSNumber)?.intValue)
            .map { "第 \($0 + 1) 步" }
        var statusText: String?
        if (display?["running"] as? Bool) == true || (resultObj?["still_running"] as? Bool) == true {
            statusText = "子代理继续运行中"
        } else if (display?["has_background"] as? Bool) == true {
            statusText = "本轮结束时仍有后台工作"
        }
        return (stepBadge, statusText)
    }

    private static func resolveFilterPills(for kind: FriendlyToolKind, args: [String: Any]?) -> [String] {
        guard kind == .fileRead, let args else { return [] }
        var pills: [String] = []
        if let offset = (args["offset"] as? NSNumber)?.intValue, offset > 0 { pills.append("offset:\(offset)") }
        if let limit = (args["limit"] as? NSNumber)?.intValue, limit > 0 { pills.append("limit:\(limit)") }
        return pills
    }

    private static func firstNonEmpty(_ dict: [String: Any], keys: [String]) -> String? {
        for key in keys {
            if let value = dict[key] as? String {
                let cleaned = compactSingleLine(value)
                if !cleaned.isEmpty { return cleaned }
            }
        }
        return nil
    }

    private static func compactSingleLine(_ raw: String) -> String {
        raw.split(whereSeparator: \.isNewline)
            .map { $0.trimmingCharacters(in: .whitespaces) }
            .filter { !$0.isEmpty }
            .joined(separator: " ")
    }
}
