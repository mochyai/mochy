package com.mochy.android.arch

/**
 * Lexical and declaration scanner for Kotlin source files used by [ArchitectureVerifier].
 * Strips comments and string/character literals while preserving line numbers so structural
 * checks never false-positive on prose or test fixtures.
 */
internal object KotlinSourceScanner {

    data class DeclaredInterface(
        val name: String,
        val relativePath: String,
        val lineNo: Int,
    )

    fun extractPackage(stripped: String): String? =
        Regex("""(?m)^\s*package\s+([A-Za-z_][A-Za-z0-9_.]*)""")
            .find(stripped)
            ?.groupValues
            ?.get(1)

    fun extractImports(stripped: String): List<Pair<Int, String>> {
        val out = mutableListOf<Pair<Int, String>>()
        stripped.lines().forEachIndexed { idx, line ->
            val match = Regex("""^\s*import\s+([A-Za-z_][A-Za-z0-9_.*]*)""").find(line)
            if (match != null) {
                out += (idx + 1) to match.groupValues[1]
            }
        }
        return out
    }

    fun extractDeclaredStoreNames(stripped: String): Set<String> {
        val names = mutableSetOf<String>()
        val regex = Regex("""\b(?:class|object|interface)\s+([A-Za-z_][A-Za-z0-9_]*Store)\b""")
        for (match in regex.findAll(stripped)) {
            names += match.groupValues[1]
        }
        return names
    }

    fun extractNonCeremonialInterfaces(
        relativePath: String,
        stripped: String,
    ): List<DeclaredInterface> {
        val results = mutableListOf<DeclaredInterface>()
        val regex = Regex(
            """(?:^|[;\n{}])\s*((?:@[A-Za-z_][A-Za-z0-9_.]*(?:\([^)]*\))?\s+)*(?:(?:public|internal|private|protected|sealed|fun|annotation|expect|actual|external)\s+)*)interface\s+([A-Za-z_][A-Za-z0-9_]*)""",
        )
        for (match in regex.findAll(stripped)) {
            val modifiers = match.groupValues[1]
            val name = match.groupValues[2]
            val modTokens = modifiers.trim().split(Regex("""\s+""")).filter { it.isNotEmpty() }
            if ("sealed" in modTokens || "fun" in modTokens || "annotation" in modTokens) {
                continue
            }
            val lineNo = lineNumberAt(stripped, match.range.first)
            results += DeclaredInterface(name = name, relativePath = relativePath, lineNo = lineNo)
        }
        return results
    }

    fun extractClassAndObjectSupertypes(stripped: String): List<Pair<String, Set<String>>> {
        val results = mutableListOf<Pair<String, Set<String>>>()
        val declRegex = Regex("""\b(class|object)\s+([A-Za-z_][A-Za-z0-9_]*)""")
        for (match in declRegex.findAll(stripped)) {
            val keyword = match.groupValues[1]
            val implName = match.groupValues[2]
            val prefixStart = (match.range.first - 20).coerceAtLeast(0)
            val before = stripped.substring(prefixStart, match.range.first)
            if (keyword == "class" && Regex("""\bannotation\s+$""").containsMatchIn(before)) {
                continue
            }

            var pos = match.range.last + 1
            pos = skipWhitespace(stripped, pos)
            if (pos < stripped.length && stripped[pos] == '<') {
                pos = skipBalanced(stripped, pos, '<', '>')
                pos = skipWhitespace(stripped, pos)
            }
            pos = skipConstructorModifiers(stripped, pos)
            if (pos < stripped.length && stripped[pos] == '(') {
                pos = skipBalanced(stripped, pos, '(', ')')
                pos = skipWhitespace(stripped, pos)
            }
            if (pos >= stripped.length || stripped[pos] != ':') {
                continue
            }
            pos++ // skip ':'

            val superSegment = readSupertypeListSegment(stripped, pos)
            val supertypes = mutableSetOf<String>()
            for (entry in splitTopLevel(superSegment, ',')) {
                val trimmed = entry.trim()
                if (trimmed.isEmpty()) continue
                val headMatch = Regex("""^([A-Za-z_][A-Za-z0-9_.]*)""").find(trimmed) ?: continue
                val qualified = headMatch.groupValues[1]
                var afterName = headMatch.range.last + 1
                afterName = skipWhitespace(trimmed, afterName)
                if (afterName < trimmed.length && trimmed[afterName] == '<') {
                    afterName = skipBalanced(trimmed, afterName, '<', '>')
                    afterName = skipWhitespace(trimmed, afterName)
                }
                // A supertype followed immediately by '(' is a superclass constructor call, not an interface.
                val isSuperClassCall = afterName < trimmed.length && trimmed[afterName] == '('
                if (!isSuperClassCall) {
                    supertypes += qualified.substringAfterLast('.')
                }
            }
            if (supertypes.isNotEmpty()) {
                results += implName to supertypes
            }
        }
        return results
    }

    private fun readSupertypeListSegment(s: String, start: Int): String {
        var i = start
        var paren = 0
        var angle = 0
        while (i < s.length) {
            val c = s[i]
            when {
                c == '(' -> paren++
                c == ')' -> if (paren > 0) paren--
                c == '<' -> angle++
                c == '>' -> if (angle > 0) angle--
                c == '{' && paren == 0 && angle == 0 -> break
                c == ';' && paren == 0 && angle == 0 -> break
                c == '\n' && paren == 0 && angle == 0 -> {
                    val prevNonWs = s.substring(start, i).trimEnd().lastOrNull()
                    val nextTrimmed = s.substring(i + 1).trimStart()
                    val continuesNextLine = prevNonWs == ',' || prevNonWs == ':' ||
                        nextTrimmed.startsWith(",") || nextTrimmed.startsWith("by ")
                    if (!continuesNextLine) break
                }
            }
            if (paren == 0 && angle == 0 && s.startsWith("where", i) &&
                (i == start || !s[i - 1].isJavaIdentifierPart()) &&
                (i + 5 >= s.length || !s[i + 5].isJavaIdentifierPart())
            ) {
                break
            }
            i++
        }
        return s.substring(start, i)
    }

    fun skipWhitespace(s: String, start: Int): Int {
        var i = start
        while (i < s.length && s[i].isWhitespace()) i++
        return i
    }

    fun skipConstructorModifiers(s: String, start: Int): Int {
        var i = skipWhitespace(s, start)
        while (i < s.length) {
            if (s[i] == '@') {
                i++
                while (i < s.length && (s[i].isJavaIdentifierPart() || s[i] == '.')) i++
                i = skipWhitespace(s, i)
                if (i < s.length && s[i] == '(') {
                    i = skipBalanced(s, i, '(', ')')
                    i = skipWhitespace(s, i)
                }
                continue
            }
            val wordMatch = Regex("""^(public|internal|private|protected|constructor)\b""").find(s.substring(i))
            if (wordMatch != null) {
                i += wordMatch.value.length
                i = skipWhitespace(s, i)
                continue
            }
            break
        }
        return i
    }

    fun stripLeadingAnnotations(text: String): String {
        var s = text.trimStart()
        while (s.startsWith("@")) {
            var i = 1
            while (i < s.length && (s[i].isJavaIdentifierPart() || s[i] == '.' || s[i] == ':')) i++
            while (i < s.length && s[i].isWhitespace()) i++
            if (i < s.length && s[i] == '(') {
                i = skipBalanced(s, i, '(', ')')
            }
            s = s.substring(i).trimStart()
        }
        return s
    }

    fun skipBalanced(s: String, openPos: Int, openChar: Char, closeChar: Char): Int {
        var depth = 1
        var i = openPos + 1
        while (i < s.length && depth > 0) {
            when (s[i]) {
                openChar -> depth++
                closeChar -> depth--
            }
            i++
        }
        return i
    }

    fun splitTopLevel(s: String, delimiter: Char): List<String> {
        val parts = mutableListOf<String>()
        var paren = 0
        var angle = 0
        var brace = 0
        var last = 0
        for (i in s.indices) {
            when (s[i]) {
                '(' -> paren++
                ')' -> if (paren > 0) paren--
                '<' -> angle++
                '>' -> if (angle > 0) angle--
                '{' -> brace++
                '}' -> if (brace > 0) brace--
                delimiter -> if (paren == 0 && angle == 0 && brace == 0) {
                    parts += s.substring(last, i)
                    last = i + 1
                }
            }
        }
        parts += s.substring(last)
        return parts
    }

    fun lineNumberAt(s: String, offset: Int): Int {
        var line = 1
        val bound = offset.coerceAtMost(s.length)
        for (i in 0 until bound) {
            if (s[i] == '\n') line++
        }
        return line
    }

    fun stripCommentsAndStrings(source: String): String {
        val sb = StringBuilder(source.length)
        var i = 0
        val n = source.length
        while (i < n) {
            if (i + 1 < n && source[i] == '/' && source[i + 1] == '/') {
                i += 2
                while (i < n && source[i] != '\n') i++
                continue
            }
            if (i + 1 < n && source[i] == '/' && source[i + 1] == '*') {
                var depth = 1
                i += 2
                while (i < n && depth > 0) {
                    if (i + 1 < n && source[i] == '/' && source[i + 1] == '*') {
                        depth++
                        i += 2
                    } else if (i + 1 < n && source[i] == '*' && source[i + 1] == '/') {
                        depth--
                        i += 2
                    } else {
                        sb.append(if (source[i] == '\n') '\n' else ' ')
                        i++
                    }
                }
                continue
            }
            if (i + 2 < n && source[i] == '"' && source[i + 1] == '"' && source[i + 2] == '"') {
                sb.append("\"\"")
                i += 3
                while (i < n && !(i + 2 < n && source[i] == '"' && source[i + 1] == '"' && source[i + 2] == '"')) {
                    sb.append(if (source[i] == '\n') '\n' else ' ')
                    i++
                }
                i = (i + 3).coerceAtMost(n)
                continue
            }
            if (source[i] == '"') {
                sb.append('"')
                i++
                while (i < n) {
                    val c = source[i]
                    if (c == '\\' && i + 1 < n) {
                        sb.append("  ")
                        i += 2
                        continue
                    }
                    if (c == '"') {
                        sb.append('"')
                        i++
                        break
                    }
                    sb.append(if (c == '\n') '\n' else ' ')
                    i++
                }
                continue
            }
            if (source[i] == '\'') {
                sb.append('\'')
                i++
                while (i < n) {
                    val c = source[i]
                    if (c == '\\' && i + 1 < n) {
                        sb.append("  ")
                        i += 2
                        continue
                    }
                    if (c == '\'') {
                        sb.append('\'')
                        i++
                        break
                    }
                    sb.append(if (c == '\n') '\n' else ' ')
                    i++
                }
                continue
            }
            sb.append(source[i])
            i++
        }
        return sb.toString()
    }
}
