package com.mochy.android.shared.workspace

import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.mochy.android.designsystem.components.MochyText
import com.mochy.android.designsystem.tokens.MochyRadius
import com.mochy.android.designsystem.tokens.MochyTheme
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement

private const val MAX_PREVIEW_CSV_ROWS = 500

@OptIn(ExperimentalSerializationApi::class)
private val PrettyJsonFormatter: Json = Json {
    prettyPrint = true
    prettyPrintIndent = "  "
}

/**
 * Formats a JSON string with 2-space indentation when valid, returning the original text
 * untouched if parsing fails.
 */
fun formatPrettyJson(rawJson: String): String {
    val trimmed = rawJson.trim()
    if (trimmed.isEmpty()) return ""
    return try {
        val element = PrettyJsonFormatter.parseToJsonElement(trimmed)
        PrettyJsonFormatter.encodeToString(JsonElement.serializer(), element)
    } catch (e: SerializationException) {
        return rawJson
    } catch (e: IllegalArgumentException) {
        return rawJson
    }
}

/**
 * Parses RFC 4180 CSV or TSV text into a bounded list of cell rows for [FilePreviewCsvTable].
 */
fun parseDelimitedTable(
    rawText: String,
    delimiter: Char = ',',
    maxRows: Int = MAX_PREVIEW_CSV_ROWS,
): List<List<String>> {
    if (rawText.isBlank()) return emptyList()
    val rows = ArrayList<List<String>>()
    val currentRow = ArrayList<String>()
    val cell = StringBuilder()
    var inQuotes = false
    var i = 0

    while (i < rawText.length && rows.size < maxRows) {
        val ch = rawText[i]
        when {
            inQuotes -> {
                if (ch == '"') {
                    if (i + 1 < rawText.length && rawText[i + 1] == '"') {
                        cell.append('"')
                        i += 2
                        continue
                    }
                    inQuotes = false
                } else {
                    cell.append(ch)
                }
            }
            ch == '"' && cell.isEmpty() -> inQuotes = true
            ch == delimiter -> {
                currentRow.add(cell.toString())
                cell.setLength(0)
            }
            ch == '\r' -> {
                if (i + 1 < rawText.length && rawText[i + 1] == '\n') i++
                currentRow.add(cell.toString())
                cell.setLength(0)
                rows.add(currentRow.toList())
                currentRow.clear()
            }
            ch == '\n' -> {
                currentRow.add(cell.toString())
                cell.setLength(0)
                rows.add(currentRow.toList())
                currentRow.clear()
            }
            else -> cell.append(ch)
        }
        i++
    }
    if ((cell.isNotEmpty() || currentRow.isNotEmpty()) && rows.size < maxRows) {
        currentRow.add(cell.toString())
        rows.add(currentRow.toList())
    }
    return rows
}

/**
 * Horizontally scrollable RFC 4180 CSV/TSV preview table with shaded header row and
 * single-owner `0.5.dp tokens.line` horizontal dividers (`CS-06`).
 */
@Composable
internal fun FilePreviewCsvTable(
    rawText: String,
    isTsv: Boolean,
    modifier: Modifier = Modifier,
) {
    val tokens = MochyTheme.tokens
    val typography = MochyTheme.typography
    val rows = remember(rawText, isTsv) {
        parseDelimitedTable(rawText, delimiter = if (isTsv) '\t' else ',')
    }
    if (rows.isEmpty()) {
        MochyText(
            text = "表格内容为空",
            style = typography.body,
            color = tokens.ink3,
            modifier = modifier.padding(16.dp),
        )
        return
    }

    val colCount = remember(rows) { rows.maxOf { it.size }.coerceAtLeast(1) }
    val shape = RoundedCornerShape(MochyRadius.Md)

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(shape)
            .background(tokens.surfaceSubtle, shape)
            .horizontalScroll(rememberScrollState()),
    ) {
        rows.forEachIndexed { rowIndex, row ->
            val isHeader = rowIndex == 0
            Row(
                modifier = Modifier
                    .background(if (isHeader) tokens.fill1 else tokens.surfaceSubtle)
                    .padding(vertical = 8.dp),
            ) {
                for (col in 0 until colCount) {
                    val value = row.getOrElse(col) { "" }
                    MochyText(
                        text = value,
                        style = if (isHeader) typography.captionMedium else typography.codeSmall,
                        color = if (isHeader) tokens.ink else tokens.ink2,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier
                            .widthIn(min = 96.dp, max = 260.dp)
                            .padding(horizontal = 10.dp),
                    )
                }
            }
            if (rowIndex < rows.lastIndex) {
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .height(0.5.dp)
                        .background(tokens.line),
                )
            }
        }
    }
}

internal fun formatByteSize(bytes: Long): String {
    if (bytes < 1024L) return "$bytes B"
    val kib = bytes / 1024.0
    if (kib < 1024.0) return String.format(java.util.Locale.ROOT, "%.1f KB", kib)
    val mib = kib / 1024.0
    if (mib < 1024.0) return String.format(java.util.Locale.ROOT, "%.1f MB", mib)
    return String.format(java.util.Locale.ROOT, "%.2f GB", mib / 1024.0)
}
