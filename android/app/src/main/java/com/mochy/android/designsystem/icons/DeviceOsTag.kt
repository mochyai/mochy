package com.mochy.android.designsystem.icons

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.PathFillType
import androidx.compose.ui.graphics.drawscope.Fill
import androidx.compose.ui.graphics.drawscope.withTransform
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.mochy.android.designsystem.svg.SvgPathParser
import kotlin.math.min

/** Operating system / container runtime silhouettes supported by [DeviceOsTag]. */
enum class DeviceOsMark {
    APPLE,
    WINDOWS,
    LINUX,
    DOCKER,
}

fun resolveDeviceOsMark(os: String): DeviceOsMark? = when (os.trim().lowercase()) {
    "darwin", "macos", "mac" -> DeviceOsMark.APPLE
    "windows", "win32" -> DeviceOsMark.WINDOWS
    "linux" -> DeviceOsMark.LINUX
    "docker", "container", "sandbox" -> DeviceOsMark.DOCKER
    else -> null
}

fun formatDevicePlatformLabel(os: String, arch: String = ""): String {
    val cleanOs = os.trim()
    val cleanArch = arch.trim()
    val osName = when (cleanOs.lowercase()) {
        "darwin", "macos", "mac" -> "macOS"
        "linux" -> "Linux"
        "windows", "win32" -> "Windows"
        "docker", "container" -> "Docker"
        else -> cleanOs
    }
    return listOf(osName, cleanArch).filter { it.isNotEmpty() }.joinToString(" · ")
}

/**
 * Compact `13.dp` silhouette + platform/architecture chip matching
 * `web/src/features/machines/components/DeviceOsTag.vue` (macOS, Linux, Windows, and Docker).
 */
@Composable
fun DeviceOsTag(
    os: String,
    arch: String = "",
    modifier: Modifier = Modifier,
    contentColor: Color = Color(0xFF5A5A62),
    backgroundColor: Color = Color(0x12000000),
    iconSize: Dp = 13.dp,
) {
    val label = remember(os, arch) { formatDevicePlatformLabel(os, arch) }
    if (label.isEmpty()) return
    val mark = remember(os) { resolveDeviceOsMark(os) }

    Row(
        modifier = modifier
            .background(color = backgroundColor, shape = RoundedCornerShape(4.dp))
            .padding(horizontal = 6.dp, vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        if (mark != null) {
            DeviceOsMarkGlyph(mark = mark, tint = contentColor, size = iconSize)
        }
        BasicText(
            text = label,
            maxLines = 1,
            style = TextStyle(
                color = contentColor,
                fontSize = 11.sp,
                lineHeight = 16.sp,
                fontWeight = FontWeight.Normal,
                fontFeatureSettings = "liga 0, clig 0, calt 0",
            ),
        )
    }
}

@Composable
fun DeviceOsMarkGlyph(
    mark: DeviceOsMark,
    tint: Color,
    modifier: Modifier = Modifier,
    size: Dp = 13.dp,
) {
    val applePath = remember { SvgPathParser.toComposePath(APPLE_SILHOUETTE_D) }
    val windowsPath = remember { SvgPathParser.toComposePath(WINDOWS_SILHOUETTE_D) }
    val linuxBodyPath = remember { SvgPathParser.toComposePath(LINUX_BODY_D, PathFillType.EvenOdd) }
    val linuxFeetPath = remember {
        Path().apply {
            addOval(Rect(8.4f - 2.5f, 20.9f - 1.25f, 8.4f + 2.5f, 20.9f + 1.25f))
            addOval(Rect(15.6f - 2.5f, 20.9f - 1.25f, 15.6f + 2.5f, 20.9f + 1.25f))
        }
    }
    val dockerPath = remember { SvgPathParser.toComposePath(DOCKER_SILHOUETTE_D) }

    Canvas(
        modifier = modifier
            .size(size)
            .clearAndSetSemantics {},
    ) {
        val minDim = min(this.size.width, this.size.height)
        if (minDim <= 0f) return@Canvas
        val s = minDim / 24f
        val dx = (this.size.width - 24f * s) * 0.5f
        val dy = (this.size.height - 24f * s) * 0.5f

        withTransform({
            translate(left = dx, top = dy)
            scale(scaleX = s, scaleY = s, pivot = Offset.Zero)
        }) {
            when (mark) {
                DeviceOsMark.APPLE -> drawPath(applePath, tint, style = Fill)
                DeviceOsMark.WINDOWS -> drawPath(windowsPath, tint, style = Fill)
                DeviceOsMark.LINUX -> {
                    drawPath(linuxBodyPath, tint, style = Fill)
                    drawPath(linuxFeetPath, tint, style = Fill)
                }
                DeviceOsMark.DOCKER -> drawPath(dockerPath, tint, style = Fill)
            }
        }
    }
}

private const val APPLE_SILHOUETTE_D: String =
    "M12.152 6.896c-.948 0-2.415-1.078-3.96-1.04-2.04.027-3.91 1.183-4.961 3.014-2.117 3.675-.546 9.103 1.519 12.09 1.013 1.454 2.208 3.09 3.792 3.039 1.52-.065 2.09-.987 3.935-.987 1.831 0 2.35.987 3.96.948 1.637-.026 2.676-1.48 3.676-2.948 1.156-1.688 1.636-3.325 1.662-3.415-.039-.013-3.182-1.221-3.22-4.857-.026-3.04 2.48-4.494 2.597-4.559-1.429-2.09-3.623-2.324-4.39-2.376-2-.156-3.675 1.09-4.61 1.09zM15.53 3.83c.843-1.012 1.4-2.427 1.245-3.83-1.207.052-2.662.805-3.532 1.818-.78.896-1.454 2.338-1.273 3.714 1.338.104 2.715-.688 3.559-1.701"

private const val WINDOWS_SILHOUETTE_D: String =
    "M3 3h8v8H3Z M13 3h8v8h-8Z M3 13h8v8H3Z M13 13h8v8h-8Z"

private const val LINUX_BODY_D: String =
    "M12 2.5c-2.9 0-4.6 2.3-4.6 5.4v2.3c0 1.1-.6 2-1.3 3-.9 1.4-1.5 2.8-1.5 4.4 0 2.4 3 3.9 7.4 3.9s7.4-1.5 7.4-3.9c0-1.6-.6-3-1.5-4.4-.7-1-1.3-1.9-1.3-3V7.9c0-3.1-1.7-5.4-4.6-5.4Z M12 11.6c-2 0-3.6 2-3.6 4.4s1.6 4.2 3.6 4.2 3.6-1.8 3.6-4.2-1.6-4.4-3.6-4.4Z M10.4 6.3a.95.95 0 1 0 0 1.9.95.95 0 0 0 0-1.9Z M13.6 6.3a.95.95 0 1 0 0 1.9.95.95 0 0 0 0-1.9Z M10.7 9.1h2.6L12 10.7Z"

private const val DOCKER_SILHOUETTE_D: String =
    "M13 5h2.5v2.5H13ZM10 5h2.5v2.5H10ZM10 8h2.5v2.5H10ZM7 8h2.5v2.5H7ZM4 8h2.5v2.5H4ZM13 8h2.5v2.5H13ZM16 8h2.5v2.5H16ZM7 5h2.5v2.5H7ZM21.8 11.2c-.6-.4-1.8-.5-2.7-.3-.2-1-.9-1.8-1.7-2.3l-.4-.3-.3.4c-.5.7-.7 1.7-.5 2.5-.5.3-1.3.4-2 .4H2.3c-.3 1.8.2 4.1 1.5 5.6 1.3 1.5 3.3 2.3 5.9 2.3 5.5 0 9.6-2.5 11.5-7.1.8.1 2.2 0 2.9-1.2l.1-.2-.4-.3Z"
