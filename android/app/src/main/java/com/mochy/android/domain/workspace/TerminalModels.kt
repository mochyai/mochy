package com.mochy.android.domain.workspace

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull

/**
 * Pure RGB / palette color model for VT100 / xterm terminal cells (free of Compose or Android UI types).
 */
sealed interface TerminalColor {
    data object Default : TerminalColor

    /**
     * Standard 16 ANSI colors (`0..7` normal, `8..15` bright).
     */
    data class Ansi16(val index: Int) : TerminalColor {
        init {
            require(index in 0..15) { "ANSI 16 color index must be in 0..15, got $index" }
        }
    }

    /**
     * xterm 256-color palette (`0..15` standard, `16..231` 6x6x6 cube, `232..255` 24-step grayscale).
     */
    data class Indexed256(val index: Int) : TerminalColor {
        init {
            require(index in 0..255) { "256-color index must be in 0..255, got $index" }
        }

        fun toRgb24(): Int = when {
            index < 16 -> STANDARD_16_RGB[index]
            index in 16..231 -> {
                val cube = index - 16
                val r = CUBE_LEVELS[cube / 36]
                val g = CUBE_LEVELS[(cube / 6) % 6]
                val b = CUBE_LEVELS[cube % 6]
                (r shl 16) or (g shl 8) or b
            }
            else -> {
                val gray = 8 + (index - 232) * 10
                (gray shl 16) or (gray shl 8) or gray
            }
        }

        private companion object {
            val CUBE_LEVELS = intArrayOf(0, 95, 135, 175, 215, 255)
            val STANDARD_16_RGB = intArrayOf(
                0x1F2937, 0xEF4444, 0x22C55E, 0xEAB308, 0x3B82F6, 0xA855F7, 0x06B6D4, 0xE5E7EB,
                0x6B7280, 0xF87171, 0x4ADE80, 0xFACC15, 0x60A5FA, 0xC084FC, 0x22D3EE, 0xF9FAFB,
            )
        }
    }

    /**
     * 24-bit TrueColor (`38;2;r;g;b` / `48;2;r;g;b`).
     */
    data class TrueColor(
        val r: Int,
        val g: Int,
        val b: Int,
    ) : TerminalColor {
        init {
            require(r in 0..255 && g in 0..255 && b in 0..255) {
                "TrueColor components must be in 0..255, got ($r, $g, $b)"
            }
        }

        val rgb24: Int
            get() = (r shl 16) or (g shl 8) or b
    }
}

/**
 * SGR visual attributes attached to each [TerminalCell].
 */
data class TerminalCellStyle(
    val foreground: TerminalColor = TerminalColor.Default,
    val background: TerminalColor = TerminalColor.Default,
    val bold: Boolean = false,
    val dim: Boolean = false,
    val italic: Boolean = false,
    val underline: Boolean = false,
    val inverse: Boolean = false,
)

/**
 * Single character cell in an [AnsiVtBuffer] grid.
 * East Asian wide glyphs occupy 2 columns: column `c` has `width = 2`, column `c + 1` has `isWideContinuation = true`.
 */
data class TerminalCell(
    val codePoint: Int = SPACE_CODE_POINT,
    val width: Int = 1,
    val isWideContinuation: Boolean = false,
    val style: TerminalCellStyle = TerminalCellStyle(),
    val combiningMarks: String = "",
) {
    val text: String
        get() = when {
            isWideContinuation || codePoint <= 0 -> ""
            combiningMarks.isEmpty() -> String(Character.toChars(codePoint))
            else -> String(Character.toChars(codePoint)) + combiningMarks
        }

    companion object {
        const val SPACE_CODE_POINT: Int = 0x20
        val BLANK: TerminalCell = TerminalCell()
    }
}

enum class TerminalSessionPhase {
    CONNECTING,
    READY,
    EXITED,
    ERROR,
}

/**
 * JSON text control frames exchanged over the `terminal.v1` WebSocket subprotocol (`ENV-06`).
 */
@Serializable
sealed interface TerminalControlFrame {
    @Serializable
    @SerialName("resize")
    data class Resize(
        val cols: Int,
        val rows: Int,
    ) : TerminalControlFrame

    @Serializable
    @SerialName("ready")
    data object Ready : TerminalControlFrame

    @Serializable
    @SerialName("exit")
    data class Exit(
        val exitCode: Int = 0,
    ) : TerminalControlFrame

    @Serializable
    @SerialName("error")
    data class Error(
        val message: String,
    ) : TerminalControlFrame
}

/**
 * Codec for `terminal.v1` WebSocket JSON control messages.
 */
object TerminalProtocolCodec {
    const val SUBPROTOCOL: String = "terminal.v1"
    const val MIN_COLS: Int = 2
    const val MAX_COLS: Int = 500
    const val MIN_ROWS: Int = 1
    const val MAX_ROWS: Int = 300

    private val json = Json { ignoreUnknownKeys = true }

    fun encodeResizeFrame(cols: Int, rows: Int): String {
        val c = cols.coerceIn(MIN_COLS, MAX_COLS)
        val r = rows.coerceIn(MIN_ROWS, MAX_ROWS)
        return """{"type":"resize","cols":$c,"rows":$r}"""
    }

    fun decodeControlFrame(rawJson: String): TerminalControlFrame? {
        val obj = try {
            json.parseToJsonElement(rawJson.trim()) as? JsonObject ?: return null
        } catch (e: SerializationException) {
            return null
        } catch (e: IllegalArgumentException) {
            return null
        }
        return when ((obj["type"] as? JsonPrimitive)?.contentOrNull) {
            "ready" -> TerminalControlFrame.Ready
            "exit" -> TerminalControlFrame.Exit(
                exitCode = (obj["exitCode"] as? JsonPrimitive)?.intOrNull ?: 0,
            )
            "error" -> TerminalControlFrame.Error(
                message = (obj["message"] as? JsonPrimitive)?.contentOrNull.orEmpty(),
            )
            "resize" -> {
                val c = (obj["cols"] as? JsonPrimitive)?.intOrNull ?: return null
                val r = (obj["rows"] as? JsonPrimitive)?.intOrNull ?: return null
                TerminalControlFrame.Resize(cols = c, rows = r)
            }
            else -> null
        }
    }
}
