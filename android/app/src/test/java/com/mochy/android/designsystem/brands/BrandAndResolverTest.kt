package com.mochy.android.designsystem.brands

import com.mochy.android.designsystem.svg.SvgPathParser
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.math.abs

class BrandAndResolverTest {
    @Test
    fun all18ModelVendorSvgSpecsParseCleanlyInLightAndDarkMode() {
        assertEquals(18, ModelVendor.entries.size)
        for (vendor in ModelVendor.entries) {
            assertEquals(vendor, ModelVendor.fromKey(vendor.key))
            for (isDark in listOf(false, true)) {
                val spec = BrandSvgCatalog.spec(vendor, isDark)
                assertEquals(vendor, spec.vendor)
                assertTrue("Invalid tileViewBox for $vendor", spec.tileViewBox.width > 0f && spec.tileViewBox.height > 0f)
                assertTrue("Invalid avatarViewBox for $vendor", spec.avatarViewBox.width > 0f && spec.avatarViewBox.height > 0f)
                assertTrue(
                    "Avatar viewBox should be at least as wide as tile viewBox for $vendor",
                    spec.avatarViewBox.width >= spec.tileViewBox.width,
                )
                assertTrue("Empty layers for $vendor (isDark=$isDark)", spec.layers.isNotEmpty())

                for ((idx, layer) in spec.layers.withIndex()) {
                    val segments = SvgPathParser.parseSegments(layer.d)
                    assertTrue("Empty parsed segments for $vendor layer $idx", segments.isNotEmpty())
                    val bounds = SvgPathParser.computeBounds(segments)
                    assertNotNull("Null bounds for $vendor layer $idx", bounds)
                    assertTrue("Zero-size layer bounds for $vendor layer $idx", bounds!!.width > 0f || bounds.height > 0f)

                    when (val paint = layer.paint) {
                        is BrandPaint.Solid -> assertTrue(paint.color.alpha > 0f)
                        is BrandPaint.LinearGradient -> assertValidStops("$vendor linear[$idx]", paint.stops)
                        is BrandPaint.RadialGradient -> {
                            assertTrue(paint.radius > 0f)
                            assertValidStops("$vendor radial[$idx]", paint.stops)
                        }
                    }
                }
            }
        }
    }

    @Test
    fun darkModeAppliesBrandTokensBrighteningAndGroundTransitions() {
        val brightenedInDark = listOf(
            ModelVendor.CLAUDE,
            ModelVendor.GPT,
            ModelVendor.DEEPSEEK,
            ModelVendor.QWEN,
            ModelVendor.DOUBAO,
            ModelVendor.MINIMAX,
            ModelVendor.GROK,
            ModelVendor.XAI,
            ModelVendor.META,
            ModelVendor.SILICONFLOW,
            ModelVendor.BAILIAN,
        )
        for (vendor in brightenedInDark) {
            val light = BrandSvgCatalog.spec(vendor, isDark = false)
            val dark = BrandSvgCatalog.spec(vendor, isDark = true)
            assertNotEquals("Expected dark-mode brightened layers for $vendor", light.layers, dark.layers)
            assertEquals(BrandColorTokens.PaperLight, light.groundColor)
            assertEquals(BrandColorTokens.PaperDark, dark.groundColor)
        }

        for (darkGroundVendor in listOf(ModelVendor.MOCHY, ModelVendor.KIMI, ModelVendor.ZHIPU, ModelVendor.OPENROUTER)) {
            val light = BrandSvgCatalog.spec(darkGroundVendor, isDark = false)
            val dark = BrandSvgCatalog.spec(darkGroundVendor, isDark = true)
            assertTrue(light.hasOwnGround)
            assertNotEquals(BrandColorTokens.PaperLight, light.groundColor)
            assertEquals(BrandColorTokens.PaperDark, dark.groundColor)
        }

        for (fixedGroundVendor in listOf(ModelVendor.XIAOMI, ModelVendor.AIHUBMIX)) {
            val light = BrandSvgCatalog.spec(fixedGroundVendor, isDark = false)
            val dark = BrandSvgCatalog.spec(fixedGroundVendor, isDark = true)
            assertTrue(light.hasOwnGround && dark.hasOwnGround)
            assertEquals(light.groundColor, dark.groundColor)
        }
    }

    @Test
    fun all19ResolverPatternsAndWebNegativeAssertionsHold() {
        // 1. GPT / OpenAI / o-series
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("gpt-4o"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("o1-mini"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("o3-pro"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("o4-mini"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("emotion-o1"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("chatgpt-4o-latest"))
        assertEquals(ModelVendor.GPT, ModelIconResolver.resolve("openai/gpt-oss:120b"))

        // 2. Claude / Anthropic
        assertEquals(ModelVendor.CLAUDE, ModelIconResolver.resolve("claude-sonnet-4-5"))
        assertEquals(ModelVendor.CLAUDE, ModelIconResolver.resolve("us.anthropic.claude-sonnet-4-5-v1:0"))
        assertEquals(ModelVendor.CLAUDE, ModelIconResolver.resolve("claude-3-5-haiku"))

        // 3. Gemini (with Web negative assertions for Gemma and Imagen)
        assertEquals(ModelVendor.GEMINI, ModelIconResolver.resolve("gemini-2.5-pro"))
        assertEquals(ModelVendor.GEMINI, ModelIconResolver.resolve("google/gemini-2.5-flash"))
        assertNull(ModelIconResolver.resolveModel("gemma3:27b"))
        assertNull(ModelIconResolver.resolveModel("google/gemma-3"))
        assertNull(ModelIconResolver.resolveModel("google/imagen-4"))
        assertEquals(ModelVendor.GEMINI, ChannelIconResolver.resolve("Google AI", presetId = "google"))

        // 4. Meta / Llama (with Web negative assertions for Ollama and MusePose)
        assertEquals(ModelVendor.META, ModelIconResolver.resolve("meta-llama/llama-3.3-70b-instruct"))
        assertEquals(ModelVendor.META, ModelIconResolver.resolve("codellama-34b"))
        assertNull(ModelIconResolver.resolveModel("ollama"))
        assertNull(ModelIconResolver.resolveModel("musepose"))

        // 5. Grok
        assertEquals(ModelVendor.GROK, ModelIconResolver.resolve("grok-3"))
        assertEquals(ModelVendor.GROK, ModelIconResolver.resolve("x.ai/grok-beta"))
        assertNull(ModelIconResolver.resolveModel("x.ai"))

        // 6. DeepSeek
        assertEquals(ModelVendor.DEEPSEEK, ModelIconResolver.resolve("deepseek-r1"))
        assertEquals(ModelVendor.DEEPSEEK, ModelIconResolver.resolve("deepseek-ai/DeepSeek-V3"))
        assertNull(ModelIconResolver.resolveModel("deep-seek-v3"))

        // 7. Doubao / Ark / Volcengine
        assertEquals(ModelVendor.DOUBAO, ModelIconResolver.resolve("doubao-1.5-pro-32k"))
        assertEquals(ModelVendor.DOUBAO, ModelIconResolver.resolve("volcengine/ark-model"))
        assertEquals(ModelVendor.DOUBAO, ModelIconResolver.resolve("豆包大模型"))

        // 8. Kimi / Moonshot
        assertEquals(ModelVendor.KIMI, ModelIconResolver.resolve("kimi-k2-instruct"))
        assertEquals(ModelVendor.KIMI, ModelIconResolver.resolve("moonshot-v1-128k"))
        assertEquals(ModelVendor.KIMI, ModelIconResolver.resolve("月之暗面"))

        // 9. Xiaomi / MiMo
        assertEquals(ModelVendor.XIAOMI, ModelIconResolver.resolve("xiaomi/mimo-7b-rl"))
        assertEquals(ModelVendor.XIAOMI, ModelIconResolver.resolve("小米大模型"))

        // 10. MiniMax / ABAB
        assertEquals(ModelVendor.MINIMAX, ModelIconResolver.resolve("minimax-m1"))
        assertEquals(ModelVendor.MINIMAX, ModelIconResolver.resolve("abab6.5s-chat"))
        assertNull(ModelIconResolver.resolveModel("mini-max-m1"))

        // 11. Qwen / QwQ / Tongyi
        assertEquals(ModelVendor.QWEN, ModelIconResolver.resolve("qwen3-235b-a22b"))
        assertEquals(ModelVendor.QWEN, ModelIconResolver.resolve("qwq-32b"))
        assertEquals(ModelVendor.QWEN, ModelIconResolver.resolve("tongyi-qianwen"))
        assertEquals(ModelVendor.QWEN, ModelIconResolver.resolve("通义千问"))

        // 12. Zhipu / GLM / ChatGLM / BigModel
        assertEquals(ModelVendor.ZHIPU, ModelIconResolver.resolve("glm-4.5"))
        assertEquals(ModelVendor.ZHIPU, ModelIconResolver.resolve("chatglm3-6b"))
        assertEquals(ModelVendor.ZHIPU, ModelIconResolver.resolve("bigmodel/glm-zero"))
        assertEquals(ModelVendor.ZHIPU, ModelIconResolver.resolve("智谱清言"))

        // 13. Mochy official
        assertEquals(ModelVendor.MOCHY, ModelIconResolver.resolve("mochy-router"))
        assertEquals(ModelVendor.MOCHY, ModelIconResolver.resolve("custom", isOfficial = true))
        assertEquals(ModelVendor.MOCHY, ChannelIconResolver.resolve("Official", isOfficial = true))

        // 14. OpenRouter
        assertEquals(ModelVendor.OPENROUTER, ModelIconResolver.resolve("openrouter"))
        assertEquals(ModelVendor.OPENROUTER, ChannelIconResolver.resolve("OR", presetId = "openrouter"))

        // 15. AIHubMix
        assertEquals(ModelVendor.AIHUBMIX, ModelIconResolver.resolve("aihubmix"))
        assertEquals(ModelVendor.AIHUBMIX, ChannelIconResolver.resolve("Hub", presetId = "aihubmix"))

        // 16. SiliconFlow
        assertEquals(ModelVendor.SILICONFLOW, ModelIconResolver.resolve("siliconflow"))
        assertEquals(ModelVendor.SILICONFLOW, ChannelIconResolver.resolve("SF", presetId = "siliconflow-cn"))

        // 17. Bailian / DashScope (distinct from Qwen)
        assertEquals(ModelVendor.BAILIAN, ModelIconResolver.resolve("bailian"))
        assertEquals(ModelVendor.BAILIAN, ModelIconResolver.resolve("dashscope"))
        assertEquals(ModelVendor.BAILIAN, ModelIconResolver.resolve("alibaba-cn"))
        assertEquals(ModelVendor.BAILIAN, ChannelIconResolver.resolve("百炼", presetId = "alibaba-cn"))

        // 18. xAI channel brand (distinct from Grok)
        assertEquals(ModelVendor.XAI, ModelIconResolver.resolve("xai"))
        assertEquals(ModelVendor.XAI, ChannelIconResolver.resolve("xAI", presetId = "xai"))

        // 19. Unrecognized -> null fallback
        assertNull(ModelIconResolver.resolve("mistralai/mistral-large-2411"))
        assertNull(ModelIconResolver.resolve("cohere/command-r-plus"))
        assertNull(ModelIconResolver.resolve("   "))
    }

    @Test
    fun modelAvatarHasherProducesDeterministicDistinctContrastSafeOklchBadges() {
        assertEquals("M", ModelAvatarHasher.initialFor("mistralai/mistral-large-2411"))
        assertEquals("C", ModelAvatarHasher.initialFor("cohere/command-r-plus"))
        assertEquals("7", ModelAvatarHasher.initialFor("org/70b-custom"))
        assertEquals("", ModelAvatarHasher.initialFor("   "))

        val hueA1 = ModelAvatarHasher.hueFor("mistralai/mistral-large-2411")
        val hueA2 = ModelAvatarHasher.hueFor("  MISTRALAI/Mistral-Large-2411  ")
        assertEquals(hueA1, hueA2, 1e-5f)

        val seeds = listOf(
            "mistralai/mistral-large",
            "cohere/command-r-plus",
            "01-ai/yi-lightning",
            "nvidia/nemotron-70b",
            "perplexity/sonar-pro",
            "upstage/solar-pro",
        )
        val hues = seeds.map { ModelAvatarHasher.hueFor(it) }
        for (h in hues) {
            assertTrue("Hue out of [0, 360): $h", h in 0f..<360f)
        }
        // Distinct seeds spread across multiple OKLCH hue sectors.
        val distinctPairs = hues.indices.sumOf { i ->
            ((i + 1) until hues.size).count { j -> abs(hues[i] - hues[j]) > 8f }
        }
        assertTrue("Expected distinct hues across unknown models, got $hues", distinctPairs >= 12)

        for (seed in seeds) {
            val lightBadge = ModelAvatarHasher.badgeColorsFor(seed, isDark = false)
            val darkBadge = ModelAvatarHasher.badgeColorsFor(seed, isDark = true)
            assertTrue("Light badge contrast < 4.5 for $seed: ${lightBadge.contrastRatio}", lightBadge.contrastRatio >= 4.5)
            assertTrue("Dark badge contrast < 4.5 for $seed: ${darkBadge.contrastRatio}", darkBadge.contrastRatio >= 4.5)
        }
    }

    private fun assertValidStops(label: String, stops: List<Pair<Float, androidx.compose.ui.graphics.Color>>) {
        assertTrue("Gradient stops must have >= 2 entries for $label", stops.size >= 2)
        var prev = -0.001f
        for ((pos, _) in stops) {
            assertTrue("Stop $pos out of [0, 1] in $label", pos in 0f..1f)
            assertTrue("Non-monotonic stop $pos after $prev in $label", pos >= prev)
            prev = pos
        }
    }
}
