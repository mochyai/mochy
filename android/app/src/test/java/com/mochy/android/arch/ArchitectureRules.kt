package com.mochy.android.arch

import com.mochy.android.arch.ArchitectureVerifier.SourceUnit

/**
 * Rule definitions and focused mechanical source checks backing [ArchitectureVerifier].
 */
internal object ArchitectureRules {
    const val ROOT_PKG = "com.mochy.android"

    val declaredFeatures: Set<String> = setOf(
        "sidebar",
        "chat",
        "cloudspace",
        "environments",
        "settings",
        "onboarding",
    )

    val allowedFeatureEdges: Set<Pair<String, String>> = emptySet()

    private val staticAllowedTargets: Map<String, Set<String>> = mapOf(
        "domain" to emptySet(),
        "transport" to setOf("domain"),
        "stores" to setOf("domain", "transport"),
        "designsystem" to setOf("domain"),
        "shared" to setOf("domain", "designsystem"),
    )

    val domainForbiddenPrefixes: List<String> = listOf(
        "android.",
        "androidx.",
        "okhttp3.",
        "java.security.KeyStore",
        "javax.crypto.",
        "java.net.HttpURLConnection",
    )

    val transportExclusivePrefixes: List<String> = listOf(
        "okhttp3.",
        "android.content.SharedPreferences",
        "androidx.security.crypto.",
        "java.security.KeyStore",
        "android.security.keystore.",
        "javax.crypto.",
        "androidx.browser.",
        "java.net.HttpURLConnection",
    )

    val globallyBannedPrefixes: List<String> = listOf(
        "androidx.compose.material.",
        "androidx.compose.material3.",
    )

    private val appContainerTokenRegex = Regex("""\bAppContainer\b""")
    private val bitmapFactoryRegex = Regex("""\bBitmapFactory\b""")
    private val globalScopeRegex = Regex("""\bGlobalScope\b""")
    private val runBlockingRegex = Regex("""\brunBlocking\b""")
    private val rawCollectAsStateRegex = Regex("""\.collectAsState\s*\(""")
    private val storeTokenRegex = Regex("""\b([A-Z][A-Za-z0-9_]*Store)\b""")

    fun allowedTargetsFor(sourceLayer: String): Set<String> {
        staticAllowedTargets[sourceLayer]?.let { return it }
        if (sourceLayer.startsWith("features.")) {
            return setOf("domain", "stores", "designsystem", "shared", sourceLayer)
        }
        if (sourceLayer == "app") {
            return setOf("domain", "transport", "stores", "designsystem", "shared") +
                declaredFeatures.map { "features.$it" }
        }
        return emptySet()
    }

    fun classifyLayer(pkg: String): String? {
        if (!pkg.startsWith("$ROOT_PKG.")) return null
        val segments = pkg.removePrefix("$ROOT_PKG.").split('.')
        return when (val top = segments.firstOrNull()) {
            "domain", "transport", "stores", "designsystem", "shared", "app" -> top
            "features" -> {
                val feature = segments.getOrNull(1) ?: return null
                if (feature in declaredFeatures) "features.$feature" else null
            }
            else -> null
        }
    }

    fun expectedPackageFromPath(relativePath: String): String? {
        val normalized = relativePath.replace('\\', '/')
        val idx = normalized.indexOf("com/mochy/android/")
        if (idx < 0) return null
        val subPath = normalized.substring(idx).substringBeforeLast('/', missingDelimiterValue = "")
        return if (subPath.isEmpty()) null else subPath.replace('/', '.')
    }

    fun containsQualifiedToken(line: String, token: String): Boolean {
        val idx = line.indexOf(token)
        if (idx < 0) return false
        val beforeOk = idx == 0 || !line[idx - 1].isJavaIdentifierPart()
        val end = idx + token.length
        val afterOk = token.endsWith(".") || end >= line.length || !line[end].isJavaIdentifierPart()
        return beforeOk && afterOk
    }

    fun checkGlobalAndLayerHygieneRules(
        unit: SourceUnit,
        stripped: String,
        sourceLayer: String,
        violations: MutableList<String>,
    ) {
        stripped.lines().forEachIndexed { idx, rawLine ->
            val trimmed = rawLine.trim()
            val lineNo = idx + 1
            if (trimmed.startsWith("package ")) return@forEachIndexed

            if (sourceLayer != "app") {
                if (appContainerTokenRegex.containsMatchIn(trimmed)) {
                    violations += "${unit.relativePath}:$lineNo: 'AppContainer' must not be referenced outside L4 app (found in $sourceLayer)"
                }
                if (!trimmed.startsWith("import ") && containsQualifiedToken(trimmed, "$ROOT_PKG.app.")) {
                    violations += "${unit.relativePath}:$lineNo: inline reference to '$ROOT_PKG.app.' is forbidden outside L4 app"
                }
            } else if (bitmapFactoryRegex.containsMatchIn(trimmed)) {
                violations += "${unit.relativePath}:$lineNo: 'BitmapFactory' is forbidden in L4 app; decode lazily in shared media"
            }

            if (trimmed.startsWith("import ")) return@forEachIndexed

            if (globalScopeRegex.containsMatchIn(trimmed)) {
                violations += "${unit.relativePath}:$lineNo: 'GlobalScope' is forbidden in production code; use a lifecycle-scoped CoroutineScope"
            }
            if (runBlockingRegex.containsMatchIn(trimmed)) {
                violations += "${unit.relativePath}:$lineNo: 'runBlocking' is forbidden in production code; use suspend functions"
            }
            if (rawCollectAsStateRegex.containsMatchIn(trimmed)) {
                violations += "${unit.relativePath}:$lineNo: raw '.collectAsState(' is forbidden; use '.collectAsStateWithLifecycle('"
            }
        }
    }

    fun checkStoreIsolationAndClientEncapsulation(
        unit: SourceUnit,
        stripped: String,
        ownStores: Set<String>,
        nonStoreImportedTypes: Set<String>,
        violations: MutableList<String>,
    ) {
        val lines = stripped.lines()
        for ((idx, line) in lines.withIndex()) {
            val trimmed = line.trim()
            if (trimmed.startsWith("package ") || trimmed.startsWith("import ")) continue
            val lineNo = idx + 1
            for (match in storeTokenRegex.findAll(line)) {
                val token = match.groupValues[1]
                if (token !in ownStores && token !in nonStoreImportedTypes) {
                    violations += "${unit.relativePath}:$lineNo: L2 store references another store '$token'; cross-store coordination belongs in L4 AppContainer"
                }
            }
        }

        val classHeaderRegex = Regex("""\bclass\s+[A-Za-z_][A-Za-z0-9_]*""")
        for (match in classHeaderRegex.findAll(stripped)) {
            var pos = match.range.last + 1
            pos = KotlinSourceScanner.skipWhitespace(stripped, pos)
            if (pos < stripped.length && stripped[pos] == '<') {
                pos = KotlinSourceScanner.skipBalanced(stripped, pos, '<', '>')
            }
            pos = KotlinSourceScanner.skipConstructorModifiers(stripped, pos)
            if (pos < stripped.length && stripped[pos] == '(') {
                val closeParen = KotlinSourceScanner.skipBalanced(stripped, pos, '(', ')')
                val paramsText = stripped.substring(pos + 1, (closeParen - 1).coerceAtLeast(pos + 1))
                for (param in KotlinSourceScanner.splitTopLevel(paramsText, ',')) {
                    val cleaned = KotlinSourceScanner.stripLeadingAnnotations(param).trim()
                    if (cleaned.isEmpty()) continue
                    val beforeColon = cleaned.substringBefore(':')
                    if (!Regex("""\b(val|var)\b""").containsMatchIn(beforeColon)) continue
                    val typePart = cleaned.substringAfter(':', missingDelimiterValue = "").substringBefore('=').trim()
                    val propName = beforeColon.trim().split(Regex("""\s+""")).lastOrNull().orEmpty()
                    if (isClientTypeOrName(typePart, propName) && !hasPrivateModifier(beforeColon)) {
                        val lineNo = KotlinSourceScanner.lineNumberAt(stripped, pos)
                        violations += "${unit.relativePath}:$lineNo: L2 store constructor property '$propName' of *Client must be private"
                    }
                }
            }
        }

        for ((idx, line) in lines.withIndex()) {
            val lineNo = idx + 1
            val cleaned = KotlinSourceScanner.stripLeadingAnnotations(line).trim()
            val propMatch = Regex("""^((?:[a-z]+\s+)*)(val|var)\s+([A-Za-z_][A-Za-z0-9_]*)\s*(?::\s*([^=;{]+))?""").find(cleaned)
            if (propMatch != null) {
                val modifiers = propMatch.groupValues[1]
                val propName = propMatch.groupValues[3]
                val propType = propMatch.groupValues[4].trim()
                if (isClientTypeOrName(propType, propName) && !hasPrivateModifier(modifiers)) {
                    violations += "${unit.relativePath}:$lineNo: L2 store property '$propName' exposing *Client must be private"
                }
            }

            val funMatch = Regex("""^((?:[a-z]+\s+)*)fun\s+([A-Za-z_][A-Za-z0-9_]*)\s*\([^)]*\)\s*:\s*([A-Za-z0-9_.,<>\s?]+)""").find(cleaned)
            if (funMatch != null) {
                val modifiers = funMatch.groupValues[1]
                val funName = funMatch.groupValues[2]
                val returnType = funMatch.groupValues[3].substringBefore('{').substringBefore('=').trim()
                if (isClientType(returnType) && !hasPrivateModifier(modifiers)) {
                    violations += "${unit.relativePath}:$lineNo: L2 store function '$funName' returning '$returnType' must be private"
                }
            }
        }
    }

    private fun isClientTypeOrName(typePart: String, propName: String): Boolean =
        isClientType(typePart) || (typePart.isEmpty() && (propName == "client" || propName.endsWith("Client")))

    private fun isClientType(typePart: String): Boolean {
        if (typePart.isEmpty()) return false
        val rawBase = typePart.substringBefore('<').trim().removeSuffix("?").substringAfterLast('.')
        return rawBase.endsWith("Client")
    }

    private fun hasPrivateModifier(prefix: String): Boolean =
        Regex("""\bprivate\b""").containsMatchIn(prefix)
}
