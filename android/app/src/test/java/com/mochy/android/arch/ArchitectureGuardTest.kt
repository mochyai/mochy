package com.mochy.android.arch

import com.mochy.android.arch.ArchitectureVerifier.SourceUnit
import java.nio.file.Files
import java.nio.file.Path
import kotlin.io.path.extension
import kotlin.io.path.invariantSeparatorsPathString
import kotlin.io.path.isRegularFile
import kotlin.io.path.readText
import kotlin.io.path.relativeTo
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Mechanical architecture gate verifying both the live `src/main` + `src/test` source tree
 * and synthetic mutation samples so no rule can silently regress.
 */
class ArchitectureGuardTest {

    @Test
    fun liveSourceTreeObeysAllFiveLayerAndZeroSingleImplRules() {
        val appDir = resolveAndroidAppDirectory()
        val mainRoot = appDir.resolve("src/main/java/com/mochy/android")
        assertTrue("Expected production source root at $mainRoot", Files.isDirectory(mainRoot))

        val units = mutableListOf<SourceUnit>()
        units += collectKotlinFiles(appDir, appDir.resolve("src/main/java/com/mochy/android"), isTest = false)
        units += collectKotlinFiles(appDir, appDir.resolve("src/test/java"), isTest = true)
        units += collectKotlinFiles(appDir, appDir.resolve("src/androidTest/java"), isTest = true)

        val violations = ArchitectureVerifier.verify(units)
        assertTrue(
            "Architecture violations detected (${violations.size}):\n" + violations.joinToString("\n"),
            violations.isEmpty(),
        )
    }

    @Test
    fun syntheticVerifierRejectsCrossFeatureImport() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/features/chat/ChatView.kt",
                content = """
                    package com.mochy.android.features.chat
                    import com.mochy.android.features.settings.SettingsPane
                    class ChatView
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("forbidden cross-feature import") && it.contains("chat -> settings") })
    }

    @Test
    fun syntheticVerifierRejectsUpwardImportsAndUndeclaredPackages() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/domain/BadDomain.kt",
                content = """
                    package com.mochy.android.domain
                    import com.mochy.android.transport.TransportConfig
                    class BadDomain
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/shared/BadShared.kt",
                content = """
                    package com.mochy.android.shared
                    import com.mochy.android.stores.PreferencesStore
                    import com.mochy.android.features.chat.ChatFeatureBoundary
                    class BadShared
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/misc/RogueHelper.kt",
                content = """
                    package com.mochy.android.misc
                    class RogueHelper
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("domain -> transport") })
        assertTrue(violations.any { it.contains("shared -> stores") })
        assertTrue(violations.any { it.contains("shared -> features.chat") })
        assertTrue(violations.any { it.contains("com.mochy.android.misc") && it.contains("declared layer") })
    }

    @Test
    fun syntheticVerifierRejectsNonPrivateStoreClientsAndStoreToStoreReferences() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/transport/auth/CredentialStore.kt",
                content = """
                    package com.mochy.android.transport.auth
                    interface CredentialStore
                    class KeystoreCredentialStore : CredentialStore
                    class InMemoryCredentialStore : CredentialStore
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/stores/LeakyChatStore.kt",
                content = """
                    package com.mochy.android.stores
                    import com.mochy.android.transport.http.HTTPClient
                    import com.mochy.android.transport.auth.CredentialStore
                    class LeakyChatStore(
                        val publicClient: HTTPClient,
                        private val credentialStore: CredentialStore,
                        private val peerStore: SiblingSessionStore,
                    ) {
                        internal val secondaryClient: HTTPClient = publicClient
                        fun exposeClient(): HTTPClient = publicClient
                    }
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("publicClient") && it.contains("must be private") })
        assertTrue(violations.any { it.contains("secondaryClient") && it.contains("must be private") })
        assertTrue(violations.any { it.contains("exposeClient") && it.contains("must be private") })
        assertTrue(violations.any { it.contains("SiblingSessionStore") })
        assertTrue(violations.none { it.contains("CredentialStore") })
    }

    @Test
    fun syntheticVerifierRejectsOkHttpAndPlatformApisOutsideTransportAndDomainImpurity() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/domain/ImpureDomain.kt",
                content = """
                    package com.mochy.android.domain
                    import android.os.Bundle
                    class ImpureDomain
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/features/chat/DirectHttpFeature.kt",
                content = """
                    package com.mochy.android.features.chat
                    import okhttp3.OkHttpClient
                    import android.content.SharedPreferences
                    class DirectHttpFeature
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("L0 domain must stay pure Kotlin") && it.contains("android.os.Bundle") })
        assertTrue(violations.any { it.contains("okhttp3.OkHttpClient") && it.contains("restricted exclusively to L1 transport") })
        assertTrue(violations.any { it.contains("android.content.SharedPreferences") && it.contains("restricted exclusively to L1 transport") })
    }

    @Test
    fun syntheticVerifierRejectsSingleImplInterfaceAndAllowsDualImplSealedAndFunInterfaces() {
        val failingUnits = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/transport/CeremonialRepo.kt",
                content = """
                    package com.mochy.android.transport
                    interface CeremonialRepo {
                        fun fetch(): String
                    }
                    class RealCeremonialRepo(
                        private val endpoint: String = "https://example.invalid",
                    ) : CeremonialRepo {
                        override fun fetch(): String = endpoint
                    }
                """.trimIndent(),
            ),
        )
        val failViolations = ArchitectureVerifier.verify(failingUnits)
        assertTrue(failViolations.any { it.contains("interface 'CeremonialRepo' has 1 implementation(s)") })

        val passingUnits = failingUnits + listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/domain/Events.kt",
                content = """
                    package com.mochy.android.domain
                    sealed interface StreamOutcome {
                        data object Done : StreamOutcome
                    }
                    fun interface ClockSource {
                        fun nowMillis(): Long
                    }
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/test/java/com/mochy/android/transport/FakeCeremonialRepo.kt",
                content = """
                    package com.mochy.android.transport
                    class FakeCeremonialRepo : CeremonialRepo {
                        override fun fetch(): String = "fake"
                    }
                """.trimIndent(),
                isTest = true,
            ),
        )
        val passViolations = ArchitectureVerifier.verify(passingUnits)
        assertTrue(
            "Expected dual-impl + sealed + fun interface to pass, got: $passViolations",
            passViolations.isEmpty(),
        )
    }

    @Test
    fun syntheticVerifierRejectsAppContainerAndInlineAppFqnOutsideApp() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/features/chat/LeakyFeature.kt",
                content = """
                    package com.mochy.android.features.chat
                    class LeakyFeature(val root: AppContainer) {
                        fun helper(): String = com.mochy.android.app.AppNavigationState.KEY_SELECTED_TAB
                    }
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("'AppContainer'") && it.contains("outside L4 app") })
        assertTrue(violations.any { it.contains("com.mochy.android.app.") && it.contains("outside L4 app") })
    }

    @Test
    fun syntheticVerifierRejectsBitmapFactoryInAppAndGlobalScopeRunBlockingAndRawCollect() {
        val units = listOf(
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/app/BadOverlay.kt",
                content = """
                    package com.mochy.android.app
                    import android.graphics.BitmapFactory
                    import kotlinx.coroutines.GlobalScope
                    import kotlinx.coroutines.runBlocking
                    fun decode(bytes: ByteArray) = BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
                    fun spawn() { GlobalScope }
                    fun block() { runBlocking {} }
                """.trimIndent(),
            ),
            SourceUnit(
                relativePath = "src/main/java/com/mochy/android/features/settings/BadScreen.kt",
                content = """
                    package com.mochy.android.features.settings
                    fun render(flow: Any) {
                        val state = flow.collectAsState()
                        val ok = flow.collectAsStateWithLifecycle()
                    }
                """.trimIndent(),
            ),
        )
        val violations = ArchitectureVerifier.verify(units)
        assertTrue(violations.any { it.contains("BitmapFactory") && it.contains("forbidden in L4 app") })
        assertTrue(violations.any { it.contains("'GlobalScope'") })
        assertTrue(violations.any { it.contains("'runBlocking'") })
        assertTrue(violations.any { it.contains(".collectAsState(") && it.contains("collectAsStateWithLifecycle") })
        assertTrue(violations.none { it.contains("val ok") })
    }

    private fun resolveAndroidAppDirectory(): Path {
        val cwd = Path.of(System.getProperty("user.dir")).toAbsolutePath().normalize()
        val candidates = listOfNotNull(
            cwd,
            cwd.resolve("app"),
            cwd.resolve("android/app"),
            cwd.parent?.resolve("app"),
        )
        return candidates.firstOrNull {
            Files.isDirectory(it.resolve("src/main/java/com/mochy/android"))
        } ?: error("Cannot locate android/app directory from CWD=$cwd")
    }

    private fun collectKotlinFiles(appDir: Path, root: Path, isTest: Boolean): List<SourceUnit> {
        if (!Files.isDirectory(root)) return emptyList()
        val out = mutableListOf<SourceUnit>()
        Files.walk(root).use { stream ->
            stream.filter { it.isRegularFile() && it.extension == "kt" }
                .sorted()
                .forEach { file ->
                    out += SourceUnit(
                        relativePath = file.relativeTo(appDir).invariantSeparatorsPathString,
                        content = file.readText(),
                        isTest = isTest,
                    )
                }
        }
        return out
    }
}
