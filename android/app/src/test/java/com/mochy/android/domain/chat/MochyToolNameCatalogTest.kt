package com.mochy.android.domain.chat

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class MochyToolNameCatalogTest {

    @Test
    fun allTwentyEightCanonicalToolCategoriesAndAliasesResolveToFriendlyChineseDescriptors() {
        assertEquals(28, MochyToolNameCatalog.canonicalCategories.size)

        val samples = listOf(
            Triple("TodoWrite", """{}""", ToolCategory.TODO_WRITE to "更新计划"),
            Triple("update_plan", """{}""", ToolCategory.TODO_WRITE to "更新计划"),
            Triple("run_command", """{"description":"Run unit tests","command":"make test"}""", ToolCategory.EXEC_COMMAND to "运行命令"),
            Triple("Bash", """{"command":"ls -la"}""", ToolCategory.EXEC_COMMAND to "运行命令"),
            Triple("write_stdin", """{"session_id":"1234567890","chars":"y\n"}""", ToolCategory.WRITE_STDIN to "向后台命令输入"),
            Triple("write_stdin", """{"session_id":"1234567890","kill":true}""", ToolCategory.WRITE_STDIN to "停止后台命令"),
            Triple("read_file", """{"file_path":"src/App.kt"}""", ToolCategory.READ_FILE to "读取文件"),
            Triple("write_file", """{"file_path":"src/New.kt","content":"class New"}""", ToolCategory.WRITE_FILE to "写入文件"),
            Triple("MultiEdit", """{"file_path":"src/App.kt"}""", ToolCategory.EDIT_FILE to "编辑文件"),
            Triple("grep", """{"pattern":"ServerIdentityScope"}""", ToolCategory.GREP to "搜索内容"),
            Triple("Glob", """{"pattern":"**/*.kt"}""", ToolCategory.GLOB to "查找文件"),
            Triple("LS", """{"path":"android/app"}""", ToolCategory.LIST_DIR to "列出目录"),
            Triple("cloud_tree", """{"path":"/Projects"}""", ToolCategory.CLOUD_TREE to "查看云端文件"),
            Triple("web_fetch", """{"url":"https://docs.mochy.example.com/guide"}""", ToolCategory.WEB_FETCH to "访问网页"),
            Triple("web_search", """{"query":"kotlin 2.1 serialization"}""", ToolCategory.WEB_SEARCH to "搜索网页"),
            Triple("cloud_pull", """{"source":"space:/Documents/spec.md"}""", ToolCategory.CLOUD_SYNC to "拉取云端文件"),
            Triple("cloud_push", """{"source":"out.pdf","target":"space:/Documents/out.pdf"}""", ToolCategory.CLOUD_SYNC to "推送到云端"),
            Triple("move", """{"source":"space:/a.txt","target":"space:/b.txt"}""", ToolCategory.MOVE_FILE to "移动文件"),
            Triple("delete_file", """{"path":"tmp/cache.bin"}""", ToolCategory.DELETE_FILE to "删除文件"),
            Triple("get_download_url", """{"path":"space:/Pictures/cat.png"}""", ToolCategory.GET_DOWNLOAD_URL to "生成下载链接"),
            Triple("get_object_info", """{"path":"space:/Pictures/cat.png"}""", ToolCategory.GET_OBJECT_INFO to "查看云端文件信息"),
            Triple("delete_object", """{"path":"space:/Pictures/old.png"}""", ToolCategory.DELETE_OBJECT to "删除云端文件"),
            Triple("use_environment", """{"id":"m-macbook","name":"MacBook Pro"}""", ToolCategory.USE_ENVIRONMENT to "切换环境"),
            Triple("query_environments", """{}""", ToolCategory.QUERY_ENVIRONMENTS to "查看环境"),
            Triple("preview", """{"port":5173,"title":"Vite Dev"}""", ToolCategory.PREVIEW_PORT to "预览"),
            Triple("activate_skill", """{"name":"android-arch"}""", ToolCategory.ACTIVATE_SKILL to "启用技能"),
            Triple("TaskStop", """{"task_id":"task-99887766"}""", ToolCategory.TASK_STOP to "停止后台任务"),
            Triple("AskUserQuestion", """{"question":"Choose deployment target"}""", ToolCategory.ASK_USER to "向你提问"),
            Triple("invoke_subagent", """{"description":"Verify L0 tests"}""", ToolCategory.SUBAGENT to "子 Agent"),
            Triple("Agent", """{"session_id":"br-sub","prompt":"Continue"}""", ToolCategory.SUBAGENT to "发消息"),
            Triple("ListSessions", """{}""", ToolCategory.SESSION_TOOLS to "列出会话"),
            Triple("ReadSession", """{"session_id":"br-42"}""", ToolCategory.SESSION_TOOLS to "读取会话"),
            Triple("SendMessage", """{"to":"verifier"}""", ToolCategory.SESSION_TOOLS to "发送消息"),
            Triple("Monitor", """{"description":"CI status"}""", ToolCategory.MONITOR to "创建 Monitor"),
            Triple("MonitorList", """{}""", ToolCategory.MONITOR to "查看 Monitor"),
            Triple("MonitorOutput", """{"id":"mon-1"}""", ToolCategory.MONITOR to "查看 Monitor 输出"),
            Triple("image_gen", """{"prompt":"Mochy glass island"}""", ToolCategory.IMAGE_GEN to "生成图片"),
        )

        val coveredCategories = HashSet<ToolCategory>()
        for ((rawName, argsJson, expected) in samples) {
            val desc = MochyToolNameCatalog.describe(rawName, argsJson)
            assertEquals("Mismatch for $rawName", expected.first, desc.category)
            assertEquals("Verb mismatch for $rawName", expected.second, desc.verbLabel)
            assertTrue("Empty iconKey for $rawName", desc.iconKey.isNotEmpty())
            coveredCategories.add(desc.category)
        }
        assertEquals(MochyToolNameCatalog.canonicalCategories.toSet(), coveredCategories)

        val laptopSwitch = MochyToolNameCatalog.describe("use_environment", """{"id":"m-studio"}""")
        assertEquals("Laptop", laptopSwitch.iconKey)
        val cloudPull = MochyToolNameCatalog.describe("cloud_pull", """{"source":"space:/Documents/a.md"}""")
        assertEquals("文件空间", cloudPull.scopeBadge)
    }

    @Test
    fun consecutiveSameKindFileToolsCoalesceAndComputeTrimmedDiffLineCounts() {
        val tools = listOf(
            MessagePart.ToolUse(
                toolCallId = "tc-1",
                toolName = "edit_file",
                argumentsJson = """{"file_path":"src/A.kt","old_string":"val a = 1\nval b = 2\nval c = 3\n","new_string":"val a = 1\nval b = 20\nval b2 = 21\nval c = 3\n"}""",
                status = ToolCallStatus.SUCCEEDED,
            ),
            MessagePart.ToolUse(
                toolCallId = "tc-2",
                toolName = "MultiEdit",
                argumentsJson = """{"file_path":"src/B.kt","edits":[{"old_string":"fun old() {}\n","new_string":"fun updated() {\n    println(1)\n}\n"}]}""",
                status = ToolCallStatus.RUNNING,
            ),
            MessagePart.ToolUse(
                toolCallId = "tc-3",
                toolName = "bash",
                argumentsJson = """{"command":"./gradlew test"}""",
                status = ToolCallStatus.SUCCEEDED,
            ),
            MessagePart.ToolUse(
                toolCallId = "tc-4",
                toolName = "write_file",
                argumentsJson = """{"file_path":"src/C.kt","content":"line1\nline2\nline3\n"}""",
                status = ToolCallStatus.SUCCEEDED,
            ),
        )

        val slots = ToolFileGroupCoalescer.coalesceToolParts(tools)
        assertEquals(3, slots.size)

        val editGroup = slots[0] as TranscriptToolSlot.CoalescedFileGroup
        assertEquals(FileToolKind.EDIT, editGroup.kind)
        assertEquals("编辑文件", editGroup.groupTitle)
        assertEquals(ToolCallStatus.RUNNING, editGroup.groupStatus)
        assertEquals(2, editGroup.members.size)
        // First edit: +2 / -1 (context lines `val a = 1` and `val c = 3` are stripped from +/- counts).
        assertEquals(2, editGroup.members[0].addedLines)
        assertEquals(1, editGroup.members[0].removedLines)
        assertEquals(1, editGroup.members[0].hunks.single().beforeContext.size)
        assertEquals(1, editGroup.members[0].hunks.single().afterContext.size)
        // Second edit: +3 / -1 -> total +5 / -2.
        assertEquals(5, editGroup.totalAddedLines)
        assertEquals(2, editGroup.totalRemovedLines)

        val singleBash = slots[1] as TranscriptToolSlot.SingleTool
        assertEquals(ToolCategory.EXEC_COMMAND, singleBash.descriptor.category)

        val singleWrite = slots[2] as TranscriptToolSlot.SingleTool
        assertEquals(3, singleWrite.fileSummary?.addedLines)

        val patchStats = ToolFileGroupCoalescer.countUnifiedDiffLines(
            """
            --- a/src/Foo.kt
            +++ b/src/Foo.kt
            @@ -10,3 +10,4 @@
             val keep = true
            -val old = 1
            +val next = 2
            +val extra = 3
            """.trimIndent(),
        )
        assertEquals(DiffLineStats(addedLines = 2, removedLines = 1), patchStats)
    }
}
