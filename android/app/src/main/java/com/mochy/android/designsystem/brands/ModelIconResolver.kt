package com.mochy.android.designsystem.brands

/**
 * Deterministic model and provider brand resolution ported from
 * `web/src/shared/utils/modelIcons.ts` and `web/src/components/settings/ui/ChannelAvatar.vue`.
 *
 * - [resolveModel] splits on non-ASCII-alphanumeric boundaries, strips trailing version numbers
 *   from each token's leading ASCII letter family (`qwen3 -> qwen`, `gpt4o -> gpt`, `o3 -> o`),
 *   and falls back to Chinese vendor substrings while preserving Web negative assertions
 *   (`gemma3:27b -> null`, `google/imagen-4 -> null`, `ollama -> null`, `x.ai -> null`).
 * - [ChannelIconResolver.resolve] maps official channels (`MOCHY`) and known channel presets
 *   (`OPENROUTER`, `AIHUBMIX`, `SILICONFLOW`, `BAILIAN`, `XAI`, etc.).
 * - [resolve] combines all 18 vendor model/channel slug patterns plus `null` unknown fallback.
 */
object ModelIconResolver {
    private val modelFamilyMap: Map<String, ModelVendor> = mapOf(
        "gpt" to ModelVendor.GPT,
        "openai" to ModelVendor.GPT,
        "chatgpt" to ModelVendor.GPT,
        "davinci" to ModelVendor.GPT,
        "o" to ModelVendor.GPT,
        "claude" to ModelVendor.CLAUDE,
        "anthropic" to ModelVendor.CLAUDE,
        "opus" to ModelVendor.CLAUDE,
        "sonnet" to ModelVendor.CLAUDE,
        "haiku" to ModelVendor.CLAUDE,
        "gemini" to ModelVendor.GEMINI,
        "bard" to ModelVendor.GEMINI,
        "palm" to ModelVendor.GEMINI,
        "llama" to ModelVendor.META,
        "meta" to ModelVendor.META,
        "facebook" to ModelVendor.META,
        "codellama" to ModelVendor.META,
        "muse" to ModelVendor.META,
        "grok" to ModelVendor.GROK,
        "xai" to ModelVendor.GROK,
        "deepseek" to ModelVendor.DEEPSEEK,
        "doubao" to ModelVendor.DOUBAO,
        "bytedance" to ModelVendor.DOUBAO,
        "skylark" to ModelVendor.DOUBAO,
        "kimi" to ModelVendor.KIMI,
        "moonshot" to ModelVendor.KIMI,
        "mooncake" to ModelVendor.KIMI,
        "mimo" to ModelVendor.XIAOMI,
        "xiaomi" to ModelVendor.XIAOMI,
        "minimax" to ModelVendor.MINIMAX,
        "abab" to ModelVendor.MINIMAX,
        "qwen" to ModelVendor.QWEN,
        "qwq" to ModelVendor.QWEN,
        "alibaba" to ModelVendor.QWEN,
        "tongyi" to ModelVendor.QWEN,
        "zhipu" to ModelVendor.ZHIPU,
        "glm" to ModelVendor.ZHIPU,
        "chatglm" to ModelVendor.ZHIPU,
        "cogview" to ModelVendor.ZHIPU,
        "codegeex" to ModelVendor.ZHIPU,
    )

    private val cjkModelSubstrings: List<Pair<String, ModelVendor>> = listOf(
        "豆包" to ModelVendor.DOUBAO,
        "字节" to ModelVendor.DOUBAO,
        "云雀" to ModelVendor.DOUBAO,
        "月之暗面" to ModelVendor.KIMI,
        "小米" to ModelVendor.XIAOMI,
        "千问" to ModelVendor.QWEN,
        "通义" to ModelVendor.QWEN,
        "阿里" to ModelVendor.QWEN,
        "智谱" to ModelVendor.ZHIPU,
    )

    private val unifiedPlatformSlugs: Map<String, ModelVendor> = mapOf(
        "mochy" to ModelVendor.MOCHY,
        "openrouter" to ModelVendor.OPENROUTER,
        "siliconflow" to ModelVendor.SILICONFLOW,
        "aihubmix" to ModelVendor.AIHUBMIX,
        "bailian" to ModelVendor.BAILIAN,
        "dashscope" to ModelVendor.BAILIAN,
        "ark" to ModelVendor.DOUBAO,
        "volc" to ModelVendor.DOUBAO,
        "volcengine" to ModelVendor.DOUBAO,
        "bigmodel" to ModelVendor.ZHIPU,
    )

    /** Exact port of `getModelVendorKey(modelNameOrId)` in `web/src/shared/utils/modelIcons.ts`. */
    fun resolveModel(modelNameOrId: String): ModelVendor? {
        val lower = modelNameOrId.lowercase()
        if (lower.isEmpty()) return null

        forEachAsciiAlnumToken(lower) { token ->
            val family = extractLeadingAsciiLetters(token)
            if (family.isNotEmpty()) {
                modelFamilyMap[family]?.let { return it }
            }
        }

        for ((keyword, vendor) in cjkModelSubstrings) {
            if (lower.contains(keyword)) return vendor
        }
        return null
    }

    /**
     * Unified model/provider/channel slug resolver covering all 18 [ModelVendor] patterns
     * and returning `null` for unrecognized names.
     */
    fun resolve(
        modelOrSlug: String,
        providerOrChannel: String? = null,
        isOfficial: Boolean = false,
    ): ModelVendor? {
        if (isOfficial) return ModelVendor.MOCHY
        val cleanSlug = modelOrSlug.trim().lowercase()
        if (cleanSlug == "xai") return ModelVendor.XAI
        if (cleanSlug == "alibaba-cn") return ModelVendor.BAILIAN
        if (cleanSlug == "siliconflow-cn") return ModelVendor.SILICONFLOW

        resolveModel(modelOrSlug)?.let { return it }

        forEachAsciiAlnumToken(cleanSlug) { token ->
            val family = extractLeadingAsciiLetters(token)
            unifiedPlatformSlugs[family]?.let { return it }
        }
        if (cleanSlug.contains("百炼")) return ModelVendor.BAILIAN

        if (!providerOrChannel.isNullOrBlank()) {
            ChannelIconResolver.resolve(
                name = providerOrChannel,
                presetId = providerOrChannel,
            )?.let { return it }
        }
        return null
    }

    internal inline fun forEachAsciiAlnumToken(input: String, block: (String) -> Unit) {
        var start = -1
        for (i in input.indices) {
            val c = input[i]
            val isAlnum = c in 'a'..'z' || c in '0'..'9'
            if (isAlnum) {
                if (start < 0) start = i
            } else if (start >= 0) {
                block(input.substring(start, i))
                start = -1
            }
        }
        if (start >= 0) {
            block(input.substring(start))
        }
    }

    internal fun extractLeadingAsciiLetters(token: String): String {
        var end = 0
        while (end < token.length && token[end] in 'a'..'z') {
            end++
        }
        return if (end == token.length) token else token.substring(0, end)
    }
}

/**
 * Channel preset and gateway brand resolver matching `web/src/components/settings/ui/ChannelAvatar.vue`.
 * Keeps `alibaba-cn` (`BAILIAN`) distinct from `QWEN` and `xai` (`XAI`) distinct from `GROK`.
 */
object ChannelIconResolver {
    private val presetVendors: Map<String, ModelVendor> = mapOf(
        "mochy" to ModelVendor.MOCHY,
        "openrouter" to ModelVendor.OPENROUTER,
        "aihubmix" to ModelVendor.AIHUBMIX,
        "siliconflow" to ModelVendor.SILICONFLOW,
        "siliconflow-cn" to ModelVendor.SILICONFLOW,
        "deepseek" to ModelVendor.DEEPSEEK,
        "moonshotai-cn" to ModelVendor.KIMI,
        "zhipuai" to ModelVendor.ZHIPU,
        "alibaba-cn" to ModelVendor.BAILIAN,
        "bailian" to ModelVendor.BAILIAN,
        "minimax-cn" to ModelVendor.MINIMAX,
        "openai" to ModelVendor.GPT,
        "anthropic" to ModelVendor.CLAUDE,
        "google" to ModelVendor.GEMINI,
        "xai" to ModelVendor.XAI,
    )

    private val fallbackRules: List<Pair<List<String>, ModelVendor>> = listOf(
        listOf("openrouter") to ModelVendor.OPENROUTER,
        listOf("aihubmix") to ModelVendor.AIHUBMIX,
        listOf("siliconflow") to ModelVendor.SILICONFLOW,
        listOf("deepseek") to ModelVendor.DEEPSEEK,
        listOf("anthropic", "claude") to ModelVendor.CLAUDE,
        listOf("openai", "chatgpt") to ModelVendor.GPT,
        listOf("gemini", "googleapis", "google") to ModelVendor.GEMINI,
        listOf("moonshot", "kimi") to ModelVendor.KIMI,
        listOf("minimax") to ModelVendor.MINIMAX,
        listOf("doubao", "volces", "volcengine", "ark") to ModelVendor.DOUBAO,
        listOf("dashscope", "aliyun", "qwen", "通义", "百炼") to ModelVendor.QWEN,
        listOf("bigmodel", "zhipu", "智谱") to ModelVendor.ZHIPU,
        listOf("x.ai", "grok") to ModelVendor.GROK,
    )

    fun resolve(
        name: String,
        baseUrl: String? = null,
        presetId: String? = null,
        isOfficial: Boolean = false,
    ): ModelVendor? {
        if (isOfficial) return ModelVendor.MOCHY
        val cleanPreset = presetId?.trim()?.lowercase()
        if (!cleanPreset.isNullOrEmpty()) {
            presetVendors[cleanPreset]?.let { return it }
        }
        val haystack = "$name ${baseUrl.orEmpty()}".lowercase()
        for ((keywords, vendor) in fallbackRules) {
            if (keywords.any { haystack.contains(it) }) return vendor
        }
        return null
    }
}
