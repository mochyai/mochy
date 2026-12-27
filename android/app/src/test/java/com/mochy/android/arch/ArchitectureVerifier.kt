package com.mochy.android.arch

/**
 * Five-layer unidirectional architecture verifier for `com.mochy.android`:
 * - Validates layer ownership (`domain`, `transport`, `stores`, `designsystem`, `shared`, `features.<name>`, `app`)
 * - Enforces downward-only dependency edges and `allowedFeatureEdges = emptySet()`
 * - Keeps L0 pure Kotlin and L1 the sole owner of HTTP/KeyStore/SharedPreferences/CustomTabs
 * - Enforces L2 store isolation (zero sibling store references) and `private` `*Client` fields
 * - Rejects ceremonial single-implementation interfaces across `src/main` + `src/test`
 * - Delegates layer/hygiene token bans to [ArchitectureRules]
 */
internal object ArchitectureVerifier {

    data class SourceUnit(
        val relativePath: String,
        val content: String,
        val isTest: Boolean = false,
    )

    val declaredFeatures: Set<String>
        get() = ArchitectureRules.declaredFeatures

    val allowedFeatureEdges: Set<Pair<String, String>>
        get() = ArchitectureRules.allowedFeatureEdges

    fun verify(units: List<SourceUnit>): List<String> {
        val mainUnits = units.filter { !it.isTest }
        if (mainUnits.isEmpty()) {
            return listOf("No production Kotlin files found under src/main/java/com/mochy/android")
        }

        val violations = mutableListOf<String>()
        val strippedByUnit = units.associateWith { KotlinSourceScanner.stripCommentsAndStrings(it.content) }

        val declaredL2Stores = mutableMapOf<String, MutableSet<String>>()
        for (unit in mainUnits) {
            val stripped = strippedByUnit.getValue(unit)
            val pkg = KotlinSourceScanner.extractPackage(stripped) ?: continue
            if (ArchitectureRules.classifyLayer(pkg) == "stores") {
                declaredL2Stores[unit.relativePath] =
                    KotlinSourceScanner.extractDeclaredStoreNames(stripped).toMutableSet()
            }
        }

        for (unit in mainUnits) {
            val stripped = strippedByUnit.getValue(unit)
            val pkg = KotlinSourceScanner.extractPackage(stripped)
            if (pkg == null) {
                violations += "${unit.relativePath}: missing package declaration"
                continue
            }
            val expectedPkg = ArchitectureRules.expectedPackageFromPath(unit.relativePath)
            if (expectedPkg != null && pkg != expectedPkg) {
                violations += "${unit.relativePath}: package '$pkg' does not match path package '$expectedPkg'"
            }

            val sourceLayer = ArchitectureRules.classifyLayer(pkg)
            if (sourceLayer == null) {
                violations += "${unit.relativePath}: package '$pkg' does not belong to any declared layer " +
                    "(domain, transport, stores, designsystem, shared, features.<declared>, app)"
                continue
            }

            checkImportsAndBoundaries(
                unit = unit,
                stripped = stripped,
                sourceLayer = sourceLayer,
                imports = KotlinSourceScanner.extractImports(stripped),
                ownStores = declaredL2Stores[unit.relativePath].orEmpty(),
                violations = violations,
            )
        }

        checkSingleImplementationInterfaces(units, strippedByUnit, violations)
        return violations
    }

    private fun checkImportsAndBoundaries(
        unit: SourceUnit,
        stripped: String,
        sourceLayer: String,
        imports: List<Pair<Int, String>>,
        ownStores: Set<String>,
        violations: MutableList<String>,
    ) {
        val rootPkg = ArchitectureRules.ROOT_PKG
        val allowedInternalLayers = ArchitectureRules.allowedTargetsFor(sourceLayer)
        val nonStoreImportedTypes = mutableSetOf<String>()

        for ((lineNo, imported) in imports) {
            for (banned in ArchitectureRules.globallyBannedPrefixes) {
                if (imported.startsWith(banned) || imported == banned.removeSuffix(".")) {
                    violations += "${unit.relativePath}:$lineNo: banned Material dependency import '$imported'"
                }
            }

            if (sourceLayer == "domain") {
                for (forbidden in ArchitectureRules.domainForbiddenPrefixes) {
                    if (imported.startsWith(forbidden) || imported == forbidden.removeSuffix(".")) {
                        violations += "${unit.relativePath}:$lineNo: L0 domain must stay pure Kotlin; forbidden import '$imported'"
                    }
                }
                if (imported.endsWith(".SharedPreferences") || imported.endsWith(".KeyStore")) {
                    violations += "${unit.relativePath}:$lineNo: L0 domain must not import '$imported'"
                }
            }

            if (sourceLayer != "transport") {
                for (exclusive in ArchitectureRules.transportExclusivePrefixes) {
                    if (imported.startsWith(exclusive) || imported == exclusive.removeSuffix(".")) {
                        violations += "${unit.relativePath}:$lineNo: '$imported' is restricted exclusively to L1 transport (found in $sourceLayer)"
                    }
                }
            }

            if (imported.startsWith("$rootPkg.")) {
                if (imported == "$rootPkg.R" || imported.startsWith("$rootPkg.R.") || imported == "$rootPkg.BuildConfig") {
                    if (sourceLayer == "domain") {
                        violations += "${unit.relativePath}:$lineNo: L0 domain must not import '$imported'"
                    }
                    continue
                }
                val isWildcard = imported.endsWith(".*")
                val targetPkg = if (isWildcard) {
                    imported.removeSuffix(".*")
                } else {
                    imported.substringBeforeLast('.', missingDelimiterValue = imported)
                }
                val targetLayer = ArchitectureRules.classifyLayer(targetPkg)
                    ?: ArchitectureRules.classifyLayer(imported)
                if (targetLayer == null) {
                    violations += "${unit.relativePath}:$lineNo: import '$imported' targets undeclared layer"
                    continue
                }

                if (targetLayer != "stores" && !isWildcard) {
                    nonStoreImportedTypes += imported.substringAfterLast('.')
                }

                if (targetLayer == sourceLayer) {
                    if (sourceLayer == "stores") {
                        if (isWildcard) {
                            violations += "${unit.relativePath}:$lineNo: wildcard import '$imported' is forbidden inside L2 stores"
                        } else {
                            val simple = imported.substringAfterLast('.')
                            if (simple.endsWith("Store") && simple !in ownStores) {
                                violations += "${unit.relativePath}:$lineNo: L2 store-to-store import '$imported' is forbidden; coordinate stores in L4 AppContainer"
                            }
                        }
                    }
                    continue
                }

                if (sourceLayer.startsWith("features.") && targetLayer.startsWith("features.")) {
                    val fromFeature = sourceLayer.removePrefix("features.")
                    val toFeature = targetLayer.removePrefix("features.")
                    if ((fromFeature to toFeature) !in allowedFeatureEdges) {
                        violations += "${unit.relativePath}:$lineNo: forbidden cross-feature import '$imported' ($fromFeature -> $toFeature)"
                    }
                    continue
                }

                if (targetLayer !in allowedInternalLayers) {
                    violations += "${unit.relativePath}:$lineNo: forbidden upward or cross-layer import '$imported' ($sourceLayer -> $targetLayer)"
                }
            }
        }

        checkInlineQualifiedReferences(unit, stripped, sourceLayer, violations)
        ArchitectureRules.checkGlobalAndLayerHygieneRules(unit, stripped, sourceLayer, violations)

        if (sourceLayer == "stores") {
            ArchitectureRules.checkStoreIsolationAndClientEncapsulation(
                unit = unit,
                stripped = stripped,
                ownStores = ownStores,
                nonStoreImportedTypes = nonStoreImportedTypes,
                violations = violations,
            )
        }
    }

    private fun checkInlineQualifiedReferences(
        unit: SourceUnit,
        stripped: String,
        sourceLayer: String,
        violations: MutableList<String>,
    ) {
        stripped.lines().forEachIndexed { idx, rawLine ->
            val trimmed = rawLine.trim()
            if (trimmed.startsWith("package ") || trimmed.startsWith("import ")) return@forEachIndexed
            val lineNo = idx + 1

            if (sourceLayer == "domain") {
                for (forbidden in listOf("android.", "androidx.", "okhttp3.", "SharedPreferences", "KeyStore")) {
                    if (ArchitectureRules.containsQualifiedToken(trimmed, forbidden)) {
                        violations += "${unit.relativePath}:$lineNo: L0 domain must not reference '$forbidden'"
                    }
                }
            }
            if (sourceLayer != "transport") {
                for (exclusive in listOf("okhttp3.", "android.content.SharedPreferences", "java.security.KeyStore", "javax.crypto.", "androidx.browser.")) {
                    if (ArchitectureRules.containsQualifiedToken(trimmed, exclusive)) {
                        violations += "${unit.relativePath}:$lineNo: '$exclusive' is restricted exclusively to L1 transport"
                    }
                }
            }
        }
    }

    private fun checkSingleImplementationInterfaces(
        units: List<SourceUnit>,
        strippedByUnit: Map<SourceUnit, String>,
        violations: MutableList<String>,
    ) {
        val declaredInterfaces = units.filter { !it.isTest }.flatMap { unit ->
            KotlinSourceScanner.extractNonCeremonialInterfaces(unit.relativePath, strippedByUnit.getValue(unit))
        }
        if (declaredInterfaces.isEmpty()) return

        val implementationsByInterface = mutableMapOf<String, MutableSet<String>>()
        for (unit in units) {
            val stripped = strippedByUnit.getValue(unit)
            for ((implName, supertypes) in KotlinSourceScanner.extractClassAndObjectSupertypes(stripped)) {
                for (superSimpleName in supertypes) {
                    implementationsByInterface
                        .getOrPut(superSimpleName) { mutableSetOf() }
                        .add("${unit.relativePath}::$implName")
                }
            }
        }

        for (iface in declaredInterfaces) {
            val impls = implementationsByInterface[iface.name].orEmpty()
            if (impls.size < 2) {
                violations += "${iface.relativePath}:${iface.lineNo}: interface '${iface.name}' has ${impls.size} " +
                    "implementation(s) across src/main + src/test (minimum 2 required; avoid single-impl interfaces)"
            }
        }
    }
}
