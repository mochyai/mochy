package com.mochy.android.domain.session

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
enum class ThemeMode(
    val id: String,
    val labelZh: String,
) {
    @SerialName("system")
    SYSTEM(id = "system", labelZh = "跟随系统"),

    @SerialName("light")
    LIGHT(id = "light", labelZh = "浅色"),

    @SerialName("dark")
    DARK(id = "dark", labelZh = "深色"),
    ;

    companion object {
        fun fromId(id: String?): ThemeMode =
            entries.firstOrNull { it.id.equals(id, ignoreCase = true) } ?: SYSTEM
    }
}

@Serializable
enum class LightStyle(
    val id: String,
    val labelZh: String,
) {
    @SerialName("clear")
    CLEAR(id = "clear", labelZh = "清透"),

    @SerialName("classic")
    CLASSIC(id = "classic", labelZh = "经典"),
    ;

    companion object {
        fun fromId(id: String?): LightStyle =
            entries.firstOrNull { it.id.equals(id, ignoreCase = true) } ?: CLEAR
    }
}

@Serializable
enum class SessionPanelLayout {
    @SerialName("tiles")
    TILES,

    @SerialName("drawer")
    DRAWER,
}

@Serializable
enum class FileInspectorStyle {
    @SerialName("inset")
    INSET,

    @SerialName("tapered")
    TAPERED,
}

@Serializable
enum class ExternalLinkOpenMode {
    @SerialName("in_app")
    IN_APP_CUSTOM_TAB,

    @SerialName("system_browser")
    SYSTEM_BROWSER,
}

/**
 * Complete visual, interaction, and Android feedback preferences (`web/src/shared/stores/preferenceStore.ts`).
 *
 * Per `ANDROID-NATIVE-R2-09`, [conversationPeek] and [fileInspectorStyle] are omitted from the Android
 * settings UI so no dead toggle appears on mobile, while remaining intact in this model for lossless
 * cross-device JSON round-trip passthrough.
 */
@Serializable
data class DisplayPreferences(
    @SerialName("theme")
    val themeMode: ThemeMode = ThemeMode.SYSTEM,
    @SerialName("lightStyle")
    val lightStyle: LightStyle = LightStyle.CLEAR,
    @SerialName("accentPreset")
    val accentPresetId: String = DEFAULT_ACCENT_PRESET_ID,
    @SerialName("customAccentHex")
    val customAccentHex: String? = null,
    @SerialName("showShadow")
    val showShadow: Boolean = true,
    @SerialName("immersiveChat")
    val immersiveChat: Boolean = true,
    @SerialName("conversationListCompact")
    val conversationListCompact: Boolean = false,
    @SerialName("hideSubagentConversations")
    val hideSubagentConversations: Boolean = false,
    @SerialName("conversationRunningHalo")
    val conversationRunningHalo: Boolean = true,
    @SerialName("sessionPanelLayout")
    val sessionPanelLayout: SessionPanelLayout = SessionPanelLayout.TILES,
    @SerialName("secondaryLongContentAutoCollapse")
    val secondaryLongContentAutoCollapse: Boolean = true,
    @SerialName("reasoningShowHeader")
    val reasoningShowHeader: Boolean = false,
    @SerialName("hideTimestamp")
    val hideTimestamp: Boolean = false,
    @SerialName("toolCallCompact")
    val toolCallCompact: Boolean = true,
    @SerialName("mergeToolCalls")
    val mergeToolCalls: Boolean = false,
    @SerialName("autoExpandStreamingTools")
    val autoExpandStreamingTools: Boolean = true,
    @SerialName("conversationPeek")
    val conversationPeek: Boolean = true,
    @SerialName("fileInspectorStyle")
    val fileInspectorStyle: FileInspectorStyle = FileInspectorStyle.INSET,
    @SerialName("hapticsEnabled")
    val hapticsEnabled: Boolean = true,
    @SerialName("ambientSoundEnabled")
    val ambientSoundEnabled: Boolean = true,
    @SerialName("pushNotificationsEnabled")
    val pushNotificationsEnabled: Boolean = true,
    @SerialName("externalLinkOpenMode")
    val externalLinkOpenMode: ExternalLinkOpenMode = ExternalLinkOpenMode.IN_APP_CUSTOM_TAB,
) {
    companion object {
        const val DEFAULT_ACCENT_PRESET_ID: String = "violet"

        val OFFICIAL_ACCENT_PRESET_IDS: Set<String> = setOf(
            "violet",
            "indigo",
            "steel",
            "pine",
            "champagne",
            "rose",
            "berry",
            "iris",
            "graphite",
        )
    }
}

/**
 * Server-persisted feature & model preferences (`/api/memory/settings`, `/api/experience/consent`, `/api/model/settings`).
 */
@Serializable
data class ServerSyncedPreferences(
    @SerialName("memory_enabled")
    val memoryEnabled: Boolean = false,
    @SerialName("memory_model")
    val memoryModel: String = "",
    @SerialName("memory_default_model")
    val memoryDefaultModel: String = "",
    @SerialName("memory_retry_at")
    val memoryRetryAt: String = "",
    @SerialName("experience_improvement_enabled")
    val experienceImprovementEnabled: Boolean = false,
    @SerialName("manual_channel_switch")
    val manualChannelSwitch: Boolean = false,
    @SerialName("default_image_model")
    val defaultImageModel: String = "",
    @SerialName("title_summary_enabled")
    val titleSummaryEnabled: Boolean = true,
    @SerialName("title_summary_model")
    val titleSummaryModel: String = "",
)

/**
 * Web search & fetch backend settings (`/api/tools/web-settings`).
 */
@Serializable
data class WebSearchPreferences(
    val method: String = "auto",
    val model: String = "",
    val provider: String = "",
    @SerialName("fetch_method")
    val fetchMethod: String = "auto",
    @SerialName("fetch_provider")
    val fetchProvider: String = "",
    @SerialName("saved_key_providers")
    val savedKeyProviders: Set<String> = emptySet(),
    @SerialName("providers")
    val searchProviders: List<String> = emptyList(),
    @SerialName("fetch_providers")
    val fetchProviders: List<String> = emptyList(),
)
