import MochyCore
import os
import SwiftUI

/// In-place expandable `.tool-details` views for all non-file friendly tools (`T-18`):
/// - `TodoWrite`, `exec_command`/`write_stdin`, `Grep`, `Glob`/`LS`/`cloud_tree`, `WebFetch`,
///   `WebSearch` (4+half fold), `fileTransfer`/`downloadUrl`/`fileInfo`, `use_environment`/
///   `query_environments`, `preview`, `activate_skill`, `Agent`, `ListSessions`/`ReadSession`/
///   `SendMessage`, `Monitor`/`MonitorList`/`MonitorOutput`, `generate_image`, and fallback `Raw`.
struct ToolCallDetailsView: View {
    private static let logger = Logger(subsystem: "ai.mochy.ios", category: "ToolCallDetailsView")
    let call: ToolCallItem
    let presentation: FriendlyToolPresentation
    let innerExpanded: Bool
    let onToggleInner: () -> Void
    var onOpenSubsession: ((String) -> Void)? = nil

    @Environment(\.mochyTokens) private var tokens

    var body: some View {
        let args = FriendlyToolFormatter.parseLenientJSONObject(call.argumentsJSON)
        let result = call.resultText ?? ""

        Group {
            switch presentation.kind {
            case .fileRead:
                ToolCallFileDetailsView(call: call, kind: .read, innerExpanded: innerExpanded, onToggleInner: onToggleInner)
            case .fileWrite:
                ToolCallFileDetailsView(call: call, kind: .write, innerExpanded: innerExpanded, onToggleInner: onToggleInner)
            case .fileEdit:
                ToolCallFileDetailsView(call: call, kind: .edit, innerExpanded: innerExpanded, onToggleInner: onToggleInner)
            case .todoWrite:
                todoWriteDetails(args: args)
            case .command, .writeStdin:
                commandDetails(args: args, result: result)
            case .grep, .glob, .ls, .cloudTree:
                searchOrTreeDetails(result: result)
            case .webFetch:
                webFetchDetails(args: args, result: result)
            case .webSearch:
                webSearchDetails(result: result)
            case .agent:
                agentDetails(args: args, result: result)
            case .downloadUrl:
                downloadLinkDetails(result: result)
            case .preview:
                previewDetails(args: args, result: result)
            case .environmentSwitch, .queryEnvironments:
                environmentDetails(args: args, result: result)
            case .monitor, .monitorList, .monitorOutput:
                monitorDetails(args: args, result: result)
            case .listSessions, .readSession, .sendMessage:
                sessionDetails(args: args, result: result)
            case .generateImage:
                imageGenDetails(args: args)
            default:
                rawDetails(argsJSON: call.argumentsJSON, result: result)
            }
        }
        .padding(.top, 2)
        .padding(.bottom, 4)
    }

    // MARK: - TodoWrite

    @ViewBuilder
    private func todoWriteDetails(args: [String: Any]?) -> some View {
        let items = (args?["todos"] as? [[String: Any]]) ?? (args?["plan"] as? [[String: Any]]) ?? []
        if !items.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                ForEach(Array(items.enumerated()), id: \.offset) { _, item in
                    let content = (item["content"] as? String) ?? (item["step"] as? String) ?? ""
                    let status = (item["status"] as? String)?.lowercased() ?? "pending"
                    HStack(alignment: .top, spacing: 6) {
                        Group {
                            if status == "completed" {
                                MochyHugeicon(.check, size: 12).foregroundStyle(tokens.okInk)
                            } else if status == "in_progress" {
                                Circle().strokeBorder(tokens.lampRun, lineWidth: 1.5).frame(width: 10, height: 10)
                            } else {
                                Circle().strokeBorder(tokens.ink3.opacity(0.5), lineWidth: 1.2).frame(width: 10, height: 10)
                            }
                        }
                        .padding(.top, 2)
                        Text(content)
                            .font(MochyFont.caption)
                            .foregroundStyle(status == "completed" ? tokens.ink3 : tokens.ink)
                            .fixedSize(horizontal: false, vertical: true)
                    }
                }
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
    }

    // MARK: - Command / WriteStdin

    private func commandDetails(args: [String: Any]?, result: String) -> some View {
        let cmd = (args?["command"] as? String)
            ?? (args?["cmd"] as? String)
            ?? (args?["chars"] as? String)
            ?? ""
        let parsed = parseCommandOutput(result)

        return VStack(alignment: .leading, spacing: 6) {
            if !cmd.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    Text(formatControlChars(cmd))
                        .font(MochyFont.codeSmall)
                        .foregroundStyle(tokens.ink)
                        .textSelection(.enabled)
                        .padding(10)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }

            if !parsed.metaLine.isEmpty {
                Text(parsed.metaLine)
                    .font(MochyFont.metaMono)
                    .foregroundStyle(tokens.ink3)
            }

            if !parsed.body.isEmpty {
                foldedCodeWell(parsed.body)
            }
        }
    }

    private func parseCommandOutput(_ raw: String) -> (metaLine: String, body: String) {
        let lines = raw.split(separator: "\n", omittingEmptySubsequences: false).map(String.init)
        var meta: [String] = []
        var bodyStart = 0
        for (idx, line) in lines.enumerated() {
            if line.hasPrefix("Exit code:") || line.hasPrefix("Process exited with code")
                || line.hasPrefix("Wall time:") || line.hasPrefix("Original token count:") {
                meta.append(line.trimmingCharacters(in: .whitespaces))
                bodyStart = idx + 1
            } else if line.trimmingCharacters(in: .whitespaces) == "Output:" {
                bodyStart = idx + 1
                break
            } else if idx > 5 {
                break
            }
        }
        let body = bodyStart < lines.count ? lines[bodyStart...].joined(separator: "\n") : raw
        return (meta.joined(separator: " · "), body.trimmingCharacters(in: .whitespacesAndNewlines))
    }

    private func formatControlChars(_ raw: String) -> String {
        raw.replacingOccurrences(of: "\n", with: "⏎\n")
            .replacingOccurrences(of: "\u{03}", with: "^C")
            .replacingOccurrences(of: "\u{04}", with: "^D")
    }

    // MARK: - Grep / Glob / LS / CloudTree

    @ViewBuilder
    private func searchOrTreeDetails(result: String) -> some View {
        let trimmed = result.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty {
            foldedCodeWell(trimmed)
        }
    }

    // MARK: - WebFetch & WebSearch (4+half fold)

    private func webFetchDetails(args: [String: Any]?, result: String) -> some View {
        let urlStr = (args?["url"] as? String) ?? ""
        let host = URL(string: urlStr)?.host ?? urlStr
        return VStack(alignment: .leading, spacing: 6) {
            if !host.isEmpty {
                HStack(spacing: 6) {
                    MochyHugeicon(.globe, size: 12).foregroundStyle(tokens.accent)
                    Text(host)
                        .font(MochyFont.captionMedium)
                        .foregroundStyle(tokens.ink)
                        .lineLimit(1)
                }
            }
            if !result.isEmpty {
                foldedCodeWell(result)
            }
        }
    }

    @ViewBuilder
    private func webSearchDetails(result: String) -> some View {
        let links = extractSearchLinks(from: result)
        if links.isEmpty {
            if result.contains("No links found.") || result.isEmpty {
                Text("没有找到结果")
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink3)
            } else {
                foldedCodeWell(result)
            }
        } else {
            ToolInnerFoldView(
                shouldFold: links.count > 4,
                isExpanded: innerExpanded,
                collapsedHeight: 112,
                expandLabel: "展开全部 · +\(links.count - 4)",
                collapseLabel: "收起",
                onToggle: onToggleInner
            ) {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(links.enumerated()), id: \.offset) { _, link in
                        VStack(alignment: .leading, spacing: 1) {
                            Text(link.title)
                                .font(MochyFont.captionMedium)
                                .foregroundStyle(tokens.accentInk)
                                .lineLimit(1)
                            Text(link.url)
                                .font(MochyFont.metaMono)
                                .foregroundStyle(tokens.ink3)
                                .lineLimit(1)
                                .truncationMode(.middle)
                        }
                    }
                }
                .padding(10)
                .frame(maxWidth: .infinity, alignment: .leading)
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        }
    }

    private func extractSearchLinks(from raw: String) -> [(title: String, url: String)] {
        guard let range = raw.range(of: "Links: ") else { return [] }
        let rest = String(raw[range.upperBound...])
        let firstLine = rest.split(separator: "\n", maxSplits: 1).first.map(String.init) ?? rest
        guard let data = firstLine.data(using: .utf8) else { return [] }
        let arr: [[String: Any]]
        do {
            guard let parsed = try JSONSerialization.jsonObject(with: data) as? [[String: Any]] else { return [] }
            arr = parsed
        } catch {
            Self.logger.debug("Ignoring malformed web search links JSON: \(error.localizedDescription)")
            return []
        }
        return arr.compactMap { item in
            guard let title = item["title"] as? String, let url = item["url"] as? String else { return nil }
            return (title, url)
        }
    }

    // MARK: - Agent Subsession

    private func agentDetails(args: [String: Any]?, result: String) -> some View {
        let isMessage = !((args?["session_id"] as? String) ?? "").isEmpty
        let promptText = (args?["prompt"] as? String) ?? (args?["message"] as? String) ?? (args?["task"] as? String) ?? ""
        return VStack(alignment: .leading, spacing: 6) {
            if !promptText.isEmpty {
                VStack(alignment: .leading, spacing: 3) {
                    Text(isMessage ? "消息内容" : "任务说明")
                        .font(MochyFont.metaMedium)
                        .foregroundStyle(tokens.ink3)
                    foldedCodeWell(promptText)
                }
            }
            if !result.isEmpty {
                VStack(alignment: .leading, spacing: 3) {
                    Text("返回结果")
                        .font(MochyFont.metaMedium)
                        .foregroundStyle(tokens.ink3)
                    foldedCodeWell(result)
                }
            }
        }
    }

    // MARK: - Download Link / Preview / Env / Monitor / Session / ImageGen / Raw

    @ViewBuilder
    private func downloadLinkDetails(result: String) -> some View {
        if let obj = FriendlyToolFormatter.parseStrictJSONObject(result),
           let urlStr = obj["url"] as? String,
           (urlStr.hasPrefix("https://") || urlStr.hasPrefix("http://") || urlStr.hasPrefix("/api")),
           let url = URL(string: urlStr) {
            Link(destination: url) {
                HStack(spacing: 6) {
                    MochyHugeicon(.link, size: 12)
                    Text(url.host ?? urlStr)
                        .font(MochyFont.captionMedium)
                        .lineLimit(1)
                }
                .foregroundStyle(tokens.accentInk)
                .padding(.horizontal, 10)
                .padding(.vertical, 6)
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        } else if !result.isEmpty {
            foldedCodeWell(result)
        }
    }

    @ViewBuilder
    private func previewDetails(args: [String: Any]?, result: String) -> some View {
        let obj = FriendlyToolFormatter.parseStrictJSONObject(result)
        let urlStr = (obj?["url"] as? String) ?? (args?["url"] as? String) ?? ""
        let title = (obj?["title"] as? String) ?? (args?["title"] as? String) ?? urlStr
        if !urlStr.isEmpty, let url = URL(string: urlStr) {
            Link(destination: url) {
                HStack(spacing: 8) {
                    MochyHugeicon(.globe, size: 14).foregroundStyle(tokens.accent)
                    VStack(alignment: .leading, spacing: 1) {
                        Text(title).font(MochyFont.captionMedium).foregroundStyle(tokens.ink).lineLimit(1)
                        Text(urlStr).font(MochyFont.metaMono).foregroundStyle(tokens.ink3).lineLimit(1)
                    }
                    Spacer(minLength: 4)
                    MochyHugeicon(.arrowUpRight, size: 13).foregroundStyle(tokens.ink3)
                }
                .padding(10)
                .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
            }
        }
    }

    @ViewBuilder
    private func environmentDetails(args: [String: Any]?, result: String) -> some View {
        if !result.isEmpty {
            foldedCodeWell(FriendlyToolFormatter.prettyJSON(result))
        }
    }

    @ViewBuilder
    private func monitorDetails(args: [String: Any]?, result: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if let cmd = args?["command"] as? String, !cmd.isEmpty {
                foldedCodeWell(cmd)
            }
            if !result.isEmpty {
                foldedCodeWell(FriendlyToolFormatter.prettyJSON(result))
            }
        }
    }

    @ViewBuilder
    private func sessionDetails(args: [String: Any]?, result: String) -> some View {
        if let body = (args?["message"] as? String) ?? (args?["content"] as? String), !body.isEmpty {
            foldedCodeWell(body)
        } else if !result.isEmpty {
            foldedCodeWell(FriendlyToolFormatter.prettyJSON(result))
        }
    }

    @ViewBuilder
    private func imageGenDetails(args: [String: Any]?) -> some View {
        if let prompt = args?["prompt"] as? String, !prompt.isEmpty {
            VStack(alignment: .leading, spacing: 4) {
                Text("提示词")
                    .font(MochyFont.metaMedium)
                    .foregroundStyle(tokens.ink3)
                Text(prompt)
                    .font(MochyFont.caption)
                    .foregroundStyle(tokens.ink2)
                    .textSelection(.enabled)
            }
            .padding(10)
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
    }

    @ViewBuilder
    private func rawDetails(argsJSON: String, result: String) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            if !argsJSON.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                foldedCodeWell(FriendlyToolFormatter.prettyJSON(argsJSON))
            }
            if !result.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                foldedCodeWell(FriendlyToolFormatter.prettyJSON(result))
            }
        }
    }

    private func foldedCodeWell(_ text: String) -> some View {
        let lines = text.split(separator: "\n", omittingEmptySubsequences: false)
        let shouldFold = lines.count > 4 || text.count > 300
        return ToolInnerFoldView(
            shouldFold: shouldFold,
            isExpanded: innerExpanded,
            collapsedHeight: 64,
            onToggle: onToggleInner
        ) {
            ScrollView(.horizontal, showsIndicators: false) {
                Text(text)
                    .font(MochyFont.codeSmall)
                    .foregroundStyle(tokens.ink)
                    .textSelection(.enabled)
                    .padding(10)
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .background(tokens.surfaceCode, in: RoundedRectangle(cornerRadius: 8, style: .continuous))
        }
    }
}
