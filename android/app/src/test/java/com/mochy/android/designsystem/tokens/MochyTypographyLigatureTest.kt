package com.mochy.android.designsystem.tokens

import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.sp
import java.nio.ByteBuffer
import java.nio.file.Files
import java.nio.file.Path
import kotlin.io.path.extension
import kotlin.io.path.isRegularFile
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

/**
 * Verifies that every single `TextStyle` in [MochyTypography] suppresses ligatures
 * (`liga 0`, `clig 0`, `calt 0`), uses valid non-intermediate weights, and is backed by
 * bundled variable TTF files in `res/font/` plus `assets/fonts/OFL.txt` outside `res/font/`.
 */
class MochyTypographyLigatureTest {

    @Test
    fun everyMochyTypographyStyleSuppressesLigaturesAndMatchesWebScale() {
        val typography = MochyTypography.Default
        val namedStyles = typography.allNamedStyles()
        assertTrue("Expected at least 18 named typography styles", namedStyles.size >= 18)
        val styleNames = namedStyles.map { it.first }.toSet()
        assertTrue("allNamedStyles must include dockLabel", "dockLabel" in styleNames)
        assertTrue("allNamedStyles must include dockLabelMedium", "dockLabelMedium" in styleNames)

        for ((name, style) in namedStyles) {
            val features = style.fontFeatureSettings
            assertNotNull("Style '$name' must set fontFeatureSettings", features)
            assertTrue("Style '$name' missing 'liga 0' ($features)", features!!.contains("liga 0"))
            assertTrue("Style '$name' missing 'clig 0' ($features)", features.contains("clig 0"))
            assertTrue("Style '$name' missing 'calt 0' ($features)", features.contains("calt 0"))

            // Intermediate weight 450 is forbidden by design-system.md §2 (CJK snapping mismatch)
            assertNotEquals("Style '$name' must never use weight 450", 450, style.fontWeight?.weight)
        }

        // Tabular digits specifically enabled on metaMono
        assertTrue(typography.metaMono.fontFeatureSettings!!.contains("tnum 1"))
        assertEquals(FontFamily.Monospace, typography.code.fontFamily)
        assertEquals(FontFamily.Monospace, typography.codeSmall.fontFamily)
        assertEquals(FontFamily.Monospace, typography.metaMono.fontFamily)
        assertEquals(PlusJakartaSansFamily, typography.body.fontFamily)

        // Exact pixel/sp steps matching design-tokens.css & docs/android-ui-spec.md §3.1
        assertEquals(24f, typography.display2XL.fontSize.value, 1e-4f)
        assertEquals(32f, typography.display2XL.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.SemiBold, typography.display2XL.fontWeight)

        assertEquals(20f, typography.displayXL.fontSize.value, 1e-4f)
        assertEquals(28f, typography.displayXL.lineHeight.value, 1e-4f)

        assertEquals(18f, typography.pageTitle.fontSize.value, 1e-4f)
        assertEquals(26f, typography.pageTitle.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Medium, typography.pageTitle.fontWeight)

        assertEquals(16f, typography.heading.fontSize.value, 1e-4f)
        assertEquals(24f, typography.heading.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Medium, typography.heading.fontWeight)
        assertEquals(FontWeight.SemiBold, typography.headingSemiBold.fontWeight)

        assertEquals(14f, typography.body.fontSize.value, 1e-4f)
        assertEquals(22f, typography.body.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Normal, typography.body.fontWeight)
        assertEquals(FontWeight.Medium, typography.bodyMedium.fontWeight)

        assertEquals(13f, typography.code.fontSize.value, 1e-4f)
        assertEquals(20f, typography.code.lineHeight.value, 1e-4f)

        assertEquals(12f, typography.codeSmall.fontSize.value, 1e-4f)
        assertEquals(18f, typography.codeSmall.lineHeight.value, 1e-4f)

        assertEquals(12f, typography.caption.fontSize.value, 1e-4f)
        assertEquals(16f, typography.caption.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Medium, typography.captionMedium.fontWeight)

        assertEquals(11f, typography.meta.fontSize.value, 1e-4f)
        assertEquals(16f, typography.meta.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Medium, typography.metaMedium.fontWeight)

        assertEquals(10f, typography.labelSm.fontSize.value, 1e-4f)
        assertEquals(16f, typography.labelSm.lineHeight.value, 1e-4f)

        // DisplayPoster responsive linear interpolation: 32/40 at <= 390dp, 38/46 at 540dp, 44/52 at >= 690dp
        val posterMin = typography.displayPoster(320f)
        val posterMid = typography.displayPoster(540f)
        val posterMax = typography.displayPoster(800f)
        assertEquals(32f, posterMin.fontSize.value, 1e-4f)
        assertEquals(40f, posterMin.lineHeight.value, 1e-4f)
        assertEquals(38f, posterMid.fontSize.value, 1e-4f)
        assertEquals(46f, posterMid.lineHeight.value, 1e-4f)
        assertEquals(44f, posterMax.fontSize.value, 1e-4f)
        assertEquals(52f, posterMax.lineHeight.value, 1e-4f)
        assertEquals(FontWeight.Medium, posterMid.fontWeight)
    }

    @Test
    fun enforceHelperInjectsLigatureSuppressionIntoCustomStyles() {
        val raw = TextStyle(fontSize = 14.sp)
        val enforced = MochyFontFeatureSettings.enforce(raw)
        assertEquals(NO_LIGATURES, enforced.fontFeatureSettings)

        val enforcedTabular = MochyFontFeatureSettings.enforce(raw, tabularNums = true)
        assertEquals(NO_LIGATURES_TABULAR, enforcedTabular.fontFeatureSettings)
    }

    @Test
    fun bundledPlusJakartaSansVariableTtfsAndOflLicenseExistInAaptSafeLocations() {
        val appDir = resolveAndroidAppDirectory()
        val fontDir = appDir.resolve("src/main/res/font")
        val regularTtf = fontDir.resolve("plus_jakarta_sans_variable.ttf")
        val italicTtf = fontDir.resolve("plus_jakarta_sans_italic_variable.ttf")
        val oflAsset = appDir.resolve("src/main/assets/fonts/OFL.txt")

        assertTrue("Missing $regularTtf", Files.isRegularFile(regularTtf))
        assertTrue("Missing $italicTtf", Files.isRegularFile(italicTtf))
        assertTrue("Missing $oflAsset", Files.isRegularFile(oflAsset))

        val regularBytes = Files.readAllBytes(regularTtf)
        val italicBytes = Files.readAllBytes(italicTtf)
        assertTrue("Regular variable TTF unexpectedly small: ${regularBytes.size}", regularBytes.size > 30_000)
        assertTrue("Italic variable TTF unexpectedly small: ${italicBytes.size}", italicBytes.size > 30_000)

        // Verify valid TrueType (0x00010000) or OpenType ('OTTO') sfnt magic header & 'fvar' variable axis table
        for ((label, bytes) in listOf("regular" to regularBytes, "italic" to italicBytes)) {
            val magic = ByteBuffer.wrap(bytes, 0, 4).int
            assertTrue("Invalid sfnt header in $label TTF: 0x${magic.toString(16)}", magic == 0x00010000 || magic == 0x4F54544F)
            val ascii = String(bytes, Charsets.ISO_8859_1)
            assertTrue("Expected variable font 'fvar' table in $label TTF", ascii.contains("fvar"))
        }

        val oflText = String(Files.readAllBytes(oflAsset), Charsets.UTF_8)
        assertTrue("OFL.txt must contain SIL Open Font License text", oflText.contains("SIL OPEN FONT LICENSE"))

        // CRITICAL: AAPT2 rejects `.txt` inside `res/font/`; ensure only `.ttf`/`.otf`/`.xml` live in `res/font/`
        Files.list(fontDir).use { stream ->
            stream.filter { it.isRegularFile() }.forEach { file ->
                assertTrue(
                    "Disallowed file '${file.fileName}' inside res/font/ (breaks AAPT2)",
                    file.extension in setOf("ttf", "otf", "ttc", "xml"),
                )
            }
        }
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
}
