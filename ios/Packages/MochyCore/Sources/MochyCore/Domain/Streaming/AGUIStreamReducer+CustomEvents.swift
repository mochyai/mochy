import Foundation

extension AGUIStreamReducer {
    // MARK: - Custom Events

    mutating func applyCustom(name: String, value: JSONValue) {
        let obj = value.objectValue ?? [:]

        switch name {
        case "round_remnant":
            applyRoundRemnant(obj)

        case "round_discard":
            let messageId = obj["message_id"]?.stringValue ?? ""
            let preserved = obj["preserved"]?.boolValue ?? false
            guard let idx = indexOfMessage(id: messageId) else { return }
            if preserved {
                messages[idx].isSuperseded = true
                messages[idx].isIncomplete = true
                messages[idx].isStreaming = false
                messages[idx].isReasoningStreaming = false
                messages[idx].trouble = nil
                for i in messages[idx].toolCalls.indices {
                    if messages[idx].toolCalls[i].status == .running {
                        messages[idx].toolCalls[i].status = .notExecuted
                    }
                }
            } else {
                messages.remove(at: idx)
            }

        case "run_retry":
            let attempt = obj["attempt"]?.intValue
            let maxRetries = obj["max_retries"]?.intValue
            let channel = obj["channel"]?.stringValue
            let providerId = obj["provider_id"]?.stringValue
            let switchable = obj["switchable"]?.boolValue ?? false
            let errorDetail = obj["error"]?.stringValue ?? obj["reason"]?.stringValue ?? ""
            let delayMs = obj["delay_ms"]?.int64Value
            let title: String
            if let attempt, let maxRetries, maxRetries > 0 {
                title = "正在重试（第 \(attempt)/\(maxRetries) 次）"
            } else if let attempt {
                title = "正在重试（第 \(attempt) 次）"
            } else {
                title = "正在重试"
            }
            let trouble = RunTroubleState(
                kind: .retrying,
                title: title,
                detail: errorDetail,
                channel: channel,
                providerId: providerId,
                attempt: attempt,
                maxRetries: maxRetries,
                switchable: switchable,
                delayMs: delayMs
            )
            latestTrouble = trouble
            if let idx = lastAssistantIndex() {
                messages[idx].trouble = trouble
            }

        case "provider_fallback":
            let fromName = obj["from_provider_name"]?.stringValue ?? obj["from_provider_id"]?.stringValue ?? "原渠道"
            let toName = obj["to_provider_name"]?.stringValue ?? obj["to_provider_id"]?.stringValue ?? "备用渠道"
            let toId = obj["to_provider_id"]?.stringValue
            let errorDetail = obj["error"]?.stringValue ?? ""
            let trouble = RunTroubleState(
                kind: .fallback,
                title: "已从 \(fromName) 切换到 \(toName)",
                detail: errorDetail,
                channel: toName,
                providerId: toId,
                switchable: false
            )
            latestTrouble = trouble
            if let idx = lastAssistantIndex() {
                messages[idx].trouble = trouble
            }

        case "message_usage", "usage":
            let usageObj = obj["usage"]?.objectValue ?? obj
            let usage = decodeUsage(usageObj)
            let targetId = obj["message_id"]?.stringValue
            if let targetId, let idx = indexOfMessage(id: targetId) {
                messages[idx].usage = usage
            } else if let idx = lastAssistantIndex() {
                messages[idx].usage = usage
            }

        case "reasoning_duration":
            guard let duration = obj["duration_ms"]?.int64Value else { return }
            let targetId = obj["message_id"]?.stringValue
            if let targetId, let idx = indexOfMessage(id: targetId) {
                messages[idx].reasoningDurationMs = duration
            } else if let idx = lastAssistantIndex() {
                messages[idx].reasoningDurationMs = duration
            }

        case "image_content":
            let msgId = obj["message_id"]?.stringValue ?? obj["messageId"]?.stringValue ?? lastAssistantMessageID()
            guard let msgId else { return }
            let idx = ensureAssistantMessage(id: msgId)
            let attachment = MessageAttachment(
                id: obj["ref"]?.stringValue ?? obj["key"]?.stringValue ?? UUID().uuidString,
                kind: "image",
                key: obj["key"]?.stringValue,
                mimeType: obj["mime_type"]?.stringValue ?? obj["mime"]?.stringValue ?? "image/png",
                url: obj["url"]?.stringValue,
                ref: obj["ref"]?.stringValue
            )
            messages[idx].attachments.append(attachment)

        case "ask_user_question", "question_pending":
            applyQuestionEvent(obj)

        case "inbox_delivered":
            if let itemId = obj["item"]?.stringValue {
                deliveredInboxIDs.insert(itemId)
            }
            if let kind = obj["kind"]?.stringValue, kind == "user_message" {
                let msgId = obj["message_id"]?.stringValue ?? "inbox-\(obj["item"]?.stringValue ?? UUID().uuidString)"
                if !messages.contains(where: { $0.id == msgId }) {
                    let text = extractInboxText(obj["message"])
                    messages.append(
                        ChatMessageItem(
                            id: msgId,
                            role: .user,
                            content: text
                        )
                    )
                }
            }

        case "inbox_withdrawn":
            if let items = value.arrayValue {
                for item in items {
                    if let id = item.objectValue?["item"]?.stringValue {
                        withdrawnInboxIDs.insert(id)
                    }
                }
            }

        case "machine_mount":
            if let mid = obj["machine_id"]?.stringValue, !mid.isEmpty {
                latestEnvironmentFocus = .machine(mid)
                environmentFocusSeq &+= 1
            }

        case "replay_end":
            isReplaying = false

        case "stream_reset":
            needsStreamReset = true

        default:
            break
        }
    }

    mutating func applyRoundRemnant(_ obj: [String: JSONValue]) {
        let keepId = obj["keep_id"]?.stringValue ?? ""
        let remnantId = obj["remnant_id"]?.stringValue ?? ""

        // Remove any prior unsplit versions of keepId or remnantId before inserting canonical split.
        messages.removeAll(where: { $0.id == keepId || $0.id == remnantId })

        let remnantText = obj["remnant_text"]?.stringValue ?? ""
        let remnantReasoning = obj["remnant_reasoning"]?.stringValue ?? ""
        let remnantCalls = decodeRemnantCalls(obj["remnant_calls"], status: .notExecuted)
        let remnantImages = decodeRemnantImages(obj["remnant_images"])

        if !remnantId.isEmpty && (!remnantText.isEmpty || !remnantReasoning.isEmpty || !remnantCalls.isEmpty || !remnantImages.isEmpty) {
            let remnantMsg = ChatMessageItem(
                id: remnantId,
                role: .assistant,
                content: remnantText,
                reasoning: remnantReasoning,
                isReasoningStreaming: false,
                attachments: remnantImages,
                toolCalls: remnantCalls,
                isStreaming: false,
                isIncomplete: true,
                isSuperseded: true,
                senderName: runInfo?.agentName,
                senderModel: runInfo?.model,
                senderMode: runInfo?.mode,
                senderAgentId: runInfo?.agentId
            )
            messages.append(remnantMsg)
        }

        let keepText = obj["keep_text"]?.stringValue ?? ""
        let keepReasoning = obj["keep_reasoning"]?.stringValue ?? ""
        let keepReasoningMs = obj["keep_reasoning_ms"]?.int64Value
        let keepUsage = obj["keep_usage"]?.objectValue.map(decodeUsage)
        let keepCalls = decodeRemnantCalls(obj["keep_calls"], status: .running)
        let keepImages = decodeRemnantImages(obj["keep_images"])

        if !keepId.isEmpty && (!keepText.isEmpty || !keepReasoning.isEmpty || !keepCalls.isEmpty || !keepImages.isEmpty) {
            let keepMsg = ChatMessageItem(
                id: keepId,
                role: .assistant,
                content: keepText,
                reasoning: keepReasoning,
                isReasoningStreaming: false,
                reasoningDurationMs: keepReasoningMs,
                attachments: keepImages,
                toolCalls: keepCalls,
                usage: keepUsage,
                isStreaming: false,
                isIncomplete: false,
                isSuperseded: false,
                senderName: runInfo?.agentName,
                senderModel: runInfo?.model,
                senderMode: runInfo?.mode,
                senderAgentId: runInfo?.agentId
            )
            for call in keepCalls {
                toolCallToMessageID[call.id] = keepId
            }
            messages.append(keepMsg)
        }
    }

    mutating func applyQuestionEvent(_ obj: [String: JSONValue]) {
        let toolCallId = obj["tool_call_id"]?.stringValue ?? ""
        let questionId = obj["question_id"]?.stringValue ?? obj["id"]?.stringValue ?? toolCallId
        let status = obj["status"]?.stringValue ?? "pending"

        if status != "pending" {
            pendingQuestions.removeAll(where: { $0.id == questionId || (!toolCallId.isEmpty && $0.toolCallId == toolCallId) })
            return
        }

        var prompts: [QuestionPrompt] = []
        var subject: ApprovalSubject?
        var kind = obj["kind"]?.stringValue ?? "question"

        if let promptObj = obj["prompt"]?.objectValue {
            if let rawQuestions = promptObj["questions"]?.arrayValue ?? promptObj["prompts"]?.arrayValue {
                prompts = decodePrompts(rawQuestions)
            } else if let text = promptObj["text"]?.stringValue ?? promptObj["question"]?.stringValue {
                let options = decodeOptions(promptObj["options"]?.arrayValue ?? [])
                prompts = [QuestionPrompt(
                    header: promptObj["header"]?.stringValue,
                    text: text,
                    options: options,
                    multiSelect: promptObj["multi_select"]?.boolValue ?? false
                )]
            }
            if let subjObj = promptObj["subject"]?.objectValue {
                kind = "approval"
                subject = ApprovalSubject(
                    kind: subjObj["kind"]?.stringValue ?? "mount_machine",
                    target: subjObj["target"]?.stringValue ?? "",
                    scope: subjObj["scope"]?.stringValue,
                    label: subjObj["label"]?.stringValue
                )
            }
        }
        if let topPrompts = obj["prompts"]?.arrayValue, prompts.isEmpty {
            prompts = decodePrompts(topPrompts)
        }

        let item = PendingQuestionItem(
            id: questionId,
            branchId: runInfo?.sessionId ?? "",
            rootBranchId: runInfo?.sessionId ?? "",
            runId: runInfo?.runId ?? "",
            rootRunId: runInfo?.runId ?? "",
            toolCallId: toolCallId,
            kind: kind,
            status: status,
            prompts: prompts,
            subject: subject,
            engaged: obj["engaged"]?.boolValue ?? false,
            expiresInMs: obj["expires_in_ms"]?.int64Value,
            timeoutMs: obj["timeout_ms"]?.int64Value ?? 0
        )

        if let idx = pendingQuestions.firstIndex(where: { $0.id == questionId || (!toolCallId.isEmpty && $0.toolCallId == toolCallId) }) {
            pendingQuestions[idx] = item
        } else {
            pendingQuestions.append(item)
        }
    }
}
