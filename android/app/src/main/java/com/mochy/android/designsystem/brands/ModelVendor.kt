package com.mochy.android.designsystem.brands

/**
 * All 18 AI model vendor and channel brand identifiers matching
 * `web/src/shared/utils/modelIcons.ts`, `ChannelAvatar.vue`, and `brand-tokens.css`.
 */
enum class ModelVendor(
    val key: String,
    val displayName: String,
) {
    MOCHY(key = "mochy", displayName = "Mochy"),
    CLAUDE(key = "claude", displayName = "Claude"),
    GPT(key = "gpt", displayName = "GPT"),
    GEMINI(key = "gemini", displayName = "Gemini"),
    DEEPSEEK(key = "deepseek", displayName = "DeepSeek"),
    QWEN(key = "qwen", displayName = "Qwen"),
    KIMI(key = "kimi", displayName = "Kimi"),
    ZHIPU(key = "zhipu", displayName = "GLM"),
    DOUBAO(key = "doubao", displayName = "豆包"),
    MINIMAX(key = "minimax", displayName = "MiniMax"),
    XIAOMI(key = "xiaomi", displayName = "MiMo"),
    GROK(key = "grok", displayName = "Grok"),
    XAI(key = "xai", displayName = "xAI"),
    META(key = "meta", displayName = "Meta"),
    OPENROUTER(key = "openrouter", displayName = "OpenRouter"),
    SILICONFLOW(key = "siliconflow", displayName = "SiliconFlow"),
    BAILIAN(key = "bailian", displayName = "百炼"),
    AIHUBMIX(key = "aihubmix", displayName = "AIHubMix");

    companion object {
        val Mochy: ModelVendor get() = MOCHY
        val Claude: ModelVendor get() = CLAUDE
        val Gpt: ModelVendor get() = GPT
        val Gemini: ModelVendor get() = GEMINI
        val DeepSeek: ModelVendor get() = DEEPSEEK
        val Qwen: ModelVendor get() = QWEN
        val Kimi: ModelVendor get() = KIMI
        val Zhipu: ModelVendor get() = ZHIPU
        val Doubao: ModelVendor get() = DOUBAO
        val MiniMax: ModelVendor get() = MINIMAX
        val Xiaomi: ModelVendor get() = XIAOMI
        val Grok: ModelVendor get() = GROK
        val Xai: ModelVendor get() = XAI
        val Meta: ModelVendor get() = META
        val OpenRouter: ModelVendor get() = OPENROUTER
        val SiliconFlow: ModelVendor get() = SILICONFLOW
        val Bailian: ModelVendor get() = BAILIAN
        val AiHubMix: ModelVendor get() = AIHUBMIX

        fun fromKey(key: String): ModelVendor? {
            val clean = key.trim().lowercase()
            return entries.firstOrNull { it.key == clean }
        }
    }
}
