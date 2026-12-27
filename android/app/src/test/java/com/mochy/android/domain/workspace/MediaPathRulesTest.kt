package com.mochy.android.domain.workspace

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class MediaPathRulesTest {

    @Test
    fun classifiesDirectUrlsApiPathsRelativePathsAndStorageKeys() {
        assertTrue(MediaPathRules.isDirectHttpUrl("https://cdn.example.com/a.png"))
        assertTrue(MediaPathRules.isDirectHttpUrl("HTTP://localhost:8080/a.png"))
        assertFalse(MediaPathRules.isDirectHttpUrl("/api/files/1"))
        assertFalse(MediaPathRules.isDirectHttpUrl("attachments/a.png"))

        assertTrue(MediaPathRules.isApiPath("/api/files/123"))
        assertTrue(MediaPathRules.isApiPath("/API/attachments/9"))
        assertTrue(MediaPathRules.isApiPath("/api"))
        assertFalse(MediaPathRules.isApiPath("/apiary/file"))
        assertFalse(MediaPathRules.isApiPath("/static/logo.png"))

        assertTrue(MediaPathRules.isStorageKey("attachments/u1/image.png"))
        assertTrue(MediaPathRules.isStorageKey("obj-12345"))
        assertFalse(MediaPathRules.isStorageKey("https://cdn.example.com/a.png"))
        assertFalse(MediaPathRules.isStorageKey("/api/files/1"))
        assertFalse(MediaPathRules.isStorageKey("/uploads/a.png"))
        assertFalse(MediaPathRules.isStorageKey("content://media/external/images/1"))
        assertFalse(MediaPathRules.isStorageKey("   "))

        assertEquals(PreviewSourceKind.DIRECT_URL, MediaPathRules.classifyPreviewSourceKind("https://example.com/x.jpg"))
        assertEquals(PreviewSourceKind.API_PATH, MediaPathRules.classifyPreviewSourceKind("/api/media/x"))
        assertEquals(PreviewSourceKind.RELATIVE_PATH, MediaPathRules.classifyPreviewSourceKind("/uploads/x"))
        assertEquals(PreviewSourceKind.STORAGE_KEY, MediaPathRules.classifyPreviewSourceKind("bucket/key.png"))
        assertEquals(PreviewSourceKind.UNKNOWN, MediaPathRules.classifyPreviewSourceKind("mochy://space/a.md"))
        assertEquals(PreviewSourceKind.UNKNOWN, MediaPathRules.classifyPreviewSourceKind(""))

        assertTrue(MediaPathRules.requiresUrlResolution("bucket/key.png"))
        assertFalse(MediaPathRules.requiresUrlResolution("/api/media/x"))
        assertFalse(MediaPathRules.requiresUrlResolution("https://example.com/x.jpg"))
    }

    @Test
    fun detectsAuthCallbackUrisStrictly() {
        assertTrue(MediaPathRules.isAuthCallbackUri("mochy://auth/callback?code=abc&state=xyz"))
        assertTrue(MediaPathRules.isAuthCallbackUri("MOCHY://AUTH/callback/extra?code=abc"))
        assertFalse(MediaPathRules.isAuthCallbackUri("mochy://auth/other?code=abc"))
        assertFalse(MediaPathRules.isAuthCallbackUri("mochy://space/Documents/a.md"))
        assertFalse(MediaPathRules.isAuthCallbackUri("https://auth/callback?code=abc"))
        assertFalse(MediaPathRules.isAuthCallbackUri("not a valid :// uri"))
        assertFalse(MediaPathRules.isAuthCallbackUri(""))
    }

    @Test
    fun classifiesPreviewKindsAndEnforcesTextSizeConstant() {
        assertEquals(512 * 1024, MediaPathRules.MAX_TEXT_PREVIEW_BYTES)

        assertEquals(FilePreviewKind.MARKDOWN, MediaPathRules.classifyPreviewKind("README.md"))
        assertEquals(FilePreviewKind.CODE, MediaPathRules.classifyPreviewKind("Main.kt"))
        assertEquals(FilePreviewKind.JSON, MediaPathRules.classifyPreviewKind("data", "application/json"))
        assertEquals(FilePreviewKind.CSV, MediaPathRules.classifyPreviewKind("table.csv"))
        assertEquals(FilePreviewKind.IMAGE, MediaPathRules.classifyPreviewKind("photo.webp"))
        assertEquals(FilePreviewKind.PDF, MediaPathRules.classifyPreviewKind("doc.pdf"))
        assertEquals(FilePreviewKind.BINARY, MediaPathRules.classifyPreviewKind("archive.bin"))

        assertTrue(MediaPathRules.isTextPreviewKind(FilePreviewKind.MARKDOWN))
        assertTrue(MediaPathRules.isTextPreviewKind(FilePreviewKind.CODE))
        assertTrue(MediaPathRules.isTextPreviewKind(FilePreviewKind.JSON))
        assertTrue(MediaPathRules.isTextPreviewKind(FilePreviewKind.CSV))
        assertTrue(MediaPathRules.isTextPreviewKind(FilePreviewKind.TEXT))

        assertTrue(MediaPathRules.isBinaryPreviewKind(FilePreviewKind.IMAGE))
        assertTrue(MediaPathRules.isBinaryPreviewKind(FilePreviewKind.PDF))
        assertTrue(MediaPathRules.isBinaryPreviewKind(FilePreviewKind.BINARY))
    }
}
