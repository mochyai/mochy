import Foundation

/// Canonical tool classification matching `web/src/features/chat/utils/toolCallFriendly.ts`.
public enum MochyToolKind: String, Sendable, Equatable {
    case todoWrite, command, writeStdin
    case fileRead, fileWrite, fileEdit
    case grep, glob, ls, cloudTree
    case webFetch, webSearch
    case fileTransfer, fileMove, fileDelete, downloadUrl, fileInfo
    case environmentSwitch, queryEnvironments
    case preview, activateSkill, taskStop
    case askUser, agent
    case listSessions, readSession, sendMessage
    case monitor, monitorList, monitorOutput
    case generateImage
    case raw
}

/// Single canonical tool name normalization & localized Chinese label catalog shared by
/// in-chat tool cards (`FriendlyToolCatalog`) and Live Activity (`MochyRunLiveActivity`).
public enum MochyToolNameCatalog {
    public static func normalize(_ raw: String) -> String {
        let trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: " ", with: "")
            .lowercased()
        let lastSegment = trimmed.split(separator: ".").last.map(String.init) ?? trimmed
        return lastSegment.replacingOccurrences(of: "-", with: "_")
    }

    public static func classify(normalized: String, action: String? = nil) -> MochyToolKind {
        switch normalized {
        case "todowrite", "todo_write", "update_plan", "write_todos", "todo": return .todoWrite
        case "exec_command", "bash", "shell", "run_command", "execute_command", "exec", "terminal", "command", "run_shell":
            return .command
        case "write_stdin": return .writeStdin
        case "read", "read_file", "view_file", "cat": return .fileRead
        case "write", "write_file", "create_file", "save_file": return .fileWrite
        case "edit", "edit_file", "multiedit", "multi_edit", "str_replace", "replace_file", "patch", "apply_patch":
            return .fileEdit
        case "grep", "search", "ripgrep", "search_content", "grep_search", "text_search": return .grep
        case "glob", "find", "find_files", "find_by_name", "file_search": return .glob
        case "ls", "list_dir", "list_directory", "list_files", "dir": return .ls
        case "cloud_tree": return .cloudTree
        case "webfetch", "web_fetch", "fetch_url", "fetch", "read_url": return .webFetch
        case "websearch", "web_search", "search_web": return .webSearch
        case "cloud_pull", "cloud_push", "copy", "copy_file": return .fileTransfer
        case "move", "move_file", "rename_file", "mv": return .fileMove
        case "delete", "delete_file", "delete_object", "remove_file", "rm": return .fileDelete
        case "get_download_url", "file_download_link": return .downloadUrl
        case "get_object_info", "file_info": return .fileInfo
        case "use_environment": return .environmentSwitch
        case "query_environments": return .queryEnvironments
        case "environment":
            return action?.lowercased() == "list" ? .queryEnvironments : .environmentSwitch
        case "preview": return .preview
        case "activate_skill": return .activateSkill
        case "taskstop", "task_stop": return .taskStop
        case "askuserquestion", "ask_user_question", "ask_user": return .askUser
        case "agent", "task", "subagent", "spawn_agent", "delegate": return .agent
        case "listsessions", "list_sessions": return .listSessions
        case "readsession", "read_session": return .readSession
        case "sendmessage", "send_message": return .sendMessage
        case "monitor": return .monitor
        case "monitorlist", "monitor_list": return .monitorList
        case "monitoroutput", "monitor_output": return .monitorOutput
        case "generate_image", "image_gen", "create_image": return .generateImage
        default: return .raw
        }
    }

    public static func displayName(for rawToolName: String) -> String {
        let trimmed = rawToolName.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !trimmed.isEmpty else { return trimmed }
        let normalized = normalize(trimmed)
        let kind = classify(normalized: normalized)
        return displayName(for: kind, normalized: normalized, fallback: trimmed)
    }

    public static func displayName(
        for kind: MochyToolKind,
        normalized: String,
        fallback: String,
        action: String? = nil,
        hasSignalOrStop: Bool = false,
        hasChars: Bool = false,
        isDir: Bool = false,
        hasSession: Bool = false
    ) -> String {
        switch kind {
        case .todoWrite: return "更新计划"
        case .command: return "运行命令"
        case .writeStdin:
            if hasSignalOrStop { return "停止后台命令" }
            return hasChars ? "向后台命令输入" : "查看后台命令输出"
        case .fileRead: return "读取文件"
        case .fileWrite: return "写入文件"
        case .fileEdit: return "编辑文件"
        case .grep: return "搜索内容"
        case .glob: return "查找文件"
        case .ls: return "列出目录"
        case .cloudTree: return "查看云端文件"
        case .webFetch: return "访问网页"
        case .webSearch: return "搜索网页"
        case .fileTransfer:
            if normalized == "cloud_pull" { return "拉取云端文件" }
            if normalized == "cloud_push" { return "推送到云端" }
            return "复制文件"
        case .fileMove: return isDir ? "移动目录" : "移动文件"
        case .fileDelete:
            if normalized == "delete_object" { return "删除云端文件" }
            return isDir ? "删除目录" : "删除文件"
        case .downloadUrl: return "生成下载链接"
        case .fileInfo: return normalized == "get_object_info" ? "查看云端文件信息" : "查看文件信息"
        case .environmentSwitch: return action?.lowercased() == "create" ? "新建临时环境" : "切换环境"
        case .queryEnvironments: return "查看环境"
        case .preview: return "预览"
        case .activateSkill: return "启用技能"
        case .taskStop: return "停止后台任务"
        case .askUser: return "向你提问"
        case .agent: return hasSession ? "发消息" : "子 Agent"
        case .listSessions: return "列出会话"
        case .readSession: return "读取会话"
        case .sendMessage: return "发送消息"
        case .monitor: return "创建 Monitor"
        case .monitorList: return "查看 Monitor"
        case .monitorOutput: return "查看 Monitor 输出"
        case .generateImage: return "生成图片"
        case .raw: return fallback
        }
    }
}
