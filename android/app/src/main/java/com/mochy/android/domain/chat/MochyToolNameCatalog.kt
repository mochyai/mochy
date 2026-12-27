package com.mochy.android.domain.chat

import java.util.Locale
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.JsonObject

/**
 * All 28 canonical friendly tool categories aligned 1:1 with Web `toolCallFriendly.ts`,
 * plus [UNKNOWN] fallback for custom or unrecognized tools.
 */
enum class ToolCategory {
    TODO_WRITE,
    EXEC_COMMAND,
    WRITE_STDIN,
    READ_FILE,
    WRITE_FILE,
    EDIT_FILE,
    GREP,
    GLOB,
    LIST_DIR,
    CLOUD_TREE,
    WEB_FETCH,
    WEB_SEARCH,
    CLOUD_SYNC,
    MOVE_FILE,
    DELETE_FILE,
    GET_DOWNLOAD_URL,
    GET_OBJECT_INFO,
    DELETE_OBJECT,
    USE_ENVIRONMENT,
    QUERY_ENVIRONMENTS,
    PREVIEW_PORT,
    ACTIVATE_SKILL,
    TASK_STOP,
    ASK_USER,
    SUBAGENT,
    SESSION_TOOLS,
    MONITOR,
    IMAGE_GEN,
    UNKNOWN,
}

enum class FileToolKind {
    READ,
    WRITE,
    EDIT,
}

/**
 * Friendly Chinese tool card header descriptor shared by chat tool cards and Android 16 Live Updates.
 */
data class ToolDescriptor(
    val category: ToolCategory,
    val canonicalName: String,
    val verbLabel: String,
    val targetLabel: String,
    val iconKey: String,
    val scopeBadge: String? = null,
    val fileToolKind: FileToolKind? = null,
    val isSingleLineHeaderOnly: Boolean = false,
)

/**
 * Complete 28-category / 45+ alias friendly tool catalog producing Chinese verb titles,
 * target summaries, scope badges, and vector icon keys.
 */
object MochyToolNameCatalog {

    val canonicalCategories: List<ToolCategory> = ToolCategory.entries.filter { it != ToolCategory.UNKNOWN }

    fun normalizeToolName(rawName: String): String =
        rawName.trim()
            .replace(Regex("""[\s_-]+"""), "")
            .lowercase(Locale.ROOT)

    fun classify(rawName: String): ToolCategory = when (normalizeToolName(rawName)) {
        "todowrite", "updateplan" -> ToolCategory.TODO_WRITE
        "execcommand", "bash", "runcommand", "shell" -> ToolCategory.EXEC_COMMAND
        "writestdin" -> ToolCategory.WRITE_STDIN
        "read", "readfile" -> ToolCategory.READ_FILE
        "write", "writefile" -> ToolCategory.WRITE_FILE
        "edit", "editfile", "multiedit" -> ToolCategory.EDIT_FILE
        "grep" -> ToolCategory.GREP
        "glob" -> ToolCategory.GLOB
        "ls", "listdir", "listfiles", "listdirectory" -> ToolCategory.LIST_DIR
        "cloudtree", "cloudspacetree" -> ToolCategory.CLOUD_TREE
        "webfetch", "fetchurl" -> ToolCategory.WEB_FETCH
        "websearch", "searchweb" -> ToolCategory.WEB_SEARCH
        "cloudpull", "cloudpush", "copy", "cloudspacepull", "cloudspacepush", "cloudspacecopy" -> ToolCategory.CLOUD_SYNC
        "move", "movefile", "cloudspacemove" -> ToolCategory.MOVE_FILE
        "delete", "deletefile" -> ToolCategory.DELETE_FILE
        "getdownloadurl", "filedownloadlink", "cloudspacedownloadurl" -> ToolCategory.GET_DOWNLOAD_URL
        "getobjectinfo", "fileinfo", "cloudspaceinfo" -> ToolCategory.GET_OBJECT_INFO
        "deleteobject", "cloudspacedelete" -> ToolCategory.DELETE_OBJECT
        "useenvironment", "environment", "switchenvironment", "createenvironment" -> ToolCategory.USE_ENVIRONMENT
        "queryenvironments", "listenvironments" -> ToolCategory.QUERY_ENVIRONMENTS
        "preview", "exposeport" -> ToolCategory.PREVIEW_PORT
        "activateskill", "skill" -> ToolCategory.ACTIVATE_SKILL
        "taskstop", "stoptask" -> ToolCategory.TASK_STOP
        "askuserquestion", "askuser" -> ToolCategory.ASK_USER
        "agent", "subagent", "task", "invokesubagent" -> ToolCategory.SUBAGENT
        "listsessions", "readsession", "sendmessage" -> ToolCategory.SESSION_TOOLS
        "monitor", "monitorlist", "monitoroutput", "monitorcreate", "monitorcancel" -> ToolCategory.MONITOR
        "generateimage", "imagegen" -> ToolCategory.IMAGE_GEN
        else -> ToolCategory.UNKNOWN
    }

    fun describe(rawName: String, argumentsJson: String = ""): ToolDescriptor {
        val norm = normalizeToolName(rawName)
        val args = parseLooseJsonObject(argumentsJson)
        val category = resolveEnvironmentSubCategory(norm, args) ?: classify(rawName)

        return when (category) {
            ToolCategory.TODO_WRITE -> ToolDescriptor(
                category = category,
                canonicalName = "TodoWrite",
                verbLabel = "更新计划",
                targetLabel = "",
                iconKey = "ListChecks",
            )
            ToolCategory.EXEC_COMMAND -> ToolDescriptor(
                category = category,
                canonicalName = "exec_command",
                verbLabel = "运行命令",
                targetLabel = args.firstNonBlank("description", "command", "cmd"),
                iconKey = "Terminal",
            )
            ToolCategory.WRITE_STDIN -> MochyToolDescriptorFormatters.describeWriteStdin(args)
            ToolCategory.READ_FILE -> ToolDescriptor(
                category = category,
                canonicalName = "Read",
                verbLabel = "读取文件",
                targetLabel = displayFileName(args.firstNonBlank("file_path", "path", "Path")),
                iconKey = "FileText",
                fileToolKind = FileToolKind.READ,
            )
            ToolCategory.WRITE_FILE -> ToolDescriptor(
                category = category,
                canonicalName = "Write",
                verbLabel = "写入文件",
                targetLabel = displayFileName(args.firstNonBlank("file_path", "path", "Path")),
                iconKey = "FilePlus2",
                fileToolKind = FileToolKind.WRITE,
            )
            ToolCategory.EDIT_FILE -> ToolDescriptor(
                category = category,
                canonicalName = if (norm == "multiedit") "MultiEdit" else "Edit",
                verbLabel = "编辑文件",
                targetLabel = displayRelativePath(args.firstNonBlank("file_path", "path", "Path")),
                iconKey = "PencilLine",
                fileToolKind = FileToolKind.EDIT,
            )
            ToolCategory.GREP -> ToolDescriptor(
                category = category,
                canonicalName = "Grep",
                verbLabel = "搜索内容",
                targetLabel = args.firstNonBlank("pattern", "query"),
                iconKey = "Search",
            )
            ToolCategory.GLOB -> ToolDescriptor(
                category = category,
                canonicalName = "Glob",
                verbLabel = "查找文件",
                targetLabel = args.firstNonBlank("pattern"),
                iconKey = "FolderSearch",
            )
            ToolCategory.LIST_DIR -> ToolDescriptor(
                category = category,
                canonicalName = "LS",
                verbLabel = "列出目录",
                targetLabel = args.firstNonBlank("path", "dir"),
                iconKey = "FolderTree",
            )
            ToolCategory.CLOUD_TREE -> ToolDescriptor(
                category = category,
                canonicalName = "cloud_tree",
                verbLabel = "查看云端文件",
                targetLabel = args.firstNonBlank("path").ifEmpty { "/cloud" },
                iconKey = "FolderTree",
            )
            ToolCategory.WEB_FETCH -> ToolDescriptor(
                category = category,
                canonicalName = "WebFetch",
                verbLabel = "访问网页",
                targetLabel = MochyToolDescriptorFormatters.extractHostOrUrl(args.firstNonBlank("url")),
                iconKey = "Globe",
            )
            ToolCategory.WEB_SEARCH -> ToolDescriptor(
                category = category,
                canonicalName = "WebSearch",
                verbLabel = "搜索网页",
                targetLabel = args.firstNonBlank("query", "q"),
                iconKey = "Search",
            )
            else -> MochyToolDescriptorFormatters.describeExtended(category, rawName, norm, args)
        }
    }

    private fun resolveEnvironmentSubCategory(norm: String, args: JsonObject?): ToolCategory? {
        if (norm != "environment") return null
        return if (args.firstNonBlank("action") == "list") {
            ToolCategory.QUERY_ENVIRONMENTS
        } else {
            ToolCategory.USE_ENVIRONMENT
        }
    }

    internal fun parseLooseJsonObject(raw: String): JsonObject? {
        val trimmed = raw.trim()
        if (!trimmed.startsWith("{")) return null
        return try {
            AGUIEventCodec.json.parseToJsonElement(trimmed) as? JsonObject
        } catch (e: SerializationException) {
            null
        } catch (e: IllegalArgumentException) {
            null
        }
    }

    internal fun displayFileName(path: String): String =
        path.trim().trimEnd('/').substringAfterLast('/').ifEmpty { path.trim() }

    internal fun displayRelativePath(path: String): String =
        path.trim().removePrefix("space:/").removePrefix("cloud:/").removePrefix("./")
}

internal fun JsonObject?.firstNonBlank(vararg keys: String): String {
    if (this == null) return ""
    for (k in keys) {
        val v = str(k)?.trim()
        if (!v.isNullOrEmpty()) return v
    }
    return ""
}
