package com.mochy.android.domain.workspace

import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.net.URLEncoder
import java.nio.charset.StandardCharsets
import java.text.Collator
import java.util.Locale

data class CloudSpaceBreadcrumb(
    val label: String,
    val normalizedPath: String,
)

/**
 * Pure Cloud Space path normalizer, traversal guard, `mochy://space/...` URI codec,
 * breadcrumb builder, preview kind classifier, conflict auto-renamer, and root entry sorter.
 */
object CloudSpacePathRules {
    const val MOCHY_SPACE_SCHEME: String = "mochy"
    const val MOCHY_SPACE_HOST: String = "space"
    const val MOCHY_SPACE_URI_PREFIX: String = "mochy://space/"
    const val SPACE_COLON_PREFIX: String = "space:/"

    val PINNED_ROOT_FOLDERS: List<String> = listOf(
        "Documents",
        "Pictures",
        "Projects",
        "Downloads",
        "Uploads",
    )

    private val markdownExtensions = setOf("md", "markdown", "mdx")
    private val pdfExtensions = setOf("pdf")
    private val csvExtensions = setOf("csv", "tsv")
    private val jsonExtensions = setOf("json", "jsonl", "ndjson", "geojson")
    private val imageExtensions = setOf("png", "jpg", "jpeg", "gif", "webp", "bmp", "svg", "heic", "heif", "avif", "ico")
    private val codeExtensions = setOf(
        "kt", "kts", "java", "go", "ts", "tsx", "js", "jsx", "mjs", "cjs", "vue", "svelte",
        "py", "rb", "rs", "c", "cc", "cpp", "cxx", "h", "hpp", "cs", "swift", "m", "mm",
        "sh", "bash", "zsh", "fish", "ps1", "yaml", "yml", "toml", "xml", "plist", "gradle",
        "html", "htm", "css", "scss", "less", "sql", "graphql", "proto", "dockerfile", "makefile",
        "lua", "php", "pl", "r", "dart", "scala", "clj", "ex", "exs", "erl", "zig", "nim",
    )
    private val textExtensions = setOf(
        "txt", "log", "ini", "cfg", "conf", "properties", "env", "gitignore", "gitattributes", "editorconfig",
    )
    private val exactCodeFileNames = setOf("dockerfile", "makefile", "gnumakefile", "cmakelists.txt", "justfile")

    /**
     * Normalizes a relative Cloud Space path (`""` for root, `"Documents/Notes.md"` for subpaths).
     * Returns `null` if [rawPath] attempts `..` parent traversal or contains control characters / backslashes.
     */
    fun normalizePath(rawPath: String): String? {
        val trimmed = rawPath.trim()
        if (trimmed.contains('\\') || trimmed.any { it.code < 0x20 || it.code == 0x7F }) {
            return null
        }
        if (trimmed.isEmpty() || trimmed == "/" || trimmed == "~") {
            return ""
        }
        val segments = ArrayList<String>()
        for (part in trimmed.split('/')) {
            when (part) {
                "", "." -> continue
                ".." -> return null
                else -> segments.add(part)
            }
        }
        return segments.joinToString("/")
    }

    /**
     * Builds a canonical `mochy://space/<percent-encoded-segments>` deep-link URI.
     */
    fun buildMochySpaceUri(rawPath: String): String? {
        val normalized = normalizePath(rawPath) ?: return null
        if (normalized.isEmpty()) return MOCHY_SPACE_URI_PREFIX
        val encodedPath = normalized.split('/').joinToString("/") { segment ->
            URLEncoder.encode(segment, StandardCharsets.UTF_8).replace("+", "%20")
        }
        return "$MOCHY_SPACE_URI_PREFIX$encodedPath"
    }

    /**
     * Builds a `space:/...` reference string suitable for `@space` composer chips.
     */
    fun toSpaceColonReference(rawPath: String): String? {
        val normalized = normalizePath(rawPath) ?: return null
        return "$SPACE_COLON_PREFIX$normalized"
    }

    /**
     * Parses either `mochy://space/...` or `space:/...` into a validated normalized relative path,
     * rejecting literal or percent-encoded `..` traversal segments.
     */
    fun parseMochySpaceUri(uriString: String): String? {
        val trimmed = uriString.trim()
        if (trimmed.isEmpty()) return null

        if (trimmed.startsWith(SPACE_COLON_PREFIX, ignoreCase = true)) {
            val rawSuffix = trimmed.substring(SPACE_COLON_PREFIX.length)
            return decodeAndNormalizeSegments(rawSuffix)
        }
        if (trimmed.equals("mochy://space", ignoreCase = true)) {
            return ""
        }

        val uri = try {
            URI(trimmed)
        } catch (e: URISyntaxException) {
            return null
        }
        if (!MOCHY_SPACE_SCHEME.equals(uri.scheme, ignoreCase = true)) return null
        if (!MOCHY_SPACE_HOST.equals(uri.host, ignoreCase = true)) return null
        if (uri.rawQuery != null || uri.rawFragment != null) return null
        return decodeAndNormalizeSegments(uri.rawPath.orEmpty())
    }

    /**
     * Produces breadcrumb segments starting with root `~` (`normalizedPath == ""`).
     */
    fun buildBreadcrumbs(rawPath: String): List<CloudSpaceBreadcrumb>? {
        val normalized = normalizePath(rawPath) ?: return null
        val crumbs = ArrayList<CloudSpaceBreadcrumb>()
        crumbs.add(CloudSpaceBreadcrumb(label = "~", normalizedPath = ""))
        if (normalized.isEmpty()) return crumbs

        val running = StringBuilder()
        for (segment in normalized.split('/')) {
            if (running.isNotEmpty()) running.append('/')
            running.append(segment)
            crumbs.add(CloudSpaceBreadcrumb(label = segment, normalizedPath = running.toString()))
        }
        return crumbs
    }

    /**
     * Classifies a file into its rich preview renderer category (`MARKDOWN`/`CODE`/`IMAGE`/`PDF`/`CSV`/`JSON`/`TEXT`/`BINARY`).
     */
    fun classifyPreviewKind(fileName: String, mimeType: String = ""): FilePreviewKind {
        val cleanName = fileName.trim().substringAfterLast('/')
        val lowerName = cleanName.lowercase(Locale.ROOT)
        val lowerMime = mimeType.trim().substringBefore(';').lowercase(Locale.ROOT)
        val ext = lowerName.substringAfterLast('.', missingDelimiterValue = "")

        return when {
            ext in markdownExtensions || lowerMime == "text/markdown" -> FilePreviewKind.MARKDOWN
            ext in pdfExtensions || lowerMime == "application/pdf" -> FilePreviewKind.PDF
            ext in csvExtensions || lowerMime == "text/csv" || lowerMime == "text/tab-separated-values" -> FilePreviewKind.CSV
            ext in jsonExtensions || lowerMime == "application/json" || lowerMime.endsWith("+json") -> FilePreviewKind.JSON
            ext in imageExtensions || lowerMime.startsWith("image/") -> FilePreviewKind.IMAGE
            lowerName in exactCodeFileNames || ext in codeExtensions -> FilePreviewKind.CODE
            ext in textExtensions || lowerMime.startsWith("text/") -> FilePreviewKind.TEXT
            else -> FilePreviewKind.BINARY
        }
    }

    /**
     * Resolves upload or move filename collisions by appending ` (1)`, ` (2)`, ... before the extension.
     */
    fun resolveConflictAutoRename(desiredName: String, existingNames: Set<String>): String {
        val clean = desiredName.trim()
        require(clean.isNotEmpty() && !clean.contains('/') && clean != "." && clean != "..") {
            "Invalid file entry name: $desiredName"
        }
        if (clean !in existingNames) return clean

        val (stem, extWithDot) = splitStemAndExtension(clean)
        var counter = 1
        while (true) {
            val candidate = "$stem ($counter)$extWithDot"
            if (candidate !in existingNames) return candidate
            counter++
        }
    }

    /**
     * Sorts Cloud Space directory entries per `CS-01`: directories before files, non-hidden before dot-hidden,
     * and `Documents, Pictures, Projects, Downloads, Uploads` pinned first at root.
     */
    fun sortEntries(entries: List<CloudSpaceEntry>, isRootDirectory: Boolean): List<CloudSpaceEntry> {
        val collator = Collator.getInstance(Locale.CHINA)
        return entries.sortedWith { a, b ->
            if (a.isHidden != b.isHidden) {
                return@sortedWith if (a.isHidden) 1 else -1
            }
            if (a.isDir != b.isDir) {
                return@sortedWith if (a.isDir) -1 else 1
            }
            if (isRootDirectory && a.isDir && !a.isHidden) {
                val pinA = PINNED_ROOT_FOLDERS.indexOf(a.name)
                val pinB = PINNED_ROOT_FOLDERS.indexOf(b.name)
                if (pinA >= 0 || pinB >= 0) {
                    if (pinA >= 0 && pinB >= 0) return@sortedWith pinA.compareTo(pinB)
                    return@sortedWith if (pinA >= 0) -1 else 1
                }
            }
            collator.compare(a.name, b.name)
        }
    }

    /**
     * Middle-ellipsizes long session UUID directory names while preserving the final 8 characters (`CS-03`).
     */
    fun abbreviateSessionUuidMiddle(rawUuid: String, maxTotalChars: Int = 20): String {
        val trimmed = rawUuid.trim()
        if (trimmed.length <= maxTotalChars || maxTotalChars <= 10) return trimmed
        val tailCount = 8
        val headCount = (maxTotalChars - tailCount - 1).coerceAtLeast(4)
        return trimmed.take(headCount) + "…" + trimmed.takeLast(tailCount)
    }

    private fun decodeAndNormalizeSegments(rawPath: String): String? {
        if (rawPath.contains('\\')) return null
        val decodedSegments = ArrayList<String>()
        for (rawSeg in rawPath.split('/')) {
            if (rawSeg.isEmpty()) continue
            val decoded = try {
                URLDecoder.decode(rawSeg.replace("+", "%2B"), StandardCharsets.UTF_8)
            } catch (e: IllegalArgumentException) {
                return null
            }
            if (decoded.contains('/') || decoded.contains('\\') || decoded.any { it.code < 0x20 || it.code == 0x7F }) {
                return null
            }
            when (decoded) {
                "", "." -> continue
                ".." -> return null
                else -> decodedSegments.add(decoded)
            }
        }
        return decodedSegments.joinToString("/")
    }

    private fun splitStemAndExtension(name: String): Pair<String, String> {
        val dotIdx = name.lastIndexOf('.')
        return if (dotIdx <= 0 || dotIdx == name.length - 1) {
            name to ""
        } else {
            name.substring(0, dotIdx) to name.substring(dotIdx)
        }
    }
}
