package com.mochy.android.transport.local

import com.mochy.android.domain.ServerIdentityScope
import com.mochy.android.domain.auth.PKCE
import com.mochy.android.domain.auth.ServerProfile
import com.mochy.android.domain.auth.UserInfo
import com.mochy.android.domain.chat.BranchSummary
import com.mochy.android.domain.chat.ConversationSummary
import com.mochy.android.domain.chat.DraftAttachment
import com.mochy.android.domain.session.DisplayPreferences
import com.mochy.android.domain.session.ExternalLinkOpenMode
import com.mochy.android.domain.session.FileInspectorStyle
import com.mochy.android.domain.session.LightStyle
import com.mochy.android.domain.session.SessionPanelLayout
import com.mochy.android.domain.session.ThemeMode
import com.mochy.android.transport.auth.ServerRegistryPersistence
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class LocalPersistenceTest {

    @Test
    fun serverRegistryPersistsServersActiveScopePendingPkceAndUserInfo() {
        val prefs = FakeSharedPreferences()
        val registry = ServerRegistryPersistence(prefs)
        val scope = ServerIdentityScope(serverId = "srv-cloud", userSub = "sub-1")
        val profile = ServerProfile(
            id = "srv-cloud",
            displayName = "Team Server",
            baseUrl = "https://mochy.example.test",
            identityKind = "oidc",
            lastConnectedAtEpochMs = 1_700_000_000_000L,
            lastUserSub = "sub-1",
            lastUserLabel = "Alice",
        )
        val pkce = PKCE.generateChallengePair()
        val userInfo = UserInfo(sub = "sub-1", name = "Alice", email = "alice@example.test")

        registry.upsertServer(profile)
        registry.saveActiveScope(scope)
        registry.savePendingAuth(serverId = "srv-cloud", challengePair = pkce, createdAtEpochMs = 1234L)
        registry.saveCachedUserInfo(scope, userInfo)

        // Fresh instance backed by the same SharedPreferences verifies JSON persistence.
        val reloaded = ServerRegistryPersistence(prefs)
        assertEquals(listOf(profile), reloaded.loadServers())
        assertEquals(scope, reloaded.loadActiveScope())
        val pending = reloaded.loadPendingAuth()
        assertEquals("srv-cloud", pending?.serverId)
        assertEquals(pkce, pending?.challengePair)
        assertEquals(1234L, pending?.createdAtEpochMs)
        assertEquals(userInfo, reloaded.loadCachedUserInfo(scope))

        reloaded.removeServer("srv-cloud")
        assertTrue(reloaded.loadServers().isEmpty())
        assertNull(reloaded.loadActiveScope())
        assertNull(reloaded.loadPendingAuth())
        assertNull(reloaded.loadCachedUserInfo(scope))
    }

    @Test
    fun displayPreferencesRoundTripsAllFieldsAndRecoversFromCorruptJson() {
        val prefs = FakeSharedPreferences()
        val persistence = LocalPreferencesPersistence(prefs)

        assertEquals(DisplayPreferences(), persistence.load())

        val custom = DisplayPreferences(
            themeMode = ThemeMode.DARK,
            lightStyle = LightStyle.CLASSIC,
            accentPresetId = "pine",
            customAccentHex = "#2A8F6B",
            showShadow = false,
            immersiveChat = false,
            conversationListCompact = true,
            hideSubagentConversations = true,
            conversationRunningHalo = false,
            sessionPanelLayout = SessionPanelLayout.DRAWER,
            secondaryLongContentAutoCollapse = false,
            reasoningShowHeader = true,
            hideTimestamp = true,
            toolCallCompact = false,
            mergeToolCalls = true,
            autoExpandStreamingTools = false,
            conversationPeek = false,
            fileInspectorStyle = FileInspectorStyle.TAPERED,
            hapticsEnabled = false,
            ambientSoundEnabled = false,
            pushNotificationsEnabled = false,
            externalLinkOpenMode = ExternalLinkOpenMode.SYSTEM_BROWSER,
        )
        persistence.save(custom)
        assertEquals(custom, LocalPreferencesPersistence(prefs).load())

        prefs.edit().putString("prefs.display_preferences", "{not-valid-json").apply()
        assertEquals(DisplayPreferences(), persistence.load())

        persistence.save(custom)
        persistence.reset()
        assertEquals(DisplayPreferences(), persistence.load())
    }

    @Test
    fun lastConversationCacheIsolatesByScopeAndClearsServer() {
        val prefs = FakeSharedPreferences()
        val cache = LastConversationCache(prefs)
        val scopeA = ServerIdentityScope(serverId = "srv-a", userSub = "user-1")
        val scopeB = ServerIdentityScope(serverId = "srv-b", userSub = "user-1")
        val conversations = listOf(
            ConversationSummary(
                treeId = "tree-1",
                version = 5L,
                branches = listOf(
                    BranchSummary(id = "br-1", treeId = "tree-1", title = "Deploy check"),
                ),
            ),
        )

        cache.saveConversations(scopeA, conversations, updatedAtEpochMs = 500L)
        cache.saveLastActiveSelection(scopeA, conversationId = "tree-1", branchId = "br-1", updatedAtEpochMs = 600L)
        cache.saveLastActiveSelection(scopeB, conversationId = "tree-b", branchId = "br-b", updatedAtEpochMs = 700L)

        val loadedA = LastConversationCache(prefs).loadSnapshot(scopeA)
        assertEquals(conversations, loadedA.conversations)
        assertEquals("tree-1", loadedA.lastConversationId)
        assertEquals("br-1", loadedA.lastBranchId)
        assertEquals(600L, loadedA.updatedAtEpochMs)

        cache.clearServer("srv-a")
        assertTrue(cache.loadSnapshot(scopeA).conversations.isEmpty())
        assertNull(cache.loadSnapshot(scopeA).lastBranchId)
        assertEquals("br-b", cache.loadSnapshot(scopeB).lastBranchId)
    }

    @Test
    fun draftPersistenceRoundTripsAdoptsAndIsolatesByScopeAndBranch() {
        val prefs = FakeSharedPreferences()
        val drafts = DraftPersistence(prefs)
        val scope = ServerIdentityScope(serverId = "srv-1", userSub = "u-1")
        val otherScope = ServerIdentityScope(serverId = "srv-2", userSub = "u-1")
        val attachments = listOf(
            DraftAttachment(
                id = "att-1",
                name = "diagram.png",
                mimeType = "image/png",
                sizeBytes = 4096L,
                localUri = "content://media/external/images/1",
                width = 800,
                height = 600,
            ),
        )

        drafts.saveDraft(
            scope = scope,
            branchKey = DraftPersistence.NEW_CONVERSATION_KEY,
            text = "Draft message",
            attachments = attachments,
            updatedAtEpochMs = 999L,
        )
        drafts.saveDraft(scope = otherScope, branchKey = "br-other", text = "Other server draft")

        val loaded = DraftPersistence(prefs).loadDraft(scope, DraftPersistence.NEW_CONVERSATION_KEY)
        assertEquals("Draft message", loaded?.text)
        assertEquals(attachments, loaded?.attachments)
        assertEquals(999L, loaded?.updatedAtEpochMs)

        val adopted = drafts.adoptDraft(scope, DraftPersistence.NEW_CONVERSATION_KEY, "br-42")
        assertEquals("Draft message", adopted?.text)
        assertNull(drafts.loadDraft(scope, DraftPersistence.NEW_CONVERSATION_KEY))
        assertEquals("Draft message", drafts.loadDraft(scope, "br-42")?.text)
        assertEquals(setOf("br-42"), drafts.listDraftKeys(scope))

        // Saving empty text with no attachments deletes the draft.
        drafts.saveDraft(scope = scope, branchKey = "br-42", text = "", attachments = emptyList())
        assertNull(drafts.loadDraft(scope, "br-42"))
        assertEquals("Other server draft", drafts.loadDraft(otherScope, "br-other")?.text)
    }
}
