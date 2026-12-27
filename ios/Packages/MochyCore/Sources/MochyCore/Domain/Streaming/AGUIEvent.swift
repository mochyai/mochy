import Foundation

public struct AGUIRunInfo: Equatable, Sendable {
    public var threadId: String
    public var runId: String
    public var sessionId: String?
    public var execId: String?
    public var agentId: String?
    public var agentName: String?
    public var mode: String?
    public var model: String?
    public var runKind: String?
    public var startedAt: Date?
    public var resumeCursor: String?
    public var liveCursor: String?
    public var roundAfter: String?

    public init(
        threadId: String = "",
        runId: String = "",
        sessionId: String? = nil,
        execId: String? = nil,
        agentId: String? = nil,
        agentName: String? = nil,
        mode: String? = nil,
        model: String? = nil,
        runKind: String? = nil,
        startedAt: Date? = nil,
        resumeCursor: String? = nil,
        liveCursor: String? = nil,
        roundAfter: String? = nil
    ) {
        self.threadId = threadId
        self.runId = runId
        self.sessionId = sessionId
        self.execId = execId
        self.agentId = agentId
        self.agentName = agentName
        self.mode = mode
        self.model = model
        self.runKind = runKind
        self.startedAt = startedAt
        self.resumeCursor = resumeCursor
        self.liveCursor = liveCursor
        self.roundAfter = roundAfter
    }
}

public enum AGUIEvent: Equatable, Sendable {
    case runStarted(AGUIRunInfo)
    case runFinished(threadId: String, runId: String, cancelled: Bool)
    case runError(message: String, code: String?)
    case textMessageStart(messageId: String, role: String?)
    case textMessageContent(messageId: String, delta: String)
    case textMessageEnd(messageId: String)
    case reasoningStart(messageId: String)
    case reasoningMessageStart(messageId: String)
    case reasoningMessageContent(messageId: String, delta: String)
    case reasoningMessageEnd(messageId: String)
    case reasoningEnd(messageId: String)
    case toolCallStart(toolCallId: String, toolCallName: String, parentMessageId: String?)
    case toolCallArgs(toolCallId: String, delta: String)
    case toolCallEnd(toolCallId: String)
    case toolCallResult(
        messageId: String,
        toolCallId: String,
        text: String,
        images: [MessageAttachment],
        display: [String: JSONValue]?
    )
    case custom(name: String, value: JSONValue)
    case unknown(String)
}

public enum AGUIEventParser {
    public static func parse(data: Data) throws -> AGUIEvent {
        let parsed = try JSONSerialization.jsonObject(with: data, options: [.fragmentsAllowed])
        let root = JSONValue.fromFoundationObject(parsed)
        guard let obj = root.objectValue,
              let type = obj["type"]?.stringValue else {
            return .unknown("")
        }
        let metadata = obj["metadata"]?.objectValue ?? [:]

        switch type {
        case "RUN_STARTED":
            let startedAtStr = metadata["mochy.startedAt"]?.stringValue ?? obj["startedAt"]?.stringValue
            let info = AGUIRunInfo(
                threadId: obj["threadId"]?.stringValue ?? "",
                runId: obj["runId"]?.stringValue ?? "",
                sessionId: metadata["mochy.sessionId"]?.stringValue ?? obj["sessionId"]?.stringValue,
                execId: metadata["mochy.execId"]?.stringValue ?? obj["execId"]?.stringValue,
                agentId: metadata["mochy.agentId"]?.stringValue ?? obj["agentId"]?.stringValue,
                agentName: metadata["mochy.agentName"]?.stringValue ?? obj["agentName"]?.stringValue,
                mode: metadata["mochy.mode"]?.stringValue ?? obj["mode"]?.stringValue,
                model: metadata["mochy.model"]?.stringValue ?? obj["model"]?.stringValue,
                runKind: metadata["mochy.runKind"]?.stringValue ?? obj["runKind"]?.stringValue,
                startedAt: startedAtStr.flatMap(MochyJSON.parseISO8601),
                resumeCursor: metadata["mochy.resumeCursor"]?.stringValue ?? obj["resumeCursor"]?.stringValue,
                liveCursor: metadata["mochy.liveCursor"]?.stringValue ?? obj["liveCursor"]?.stringValue,
                roundAfter: metadata["mochy.roundAfter"]?.stringValue ?? obj["roundAfter"]?.stringValue
            )
            return .runStarted(info)

        case "RUN_FINISHED":
            let threadId = obj["threadId"]?.stringValue ?? ""
            let runId = obj["runId"]?.stringValue ?? ""
            let outcomeType = obj["outcome"]?.objectValue?["type"]?.stringValue
                ?? obj["outcome"]?.stringValue
            return .runFinished(
                threadId: threadId,
                runId: runId,
                cancelled: outcomeType == "cancelled"
            )

        case "RUN_ERROR":
            let code = obj["code"]?.stringValue
            let message = obj["message"]?.stringValue ?? ""
            if code == "cancelled" {
                return .runFinished(threadId: "", runId: "", cancelled: true)
            }
            return .runError(message: message, code: code)

        case "TEXT_MESSAGE_START":
            return .textMessageStart(
                messageId: obj["messageId"]?.stringValue ?? "",
                role: obj["role"]?.stringValue
            )

        case "TEXT_MESSAGE_CONTENT":
            return .textMessageContent(
                messageId: obj["messageId"]?.stringValue ?? "",
                delta: obj["delta"]?.stringValue ?? ""
            )

        case "TEXT_MESSAGE_END":
            return .textMessageEnd(messageId: obj["messageId"]?.stringValue ?? "")

        case "REASONING_START":
            return .reasoningStart(messageId: obj["messageId"]?.stringValue ?? "")

        case "REASONING_MESSAGE_START":
            return .reasoningMessageStart(messageId: obj["messageId"]?.stringValue ?? "")

        case "REASONING_MESSAGE_CONTENT":
            return .reasoningMessageContent(
                messageId: obj["messageId"]?.stringValue ?? "",
                delta: obj["delta"]?.stringValue ?? ""
            )

        case "REASONING_MESSAGE_END":
            return .reasoningMessageEnd(messageId: obj["messageId"]?.stringValue ?? "")

        case "REASONING_END":
            return .reasoningEnd(messageId: obj["messageId"]?.stringValue ?? "")

        case "TOOL_CALL_START":
            return .toolCallStart(
                toolCallId: obj["toolCallId"]?.stringValue ?? "",
                toolCallName: obj["toolCallName"]?.stringValue ?? "",
                parentMessageId: obj["parentMessageId"]?.stringValue
            )

        case "TOOL_CALL_ARGS":
            return .toolCallArgs(
                toolCallId: obj["toolCallId"]?.stringValue ?? "",
                delta: obj["delta"]?.stringValue ?? ""
            )

        case "TOOL_CALL_END":
            return .toolCallEnd(toolCallId: obj["toolCallId"]?.stringValue ?? "")

        case "TOOL_CALL_RESULT":
            let messageId = obj["messageId"]?.stringValue ?? ""
            let toolCallId = obj["toolCallId"]?.stringValue ?? ""
            let (text, contentImages) = parseResultContent(obj["content"])
            let metaImages = parseMetaImages(metadata["mochy.images"])
            let mergedImages = metaImages.isEmpty ? contentImages : metaImages
            let display = metadata["mochy.display"]?.objectValue
            return .toolCallResult(
                messageId: messageId,
                toolCallId: toolCallId,
                text: text,
                images: mergedImages,
                display: display
            )

        case "CUSTOM":
            let rawName = obj["name"]?.stringValue ?? ""
            let normalizedName = rawName.hasPrefix("mochy.") ? String(rawName.dropFirst(6)) : rawName
            return .custom(name: normalizedName, value: obj["value"] ?? .object([:]))

        default:
            return .unknown(type)
        }
    }

    private static func parseResultContent(_ raw: JSONValue?) -> (String, [MessageAttachment]) {
        guard let raw else { return ("", []) }
        if let str = raw.stringValue {
            return (str, [])
        }
        guard let parts = raw.arrayValue else {
            return ("", [])
        }
        var texts: [String] = []
        var images: [MessageAttachment] = []
        for part in parts {
            guard let partObj = part.objectValue,
                  let kind = partObj["type"]?.stringValue else { continue }
            if kind == "text", let text = partObj["text"]?.stringValue {
                texts.append(text)
            } else if kind == "image", let source = partObj["source"]?.objectValue {
                let sourceType = source["type"]?.stringValue ?? ""
                let mime = source["mimeType"]?.stringValue ?? source["mime_type"]?.stringValue ?? "image/png"
                if sourceType == "url", let url = source["value"]?.stringValue {
                    images.append(MessageAttachment(kind: "image", mimeType: mime, url: url))
                } else if sourceType == "data", let b64 = source["value"]?.stringValue {
                    images.append(MessageAttachment(kind: "image", mimeType: mime, inlineBase64: b64))
                }
            }
        }
        return (texts.joined(), images)
    }

    private static func parseMetaImages(_ raw: JSONValue?) -> [MessageAttachment] {
        guard let items = raw?.arrayValue else { return [] }
        return items.compactMap { item -> MessageAttachment? in
            guard let obj = item.objectValue else { return nil }
            let url = obj["url"]?.stringValue
            let ref = obj["ref"]?.stringValue
            let key = obj["key"]?.stringValue
            let mime = obj["mime_type"]?.stringValue ?? obj["mime"]?.stringValue ?? "image/png"
            guard url != nil || ref != nil || key != nil else { return nil }
            return MessageAttachment(
                id: ref ?? key ?? url ?? UUID().uuidString,
                kind: "image",
                key: key,
                mimeType: mime,
                url: url,
                ref: ref,
                sourceRef: obj["source_ref"]?.stringValue,
                quotedRef: obj["quoted_ref"]?.stringValue
            )
        }
    }
}
