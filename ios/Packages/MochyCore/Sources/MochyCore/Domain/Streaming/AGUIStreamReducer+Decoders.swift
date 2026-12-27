import Foundation

extension AGUIStreamReducer {
    func decodeUsage(_ obj: [String: JSONValue]) -> RoundUsage {
        RoundUsage(
            inputTokens: obj["input"]?.int64Value ?? 0,
            cacheReadTokens: obj["cache_read"]?.int64Value ?? 0,
            cacheWriteTokens: obj["cache_write"]?.int64Value ?? 0,
            outputTokens: obj["output"]?.int64Value ?? 0,
            reasoningTokens: obj["reasoning"]?.int64Value ?? 0,
            totalTokens: obj["total"]?.int64Value ?? 0,
            generatedImages: obj["generated_images"]?.intValue ?? 0
        )
    }

    func decodeRemnantCalls(_ raw: JSONValue?, status: ToolCallStatus) -> [ToolCallItem] {
        guard let arr = raw?.arrayValue else { return [] }
        return arr.compactMap { item -> ToolCallItem? in
            guard let obj = item.objectValue,
                  let id = obj["id"]?.stringValue,
                  let name = obj["name"]?.stringValue else { return nil }
            let args = obj["args"]?.stringValue ?? ""
            let incompleteArgs = !args.isEmpty && !Self.isValidJSONDocument(args)
            return ToolCallItem(
                id: id,
                name: name,
                argumentsJSON: args,
                status: status,
                isArgumentsIncomplete: incompleteArgs
            )
        }
    }

    private static func isValidJSONDocument(_ raw: String) -> Bool {
        do {
            let parsed = try JSONSerialization.jsonObject(with: Data(raw.utf8))
            return !(parsed is NSNull) || raw.trimmingCharacters(in: .whitespacesAndNewlines) == "null"
        } catch {
            return false
        }
    }

    func decodeRemnantImages(_ raw: JSONValue?) -> [MessageAttachment] {
        guard let arr = raw?.arrayValue else { return [] }
        return arr.compactMap { item -> MessageAttachment? in
            guard let obj = item.objectValue else { return nil }
            let url = obj["url"]?.stringValue
            let ref = obj["ref"]?.stringValue
            let key = obj["key"]?.stringValue
            guard url != nil || ref != nil || key != nil else { return nil }
            return MessageAttachment(
                id: ref ?? key ?? url ?? UUID().uuidString,
                kind: "image",
                key: key,
                mimeType: obj["mime_type"]?.stringValue ?? "image/png",
                url: url,
                ref: ref
            )
        }
    }

    func decodePrompts(_ arr: [JSONValue]) -> [QuestionPrompt] {
        arr.compactMap { item -> QuestionPrompt? in
            guard let obj = item.objectValue else { return nil }
            let text = obj["text"]?.stringValue ?? obj["question"]?.stringValue ?? ""
            guard !text.isEmpty else { return nil }
            return QuestionPrompt(
                header: obj["header"]?.stringValue,
                text: text,
                options: decodeOptions(obj["options"]?.arrayValue ?? []),
                multiSelect: obj["multi_select"]?.boolValue ?? false
            )
        }
    }

    func decodeOptions(_ arr: [JSONValue]) -> [QuestionOption] {
        arr.compactMap { item -> QuestionOption? in
            guard let obj = item.objectValue,
                  let label = obj["label"]?.stringValue else { return nil }
            return QuestionOption(
                label: label,
                description: obj["description"]?.stringValue,
                preview: obj["preview"]?.stringValue
            )
        }
    }

    func extractDiffCounts(from display: [String: JSONValue]?) -> (added: Int?, removed: Int?) {
        guard let display else { return (nil, nil) }
        if let diff = display["diff"]?.objectValue {
            let added = diff["added"]?.intValue ?? diff["additions"]?.intValue
            let removed = diff["removed"]?.intValue ?? diff["deletions"]?.intValue
            if added != nil || removed != nil {
                return (added, removed)
            }
        }
        let added = display["added"]?.intValue ?? display["additions"]?.intValue
        let removed = display["removed"]?.intValue ?? display["deletions"]?.intValue
        return (added, removed)
    }

    func extractInboxText(_ raw: JSONValue?) -> String {
        guard let obj = raw?.objectValue else { return "" }
        if let text = obj["text"]?.stringValue {
            return text
        }
        if let content = obj["content"]?.stringValue {
            return content
        }
        if let parts = obj["parts"]?.arrayValue {
            return parts.compactMap { part in
                part.objectValue?["t"]?.stringValue == "text" ? part.objectValue?["text"]?.stringValue : nil
            }.joined(separator: "\n")
        }
        return ""
    }
}
