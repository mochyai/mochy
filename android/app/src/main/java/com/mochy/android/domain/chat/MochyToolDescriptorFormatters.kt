package com.mochy.android.domain.chat

import java.net.URI
import java.net.URISyntaxException
import kotlinx.serialization.json.JsonObject

/**
 * Extended descriptor formatters for cloud transfer, environment, session, monitor, subagent,
 * and image generation categories inside [MochyToolNameCatalog].
 */
internal object MochyToolDescriptorFormatters {

    fun describeWriteStdin(args: JsonObject?): ToolDescriptor {
        val kill = args?.bool("kill") == true || args?.bool("terminate") == true
        val chars = args.firstNonBlank("chars", "input")
        val verb = when {
            kill -> "停止后台命令"
            chars.isNotEmpty() -> "向后台命令输入"
            else -> "查看后台命令输出"
        }
        return ToolDescriptor(
            category = ToolCategory.WRITE_STDIN,
            canonicalName = "write_stdin",
            verbLabel = verb,
            targetLabel = args.firstNonBlank("session_id", "sessionId").take(8),
            iconKey = if (kill) "Square" else "Keyboard",
        )
    }

    fun describeExtended(
        category: ToolCategory,
        rawName: String,
        norm: String,
        args: JsonObject?,
    ): ToolDescriptor = when (category) {
        ToolCategory.CLOUD_SYNC -> describeCloudSync(norm, args)

        ToolCategory.MOVE_FILE -> {
            val src = args.firstNonBlank("source", "src", "from")
            val dst = args.firstNonBlank("target", "dest", "to")
            val isDir = args?.bool("is_dir") == true
            ToolDescriptor(
                category = category,
                canonicalName = "move",
                verbLabel = if (isDir) "移动目录" else "移动文件",
                targetLabel = formatArrowTarget(src, dst),
                iconKey = "ArrowRight",
                scopeBadge = inferScopeBadge(src.ifEmpty { dst }),
            )
        }

        ToolCategory.DELETE_FILE -> {
            val p = args.firstNonBlank("path", "target")
            val isDir = args?.bool("is_dir") == true
            ToolDescriptor(
                category = category,
                canonicalName = "delete",
                verbLabel = if (isDir) "删除目录" else "删除文件",
                targetLabel = MochyToolNameCatalog.displayRelativePath(p),
                iconKey = "Trash2",
                scopeBadge = inferScopeBadge(p),
                isSingleLineHeaderOnly = true,
            )
        }

        ToolCategory.GET_DOWNLOAD_URL -> {
            val p = args.firstNonBlank("path")
            ToolDescriptor(
                category = category,
                canonicalName = "get_download_url",
                verbLabel = "生成下载链接",
                targetLabel = MochyToolNameCatalog.displayRelativePath(p),
                iconKey = "Link",
                scopeBadge = inferScopeBadge(p),
            )
        }

        ToolCategory.GET_OBJECT_INFO -> {
            val p = args.firstNonBlank("path")
            val isCloud = norm != "fileinfo"
            ToolDescriptor(
                category = category,
                canonicalName = "get_object_info",
                verbLabel = if (isCloud) "查看云端文件信息" else "查看文件信息",
                targetLabel = MochyToolNameCatalog.displayRelativePath(p),
                iconKey = "Cloud",
                scopeBadge = inferScopeBadge(p),
            )
        }

        ToolCategory.DELETE_OBJECT -> {
            val p = args.firstNonBlank("path")
            ToolDescriptor(
                category = category,
                canonicalName = "delete_object",
                verbLabel = "删除云端文件",
                targetLabel = MochyToolNameCatalog.displayRelativePath(p),
                iconKey = "Trash2",
                scopeBadge = inferScopeBadge(p),
                isSingleLineHeaderOnly = true,
            )
        }

        ToolCategory.USE_ENVIRONMENT -> {
            val action = args.firstNonBlank("action")
            val envId = args.firstNonBlank("environment_id", "id", "target")
            val creating = norm == "createenvironment" || action == "create"
            val icon = if (envId.startsWith("m-")) "Laptop" else "Server"
            ToolDescriptor(
                category = category,
                canonicalName = "use_environment",
                verbLabel = if (creating) "新建临时环境" else "切换环境",
                targetLabel = args.firstNonBlank("name", "environment_id", "id"),
                iconKey = icon,
            )
        }

        ToolCategory.QUERY_ENVIRONMENTS -> ToolDescriptor(
            category = category,
            canonicalName = "query_environments",
            verbLabel = "查看环境",
            targetLabel = args.firstNonBlank("environment_id", "id").ifEmpty { "全部会话" },
            iconKey = "Layers",
        )

        ToolCategory.PREVIEW_PORT -> {
            val port = args?.long("port")?.let { ":$it" }.orEmpty()
            ToolDescriptor(
                category = category,
                canonicalName = "preview",
                verbLabel = "预览",
                targetLabel = args.firstNonBlank("title").ifEmpty { port },
                iconKey = "Globe",
            )
        }

        ToolCategory.ACTIVATE_SKILL -> ToolDescriptor(
            category = category,
            canonicalName = "activate_skill",
            verbLabel = "启用技能",
            targetLabel = args.firstNonBlank("name", "skill"),
            iconKey = "Zap",
        )

        ToolCategory.TASK_STOP -> ToolDescriptor(
            category = category,
            canonicalName = "TaskStop",
            verbLabel = "停止后台任务",
            targetLabel = args.firstNonBlank("task_id", "taskId", "id").take(8),
            iconKey = "Square",
        )

        ToolCategory.ASK_USER -> ToolDescriptor(
            category = category,
            canonicalName = "AskUserQuestion",
            verbLabel = "向你提问",
            targetLabel = args.firstNonBlank("question", "prompt"),
            iconKey = "MessageQuestion",
        )

        ToolCategory.SUBAGENT -> {
            val hasSession = args.firstNonBlank("session_id", "sessionId").isNotEmpty()
            ToolDescriptor(
                category = category,
                canonicalName = "Agent",
                verbLabel = if (hasSession) "发消息" else "子 Agent",
                targetLabel = args.firstNonBlank("description", "prompt", "task"),
                iconKey = "AgentSymbol",
            )
        }

        ToolCategory.SESSION_TOOLS -> describeSessionTool(norm, args)
        ToolCategory.MONITOR -> describeMonitorTool(norm, args)

        ToolCategory.IMAGE_GEN -> ToolDescriptor(
            category = category,
            canonicalName = "generate_image",
            verbLabel = "生成图片",
            targetLabel = args.firstNonBlank("model", "prompt"),
            iconKey = "Image",
        )

        else -> ToolDescriptor(
            category = ToolCategory.UNKNOWN,
            canonicalName = rawName.trim(),
            verbLabel = rawName.trim().ifEmpty { "调用工具" },
            targetLabel = args.firstNonBlank("path", "query", "name", "id"),
            iconKey = "Code2",
        )
    }

    private fun describeCloudSync(norm: String, args: JsonObject?): ToolDescriptor {
        val src = args.firstNonBlank("source", "src", "path")
        val dst = args.firstNonBlank("target", "dest")
        return when {
            norm.contains("push") -> ToolDescriptor(
                category = ToolCategory.CLOUD_SYNC,
                canonicalName = "cloud_push",
                verbLabel = "推送到云端",
                targetLabel = MochyToolNameCatalog.displayRelativePath(src.ifEmpty { dst }),
                iconKey = "CloudUpload",
                scopeBadge = inferScopeBadge(dst.ifEmpty { src }),
            )
            norm.contains("copy") -> ToolDescriptor(
                category = ToolCategory.CLOUD_SYNC,
                canonicalName = "copy",
                verbLabel = "复制文件",
                targetLabel = formatArrowTarget(src, dst),
                iconKey = "Copy",
                scopeBadge = inferScopeBadge(src.ifEmpty { dst }),
            )
            else -> ToolDescriptor(
                category = ToolCategory.CLOUD_SYNC,
                canonicalName = "cloud_pull",
                verbLabel = "拉取云端文件",
                targetLabel = MochyToolNameCatalog.displayRelativePath(src),
                iconKey = "CloudDownload",
                scopeBadge = inferScopeBadge(src),
            )
        }
    }

    private fun describeSessionTool(norm: String, args: JsonObject?): ToolDescriptor = when (norm) {
        "listsessions" -> ToolDescriptor(ToolCategory.SESSION_TOOLS, "ListSessions", "列出会话", "", "LayoutList")
        "readsession" -> ToolDescriptor(
            ToolCategory.SESSION_TOOLS,
            "ReadSession",
            "读取会话",
            args.firstNonBlank("session_id", "id"),
            "BookOpenText",
        )
        else -> ToolDescriptor(
            ToolCategory.SESSION_TOOLS,
            "SendMessage",
            "发送消息",
            args.firstNonBlank("to", "target", "session_id").let { if (it.isNotEmpty()) "@$it" else "" },
            "MessageSquare",
        )
    }

    private fun describeMonitorTool(norm: String, args: JsonObject?): ToolDescriptor = when (norm) {
        "monitorlist" -> ToolDescriptor(ToolCategory.MONITOR, "MonitorList", "查看 Monitor", "", "Eye")
        "monitoroutput" -> ToolDescriptor(
            ToolCategory.MONITOR,
            "MonitorOutput",
            "查看 Monitor 输出",
            args.firstNonBlank("monitor_id", "id"),
            "Eye",
        )
        else -> ToolDescriptor(
            ToolCategory.MONITOR,
            "Monitor",
            "创建 Monitor",
            args.firstNonBlank("description", "task", "id"),
            "Eye",
        )
    }

    private fun formatArrowTarget(src: String, dst: String): String = when {
        src.isNotEmpty() && dst.isNotEmpty() ->
            "${MochyToolNameCatalog.displayRelativePath(src)} → ${MochyToolNameCatalog.displayRelativePath(dst)}"
        src.isNotEmpty() -> MochyToolNameCatalog.displayRelativePath(src)
        else -> MochyToolNameCatalog.displayRelativePath(dst)
    }

    private fun inferScopeBadge(path: String): String? = when {
        path.startsWith("space:/") || path.startsWith("cloud:/") -> "文件空间"
        path.startsWith("attachment:/") -> "会话附件"
        else -> null
    }

    fun extractHostOrUrl(rawUrl: String): String {
        if (rawUrl.isEmpty()) return ""
        return try {
            URI(rawUrl).host?.takeIf { it.isNotEmpty() } ?: rawUrl
        } catch (e: URISyntaxException) {
            rawUrl
        }
    }
}
